//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

// thumbReaches reports whether the thumb of a right hand comes to a control of a
// phone of 390 by 844 without moving the hand.
func thumbReaches(r ui.Rect) bool {
	dx, dy := r.X+r.W/2-400, r.Y+r.H/2-602.5
	return dx*dx+dy*dy <= 392*392
}

func wantInReach(t *testing.T, tt *ui.Tester, role ui.AccessRole, names ...string) {
	t.Helper()
	for _, name := range names {
		node, ok := tt.AccessByRole(role, name)
		if !ok {
			t.Errorf("no %q; texts=%v", name, tt.Texts())
		} else if !thumbReaches(node.Bounds) {
			t.Errorf("%q stands at %v, out of the thumb's reach", name, node.Bounds)
		}
	}
}

// TestPhoneChatMenuStandsInMessageBox opens the menu of a chat from the message
// box and marks the chat unread, which goes back to the list.
func TestPhoneChatMenuStandsInMessageBox(t *testing.T) {
	a, f, _ := newChatFinger(t)
	tx, ws, dir := a.tx(), a.wsCtrl(), os.Getenv("KONG_RENDER_DIR")
	more, ok := f.tt.AccessByRole(ui.RoleButton, tx.LayoutPaneActions())
	if !ok || more.Bounds.Y < 700 || more.Bounds.W < kit.MinTouchTarget || !thumbReaches(more.Bounds) {
		t.Fatalf("the menu is not by the thumb: %+v", more.Bounds)
	}
	if _, ok := f.tt.AccessByRole(ui.RoleButton, tx.AgentSend()); ok {
		t.Error("an empty box shows Send beside the menu")
	}
	f.tap(t, tx.LayoutPaneActions())
	savePhoneSnapshotPNG(t, dir, "chat-menu", f.tt)
	wantInReach(t, f.tt, ui.RoleButton, tx.AgentSettleSession(), tx.AgentArchiveSession(), tx.AgentPinSession(), tx.AgentMarkSessionUnread())
	sid := ws.EnsureLayout().Blocks[ws.EnsureLayout().ActiveWindow().FocusedBlockID].SessionID
	f.tap(t, tx.AgentMarkSessionUnread())
	f.frames(30)
	if sess, _ := a.chatCtrl().AgentFindSession(sid); !ws.NavA.PhoneOnSessionList || !sess.HasUnread {
		t.Fatalf("on the list: %v, unread: %v", ws.NavA.PhoneOnSessionList, sess.HasUnread)
	}

	// What is written takes the place of the menu while the keyboard is up, and
	// stands beside it after.
	ws.EnterPhoneThreadView()
	f.frames(30)
	pv := a.chatCtrl().State.EnsurePaneView(ws.EnsureLayout().ActiveWindow().FocusedBlockID)
	pv.Draft = "Keep this for later, and make it long enough for the button that unfolds the field to want its place."
	f.frames(20)
	savePhoneSnapshotPNG(t, dir, "chat-menu-draft", f.tt)
	send, sends := f.tt.AccessByRole(ui.RoleButton, tx.AgentSend())
	menu, menus := f.tt.AccessByRole(ui.RoleButton, tx.LayoutPaneActions())
	if !sends || !menus || send.Bounds.X+send.Bounds.W > 390 || menu.Bounds.X >= send.Bounds.X {
		t.Errorf("with a draft: Send %v at %v, menu %v at %v", sends, send.Bounds, menus, menu.Bounds)
	}
	f.tt.SetInsets(59, 0, 336, 0)
	f.frames(20)
	if _, ok := f.tt.AccessByRole(ui.RoleButton, tx.LayoutPaneActions()); ok {
		t.Error("the menu takes room from what is being typed")
	}
	f.tt.SetInsets(59, 0, 34, 0)
	pv.Draft = ""
}

// TestPhoneSwipeOpensWorkspace swipes a chat to the left for its workspace, which
// is made for a chat that has none and goes again when the finger turns back.
func TestPhoneSwipeOpensWorkspace(t *testing.T) {
	a, f, _ := newChatFinger(t)
	ws, tx, dir := a.wsCtrl(), a.tx(), os.Getenv("KONG_RENDER_DIR")
	win := ws.EnsureLayout().ActiveWindow()
	chat := win.FocusedBlockID
	f.drag(300, 200, -150, 3)
	savePhoneSnapshotPNG(t, dir, "swipe-onward", f.tt)
	if ws.FindOwnedRightPanelBlock(win, ws.EnsureLayout().Blocks[chat]) == nil {
		t.Fatal("the workspace does not come in under the finger")
	}
	f.tt.FingerCancel()
	f.frames(40)
	if win.FocusedBlockID != chat || ws.FindOwnedRightPanelBlock(win, ws.EnsureLayout().Blocks[chat]) != nil {
		t.Fatalf("a swipe that turned back left a workspace behind: on %q", win.FocusedBlockID)
	}
	for range 2 {
		f.swipe(300, 200, -230, 3)
		f.frames(30)
		if blk := ws.EnsureLayout().Blocks[win.FocusedBlockID]; blk == nil || blk.Kind != kit.BlockKindRightPanel {
			t.Fatalf("a swipe to the left did not open the workspace; texts=%v", f.tt.Texts())
		}
		savePhoneSnapshotPNG(t, dir, "workspace-launcher", f.tt)
		f.swipe(100, 300, 230, 3)
		f.frames(30)
		if win.FocusedBlockID != chat || ws.NavA.PhoneOnSessionList {
			t.Fatal("a swipe to the right did not go back to the chat")
		}
	}
	rp := ws.EnsureWorkspaceRightPanelOpen(chat)
	ws.OpenRightPanelSurfaceInPane(rp, chat, "diff", "HEAD", nil)
	ws.OpenRightPanelSurfaceInPane(rp, chat, workspace.RPKindBrowser, "https://example.com/docs", nil)
	win.FocusedBlockID = rp
	f.frames(40)
	snapshotBothSchemes(t, a, f.tt, "workspace-browser")
	back, ok := f.tt.AccessByRole(ui.RoleButton, tx.NavBack())
	if !ok || back.Bounds.Y < 640 {
		t.Errorf("the workspace's bar is not at the bottom: %v", back.Bounds)
	}
}

// TestPhoneSwipeOpensBotProfile swipes a Bot's chat to the left for its profile,
// and back.
func TestPhoneSwipeOpensBotProfile(t *testing.T) {
	s, f := newBotFinger(t, nil)
	tx := s.a.tx()
	open := func() bool { return f.tt.HasText(tx.BotsNotifications()) }
	if open() {
		t.Fatal("the profile is open at first")
	}
	f.drag(300, 300, -150, 3)
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "swipe-bot-profile", f.tt)
	f.tt.FingerCancel()
	f.frames(30)
	if open() {
		t.Fatal("a swipe the system took away opened the profile")
	}
	f.swipe(300, 300, -230, 3)
	f.frames(20)
	if !open() {
		t.Fatalf("a swipe to the left did not open the profile; texts=%v", f.tt.Texts())
	}
	f.swipe(130, 480, 230, 3)
	if open() || s.a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("a swipe to the right did not go back to the chat")
	}
}

// TestPhoneSessionsSwipe turns the pages of the Sessions tab with a finger. A
// swipe over an approval turns the page too, and never answers it.
func TestPhoneSessionsSwipe(t *testing.T) {
	a, gw, _, tx := newMobileHomeTestApp(t)
	answered := 0
	for _, method := range []string{"agent.approval.respond", "agent.request.respond", "agent.approval.resolve"} {
		gw.Handle(method, func(context.Context, string, json.RawMessage) (any, error) {
			answered++
			return map[string]any{}, nil
		})
	}
	now := time.Now().UnixMilli()
	index := agentproto.IndexSnapshot{
		Revision: 1, Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{{ID: "s-appr", ProjectID: "proj-1", Title: "Approval Session", Status: "idle", PendingCount: 1, UpdatedAt: now}},
	}
	for i := range 30 {
		index.Sessions = append(index.Sessions, agentproto.Session{ID: "s-" + string(rune('a'+i)), ProjectID: "proj-1", Title: "Chat " + string(rune('A'+i)), Status: "idle", UpdatedAt: now - int64(i+1)*1000})
	}
	a.gwMgr().RecordLocalAgentIndex(index)
	f := newPhoneFinger(a, 844)
	page := func() string {
		for _, name := range []string{tx.MobileTabPulse(), tx.MobileFilterAll(), tx.SidebarSettledShelf()} {
			if tab, ok := f.tt.AccessByRole(ui.RoleTab, name); ok && tab.Selected && tab.Bounds.Y < 400 {
				return name
			}
		}
		return ""
	}
	want := func(when, name string) {
		t.Helper()
		if got := page(); got != name {
			t.Fatalf("%s: on %q, want %q", when, got, name)
		}
	}
	want("at first", tx.MobileTabPulse())
	card, ok := f.tt.Find("Approval Session")
	if !ok {
		t.Fatalf("no approval; texts=%v", f.tt.Texts())
	}
	f.swipe(card.X+card.W/2+60, card.Y+card.H/2, -230, 3)
	want("after a swipe over an approval", tx.MobileFilterAll())
	if answered != 0 {
		t.Fatal("a swipe answered an approval")
	}
	// Each page keeps its place.
	f.swipe(200, 700, 3, -300)
	f.frames(60)
	at, _ := f.tt.Find("Chat O")
	f.swipe(330, 500, -300, 3)
	want("after the second swipe", tx.SidebarSettledShelf())
	f.swipe(330, 500, -300, 3)
	want("past the last page", tx.SidebarSettledShelf())
	f.swipe(60, 500, 300, 3)
	want("after a swipe back", tx.MobileFilterAll())
	if again, ok := f.tt.Find("Chat O"); !ok || kit.AbsF(again.Y-at.Y) > 2 {
		t.Errorf("the page moved from %v to %v", at, again)
	}
	f.swipe(60, 500, 300, 3)
	want("at the first page", tx.MobileTabPulse())
	f.swipe(60, 500, 300, 3)
	want("past the first page", tx.MobileTabPulse())
	wantInReach(t, f.tt, ui.RoleTab, tx.MobileTabSessions(), tx.IssuesTitle())
	wantInReach(t, f.tt, ui.RoleButton, tx.PaletteTitle(), tx.MobileNewTaskTitle())
}

// TestPhoneSettleSlidesMenuAwayFirst finishes a chat from its row's menu: the menu
// goes down before the row leaves, and the notice over the bottom bar undoes it.
func TestPhoneSettleSlidesMenuAwayFirst(t *testing.T) {
	a, gw, _, tx := newMobileHomeTestApp(t)
	gw.Handle("agent.session.settle", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})
	now := time.Now().UnixMilli()
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1, Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{{ID: "s-1", ProjectID: "proj-1", Title: "Read Session", Status: "idle", HasUnread: true, UpdatedAt: now}},
	})
	f := newPhoneFinger(a, 844)
	settled := func() bool {
		sess, _ := a.chatCtrl().AgentFindSession("s-1")
		return sess.SettledAt != nil
	}
	row, ok := f.tt.Find("Read Session")
	if !ok {
		t.Fatalf("no row; texts=%v", f.tt.Texts())
	}
	f.tt.FingerDown(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	f.frames(50)
	f.tt.FingerUp(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	f.frames(30)
	snapshotBothSchemes(t, a, f.tt, "row-menu")
	wantInReach(t, f.tt, ui.RoleButton, tx.AgentSettleSession(), tx.AgentArchiveSession(), tx.AgentPinSession(), tx.AgentMarkSessionRead())
	done, _ := f.tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession())
	f.tt.FingerDown(ui.Point{X: done.Bounds.X + done.Bounds.W/2, Y: done.Bounds.Y + done.Bounds.H/2})
	f.frames(2)
	f.tt.FingerUp(ui.Point{X: done.Bounds.X + done.Bounds.W/2, Y: done.Bounds.Y + done.Bounds.H/2})
	f.frames(3)
	if settled() {
		t.Error("the row leaves under its own menu")
	}
	f.frames(40)
	if !settled() {
		t.Fatal("the chat is not finished")
	}
	snapshotBothSchemes(t, a, f.tt, "row-settled-notice")
	undo, ok := f.tt.AccessByRole(ui.RoleButton, tx.AgentUndoAction())
	if !ok || undo.Bounds.Y < 600 || undo.Bounds.Y > 760 {
		t.Fatalf("no undo over the bottom bar: %v (%v)", undo.Bounds, ok)
	}
	f.tap(t, tx.AgentUndoAction())
	if settled() {
		t.Error("undo did not bring the chat back")
	}
}

// TestPhonePagesAndSearch turns the pages of Tasks and Usage with a finger, finds
// a task by the search button of the bottom bar, and writes a new one down.
func TestPhonePagesAndSearch(t *testing.T) {
	a, _, _, tx := newPhoneTasksTestApp(t)
	f := newPhoneFinger(a, 844)
	settle := func() { settleTasks(f.tt); f.frames(30) }
	clickNamed(t, f.tt, ui.RoleTab, tx.MobileTabUsage())
	settle()
	usage := func() int {
		var tabs []ui.AccessInfo
		for _, n := range f.tt.AccessAll() {
			if n.Role == ui.RoleRadio && n.Bounds.Y < 400 {
				tabs = append(tabs, n)
			}
		}
		return slices.IndexFunc(tabs, func(n ui.AccessInfo) bool { return n.Checked })
	}
	if usage() != 2 {
		t.Fatalf("Usage opens on page %d", usage())
	}
	f.swipe(60, 600, 260, 3)
	if usage() != 1 {
		t.Fatalf("a swipe to the right led to page %d of Usage", usage())
	}
	f.swipe(330, 600, -260, 3)
	if usage() != 2 {
		t.Fatalf("a swipe to the left led to page %d of Usage", usage())
	}
	// Cost and Tokens both have a chart, and show together while one turns.
	f.swipe(60, 600, 260, 3)
	f.swipe(60, 600, 260, 3)
	if usage() != 0 {
		t.Fatalf("two swipes to the right led to page %d of Usage", usage())
	}
	f.swipe(330, 600, -260, 3)
	f.swipe(330, 600, -260, 3)

	open := func() bool {
		tab, ok := f.tt.AccessByRole(ui.RoleTab, tx.IssuesOpen())
		return ok && tab.Selected
	}
	clickNamed(t, f.tt, ui.RoleTab, tx.IssuesTitle())
	settle()
	snapshotBothSchemes(t, a, f.tt, "tab-tasks")
	was := open()
	f.swipe(330, 600, -260, 3)
	now := open()
	f.swipe(60, 600, 260, 3)
	if !was || now || !open() {
		t.Fatalf("the open tasks show at first: %v, after a swipe: %v, after one back: %v", was, now, open())
	}
	f.tap(t, tx.IssuesNew())
	settle()
	f.tt.SetInsets(59, 0, 336, 0)
	f.frames(20)
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "task-create", f.tt)
	wantInReach(t, f.tt, ui.RoleButton, tx.IssueCreateShort())
	// In English, whose names are longer, and on the smallest phone.
	a.prefs.Interface.Language = "en"
	f.tt.Resize(375, 667)
	f.tt.SetInsets(20, 0, 260, 0)
	f.frames(20)
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "task-create-narrow", f.tt)
	if node, ok := f.tt.AccessByRole(ui.RoleButton, a.tx().IssueCreateShort()); !ok || node.Bounds.H < 40 || node.Bounds.X+node.Bounds.W > 375 || node.Bounds.Y+node.Bounds.H > 407 {
		t.Errorf("Create stands off a small phone: %v", node.Bounds)
	}
	a.prefs.Interface.Language = "zh-Hans"
	f.tt.Resize(390, 844)
	f.tt.SetInsets(59, 0, 34, 0)
	f.frames(30)
	f.tap(t, tx.IssueCancel())
	settle()

	f.tap(t, tx.PaletteTitle())
	f.tt.SetInsets(59, 0, 336, 0)
	f.frames(20)
	f.tt.Type("signing in")
	settle()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "palette-task", f.tt)
	const task = "The phone app closes after signing in"
	var row ui.Rect
	for _, node := range f.tt.AccessAll() {
		if strings.Contains(node.Name, task) && node.Bounds.Y > 320 { // over the list, which has it too
			row = node.Bounds
		}
	}
	if row.W == 0 {
		t.Fatalf("the search does not find the task; texts=%v", f.tt.Texts())
	}
	f.tt.ClickAt(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	f.tt.SetInsets(59, 0, 34, 0)
	settle()
	if a.wsCtrl().NavA.PhoneOnSessionList || !f.tt.HasText("It happens now and then.") {
		t.Fatalf("the found task did not open; texts=%v", f.tt.Texts())
	}
}
