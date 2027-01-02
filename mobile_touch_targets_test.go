//go:build !ios && !android

package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// fingerTap presses a point as a finger does. The engine helps a finger to the
// nearest control, which a mouse click never shows.
func fingerTap(tt *ui.Tester, x, y float32) {
	tt.FingerDown(ui.Point{X: x, Y: y})
	tt.Frame()
	tt.FingerUp(ui.Point{X: x, Y: y})
	for range 3 {
		tt.Frame()
	}
}

// The actions under a message stand far enough apart for a finger, and one near
// the edge of an action still presses it.
func TestPhoneMessageActionsTakeAFinger(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}, Dark: true})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	tx := a.tx()
	at := map[string]ui.Rect{}
	for _, label := range []string{tx.AgentCopyMessage(), tx.AgentTurnForkAction(), tx.AgentCheckReply(), tx.AgentCopyUserMessage(), tx.AgentTurnRollbackAction()} {
		node, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("no action %q; texts=%v", label, tt.Texts())
		}
		if node.Bounds.W < 36 {
			t.Fatalf("action %q is %.0f wide, too narrow for a finger", label, node.Bounds.W)
		}
		if node.Bounds.X < 0 || node.Bounds.X+node.Bounds.W > 393 {
			t.Fatalf("action %q leaves the screen: %+v", label, node.Bounds)
		}
		at[label] = node.Bounds
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "touch-message-actions", tt)
	b := at[tx.AgentCopyMessage()]
	fingerTap(tt, b.X+b.W-3, b.Y+3)
	if !strings.Contains(tt.Clipboard(), "updated cleanly") {
		t.Fatalf("a finger near the edge of Copy did not copy the message, clipboard=%q", tt.Clipboard())
	}
}

// Every part of a sheet's Close takes a finger. Its disc fills it, and once sent
// most fingers to the sheet behind.
func TestPhoneSheetCloseTakesAFinger(t *testing.T) {
	for _, at := range [][2]float32{{0.5, 0.12}, {0.5, 0.88}, {0.12, 0.5}, {0.88, 0.5}, {0.5, 0.5}} {
		_, _, tt, tx := newMobileHomeTestApp(t)
		tt.Frame()
		clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNewTaskOrb())
		node, ok := tt.AccessByRole(ui.RoleButton, tx.UsageClose())
		if !ok {
			t.Fatalf("the sheet has no Close; texts=%v", tt.Texts())
		}
		fingerTap(tt, node.Bounds.X+node.Bounds.W*at[0], node.Bounds.Y+node.Bounds.H*at[1])
		tt.Advance(time.Second)
		if _, open := tt.AccessByRole(ui.RoleButton, tx.UsageClose()); open {
			t.Errorf("a finger at %v of Close %+v left the sheet open", at, node.Bounds)
		}
	}
}

// The button that puts the keyboard away stays whole and in sight however
// long the names of the computer and the project are.
func TestPhoneHideKeyboardStaysInSight(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: []kongproto.HostRecord{{
		ID: "mac-studio", HostID: "host:mac-studio", Label: "Mac Studio in the back office",
		Endpoints: []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("5a", 32))},
	}}})
	a.gw.Mu.Lock()
	if st := a.gw.Nodes["mac-studio"]; st != nil {
		st.Connected = true
	}
	a.gw.Mu.Unlock()
	a.gwMgr().RecordServerAgentIndex("mac-studio", agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-remote", Name: "Kong Studio with a long name", RootPath: "/Users/me/studio"}},
	})
	tt.Resize(375, 667)
	tt.SetInsets(20, 0, 0, 0)
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNewTaskOrb())
	clickSheetButton(t, tt, tx.AgentNewSession())
	tt.SetInsets(20, 0, 300, 0)
	for range 4 {
		tt.Frame()
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "touch-hide-keyboard", tt)
	node, ok := tt.AccessByRole(ui.RoleButton, tx.AgentHideKeyboard())
	if !ok {
		t.Fatalf("no button to hide the keyboard; texts=%v", tt.Texts())
	}
	if node.Bounds.W < 36 || node.Bounds.X+node.Bounds.W > 375 {
		t.Fatalf("the button to hide the keyboard is cut off: %+v", node.Bounds)
	}
}

// On a phone on its side the count of a tab stands clear of the tab's name, and
// the top bar clear of the edge.
func TestPhoneLandscapeKeepsClear(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{{
			ID: "sess-pend", ProjectID: "proj-1", Title: "Cleanup cache", Status: "idle", PendingCount: 1, UpdatedAt: time.Now().UnixMilli(),
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
		}},
	})
	seedPendingCommandRequest(a, "sess-pend", "req-1", "ls", "List")
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabUsage
	tt.Resize(852, 393)
	tt.SetInsets(0, 59, 21, 59)
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "touch-landscape-badge", tt)
	tab, ok := tt.AccessByRole(ui.RoleTab, tx.MobileTabSessions())
	if !ok {
		t.Fatalf("no Sessions tab; texts=%v", tt.Texts())
	}
	badge, ok := tt.Find("1")
	if !ok {
		t.Fatalf("no count on the Sessions tab; texts=%v", tt.Texts())
	}
	// The icon and the name share the middle of the tab, the icon first: a
	// count left of the middle by the width of the icon is clear of the name.
	if middle := tab.Bounds.X + tab.Bounds.W/2; badge.X+badge.W > middle-14 {
		t.Fatalf("the count %+v covers the name in the tab %+v", badge, tab.Bounds)
	}
	if gear, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarOpenSettings()); !ok || gear.Bounds.Y < 4 {
		t.Fatalf("the top bar touches the edge: %+v", gear.Bounds)
	}
}
