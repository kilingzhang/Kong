//go:build !ios && !android

package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
)

func TestAgentDisclosureExpandDoesNotFlashOffscreenTurnsOrJumpBelow(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Developer.MinimalStream = true
	a.motion = int(motionNatural)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Disclosure-Flicker", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Disclosure flicker regression", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1024, 900)
	tt.SetDark(false)
	a.bindActivePaneToSession(sess.ID)
	blkID := a.ensureLayout().activeWindow().FocusedBlockID

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydration.hydrated = true
	sv.status = "running"
	sv.activeTurnID = "turn-live"

	// Populate >8 completed historical turns containing wide Markdown tables so
	// offscreen virtualization activates and cold-remounting them would trigger
	// TableFillWidth height drift if disclosure toggles wiped turnHeights.
	var items []*agentRenderItem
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
			&agentRenderItem{
				ID:        fmt.Sprintf("u-%02d", i),
				TurnID:    tid,
				Kind:      "user",
				Completed: true,
				Status:    "completed",
				Text:      fmt.Sprintf("Historical prompt %02d reviewing architecture and verification details.", i),
			},
			&agentRenderItem{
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
		&agentRenderItem{
			ID:        "u-live",
			TurnID:    "turn-live",
			Kind:      "user",
			Completed: true,
			Status:    "completed",
			SentAtMs:  startMs,
			Text:      "Go ahead and implement this plan now.",
		},
		&agentRenderItem{
			ID:        "c-live-1",
			TurnID:    "turn-live",
			Kind:      "commentary",
			Completed: true,
			Status:    "completed",
			SentAtMs:  startMs + 1000,
			Text:      "First folded update: wired per-session quota hooks and verified marker isolation across background processes and tool shells.",
		},
		&agentRenderItem{
			ID:        "c-live-2",
			TurnID:    "turn-live",
			Kind:      "commentary",
			Completed: true,
			Status:    "completed",
			SentAtMs:  startMs + 2000,
			Text:      "Second folded update: confirmed CPU time conversion on Apple Silicon and cross-checked memory pressure recovery paths.",
		},
		&agentRenderItem{
			ID:        "c-live-3",
			TurnID:    "turn-live",
			Kind:      "commentary",
			Completed: true,
			Status:    "completed",
			SentAtMs:  startMs + 3000,
			Text:      "Latest visible inline update shown right beneath the folded updates row.",
		},
		&agentRenderItem{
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
		sv.indexRenderItem(it)
	}
	sv.items = items
	sv.contentSeq++

	pv := a.agent.ensurePaneView(blkID)
	pv.creating.pinnedBottom = true
	pv.scroll.Y = 1e9
	for i := 0; i < 6; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	turnHeightsBefore := len(pv.mdLayout.turnHeights)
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

		if len(pv.mdLayout.turnHeights) < turnHeightsBefore {
			t.Fatalf("frame %d: disclosure click wiped turnHeights (%d -> %d)", frame, turnHeightsBefore, len(pv.mdLayout.turnHeights))
		}
		curBtn, ok := findAccessContaining(tt, "2 updates")
		if !ok {
			t.Fatalf("frame %d: updates disclosure row vanished from viewport (scrollY=%.1f maxY=%.1f)", frame, pv.scroll.Y, pv.scroll.MaxY)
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
	a.motion = int(motionNatural)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Tool-More-Flicker", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Tool card show more regression", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1024, 900)
	tt.SetDark(false)
	a.bindActivePaneToSession(sess.ID)

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydration.hydrated = true
	var outLines []string
	for i := 1; i <= 40; i++ {
		outLines = append(outLines, fmt.Sprintf("agent_ui.go:%d: matching line %02d for tool card expand animation check", i*10, i))
	}
	sv.items = []*agentRenderItem{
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
			Actions: []agentsvc.CommandActionMeta{{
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
	sv.contentSeq++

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
	a.motion = int(motionNatural)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Queue-Flicker", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Queue collapse regression", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1024, 820)
	tt.SetDark(false)
	a.bindActivePaneToSession(sess.ID)

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydration.hydrated = true
	sv.status = "running"
	sv.items = []*agentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Run task"},
	}
	sv.schedUI.queuedTurns = []agentsvc.QueuedTurn{
		{ID: "q1", Prompt: "Queued follow-up 1 verifying smooth collapse with zero final-frame flash."},
		{ID: "q2", Prompt: "Queued follow-up 2 verifying smooth collapse with zero final-frame flash."},
	}
	sv.contentSeq++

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
	sv.schedUI.queuedTurns = nil
	sv.contentSeq++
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
	a.motion = int(motionOff)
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
	a.applyAgentIndex(snap)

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
