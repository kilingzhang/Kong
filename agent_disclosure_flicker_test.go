//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"fmt"
	"kong/internal/agentproto"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestAgentDisclosureExpandDoesNotFlashOffscreenTurnsOrJumpBelow(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Developer.MinimalStream = true
	a.motion = int(kit.MotionNatural)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Disclosure-Flicker", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Disclosure flicker regression", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1024, 900)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "turn-live"

	// Populate >8 completed historical turns containing wide Markdown tables so
	// offscreen virtualization activates and cold-remounting them would trigger
	// TableFillWidth height drift if disclosure toggles wiped turnHeights.
	var items []*chat.AgentRenderItem
	tableMD := strings.Join([]string{
		"| Component | Scope | Policy | Notes |",
		"| --- | --- | --- | --- |",
		"| Sampler | Host + Session | 2s batch check | Reuses single process sample pass with cached metadata across turns |",
		"| Limiter | Per-session CPU & RSS | Confirm after 1s | Isolates shared daemons and never touches unrelated user terminals |",
		"| Recovery | Original thread ID | Diagnostic turn first | Resumes queued prompts only after root cause is confirmed safe |",
	}, "\n")
	for i := 0; i < 10; i++ {
		tid := fmt.Sprintf("turn-hist-%02d", i)
		items = append(items,
			&chat.AgentRenderItem{
				ID:        fmt.Sprintf("u-%02d", i),
				TurnID:    tid,
				Kind:      "user",
				Completed: true,
				Status:    "completed",
				Text:      fmt.Sprintf("Historical prompt %02d reviewing architecture and verification details.", i),
			},
			&chat.AgentRenderItem{
				ID:        fmt.Sprintf("a-%02d", i),
				TurnID:    tid,
				Kind:      "assistant",
				Completed: true,
				Status:    "completed",
				Text:      fmt.Sprintf("## Section %02d\n\n%s\n\nSummary paragraph %02d explaining invariants.", i, tableMD, i),
			},
		)
	}

	// Active running turn with 3 commentary updates (first 2 folded under
	// "Worked for ... · 2 updates") and an active tool step right below.
	startMs := tt.Now().Add(-2 * time.Minute).UnixMilli()
	items = append(items,
		&chat.AgentRenderItem{
			ID:        "u-live",
			TurnID:    "turn-live",
			Kind:      "user",
			Completed: true,
			Status:    "completed",
			SentAtMs:  startMs,
			Text:      "Go ahead and implement this plan now.",
		},
		&chat.AgentRenderItem{
			ID:        "c-live-1",
			TurnID:    "turn-live",
			Kind:      "commentary",
			Completed: true,
			Status:    "completed",
			SentAtMs:  startMs + 1000,
			Text:      "First folded update: wired per-session quota hooks and verified marker isolation across background processes and tool shells.",
		},
		&chat.AgentRenderItem{
			ID:        "c-live-2",
			TurnID:    "turn-live",
			Kind:      "commentary",
			Completed: true,
			Status:    "completed",
			SentAtMs:  startMs + 2000,
			Text:      "Second folded update: confirmed CPU time conversion on Apple Silicon and cross-checked memory pressure recovery paths.",
		},
		&chat.AgentRenderItem{
			ID:        "c-live-3",
			TurnID:    "turn-live",
			Kind:      "commentary",
			Completed: true,
			Status:    "completed",
			SentAtMs:  startMs + 3000,
			Text:      "Latest visible inline update shown right beneath the folded updates row.",
		},
		&chat.AgentRenderItem{
			ID:        "cmd-live",
			TurnID:    "turn-live",
			Kind:      "command",
			Completed: false,
			Status:    "running",
			SentAtMs:  startMs + 4000,
			Command:   "go test ./internal/resourcediag",
		},
	)
	for _, it := range items {
		sv.IndexRenderItem(it)
	}
	sv.Items = items
	sv.ContentSeq++

	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Creating.PinnedBottom = true
	pv.Scroll.Y = 1e9
	for i := 0; i < 6; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	turnHeightsBefore := len(pv.MdLayout.TurnHeights)
	if turnHeightsBefore < 8 {
		t.Fatalf("expected turnHeights cache populated for long transcript, got %d", turnHeightsBefore)
	}

	updatesBtn, ok := findAccessContaining(tt, "2 updates")
	if !ok {
		t.Fatalf("expected folded updates disclosure button, texts=%v", tt.Texts())
	}
	belowRow, ok := findAccessContaining(tt, "go test ./internal/resourcediag")
	if !ok {
		t.Fatalf("expected running command row below updates disclosure, texts=%v", tt.Texts())
	}
	headerYBefore := updatesBtn.Bounds.Y
	belowYBefore := belowRow.Bounds.Y

	// Click to expand "Worked for ... · 2 updates" with motion enabled.
	tt.ClickAt(updatesBtn.Bounds.X+24, updatesBtn.Bounds.Y+updatesBtn.Bounds.H/2)

	prevBelowY := belowYBefore
	maxBelowY := belowYBefore
	for frame := 1; frame <= 24; frame++ {
		if frame > 1 {
			tt.Advance(16 * time.Millisecond)
		}
		tt.Frame()

		if len(pv.MdLayout.TurnHeights) < turnHeightsBefore {
			t.Fatalf("frame %d: disclosure click wiped turnHeights (%d -> %d)", frame, turnHeightsBefore, len(pv.MdLayout.TurnHeights))
		}
		curBtn, ok := findAccessContaining(tt, "2 updates")
		if !ok {
			t.Fatalf("frame %d: updates disclosure row vanished from viewport (scrollY=%.1f maxY=%.1f)", frame, pv.Scroll.Y, pv.Scroll.MaxY)
		}
		if math.Abs(float64(curBtn.Bounds.Y-headerYBefore)) > 2.0 {
			t.Fatalf("frame %d: viewport flashed/shifted above disclosure header (before=%.1f now=%.1f)", frame, headerYBefore, curBtn.Bounds.Y)
		}
		curBelow, ok := findAccessContaining(tt, "go test ./internal/resourcediag")
		if !ok {
			t.Fatalf("frame %d: row below disclosure vanished", frame)
		}
		if frame == 1 && curBelow.Bounds.Y > belowYBefore+2.0 {
			t.Fatalf("frame 1: blank-gap flash exploded below disclosure before animation started (before=%.1f frame1=%.1f)", belowYBefore, curBelow.Bounds.Y)
		}
		if curBelow.Bounds.Y < prevBelowY-1.5 {
			t.Fatalf("frame %d: row below disclosure snapped back upward mid-expand (prev=%.1f now=%.1f)", frame, prevBelowY, curBelow.Bounds.Y)
		}
		prevBelowY = curBelow.Bounds.Y
		if curBelow.Bounds.Y > maxBelowY {
			maxBelowY = curBelow.Bounds.Y
		}
	}
	if maxBelowY <= belowYBefore+20 {
		t.Fatalf("expected folded updates body to expand smoothly downward (before=%.1f max=%.1f)", belowYBefore, maxBelowY)
	}
}

func TestAgentToolCardShowMoreDoesNotFlashOnFirstFrame(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionNatural)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Tool-More-Flicker", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Tool card show more regression", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1024, 900)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	var outLines []string
	for i := 1; i <= 40; i++ {
		outLines = append(outLines, fmt.Sprintf("agent_ui.go:%d: matching line %02d for tool card expand animation check", i*10, i))
	}
	sv.Items = []*chat.AgentRenderItem{
		{
			ID:        "u1",
			TurnID:    "t1",
			Kind:      "user",
			Completed: true,
			Status:    "completed",
			Text:      "Search timeline disclosures",
		},
		{
			ID:        "srch1",
			TurnID:    "t1",
			Kind:      "command",
			Completed: true,
			Status:    "completed",
			Command:   "rg -n disclosureAnchor .",
			Actions: []agentproto.CommandActionMeta{{
				Kind:  "search",
				Query: "disclosureAnchor",
				Path:  h.repoDir,
			}},
			Output: strings.Join(outLines, "\n"),
		},
		{
			ID:        "a1",
			TurnID:    "t1",
			Kind:      "assistant",
			Completed: true,
			Status:    "completed",
			Text:      "Search completed cleanly.",
		},
	}
	sv.ContentSeq++

	for i := 0; i < 4; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	// 1. Expand the tool step row itself: verify Frame 1 does not explode to full height then snap back.
	stepBtn, ok := findAccessContaining(tt, "disclosureAnchor")
	if !ok {
		t.Fatalf("expected collapsed search step row, texts=%v", tt.Texts())
	}
	ansBefore, ok := findAccessContaining(tt, "Search completed cleanly.")
	if !ok {
		t.Fatalf("expected assistant reply below search step, texts=%v", tt.Texts())
	}
	ansYBefore := ansBefore.Bounds.Y
	tt.ClickAt(stepBtn.Bounds.X+24, stepBtn.Bounds.Y+stepBtn.Bounds.H/2)
	prevAnsY := ansYBefore
	maxAnsY := ansYBefore
	for frame := 1; frame <= 24; frame++ {
		if frame > 1 {
			tt.Advance(16 * time.Millisecond)
		}
		tt.Frame()
		curAns, ok := findAccessContaining(tt, "Search completed cleanly.")
		if !ok {
			t.Fatalf("step frame %d: assistant reply vanished", frame)
		}
		if frame == 1 && curAns.Bounds.Y > ansYBefore+2.0 {
			t.Fatalf("step frame 1: tool step blank-gap flash exploded (before=%.1f frame1=%.1f)", ansYBefore, curAns.Bounds.Y)
		}
		if curAns.Bounds.Y < prevAnsY-1.5 {
			t.Fatalf("step frame %d: assistant reply snapped back upward mid-expand (prev=%.1f now=%.1f)", frame, prevAnsY, curAns.Bounds.Y)
		}
		prevAnsY = curAns.Bounds.Y
		if curAns.Bounds.Y > maxAnsY {
			maxAnsY = curAns.Bounds.Y
		}
	}
	if maxAnsY <= ansYBefore+20 {
		t.Fatalf("expected tool step to expand smoothly downward (before=%.1f max=%.1f)", ansYBefore, maxAnsY)
	}

	// 2. Expand "Show N more lines" inside the search card: verify Frame 1 does not jump to maxH then snap back.
	moreBtn, ok := findAccessContaining(tt, "more lines")
	if !ok {
		t.Fatalf("expected Show more lines button on expanded search card, texts=%v", tt.Texts())
	}
	moreYBefore := moreBtn.Bounds.Y
	tt.ClickAt(moreBtn.Bounds.X+24, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)

	prevY := moreYBefore
	maxY := moreYBefore
	for frame := 1; frame <= 24; frame++ {
		if frame > 1 {
			tt.Advance(16 * time.Millisecond)
		}
		tt.Frame()
		curBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentToolShowLess())
		if !ok {
			t.Fatalf("frame %d: expected Show less button after expanding tool card", frame)
		}
		if frame == 1 && curBtn.Bounds.Y > moreYBefore+2.0 {
			t.Fatalf("frame 1: tool card jumped to full height on first frame (before=%.1f frame1=%.1f)", moreYBefore, curBtn.Bounds.Y)
		}
		if curBtn.Bounds.Y < prevY-1.5 {
			t.Fatalf("frame %d: tool card snapped back upward mid-expand (prev=%.1f now=%.1f)", frame, prevY, curBtn.Bounds.Y)
		}
		prevY = curBtn.Bounds.Y
		if curBtn.Bounds.Y > maxY {
			maxY = curBtn.Bounds.Y
		}
	}
	if maxY <= moreYBefore+20 {
		t.Fatalf("expected tool card to expand smoothly downward (before=%.1f max=%.1f)", moreYBefore, maxY)
	}
}

func TestAgentQueueDeckCollapseDoesNotFlashFullHeightOnFinalFrame(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionNatural)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Queue-Flicker", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Queue collapse regression", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1024, 820)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Run task"},
	}
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
		{ID: "q1", Prompt: "Queued follow-up 1 verifying smooth collapse with zero final-frame flash."},
		{ID: "q2", Prompt: "Queued follow-up 2 verifying smooth collapse with zero final-frame flash."},
	}
	sv.ContentSeq++

	for i := 0; i < 20; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	q1Open, ok := findAccessContaining(tt, "Queued follow-up 1")
	if !ok {
		t.Fatalf("expected queued turn card open before collapse, texts=%v", tt.Texts())
	}
	openTopY := q1Open.Bounds.Y

	// Clear the queue to trigger the collapse animation and verify no final-frame
	// full-height bounce occurs when prog reaches <= 0.005.
	sv.Sched.QueuedTurns = nil
	sv.ContentSeq++
	prevDeckTop := openTopY
	for frame := 1; frame <= 36; frame++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		q1Now, present := findAccessContaining(tt, "Queued follow-up 1")
		if !present {
			break
		}
		if q1Now.Bounds.Y < prevDeckTop-2.0 {
			t.Fatalf("frame %d: closing queue deck bounced back upward/full-height (prevTop=%.1f nowTop=%.1f)", frame, prevDeckTop, q1Now.Bounds.Y)
		}
		prevDeckTop = q1Now.Bounds.Y
	}
	if _, stillOpen := findAccessContaining(tt, "Queued follow-up 1"); stillOpen {
		t.Fatal("expected queued turn deck to finish collapsing")
	}
}

func TestSidebarBottomDrawersDoNotJumpFromTopToBottomOnFirstFrame(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Sidebar-Jump", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = h.svc.CreateSession(proj.ID, "Recent thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	settledSess, snap, err := h.svc.CreateSession(proj.ID, "Settled thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	nowMs := time.Now().UnixMilli()
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == settledSess.ID {
			snap.Sessions[i].SettledAt = &nowMs
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1200, 840)
	tt.SetDark(false)

	tt.Frame()
	settled1, ok := findAccessContaining(tt, "Done")
	if !ok {
		settled1, ok = findAccessContaining(tt, a.msg().SidebarSettledShelf())
	}
	if !ok {
		t.Fatalf("frame 1: expected settled drawer header in sidebar, texts=%v", tt.Texts())
	}
	y1 := settled1.Bounds.Y

	tt.Frame()
	settled2, ok := findAccessContaining(tt, settled1.Name)
	if !ok {
		t.Fatalf("frame 2: settled drawer header vanished")
	}
	y2 := settled2.Bounds.Y
	if math.Abs(float64(y2-y1)) > 48 {
		t.Fatalf("sidebar bottom drawer jumped vertically between Frame 1 (y=%.1f) and Frame 2 (y=%.1f)", y1, y2)
	}
}

func TestAgentMinimalWorkGroupDebouncesSubSecondTailThinking(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Developer.MinimalStream = true
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("TailThink-Debounce", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Tail thinking debounce", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1024, 760)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tx := a.msg()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-tail"

	exitOne := int32(1)
	nowMs := tt.Now().UnixMilli()
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t-tail", Kind: "user", Completed: true, Status: "completed", SentAtMs: nowMs - 5000, Text: "Inspect files"},
		{
			ID: "cmd1", TurnID: "t-tail", Kind: "command", Completed: true, Status: "completed", DurationMs: 500,
			Command: "sed -n '1,10p' main.go", Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: filepath.Join(h.repoDir, "main.go"), Name: "main.go"}},
		},
		{ID: "cmd2", TurnID: "t-tail", Kind: "command", Completed: true, Status: "failed", DurationMs: 200, Command: "false", ExitCode: &exitOne},
		{ID: "th-tail", TurnID: "t-tail", Kind: "thought", Completed: false, Status: "running", StartedAtMs: nowMs, ThoughtSummary: "Quick tail check"},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++

	wantSummary := chat.AgentToolGroupSummary(tx, h.repoDir, sv.Items[1:3])
	wantExitBadge := tx.AgentToolExitCode("1")

	tt.Frame()
	if !tt.HasText(wantSummary) || tt.HasText(tx.AgentThinkingBare()) || !tt.HasText(wantExitBadge) {
		t.Fatalf("expected tool summary %q and exit badge %q during <1s thought at 0ms, texts=%v", wantSummary, wantExitBadge, tt.Texts())
	}

	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(wantSummary) || tt.HasText(tx.AgentThinkingBare()) {
		t.Fatalf("expected tool summary %q without bare thinking at 500ms, texts=%v", wantSummary, tt.Texts())
	}

	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	wantThinking1s := tx.AgentThinkingFor("1s")
	if !tt.HasText(wantThinking1s) {
		t.Fatalf("expected %q once tail thought crosses 1s, texts=%v", wantThinking1s, tt.Texts())
	}
	if tt.HasText(wantExitBadge) {
		t.Fatalf("did not expect stale tool failure badge %q while showing %q, texts=%v", wantExitBadge, wantThinking1s, tt.Texts())
	}

	sv.Items[3].Completed = true
	sv.Items[3].Status = "completed"
	sv.ContentSeq++
	tt.Frame()
	if !tt.HasText(wantSummary) || !tt.HasText(wantExitBadge) {
		t.Fatalf("expected restored tool summary %q and badge %q after thought completes, texts=%v", wantSummary, wantExitBadge, tt.Texts())
	}
}

func TestAgentSubagentRowsHugContentAndTooltipDoesNotStealSiblingHover(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Subagent-Hover-Fix", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "Subagent hover isolation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	nowMs := time.Now().UnixMilli()
	sub1, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID, ParentThreadID: "th-p", ParentTurnID: "turn-1",
		ThreadID: "th-s27", SubagentID: "codex:th-s27", AgentPath: "/root/schema27",
		Origin: agentproto.SubagentOriginProviderNative, Status: agentproto.SubagentStatusFailed,
		Model: "gpt-5.4", Result: "Schema27 failure preview.", StartedAtMs: nowMs - 9000, CompletedAtMs: nowMs - 8000,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub2, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID, ParentThreadID: "th-p", ParentTurnID: "turn-1",
		ThreadID: "th-s27b", SubagentID: "codex:th-s27b", AgentPath: "/root/schema27b",
		Origin: agentproto.SubagentOriginProviderNative, Status: agentproto.SubagentStatusRunning,
		Model: "gpt-5.4-mini", StartedAtMs: nowMs - 4000,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "turn-1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", Text: "Run two schema workers"},
		{ID: "cmd1", TurnID: "turn-1", Kind: "command", Completed: true, Status: "completed", Command: "echo prep", StartedAtMs: nowMs - 9500, CompletedAtMs: nowMs - 9100},
		{
			ID: "sub:1", TurnID: "turn-1", Kind: "subagent", Status: agentproto.SubagentStatusFailed, StartedAtMs: nowMs - 9000, CompletedAtMs: nowMs - 8000,
			Subagents: []agentproto.SubagentStateMeta{{
				SessionID: sub1.ID, SubagentID: "codex:th-s27", ThreadID: "th-s27",
				Title: "Schema27", Status: agentproto.SubagentStatusFailed, Message: "Schema27 failure preview.", StartedAtMs: nowMs - 9000, CompletedAtMs: nowMs - 8000,
			}},
		},
		{ID: "cmd2", TurnID: "turn-1", Kind: "command", Completed: false, Status: "running", Command: "echo wait", StartedAtMs: nowMs - 4500},
		{
			ID: "sub:2", TurnID: "turn-1", Kind: "subagent", Status: agentproto.SubagentStatusRunning, StartedAtMs: nowMs - 4000,
			Subagents: []agentproto.SubagentStateMeta{{
				SessionID: sub2.ID, SubagentID: "codex:th-s27b", ThreadID: "th-s27b",
				Title: "Schema27b", Status: agentproto.SubagentStatusRunning, Progress: "Schema27b active preview.", StartedAtMs: nowMs - 4000,
			}},
		},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++

	tt := newTester(t, a)
	tt.SetSize(1024, 760)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()
	tt.Frame()

	r1, ok1 := tt.Find("Schema27 · Failed")
	if !ok1 {
		t.Fatalf("expected Schema27 row button, texts=%v", tt.Texts())
	}
	var r2 ui.Rect
	var ok2 bool
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, "Schema27b · ") {
			r2 = info.Bounds
			ok2 = true
			break
		}
	}
	if !ok2 {
		t.Fatalf("expected Schema27b row button, texts=%v", tt.Texts())
	}
	if r1.W >= 360 || r2.W >= 360 {
		t.Fatalf("expected subagent rows to hug content (<360pt), got r1.W=%.1f r2.W=%.1f", r1.W, r2.W)
	}

	tt.Move(r2.X+20, r2.Y+r2.H/2)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tipNode, okTip := tt.Find("Running · gpt-5.4-mini")
	if !okTip {
		t.Fatalf("expected Schema27b tooltip visible on hover, texts=%v", tt.Texts())
	}
	if tipNode.X < r2.X+r2.W {
		t.Fatalf("expected Schema27b tooltip to open right of row (rowEnd=%.1f tipX=%.1f)", r2.X+r2.W, tipNode.X)
	}

	// Moving pointer into empty space right of Schema27 must not hit Schema27 or open its tooltip.
	tt.Move(r1.X+r1.W+120, r1.Y+r1.H/2)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if tt.HasText("Schema27 failure preview.") || tt.HasText("Failed · gpt-5.4") {
		t.Fatalf("moving right of Schema27 unexpectedly hovered Schema27, texts=%v", tt.Texts())
	}
}

func TestAgentPinnedStreamContentSeqDoesNotPulseScrollMoving(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Developer.MinimalStream = true
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Pinned-ScrollMoving", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Pinned scrollMoving check", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-live"
	var items []*chat.AgentRenderItem
	for i := range 18 {
		tid := fmt.Sprintf("t-hist-%02d", i)
		items = append(items,
			&chat.AgentRenderItem{ID: fmt.Sprintf("u-%02d", i), TurnID: tid, Kind: "user", Completed: true, Status: "completed", Text: fmt.Sprintf("Prompt %02d for tall transcript.", i)},
			&chat.AgentRenderItem{ID: fmt.Sprintf("a-%02d", i), TurnID: tid, Kind: "assistant", Completed: true, Status: "completed", Text: fmt.Sprintf("Answer %02d with enough text to ensure scroll MaxY grows past viewport height.", i)},
		)
	}
	items = append(items,
		&chat.AgentRenderItem{ID: "u-live", TurnID: "t-live", Kind: "user", Completed: true, Status: "completed", Text: "Live prompt"},
		&chat.AgentRenderItem{ID: "cmd-live", TurnID: "t-live", Kind: "command", Completed: false, Status: "running", Command: "echo running"},
	)
	sv.Items = items
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++

	tt := newTester(t, a)
	tt.SetSize(960, 640)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	pv.Creating.PinnedBottom = true
	pv.Scroll.Y = 1e9
	tt.Frame()
	tt.Frame()
	if pv.Scroll.MaxY < 200 {
		t.Fatalf("expected scrollable transcript, got MaxY=%.1f", pv.Scroll.MaxY)
	}

	for step := range 3 {
		sv.ContentSeq++
		tt.Frame()
		if pv.ScrollAnchor.ScrollMoving {
			t.Fatalf("step %d: unchanged-height contentSeq update pulsed scrollMoving (scrollY=%.1f lastRendered=%.1f maxY=%.1f)",
				step, pv.Scroll.Y, pv.ScrollAnchor.LastRenderedScrollY, pv.Scroll.MaxY)
		}
		if pv.ScrollAnchor.LastRenderedScrollY > pv.Scroll.MaxY+1 {
			t.Fatalf("step %d: lastRenderedScrollY leaked unclamped sentinel %.1f > maxY %.1f", step, pv.ScrollAnchor.LastRenderedScrollY, pv.Scroll.MaxY)
		}
	}
}

func TestAgentPostCompactionTimerDoesNotTickSettledSegment(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Developer.MinimalStream = true
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Compaction-Timer", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Compaction timer isolation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1024, 820)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-cmp"

	t0 := tt.Now()
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t-cmp", Kind: "user", Completed: true, Status: "completed", SentAtMs: t0.Add(-90 * time.Second).UnixMilli(), Text: "Long multi-stage turn"},
		{ID: "th0", TurnID: "t-cmp", Kind: "thought", Completed: true, Status: "completed", DurationMs: 5000, ThoughtSummary: "Before compaction thinking"},
		{ID: "cmd0", TurnID: "t-cmp", Kind: "command", Completed: true, Status: "completed", DurationMs: 10000, Command: "echo pre-compact"},
		{ID: "a0", TurnID: "t-cmp", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Pre-compaction checkpoint."},
		{ID: "cmp1", TurnID: "t-cmp", Kind: "compaction", Completed: true, Status: "completed", DurationMs: 2000},
		{ID: "cm-post-1", TurnID: "t-cmp", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", SentAtMs: t0.Add(-25 * time.Second).UnixMilli(), Text: "Post-compaction update 1."},
		{ID: "cm-post-2", TurnID: "t-cmp", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", SentAtMs: t0.Add(-10 * time.Second).UnixMilli(), Text: "Post-compaction update 2."},
		{ID: "cmd1", TurnID: "t-cmp", Kind: "command", Completed: false, Status: "running", StartedAtMs: t0.UnixMilli(), Command: "echo post-compact"},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++

	tt.Frame()
	wantSettled := a.msg().AgentWorkedFor("15s")
	if !tt.HasText(wantSettled) {
		t.Fatalf("expected settled pre-compaction label %q, texts=%v", wantSettled, tt.Texts())
	}

	tt.Advance(5 * time.Second)
	tt.Frame()
	if !tt.HasText(wantSettled) {
		t.Fatalf("settled pre-compaction label %q mutated after advancing post-compaction live timer, texts=%v", wantSettled, tt.Texts())
	}
	if !tt.HasText(a.msg().AgentWorkedForUpdates("30s", 1)) {
		t.Fatalf("expected live post-compaction updates label %q after 5s, texts=%v", a.msg().AgentWorkedForUpdates("30s", 1), tt.Texts())
	}
	if gotTurnMs := chat.AgentSingleTurnWorkedMs(sv, "t-cmp"); gotTurnMs < 29_000 {
		t.Fatalf("expected post-compaction live turn clock under turn key >= 29s, got %dms", gotTurnMs)
	}
}
