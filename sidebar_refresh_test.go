//go:build !ios && !android

package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
)

func newSidebarRefreshTestApp(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	scrubMobileHomeTestEnv(t)
	a := newApp()
	gw := newFakeGateway(localServerID)
	a.setTestGateway(gw)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	isDesktop := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &isDesktop
	a.wsCtrl().EnsureLayout()
	a.wsCtrl().ReturnToPhoneSessionList()
	tt := ui.NewTesterWith(a.inWindow(), 390, 844, ui.TesterOptions{
		Now: time.Now(),
		Preferences: ui.Preferences{
			Pointer: ui.PointerCoarse,
			NoHover: true,
		},
	})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	return a, tt
}

func seedSidebarRefreshSessions(a *app) {
	nowMs := time.Now().UnixMilli()
	var sessions []agentproto.Session
	for i := 0; i < 12; i++ {
		sessions = append(sessions, agentproto.Session{
			ID:        fmt.Sprintf("sess-%02d", i),
			ProjectID: "proj-1",
			Title:     fmt.Sprintf("Session %02d", i),
			Status:    "idle",
			UpdatedAt: nowMs - int64(i)*60_000,
		})
	}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: sessions,
	})
	showAllPhoneSessions(a)
}

func settleSidebarRefreshFrame(tt *ui.Tester) {
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
}

func TestSidebarRefreshIndicatorLeavesTopWhenListScrolls(t *testing.T) {
	a, tt := newSidebarRefreshTestApp(t)
	seedSidebarRefreshSessions(a)
	for range 30 { // the pages of the tab glide to the one with all chats
		settleSidebarRefreshFrame(tt)
	}

	row := func() ui.Rect {
		t.Helper()
		n, ok := tt.Find("Session 04")
		if !ok {
			t.Fatalf("missing Session 04 after render; texts=%v", tt.Texts())
		}
		return n
	}
	restY := row().Y

	// A completed pull shows the indicator and holds the content 60 DIP down.
	tt.FingerDown(ui.Point{X: 200, Y: 500})
	tt.FingerCancel()
	a.chatCtrl().State.SidebarShelves.SidebarRefreshing = true
	for i := 0; i < 30; i++ {
		settleSidebarRefreshFrame(tt)
	}
	heldY := row().Y
	if !a.chatCtrl().State.SidebarShelves.SidebarRefreshing {
		t.Fatal("refresh indicator cleared while the list stayed at the top")
	}
	if heldY < restY+40 {
		t.Fatalf("refresh hold did not move content down: rest y=%.1f held y=%.1f", restY, heldY)
	}

	// Scrolling the list away from the top must release the pinned indicator;
	// otherwise it draws over the rows that scroll under it.
	tt.FingerDown(ui.Point{X: 200, Y: 500})
	tt.Advance(16 * time.Millisecond)
	for i := 0; i < 10; i++ {
		tt.FingerMove(ui.Point{X: 200, Y: 490 - float32(i)*15})
		settleSidebarRefreshFrame(tt)
	}
	tt.FingerUp(ui.Point{X: 200, Y: 350})
	for i := 0; i < 20; i++ {
		settleSidebarRefreshFrame(tt)
	}

	if a.chatCtrl().State.SidebarShelves.SidebarListScroll.Y() <= 1 {
		t.Fatalf("list did not scroll: y=%.1f", a.chatCtrl().State.SidebarShelves.SidebarListScroll.Y())
	}
	if a.chatCtrl().State.SidebarShelves.SidebarRefreshing {
		t.Fatal("refresh indicator stayed pinned after the list scrolled away from the top")
	}
	if afterY := row().Y; afterY >= restY {
		t.Fatalf("content kept the refresh hold after scrolling: rest y=%.1f after y=%.1f", restY, afterY)
	}
}

func TestSidebarPullRefreshIgnoresSecondPullWhileInFlight(t *testing.T) {
	a, _ := newSidebarRefreshTestApp(t)
	shelves := &a.chatCtrl().State.SidebarShelves
	shelves.SidebarRefreshInFlight = true
	shelves.SidebarRefreshSeq = 7

	a.triggerSidebarPullRefresh()

	if shelves.SidebarRefreshSeq != 7 {
		t.Fatalf("a second pull started another refresh: seq=%d", shelves.SidebarRefreshSeq)
	}
	if !shelves.SidebarRefreshInFlight {
		t.Fatal("the in-flight refresh lost ownership after a second pull")
	}
}
