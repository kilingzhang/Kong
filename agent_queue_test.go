package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	shortcutsui "kong/internal/ui/shortcuts"
)

func clickButtonAtRowIndex(t *testing.T, tt *testpreview.Tester, label string, rowIdx int) {
	t.Helper()
	var matches []ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == label && info.Bounds.W > 0 && info.Bounds.H > 0 {
			matches = append(matches, info.Bounds)
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Y != matches[j].Y {
			return matches[i].Y < matches[j].Y
		}
		return matches[i].X < matches[j].X
	})
	if rowIdx < 0 || rowIdx >= len(matches) {
		t.Fatalf("expected at least %d buttons named %q, got %d (texts=%v)", rowIdx+1, label, len(matches), tt.Texts())
	}
	b := matches[rowIdx]
	tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
}

func extractTurnInputText(raw json.RawMessage) string {
	var parsed struct {
		Input []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"input"`
	}
	_ = json.Unmarshal(raw, &parsed)
	var parts []string
	for _, item := range parsed.Input {
		if item.Type == "text" && strings.TrimSpace(item.Text) != "" {
			parts = append(parts, strings.TrimSpace(item.Text))
		}
	}
	return strings.Join(parts, "\n")
}

func TestAgentQueueSendWhileRunningSteerEditRemoveAndAutoDrain(t *testing.T) {
	var (
		mu         sync.Mutex
		turnStarts []string
		steerCalls []string
		turnSeq    int
	)
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "turn/start":
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-q-%d", turnSeq)
			turnStarts = append(turnStarts, extractTurnInputText(req.Params))
			mu.Unlock()
			turnObj := map[string]any{"id": tid, "status": "inProgress", "items": []any{}}
			b, _ := json.Marshal(map[string]any{"turn": turnObj})
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-m2",
					"turn":     turnObj,
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "turn/steer":
			mu.Lock()
			steerCalls = append(steerCalls, extractTurnInputText(req.Params))
			mu.Unlock()
			var p struct {
				ExpectedTurnID string `json:"expectedTurnId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			b, _ := json.Marshal(map[string]any{"turnId": p.ExpectedTurnID})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tx := a.msg()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	mu.Lock()
	if len(turnStarts) != 1 || turnStarts[0] != "bootstrap turn" {
		mu.Unlock()
		t.Fatalf("expected 1 bootstrap turn/start, got %v", turnStarts)
	}
	mu.Unlock()

	// 1. Submit via Enter while running -> queues #1 and clears composer immediately.
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Queued message alpha")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)

	if pv.Draft != "" {
		t.Fatalf("expected composer draft cleared after queueing, got %q", pv.Draft)
	}
	if !tt.HasText(tx.AgentQueueDeckTitle(1)) || !tt.HasText("Queued message alpha") {
		t.Fatalf("expected queue deck with 1 item, texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.AgentSteerButton()) {
		t.Fatalf("expected Steer action button inside queue row, texts=%v", tt.Texts())
	}
	mu.Lock()
	if len(turnStarts) != 1 || len(steerCalls) != 0 {
		mu.Unlock()
		t.Fatalf("queueing must not fire turn/start or turn/steer immediately: starts=%v steers=%v", turnStarts, steerCalls)
	}
	mu.Unlock()

	// 2. Submit #2 via Queue button and #3 via Enter, then remove #3.
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Queued message beta")
	tt.Frame()
	click(t, tt, tx.AgentQueueButton())
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)

	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Temporary third item")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)

	if !tt.HasText(tx.AgentQueueDeckTitle(3)) {
		t.Fatalf("expected queue deck with 3 items, texts=%v", tt.Texts())
	}
	clickButtonAtRowIndex(t, tt, tx.AgentQueueRemoveTooltip(), 2)
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)
	if !tt.HasText(tx.AgentQueueDeckTitle(2)) || tt.HasText("Temporary third item") {
		t.Fatalf("expected 3rd queued item removed cleanly, texts=%v", tt.Texts())
	}

	// 3. Edit #1 back into composer, refine text, and re-queue (now becomes #2 behind beta).
	clickButtonAtRowIndex(t, tt, tx.AgentQueueEditTooltip(), 0)
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)
	if pv.Draft != "Queued message alpha" {
		t.Fatalf("expected Edit to restore queued prompt into composer draft, got %q", pv.Draft)
	}
	if !tt.HasText(tx.AgentQueueDeckTitle(1)) {
		t.Fatalf("expected 1 item remaining in queue while editing, texts=%v", tt.Texts())
	}
	tt.Type(" refined")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)
	if !tt.HasText(tx.AgentQueueDeckTitle(2)) || !tt.HasText("Queued message alpha refined") {
		t.Fatalf("expected refined message re-queued as #2, texts=%v", tt.Texts())
	}

	// 4. Click Steer on #2 ("Queued message alpha refined") while #1 ("Queued message beta") stays queued!
	clickButtonAtRowIndex(t, tt, tx.AgentSteerButton(), 1)
	pumpWithAdvance(h, a, tt, 150*time.Millisecond)

	mu.Lock()
	gotSteers := append([]string(nil), steerCalls...)
	mu.Unlock()
	if len(gotSteers) != 1 || gotSteers[0] != "Queued message alpha refined" {
		t.Fatalf("expected turn/steer with #2 prompt, got %v", gotSteers)
	}
	if !tt.HasText(tx.AgentSteeredBadge()) || !tt.HasText("Queued message alpha refined") {
		t.Fatalf("expected Steered user bubble in timeline, texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.AgentQueueDeckTitle(1)) || !tt.HasText("Queued message beta") {
		t.Fatalf("expected #1 ('Queued message beta') to remain queued for next turn, texts=%v", tt.Texts())
	}

	// 5. Complete Turn 1 normally -> daemon automatically drains #1 ("Queued message beta") as Turn 2
	//    without ever dropping the session status out of running in the UI!
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-q-1", "status": "completed", "items": []any{}},
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pumpWithAdvance(h, a, tt, 30*time.Millisecond)
		if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && sv.Status != "running" {
			t.Fatalf("expected session status to remain running across queued turn drain, got %q", sv.Status)
		}
		if cur, _, ok := h.svc.FindSession(sess.ID); ok && cur.Status != "running" {
			t.Fatalf("expected store session status to remain running across queued turn drain, got %q", cur.Status)
		}
		mu.Lock()
		nStarts := len(turnStarts)
		mu.Unlock()
		if nStarts >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pumpWithAdvance(h, a, tt, 150*time.Millisecond)

	mu.Lock()
	gotStarts := append([]string(nil), turnStarts...)
	mu.Unlock()
	if len(gotStarts) != 2 || gotStarts[1] != "Queued message beta" {
		t.Fatalf("expected Turn 2 auto-drained with 'Queued message beta', got %v", gotStarts)
	}
	if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && len(sv.Sched.QueuedTurns) != 0 {
		t.Fatalf("expected session queue empty after auto-drain, got %+v", sv.Sched.QueuedTurns)
	}
	if !tt.HasText("Queued message beta") {
		t.Fatalf("expected auto-drained Turn 2 user bubble in timeline, texts=%v", tt.Texts())
	}
}

func TestAgentQueueRendersCitationCards(t *testing.T) {
	h, a, tt, _, sess, blockID := newM2AppHarness(t, nil)
	const quote = "An excerpt from the assistant"
	comment := "How does this apply here?"
	citation := citpkg.Citation{
		Version: citpkg.Version, EnvironmentID: localServerID, ThreadID: sess.ID,
		MessageID: "quoted-message", Text: quote, Comment: &comment, End: len(quote),
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	source := &chat.AgentRenderItem{
		ID: citation.MessageID, TurnID: "turn-m2-1", Kind: "assistant",
		Phase: "final_answer", Status: "completed", Completed: true, Text: quote,
	}
	sv.Items = append(sv.Items, source)
	sv.IndexRenderItem(source)
	sv.ContentSeq++
	link := citpkg.Serialize(citation)
	mixed := "Compare this " + link + " with the other approach."
	for _, prompt := range []string{link, mixed} {
		a.chatCtrl().AgentEnqueueTurn(chat.AgentTurnEnqueueReq{BlockID: blockID, SessionID: sess.ID, Prompt: prompt})
		h.pump(a, tt)
	}

	var cards []ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleLink && info.Name == a.msg().AgentCitationCardLabel() {
			cards = append(cards, info.Bounds)
		}
	}
	if len(cards) != 2 || !tt.HasText(comment) || !tt.HasText("Compare this") ||
		!tt.HasText("with the other approach.") || tt.HasText(citpkg.HrefPrefix) {
		t.Fatalf("expected quote-only and mixed messages to render compact citation cards: %v", tt.Texts())
	}
	saveSnapshot(t, tt, "codex-queue-citations")
	card := cards[0]
	tt.ClickAt(card.X+card.W/2, card.Y+card.H/2)
	pv := a.chatCtrl().State.Panes[blockID]
	if pv.Citations.CitationHighlight.MessageID != citation.MessageID {
		t.Fatalf("queued citation did not reveal its source: %q", pv.Citations.CitationHighlight.MessageID)
	}

	// Drag from the citation itself. The same gesture must not follow its link.
	pv.Citations.CitationHighlight = citpkg.Citation{}
	tt.Press(card.X+card.W/2, card.Y+card.H/2)
	tt.Move(cards[1].X+card.W/2, cards[1].Y+cards[1].H/2)
	tt.Release(cards[1].X+card.W/2, cards[1].Y+cards[1].H/2)
	h.pump(a, tt)
	queued := h.svc.QueuedTurns(sess.ID)
	if len(queued) != 2 || queued[0].Prompt != mixed || queued[1].Prompt != link || pv.Citations.CitationHighlight.MessageID != "" {
		t.Fatalf("dragging a citation should reorder the original prompts without following the link: %v", queued)
	}

	clickButtonAtRowIndex(t, tt, a.msg().AgentQueueEditTooltip(), 0)
	h.pump(a, tt)
	if pv.Draft != mixed {
		t.Fatalf("edit did not restore the original mixed prompt: %q", pv.Draft)
	}
}

func TestAgentQueueRendersRichMessageContent(t *testing.T) {
	h, a, tt, _, sess, blockID := newM2AppHarness(t, nil)
	tt.SetSize(1120, 900)
	imagePath := filepath.Join(h.repoDir, "queue-image.png")
	audioPath := filepath.Join(h.repoDir, "queue-audio.wav")
	filePath := filepath.Join(h.repoDir, "queue-notes.txt")
	for path, data := range map[string][]byte{
		imagePath: makeM2TestPNG(80, 60, color.RGBA{R: 48, G: 130, B: 230, A: 255}),
		audioPath: makeM2TestWAV(2300),
		filePath:  []byte("Queued attachment body"),
	} {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const prompt = "Review @queue-notes.txt\nKeep the second line."
	a.chatCtrl().AgentEnqueueTurn(chat.AgentTurnEnqueueReq{
		BlockID: blockID, SessionID: sess.ID, Prompt: prompt, Attachments: []string{filePath},
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: imagePath, Detail: agentproto.ImageDetailHigh},
			{Kind: agentproto.MediaKindLocalAudio, Path: audioPath, DurationMs: 2300},
		},
		Skills:   []agentproto.SkillInput{{Name: "review", Path: filepath.Join(h.repoDir, "SKILL.md")}},
		Mentions: []agentproto.MentionInput{{Name: "queue-notes.txt", Path: filePath}},
	})
	h.pump(a, tt)

	tx := a.msg()
	for _, label := range []string{"queue-image.png", "queue-audio.wav", "@queue-notes.txt", tx.AgentAudioPlay()} {
		if control, ok := tt.AccessByRole(ui.RoleButton, label); !ok || control.Disabled || control.Offscreen {
			t.Fatalf("expected usable queued content control %q, got %+v", label, control)
		}
	}
	if control, ok := tt.AccessByRole(ui.RoleButton, "queue-notes.txt"); ok {
		t.Fatalf("queued file mention rendered a duplicate attachment chip: %+v", control)
	}
	for _, label := range []string{prompt, "$review", "0:02", chat.AgentImageDetailShortLabel(tx, agentproto.ImageDetailHigh)} {
		if !tt.HasText(label) {
			t.Fatalf("expected queued content %q, texts=%v", label, tt.Texts())
		}
	}
	saveSnapshot(t, tt, "codex-queue-rich")
	click(t, tt, "queue-image.png")
	if preview := a.media().ImagePreview; !preview.Open || preview.Width != 80 || preview.Height != 60 {
		t.Fatalf("queued image did not open its preview: open=%v size=%dx%d", preview.Open, preview.Width, preview.Height)
	}
	tt.Key(0, ui.KeyEscape)

	const last = "The final item stays reachable"
	a.chatCtrl().AgentEnqueueTurn(chat.AgentTurnEnqueueReq{BlockID: blockID, SessionID: sess.ID, Prompt: last})
	h.pump(a, tt)
	tt.SetSize(800, 580)
	imageTile, _ := tt.AccessByRole(ui.RoleButton, "queue-image.png")
	tt.Scroll(imageTile.Bounds.X+imageTile.Bounds.W/2, imageTile.Bounds.Y+12, 0, 340)
	tt.Advance(250 * time.Millisecond)
	if item, ok := tt.AccessByRole(ui.RoleGroup, last); !ok || item.Offscreen {
		t.Fatalf("queue did not scroll to the last message: %+v", item)
	}
	if composer, ok := tt.AccessByRole(ui.RoleTextField, tx.AgentComposerPlaceholder()); !ok || composer.Offscreen {
		t.Fatalf("queue displaced the composer: %+v", composer)
	}
	saveSnapshot(t, tt, "codex-queue-rich-scrolled")
}

func TestAgentQueueReorderChangesAutomaticSendOrder(t *testing.T) {
	started := make(chan string, 4)
	var turnSeq atomic.Int32
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(_ *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method != "turn/start" {
			return agentsvc.MockJSONRPCResponse{}, false, nil
		}
		started <- extractTurnInputText(req.Params)
		turn := map[string]any{"id": fmt.Sprintf("turn-reorder-%d", turnSeq.Add(1)), "status": "inProgress", "items": []any{}}
		b, _ := json.Marshal(map[string]any{"turn": turn})
		go func() {
			time.Sleep(5 * time.Millisecond)
			tr.emitNotify(context.Background(), "turn/started", map[string]any{"threadId": "thr-m2", "turn": turn})
		}()
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
	})
	queue := []string{"Follow-up A", "Follow-up B", "Follow-up C"}
	for _, prompt := range queue {
		click(t, tt, a.msg().AgentComposerPlaceholder())
		tt.Type(prompt)
		tt.Key(0, ui.KeyEnter)
		h.pump(a, tt)
	}
	assertOrder := func(want ...string) {
		t.Helper()
		h.pump(a, tt)
		var got []string
		lastY := float32(-1)
		for _, item := range h.svc.QueuedTurns(sess.ID) {
			got = append(got, item.Prompt)
			bounds, ok := tt.Find(item.Prompt)
			if !ok || bounds.Y <= lastY {
				t.Fatalf("UI does not show queue in server order: %v", tt.Texts())
			}
			lastY = bounds.Y
		}
		if !slices.Equal(got, want) {
			t.Fatalf("queue order %v, want %v", got, want)
		}
	}
	startDrag := func(from, to string) (float32, float32) {
		t.Helper()
		source, hasSource := tt.Find(from)
		target, hasTarget := tt.Find(to)
		if !hasSource || !hasTarget {
			t.Fatalf("missing drag source %q or target %q", from, to)
		}
		tt.Press(source.X+source.W/2, source.Y+source.H/2)
		x, y := target.X+target.W/2, target.Y+target.H/2
		tt.Move(x, y)
		return x, y
	}

	assertOrder(queue...)
	x, y := startDrag(queue[2], queue[0])
	saveSnapshot(t, tt, "codex-queue-reorder-dragging")
	assertOrder(queue...)
	tt.Release(x, y)
	assertOrder(queue[2], queue[0], queue[1])

	x, y = startDrag(queue[2], queue[1])
	tt.Release(x, y)
	assertOrder(queue...)

	x, y = startDrag(queue[1], queue[0])
	tt.Key(0, ui.KeyEscape)
	tt.Release(x, y)
	assertOrder(queue...)

	startDrag(queue[1], queue[0])
	tt.Move(5, 5)
	tt.Release(5, 5)
	assertOrder(queue...)

	click(t, tt, queue[1])
	tt.Key(0, ui.KeyUp)
	want := []string{queue[1], queue[0], queue[2]}
	assertOrder(want...)
	saveSnapshot(t, tt, "codex-queue-reordered")

	if got := <-started; got != "bootstrap turn" {
		t.Fatalf("first turn/start input = %q", got)
	}
	for i, prompt := range want {
		h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
			"threadId": "thr-m2",
			"turn":     map[string]any{"id": fmt.Sprintf("turn-reorder-%d", i+1), "status": "completed", "items": []any{}},
		})
		select {
		case got := <-started:
			if got != prompt {
				t.Fatalf("auto-dispatched input %q, want %q", got, prompt)
			}
		case <-time.After(3 * time.Second):
			var events []string
			for _, ev := range h.pump(a, tt) {
				events = append(events, ev.Type+":"+ev.TurnID+":"+ev.Error)
			}
			t.Fatalf("queued input %q did not auto-dispatch: active=%q queue=%v events=%v", prompt, h.svc.ActiveTurnID(sess.ID), h.svc.QueuedTurns(sess.ID), events)
		}
		if i+1 < len(want) {
			h.waitForEvent(t, a, tt, "turn_started")
		}
	}
	if remaining := h.svc.QueuedTurns(sess.ID); len(remaining) != 0 {
		t.Fatalf("queue still contains messages after dispatch: %v", remaining)
	}
}

func TestAgentQueuePausesOnInterruptAndResumesWithSendNow(t *testing.T) {
	var (
		mu         sync.Mutex
		turnStarts []string
		turnSeq    int
	)
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "turn/start":
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-pause-%d", turnSeq)
			turnStarts = append(turnStarts, extractTurnInputText(req.Params))
			mu.Unlock()
			turnObj := map[string]any{"id": tid, "status": "inProgress", "items": []any{}}
			b, _ := json.Marshal(map[string]any{"turn": turnObj})
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-m2",
					"turn":     turnObj,
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "turn/interrupt":
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-m2",
					"turn":     map[string]any{"id": "turn-pause-1", "status": "interrupted", "items": []any{}},
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tx := a.msg()

	// Queue a follow-up while Turn 1 is running.
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Hold this until I confirm")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)

	// Interrupt Turn 1 via Stop button -> turn completes with status="interrupted".
	click(t, tt, tx.AgentStop())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pumpWithAdvance(h, a, tt, 30*time.Millisecond)
		if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && sv.Status != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pumpWithAdvance(h, a, tt, 250*time.Millisecond)

	// Must NOT auto-start Turn 2 after user explicitly stopped Turn 1.
	mu.Lock()
	nStartsAfterStop := len(turnStarts)
	mu.Unlock()
	if nStartsAfterStop != 1 {
		t.Fatalf("expected queued message NOT to auto-drain on interrupted turn, got turnStarts=%v", turnStarts)
	}
	if !tt.HasText(tx.AgentQueueDeckHintPaused()) || !tt.HasText(tx.AgentQueueSendNowButton()) {
		t.Fatalf("expected paused queue hint and Send now button after interrupt, texts=%v", tt.Texts())
	}

	// Verify zero idle animation frames when settled with Motion: Off.
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero idle RequestFrame pending while paused queue deck sits at rest")
	}

	// Clicking "Send now" dispatches Turn 2 immediately and clears queue.
	click(t, tt, tx.AgentQueueSendNowButton())
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pumpWithAdvance(h, a, tt, 30*time.Millisecond)
		mu.Lock()
		nStarts := len(turnStarts)
		mu.Unlock()
		if nStarts >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pumpWithAdvance(h, a, tt, 150*time.Millisecond)

	mu.Lock()
	gotStarts := append([]string(nil), turnStarts...)
	mu.Unlock()
	if len(gotStarts) != 2 || gotStarts[1] != "Hold this until I confirm" {
		t.Fatalf("expected Send now to start Turn 2 with queued prompt, got %v", gotStarts)
	}
	if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && len(sv.Sched.QueuedTurns) != 0 {
		t.Fatalf("expected queue cleared after Send now, got %+v", sv.Sched.QueuedTurns)
	}
}

func TestAgentComposerContinueAfterInterruptAndQueue(t *testing.T) {
	var (
		mu         sync.Mutex
		turnStarts []string
		turnIDs    []string
		turnSeq    int
	)
	h, a, tt, _, sess, _ := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "turn/start":
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-cont-%d", turnSeq)
			turnStarts = append(turnStarts, extractTurnInputText(req.Params))
			turnIDs = append(turnIDs, tid)
			mu.Unlock()
			turnObj := map[string]any{"id": tid, "status": "inProgress", "items": []any{}}
			b, _ := json.Marshal(map[string]any{"turn": turnObj})
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-m2",
					"turn":     turnObj,
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "turn/interrupt":
			mu.Lock()
			activeID := ""
			if len(turnIDs) > 0 {
				activeID = turnIDs[len(turnIDs)-1]
			}
			mu.Unlock()
			go func(id string) {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-m2",
					"turn":     map[string]any{"id": id, "status": "interrupted", "items": []any{}},
				})
			}(activeID)
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tx := a.msg()

	// Enqueue a follow-up while Turn 1 is running, then interrupt Turn 1.
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Queued after continue")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)

	click(t, tt, tx.AgentStop())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pumpWithAdvance(h, a, tt, 30*time.Millisecond)
		if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && sv.Status != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pumpWithAdvance(h, a, tt, 200*time.Millisecond)

	findButton := func(label string) (disabled, ok bool) {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == label && info.Bounds.W > 0 && info.Bounds.H > 0 {
				return info.Disabled, true
			}
		}
		return false, false
	}

	// Empty composer after interrupt must render enabled Continue (not Send).
	if disabled, ok := findButton(tx.AgentContinue()); !ok || disabled {
		t.Fatalf("expected enabled Continue button on empty interrupted composer, ok=%v disabled=%v", ok, disabled)
	}
	if _, ok := findButton(tx.AgentSend()); ok {
		t.Fatalf("did not expect Send button on empty interrupted composer")
	}

	// Pressing bare Enter in an empty interrupted composer must NOT auto-fire Continue.
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Key(0, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 80*time.Millisecond)
	mu.Lock()
	if len(turnStarts) != 1 {
		mu.Unlock()
		t.Fatalf("bare Enter on empty composer should not trigger Continue, got %v", turnStarts)
	}
	mu.Unlock()

	// Typing text flips Continue -> enabled Send; deleting back to empty flips Send -> enabled Continue.
	tt.Type("custom")
	tt.Frame()
	if disabled, ok := findButton(tx.AgentSend()); !ok || disabled {
		t.Fatalf("expected enabled Send button while draft has text, ok=%v disabled=%v", ok, disabled)
	}
	if _, ok := findButton(tx.AgentContinue()); ok {
		t.Fatalf("did not expect Continue button while draft has text")
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if disabled, ok := findButton(tx.AgentContinue()); !ok || disabled {
		t.Fatalf("expected enabled Continue button restored once draft is cleared, ok=%v disabled=%v", ok, disabled)
	}
	if _, ok := findButton(tx.AgentSend()); ok {
		t.Fatalf("did not expect Send button once draft is cleared")
	}

	// Zero idle animation frames with Motion: Off.
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero idle frames while interrupted composer sits at rest")
	}

	if got := tx.AgentContinuePrompt(); got != "Continue" {
		t.Fatalf("expected en CodexContinuePrompt %q, got %q", "Continue", got)
	}

	// Live locale switch updates button label and localized continuation prompt.
	a.setLanguage("zh-Hans")
	tt.Frame()
	zhTx := a.msg()
	if got := zhTx.AgentContinuePrompt(); got != "继续" {
		t.Fatalf("expected zh-Hans CodexContinuePrompt %q, got %q", "继续", got)
	}
	if disabled, ok := findButton(zhTx.AgentContinue()); !ok || disabled {
		t.Fatalf("expected localized zh-Hans Continue button (%q), ok=%v disabled=%v", zhTx.AgentContinue(), ok, disabled)
	}

	// Click Continue ("继续") -> starts Turn 2 with localized continuation prompt,
	// keeping the paused queue intact until Turn 2 completes cleanly.
	click(t, tt, zhTx.AgentContinue())
	h.waitForEvent(t, a, tt, "turn_started")
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)

	mu.Lock()
	gotTurn2 := turnStarts[1]
	turn2ID := turnIDs[1]
	mu.Unlock()
	if gotTurn2 != "继续" {
		t.Fatalf("expected Turn 2 prompt %q, got %q", "继续", gotTurn2)
	}
	if !tt.HasText(zhTx.AgentStop()) {
		t.Fatalf("expected Stop button while resumed Turn 2 is running, texts=%v", tt.Texts())
	}

	// Complete Turn 2 normally -> queued follow-up ("Queued after continue") auto-drains as Turn 3!
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": turn2ID, "status": "completed", "items": []any{}},
	})
	h.waitForEvent(t, a, tt, "turn_started")
	pumpWithAdvance(h, a, tt, 150*time.Millisecond)

	mu.Lock()
	gotStarts := append([]string(nil), turnStarts...)
	turn3ID := turnIDs[2]
	mu.Unlock()
	if len(gotStarts) != 3 || gotStarts[2] != "Queued after continue" {
		t.Fatalf("expected paused queue to auto-drain after Continue turn completed, got %v", gotStarts)
	}

	// Complete Turn 3 normally -> session settles to idle and empty composer reverts to disabled Send.
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": turn3ID, "status": "completed", "items": []any{}},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pumpWithAdvance(h, a, tt, 30*time.Millisecond)
		if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && sv.Status == "idle" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)
	if disabled, ok := findButton(zhTx.AgentSend()); !ok || !disabled {
		t.Fatalf("expected idle completed session to show disabled Send, ok=%v disabled=%v", ok, disabled)
	}
	if _, ok := findButton(zhTx.AgentContinue()); ok {
		t.Fatalf("did not expect Continue button on idle completed session")
	}
}

func TestAgentComposerContinueAfterFailedTurn(t *testing.T) {
	starts := make(chan agentsvc.MockJSONRPCRequest, 2)
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(_ *agentTestHarness, _ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method == "turn/start" {
			starts <- req
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	<-starts // Discard the harness's initial turn request.
	tx := a.msg()
	const failure = "Fatal error: application network permission was revoked"
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn": map[string]any{
			"id":     a.chatCtrl().State.Sessions[sess.ID].ActiveTurnID,
			"status": "failed",
			"items":  []any{},
			"error":  map[string]any{"message": failure},
		},
	})
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.SessionID == sess.ID && ev.Type == "turn_completed" && ev.Status == "failed"
	})
	if button, ok := tt.AccessByRole(ui.RoleButton, tx.AgentContinue()); !ok || button.Disabled {
		t.Fatalf("expected an enabled Continue button after the turn failed, texts=%v", tt.Texts())
	}
	if !tt.HasText(failure) || tt.HasText(tx.AgentTurnInterrupted()) {
		t.Fatalf("expected the failure banner without an interruption notice, texts=%v", tt.Texts())
	}

	click(t, tt, tx.AgentContinue())
	resumed := waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.SessionID == sess.ID && ev.Type == "turn_started"
	})
	req := <-starts
	if prompt := extractTurnInputText(req.Params); prompt != tx.AgentContinuePrompt() || resumed.ThreadID != "thr-m2" {
		t.Fatalf("expected continuation on the same thread, got prompt=%q thread=%q", prompt, resumed.ThreadID)
	}
	if a.chatCtrl().State.EnsurePaneView(blkID).Draft != "" || tt.HasText(failure) {
		t.Fatalf("expected an empty draft and a cleared error after resuming, texts=%v", tt.Texts())
	}
	if button, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStop()); !ok || button.Disabled {
		t.Fatalf("expected an enabled Stop button on the resumed turn, texts=%v", tt.Texts())
	}
}

func TestAgentComposerContinueErrorPreservesEmptyDraft(t *testing.T) {
	var (
		mu      sync.Mutex
		turnSeq int
	)
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "turn/start":
			mu.Lock()
			turnSeq++
			seq := turnSeq
			mu.Unlock()
			if seq >= 2 {
				return agentsvc.MockJSONRPCResponse{}, true, fmt.Errorf("transient upstream failure")
			}
			turnObj := map[string]any{"id": "turn-err-1", "status": "inProgress", "items": []any{}}
			b, _ := json.Marshal(map[string]any{"turn": turnObj})
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-m2",
					"turn":     turnObj,
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "turn/interrupt":
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-m2",
					"turn":     map[string]any{"id": "turn-err-1", "status": "interrupted", "items": []any{}},
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tx := a.msg()

	click(t, tt, tx.AgentStop())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pumpWithAdvance(h, a, tt, 30*time.Millisecond)
		if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && sv.Status != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pumpWithAdvance(h, a, tt, 150*time.Millisecond)

	// Click Continue -> RPC fails on Turn 2.
	click(t, tt, tx.AgentContinue())
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pumpWithAdvance(h, a, tt, 30*time.Millisecond)
		if sv := a.chatCtrl().State.Sessions[sess.ID]; sv != nil && sv.Status == "error" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)

	if gotDraft := a.chatCtrl().State.EnsurePaneView(blkID).Draft; gotDraft != "" {
		t.Fatalf("expected failed Continue not to pollute empty composer draft, got %q", gotDraft)
	}
	if !tt.HasText(tx.AgentContinue()) {
		t.Fatalf("expected Continue button to remain available for retry after RPC failure, texts=%v", tt.Texts())
	}
}

func TestAgentQueueCmdEnterSteersWithoutSplittingPane(t *testing.T) {
	var (
		mu         sync.Mutex
		steerCalls []string
		turnSeq    int
	)
	h, a, tt, _, _, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "turn/start":
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-cmd-enter-%d", turnSeq)
			mu.Unlock()
			turnObj := map[string]any{"id": tid, "status": "inProgress", "items": []any{}}
			b, _ := json.Marshal(map[string]any{"turn": turnObj})
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-m2",
					"turn":     turnObj,
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "turn/steer":
			mu.Lock()
			steerCalls = append(steerCalls, extractTurnInputText(req.Params))
			mu.Unlock()
			var p struct {
				ExpectedTurnID string `json:"expectedTurnId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			b, _ := json.Marshal(map[string]any{"turnId": p.ExpectedTurnID})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	tx := a.msg()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	initialBlocks := len(a.wsCtrl().EnsureLayout().Blocks)

	if got := shortcutsui.Key(a.prefs.Shortcuts, "pane.split.auto"); got != "" {
		t.Fatalf("expected pane.split.auto default shortcut to be empty, got %q", got)
	}

	// 1. Queue #1 with Enter, then press Cmd+Enter with an empty composer -> steers #1 without splitting.
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Queued first")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)
	if !tt.HasText(tx.AgentQueueDeckTitle(1)) {
		t.Fatalf("expected 1 queued item after Enter, texts=%v", tt.Texts())
	}

	tt.Key(ui.Cmd, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 150*time.Millisecond)
	if len(a.wsCtrl().EnsureLayout().Blocks) != initialBlocks {
		t.Fatalf("Cmd+Enter must not split the pane: blocks=%d want=%d", len(a.wsCtrl().EnsureLayout().Blocks), initialBlocks)
	}
	mu.Lock()
	gotSteers := append([]string(nil), steerCalls...)
	mu.Unlock()
	if len(gotSteers) != 1 || gotSteers[0] != "Queued first" {
		t.Fatalf("expected Cmd+Enter after queuing to steer #1, got %v", gotSteers)
	}
	if tt.HasText(tx.AgentQueueDeckTitle(1)) {
		t.Fatalf("expected queue to be empty after steering #1, texts=%v", tt.Texts())
	}

	// 2. Queue another item, then type a fresh message and press Cmd+Enter -> steers directly while keeping the queue.
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Queued keep")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)

	tt.Type("Direct steer")
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 150*time.Millisecond)
	if len(a.wsCtrl().EnsureLayout().Blocks) != initialBlocks {
		t.Fatalf("Cmd+Enter with draft must not split the pane: blocks=%d want=%d", len(a.wsCtrl().EnsureLayout().Blocks), initialBlocks)
	}
	if pv.Draft != "" {
		t.Fatalf("expected composer draft cleared after direct Cmd+Enter steer, got %q", pv.Draft)
	}
	mu.Lock()
	gotSteers = append([]string(nil), steerCalls...)
	mu.Unlock()
	if len(gotSteers) != 2 || gotSteers[1] != "Direct steer" {
		t.Fatalf("expected Cmd+Enter with text to steer directly, got %v", gotSteers)
	}
	if !tt.HasText(tx.AgentQueueDeckTitle(1)) || !tt.HasText("Queued keep") {
		t.Fatalf("expected previously queued item to stay queued, texts=%v", tt.Texts())
	}

	// 3. Unfocus composer (click outside input), then press Cmd+Enter -> steers the remaining queued item without splitting.
	tt.ClickAt(20, 20)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 150*time.Millisecond)
	if len(a.wsCtrl().EnsureLayout().Blocks) != initialBlocks {
		t.Fatalf("Cmd+Enter while unfocused must not split the pane: blocks=%d want=%d", len(a.wsCtrl().EnsureLayout().Blocks), initialBlocks)
	}
	mu.Lock()
	gotSteers = append([]string(nil), steerCalls...)
	mu.Unlock()
	if len(gotSteers) != 3 || gotSteers[2] != "Queued keep" {
		t.Fatalf("expected unfocused Cmd+Enter to steer remaining queued item, got %v", gotSteers)
	}
}

type uiCrossEngineMockDriver struct {
	name           string
	mu             sync.Mutex
	startedPrompts []string
	interrupts     int
	lastSess       *uiCrossEngineMockSession
}

func (d *uiCrossEngineMockDriver) Name() string { return d.name }
func (d *uiCrossEngineMockDriver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	s := &uiCrossEngineMockSession{cfg: cfg, drv: d, alive: true}
	d.mu.Lock()
	d.lastSess = s
	d.mu.Unlock()
	return s, nil
}
func (d *uiCrossEngineMockDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *uiCrossEngineMockDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *uiCrossEngineMockDriver) Close() error { return nil }

type uiCrossEngineMockSession struct {
	cfg          agentsvc.ProviderSessionConfig
	drv          *uiCrossEngineMockDriver
	mu           sync.Mutex
	alive        bool
	turnSeq      int
	activeTurnID string
}

func (s *uiCrossEngineMockSession) Driver() string             { return s.drv.name }
func (s *uiCrossEngineMockSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *uiCrossEngineMockSession) ServerID() string           { return s.cfg.ServerID }
func (s *uiCrossEngineMockSession) NativeThreadID() string     { return "thr-ui-claude-" + s.cfg.SessionID }
func (s *uiCrossEngineMockSession) Cwd() string                { return s.cfg.Cwd }
func (s *uiCrossEngineMockSession) RuntimeMode() string        { return s.cfg.RuntimeMode }
func (s *uiCrossEngineMockSession) CurrentModel() string       { return s.cfg.Profile.Model }
func (s *uiCrossEngineMockSession) CurrentEffort() string      { return s.cfg.Profile.Effort }
func (s *uiCrossEngineMockSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}
func (s *uiCrossEngineMockSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *uiCrossEngineMockSession) AttachMCP(context.Context, string, string) error { return nil }
func (s *uiCrossEngineMockSession) StartTurn(_ context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	s.drv.mu.Lock()
	s.drv.startedPrompts = append(s.drv.startedPrompts, req.Prompt)
	s.drv.mu.Unlock()

	s.mu.Lock()
	s.turnSeq++
	tid := fmt.Sprintf("turn-ui-claude-%d", s.turnSeq)
	s.activeTurnID = tid
	s.mu.Unlock()

	if s.cfg.OnEvent != nil {
		s.cfg.OnEvent(agentproto.SessionEvent{
			Type:      "turn_started",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.NativeThreadID(),
			TurnID:    tid,
		})
	}
	return tid, nil
}
func (s *uiCrossEngineMockSession) SteerTurn(context.Context, agentsvc.ProviderTurnRequest) (string, bool, error) {
	return "", false, fmt.Errorf("unexpected same-engine SteerTurn")
}
func (s *uiCrossEngineMockSession) InterruptTurn(_ context.Context, _ string) error {
	s.drv.mu.Lock()
	s.drv.interrupts++
	s.drv.mu.Unlock()

	s.mu.Lock()
	tid := s.activeTurnID
	s.activeTurnID = ""
	s.mu.Unlock()
	if tid != "" && s.cfg.OnEvent != nil {
		go s.cfg.OnEvent(agentproto.SessionEvent{
			Type:      "turn_completed",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.NativeThreadID(),
			TurnID:    tid,
			Status:    "interrupted",
		})
	}
	return nil
}
func (s *uiCrossEngineMockSession) ForkSession(context.Context, agentsvc.ProviderForkOptions) (string, error) {
	return "", agentsvc.ErrUnsupportedCapability
}
func (s *uiCrossEngineMockSession) Close() error {
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	return nil
}

func TestAgentQueueAndDirectCrossEngineSteer(t *testing.T) {
	var (
		mu              sync.Mutex
		codexStarts     []string
		codexInterrupts int
		turnSeq         int
	)
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "turn/start":
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-xeng-codex-%d", turnSeq)
			codexStarts = append(codexStarts, extractTurnInputText(req.Params))
			mu.Unlock()
			turnObj := map[string]any{"id": tid, "status": "inProgress", "items": []any{}}
			b, _ := json.Marshal(map[string]any{"turn": turnObj})
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-m2",
					"turn":     turnObj,
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		case "turn/interrupt":
			var p struct {
				ThreadID string `json:"threadId"`
				TurnID   string `json:"turnId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			codexInterrupts++
			mu.Unlock()
			go func() {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": p.ThreadID,
					"turn":     map[string]any{"id": p.TurnID, "status": "interrupted", "items": []any{}},
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})

	claudeDrv := &uiCrossEngineMockDriver{name: agentproto.DriverClaude}
	h.svc.RegisterDriver(claudeDrv)

	tx := a.msg()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)

	// 1. Switch composer engine to Claude while Codex turn is running, queue via Enter, then click Steer.
	pv.PickerUI.EngineOverride = agentproto.EngineClaude
	pv.PickerUI.ModelOverride = "claude-opus-4-6"
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Switch to Claude via queued steer")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 120*time.Millisecond)

	if !tt.HasText(tx.AgentQueueDeckTitle(1)) {
		t.Fatalf("expected cross-engine message queued before steer, texts=%v", tt.Texts())
	}
	clickButtonAtRowIndex(t, tt, tx.AgentSteerButton(), 0)
	pumpWithAdvance(h, a, tt, 250*time.Millisecond)

	mu.Lock()
	gotCodexIntr := codexInterrupts
	mu.Unlock()
	claudeDrv.mu.Lock()
	gotClaudePrompts := append([]string(nil), claudeDrv.startedPrompts...)
	claudeDrv.mu.Unlock()
	if gotCodexIntr != 1 {
		t.Fatalf("expected Codex turn interrupted once on queued cross-engine steer, got %d", gotCodexIntr)
	}
	if len(gotClaudePrompts) != 1 || !strings.Contains(gotClaudePrompts[0], "Switch to Claude via queued steer") {
		t.Fatalf("expected Claude turn started with queued prompt, got %+v", gotClaudePrompts)
	}
	if sv.TurnError != "" {
		t.Fatalf("expected no turn error after cross-engine queued steer, got %q", sv.TurnError)
	}
	if sv.Interrupted || sv.Status != "running" {
		t.Fatalf("expected session running without interrupted notice, status=%q interrupted=%v", sv.Status, sv.Interrupted)
	}
	if len(sv.Sched.QueuedTurns) != 0 {
		t.Fatalf("expected queue empty after cross-engine steer, got %+v", sv.Sched.QueuedTurns)
	}

	// 2. While Claude turn is running, switch composer back to Codex and press Cmd+Enter for direct cross-engine steer.
	pv.PickerUI.EngineOverride = agentproto.EngineCodex
	pv.PickerUI.ModelOverride = "gpt-5.4"
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Direct steer back to Codex")
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	pumpWithAdvance(h, a, tt, 250*time.Millisecond)

	claudeDrv.mu.Lock()
	gotClaudeIntr := claudeDrv.interrupts
	claudeDrv.mu.Unlock()
	mu.Lock()
	gotCodexStarts := append([]string(nil), codexStarts...)
	mu.Unlock()
	if gotClaudeIntr != 1 {
		t.Fatalf("expected Claude turn interrupted once on direct cross-engine steer, got %d", gotClaudeIntr)
	}
	if len(gotCodexStarts) < 2 || !strings.Contains(gotCodexStarts[len(gotCodexStarts)-1], "Direct steer back to Codex") {
		t.Fatalf("expected Codex restarted directly on Cmd+Enter cross-engine steer, starts=%+v", gotCodexStarts)
	}
	if pv.Draft != "" {
		t.Fatalf("expected composer draft cleared after direct cross-engine steer, got %q", pv.Draft)
	}
	if sv.TurnError != "" {
		t.Fatalf("expected no turn error after direct cross-engine steer, got %q", sv.TurnError)
	}
}
