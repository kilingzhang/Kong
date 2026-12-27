//go:build !ios && !android

package main

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	shellui "kong/internal/ui/shell"
	"kong/internal/ui/workspace"
)

// The column of sides has its sides at the top and its buttons at the bottom.
// In the lowest window they still stand apart, also while an update adds one
// more button, and they are the same on every side.
func TestSideColumnNeverOverlaps(t *testing.T) {
	const lowest = 430
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant())
	a.gw.Hosts = []kongproto.HostRecord{{ID: "h1", Label: "Studio"}}
	tt.SetSize(900, lowest)
	settleTasks(tt)
	updater := &a.shell().Updater
	sides := []string{tx.MobileTabSessions(), tx.BotsTitle(), tx.IssuesTitle(), tx.FlowTitle(), tx.SidesSchedules()}
	for _, side := range sides {
		clickNamed(t, tt, ui.RoleTab, side)
		settleTasks(tt)
		for _, ready := range []bool{false, true} {
			updater.Phase = shellui.UpdatePhaseIdle
			labels := slices.Clone(sides)
			if ready {
				updater.Phase, updater.StagedVersion = shellui.UpdatePhaseReady, "9.9.9"
				labels = append(labels, tx.SidebarUpdateReadyAway("9.9.9"))
			}
			labels = append(labels, tx.SidebarToggleAppearance(), tx.WorkbenchOpenFolder(), tx.SidebarSendFeedback(),
				tx.SidebarOpenConnections(), tx.SidebarOpenUsage(), tx.SidebarOpenSettings())
			settleTasks(tt)
			bottom := float32(0)
			for _, label := range labels {
				var b ui.Rect
				for _, info := range tt.AccessAll() {
					if info.Name == label && info.Bounds.X+info.Bounds.W <= workspace.SideColumnWidth && (info.Role == ui.RoleTab || info.Role == ui.RoleButton) {
						b = info.Bounds
						break
					}
				}
				if b.W < 20 || b.H < 20 {
					t.Fatalf("%s, update %v: %q is not in the column: %+v", side, ready, label, b)
				}
				if b.Y < bottom {
					t.Errorf("%s, update %v: %q starts at %.1f, the one before ends at %.1f", side, ready, label, b.Y, bottom)
				}
				bottom = b.Y + b.H
			}
			if bottom > lowest {
				t.Errorf("%s, update %v: the last button ends at %.1f", side, ready, bottom)
			}
			if ready && side == tx.FlowTitle() {
				shotTasks(tt, "column-low")
			}
		}
	}
}
