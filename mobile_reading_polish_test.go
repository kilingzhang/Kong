//go:build !ios && !android

package main

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestMobileStreamHapticsThrottlingAndPreferences(t *testing.T) {
	// 1. Default preference is enabled and persists across save/reload.
	prefPath := filepath.Join(t.TempDir(), "preferences.json")
	prefs, err := readPreferences(prefPath)
	if err != nil {
		t.Fatalf("read default prefs: %v", err)
	}
	if !prefs.Interface.StreamHaptics {
		t.Fatal("expected StreamHaptics default true")
	}
	prefs.Interface.StreamHaptics = false
	if err := writePreferences(prefPath, prefs); err != nil {
		t.Fatalf("write prefs: %v", err)
	}
	reloaded, err := readPreferences(prefPath)
	if err != nil {
		t.Fatalf("reload prefs: %v", err)
	}
	if reloaded.Interface.StreamHaptics {
		t.Fatal("expected persisted StreamHaptics=false after reload")
	}

	// 2. Opening an already-streaming thread seeds silently (0 ticks), then
	// subsequent deltas fire throttled at >=320ms intervals, and turning off
	// StreamHaptics suppresses further ticks.
	a, _, _, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.StreamHaptics = true
	sv.status = "running"
	streamItem := &agentRenderItem{
		ID:        "a-stream",
		TurnID:    "t-stream",
		Kind:      "assistant",
		Status:    "running",
		Completed: false,
		Text:      "Already streamed prefix ",
	}
	sv.items = append(sv.items, streamItem)
	sv.contentSeq++

	ticks := 0
	a.agent.mediaModals.streamHaptics.testHook = func() { ticks++ }

	uiPrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: uiPrefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	if ticks != 0 {
		t.Fatalf("expected 0 haptic ticks on initial open of already-streaming thread, got %d", ticks)
	}

	// Delta #1 immediately fires the first tick.
	streamItem.Text += "token1 "
	sv.contentSeq++
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	if ticks != 1 {
		t.Fatalf("expected 1 haptic tick after first post-seed delta, got %d", ticks)
	}

	// Delta #2 within 100ms is throttled (<320ms).
	streamItem.Text += "token2 "
	sv.contentSeq++
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if ticks != 1 {
		t.Fatalf("expected delta within 320ms window throttled, got %d ticks", ticks)
	}

	// Delta #3 after >=320ms fires tick #2.
	streamItem.Text += "token3 "
	sv.contentSeq++
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if ticks != 2 {
		t.Fatalf("expected 2nd haptic tick after >=320ms elapsed, got %d", ticks)
	}

	// Disabling StreamHaptics suppresses ticks completely.
	a.prefs.Interface.StreamHaptics = false
	streamItem.Text += "token4 "
	sv.contentSeq++
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if ticks != 2 {
		t.Fatalf("expected 0 ticks when StreamHaptics disabled, got %d", ticks)
	}
	_ = blk
	_ = sess
}

func TestMobileDisclosureScrollAnchorPreservation(t *testing.T) {
	a, _, _, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.motion = int(kit.MotionOff)

	// Build a long transcript containing a historical turn with a collapsible
	// thought/tool trace in the middle so toggling it while scrolled up exercises
	// anchor preservation without interfering with TrackScroll.
	sv.items = nil
	for i := 0; i < 10; i++ {
		turnID := fmt.Sprintf("turn-%d", i)
		sv.items = append(sv.items, &agentRenderItem{
			ID:        fmt.Sprintf("u-%d", i),
			TurnID:    turnID,
			Kind:      "user",
			Completed: true,
			Status:    "completed",
			Text:      fmt.Sprintf("Prompt %d: %s", i, strings.Repeat("review layout behavior ", 4)),
		})
		if i == 4 {
			sv.items = append(sv.items, &agentRenderItem{
				ID:             "thought-mid",
				TurnID:         turnID,
				Kind:           "thought",
				Completed:      true,
				Status:         "completed",
				DurationMs:     4000,
				ThoughtSummary: "Checked mobile anchor geometry",
				ThoughtText:    strings.Repeat("Detailed reasoning line verifying scroll anchor stability.\n", 18),
			})
		}
		sv.items = append(sv.items, &agentRenderItem{
			ID:        fmt.Sprintf("a-%d", i),
			TurnID:    turnID,
			Kind:      "assistant",
			Completed: true,
			Status:    "completed",
			Text:      fmt.Sprintf("Answer %d:\n%s", i, strings.Repeat("Steady viewport reading line.\n", 6)),
		})
	}
	sv.contentSeq++
	pv := a.agent.ensurePaneView(blk.ID)

	uiPrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: uiPrefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// Scroll up into historical turn 4 so the disclosure button is visible.
	pv.creating.pinnedBottom = false
	pv.scroll.Y = pv.scroll.MaxY * 0.42
	tt.Frame()
	tt.Frame()

	// Locate the Thought disclosure button in turn 4.
	thoughtLabel := a.msg().AgentThoughtFor(formatAgentWorkDuration(4000))
	btnBefore, ok := tt.AccessByRole(ui.RoleButton, thoughtLabel)
	if !ok {
		// Fall back to searching any worked-for disclosure button.
		workedLabel := a.msg().AgentWorkedFor(formatAgentWorkDuration(4000))
		btnBefore, ok = tt.AccessByRole(ui.RoleButton, workedLabel)
		if !ok {
			t.Fatalf("expected historical disclosure button (%q or %q) in viewport", thoughtLabel, workedLabel)
		}
		thoughtLabel = workedLabel
	}
	yBefore := btnBefore.Bounds.Y

	// Click to expand and verify the clicked header stays anchored within 2pt.
	tt.ClickAt(btnBefore.Bounds.X+16, btnBefore.Bounds.Y+btnBefore.Bounds.H/2)
	tt.Frame()
	tt.Frame()

	btnAfterExpand, ok := tt.AccessByRole(ui.RoleButton, thoughtLabel)
	if !ok {
		t.Fatal("expected disclosure button to remain present after expand")
	}
	if math.Abs(float64(btnAfterExpand.Bounds.Y-yBefore)) > 2.5 {
		t.Fatalf("expected disclosure header anchored on expand (before=%.1f after=%.1f)", yBefore, btnAfterExpand.Bounds.Y)
	}

	// Click again to collapse and verify the header stays anchored within 2pt.
	tt.ClickAt(btnAfterExpand.Bounds.X+16, btnAfterExpand.Bounds.Y+btnAfterExpand.Bounds.H/2)
	tt.Frame()
	tt.Frame()

	btnAfterCollapse, ok := tt.AccessByRole(ui.RoleButton, thoughtLabel)
	if !ok {
		t.Fatal("expected disclosure button to remain present after collapse")
	}
	if math.Abs(float64(btnAfterCollapse.Bounds.Y-yBefore)) > 2.5 {
		t.Fatalf("expected disclosure header anchored on collapse (before=%.1f after=%.1f)", yBefore, btnAfterCollapse.Bounds.Y)
	}
	_ = sess
}
