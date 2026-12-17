//go:build !ios && !android

package main

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	shellui "kong/internal/ui/shell"
)

// The sidebar's bottom bar keeps every button apart from the next at each width
// the sidebar can have, also while an update adds one more.
func TestSidebarFooterButtonsNeverOverlap(t *testing.T) {
	for _, side := range []string{"sessions", "bots"} {
		t.Run(side, func(t *testing.T) { checkSidebarFooter(t, side == "bots") })
	}
}

func checkSidebarFooter(t *testing.T, bots bool) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	start := []string{tx.SidebarToggleAppearance(), tx.WorkbenchOpenFolder()}
	if bots {
		seedPhoneBots(a, gw, testAssistant())
		tt.Frame()
		tt.Frame()
		clickNamed(t, tt, ui.RoleRadio, tx.BotsTitle())
		start = []string{tx.BotsApps()}
	}
	a.gw.Hosts = []kongproto.HostRecord{{ID: "h1", Label: "Studio"}}
	updater := &a.shell().Updater
	for _, width := range []float32{200, 220, 236, 288, 380} {
		for _, ready := range []bool{false, true} {
			a.sidebarWidth, a.prefs.Interface.SidebarWidth = width, width
			updater.Phase = shellui.UpdatePhaseIdle
			labels := slices.Clone(start)
			if ready {
				updater.Phase, updater.StagedVersion = shellui.UpdatePhaseReady, "9.9.9"
				labels = append(labels, tx.SidebarUpdateReadyAway("9.9.9"))
			}
			labels = append(labels, tx.SidebarSendFeedback(), tx.SidebarOpenConnections(), tx.SidebarOpenUsage(), tx.SidebarOpenSettings())
			tt.Frame()
			tt.Frame()
			right := float32(0)
			for _, label := range labels {
				b, ok := tt.Find(label)
				if !ok {
					t.Fatalf("width %v, update %v: no %q", width, ready, label)
				}
				if b.X < right {
					t.Errorf("width %v, update %v: %q starts at %.1f, the one before ends at %.1f", width, ready, label, b.X, right)
				}
				// A hidden part would show as a narrower button.
				if b.W < 20 {
					t.Errorf("width %v, update %v: %q is only %.1f wide", width, ready, label, b.W)
				}
				right = b.X + b.W
			}
			if right > width-7.5 {
				t.Errorf("width %v, update %v: the last button ends at %.1f", width, ready, right)
			}
		}
	}
}
