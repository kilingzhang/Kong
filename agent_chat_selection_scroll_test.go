package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

func TestAgentChatDoubleClickSelectionKeepsTimelineStill(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Selection-Jump", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Selection Jump", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1180, 780)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	_, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 40)
	tt.Frame()
	tt.Frame()

	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = pv.Scroll.MaxY / 2
	for range 3 {
		tt.Frame()
	}

	var target ui.AccessInfo
	found := false
	for _, info := range tt.AccessAll() {
		if len(info.Name) > 40 && info.Bounds.W > 50 && info.Bounds.X > 200 &&
			info.Bounds.Y > 100 && info.Bounds.Y < 700 &&
			strings.Contains(info.Name, "answer referencing") {
			target, found = info, true
			break
		}
	}
	if !found {
		t.Fatalf("no visible answer text; texts=%v", tt.Texts())
	}
	y0, scroll0, max0 := target.Bounds.Y, pv.Scroll.Y, pv.Scroll.MaxY

	x := target.Bounds.X + 6
	y := target.Bounds.Y + target.Bounds.H/2
	tt.Press(x, y)
	tt.Release(x, y)
	tt.Press(x, y)
	tt.Release(x, y)
	tt.Frame()
	tt.Frame()

	y1 := float32(-1)
	for _, info := range tt.AccessAll() {
		if info.Name == target.Name {
			y1 = info.Bounds.Y
			break
		}
	}
	if y1 < 0 {
		t.Fatalf("selected text disappeared after double click; target=%q", target.Name)
	}
	if pv.Scroll.Y != scroll0 || y1 != y0 || pv.Scroll.MaxY != max0 {
		t.Fatalf(
			"double-click shifted the timeline: scroll %.2f -> %.2f, textY %.2f -> %.2f, maxY %.2f -> %.2f",
			scroll0, pv.Scroll.Y, y0, y1, max0, pv.Scroll.MaxY,
		)
	}
	selected := tt.SelectedTexts(pv.MdLayout.ChatColID)
	if len(selected) == 0 {
		t.Fatal("double click selected no text")
	}
	var selectedTurn int
	if _, err := fmt.Sscanf(target.Name, "Turn %d answer", &selectedTurn); err != nil {
		t.Fatalf("parse selected turn from %q: %v", target.Name, err)
	}
	otherTurn := selectedTurn + 6
	if otherTurn > 39 {
		otherTurn = selectedTurn - 6
	}

	pv.Scroll.Y = 0
	for range 3 {
		tt.Frame()
	}
	if got := tt.SelectedTexts(pv.MdLayout.ChatColID); len(got) == 0 {
		t.Fatalf("selection dropped after scrolling away; selected before=%q", selected[0].Text)
	}
	if !hasAccessContaining(tt, fmt.Sprintf("Turn %02d answer referencing", selectedTurn)) {
		t.Fatalf("selected turn %02d collapsed after scrolling away", selectedTurn)
	}
	if hasAccessContaining(tt, fmt.Sprintf("Turn %02d answer referencing", otherTurn)) {
		t.Fatalf("unselected offscreen turn %02d stayed mounted", otherTurn)
	}
}
