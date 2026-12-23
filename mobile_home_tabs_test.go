//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	usageui "kong/internal/ui/usage"
	"kong/internal/ui/workspace"
	"kong/locales"
)

func scrubMobileHomeTestEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"KONG_SERVER_SOCK",
		"KONG_SERVER",
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_BASE_URL",
		"CLAUDE_CODE_MODEL_CATALOG",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("KONG_STATE_DIR", t.TempDir())
}

func newMobileHomeTestApp(t *testing.T) (*app, *FakeGateway, *ui.Tester, locales.Messages) {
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
	a.wsCtrl().ReturnToPhoneSessionList(nil)

	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, pal, _ := a.applyTheme(c)
		a.wsCtrl().UpdateViewportProfile(c)
		if a.settings.Window.InWindowOpen {
			a.renderInWindowSettings(c, pal)
			return
		}
		a.view(c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{
			Pointer:      ui.PointerCoarse,
			NoHover:      true,
			ReduceMotion: true,
		},
	})
	tt.SetInsets(59, 0, 34, 0)
	return a, gw, tt, a.msg()
}

func clickAccessCenter(t *testing.T, tt *ui.Tester, role ui.Role, label string) ui.Rect {
	t.Helper()
	node, ok := tt.AccessByRole(role, label)
	if !ok {
		t.Fatalf("missing accessibility node role=%v label=%q; texts=%v", role, label, tt.Texts())
	}
	tt.ClickAt(node.Bounds.X+node.Bounds.W/2, node.Bounds.Y+node.Bounds.H/2)
	tt.Frame()
	return node.Bounds
}

func countTestText(tt *ui.Tester, text string) int {
	count := 0
	for _, shown := range tt.Texts() {
		if shown == text {
			count++
		}
	}
	return count
}

func clickAccessBelow(t *testing.T, tt *ui.Tester, role ui.Role, label string, minY float32) ui.Rect {
	t.Helper()
	for _, info := range tt.AccessAll() {
		if info.Role == role && info.Name == label && info.Bounds.Y >= minY && info.Bounds.W > 0 && info.Bounds.H > 0 {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			return info.Bounds
		}
	}
	t.Fatalf("missing accessibility node below y=%v role=%v label=%q; texts=%v", minY, role, label, tt.Texts())
	return ui.Rect{}
}

func clickAccessCoveringY(t *testing.T, tt *ui.Tester, role ui.Role, label string, y float32) ui.Rect {
	t.Helper()
	for _, info := range tt.AccessAll() {
		if info.Role == role && info.Name == label && info.Bounds.W > 0 && info.Bounds.H > 0 &&
			info.Bounds.Y <= y && info.Bounds.Y+info.Bounds.H >= y {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			return info.Bounds
		}
	}
	t.Fatalf("missing accessibility node covering y=%v role=%v label=%q; texts=%v", y, role, label, tt.Texts())
	return ui.Rect{}
}

func seedPendingCommandRequest(a *app, sessionID, reqID, command, reason string) {
	sv := a.chatCtrl().State.EnsureSessionView(sessionID)
	sv.PendingRequests = []agentproto.PendingRequest{
		{
			ID:        reqID,
			SessionID: sessionID,
			Kind:      agentproto.PendingRequestCommandExecution,
			Command:   command,
			Reason:    reason,
			Cwd:       "/tmp/kong",
		},
	}
}

type respondRPCCapture struct {
	SessionID string                     `json:"session_id"`
	RequestID string                     `json:"request_id"`
	Decision  agentproto.RequestDecision `json:"decision"`
}

func TestMobileHomeTabsDockSwitchingAndPulseActions(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()

	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{
			{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"},
		},
		Sessions: []agentproto.Session{
			{
				ID:            "sess-run",
				ProjectID:     "proj-1",
				Title:         "Streaming refactor",
				Status:        "running",
				Branch:        "feat/pulse",
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
				UpdatedAt:     nowMs - 500,
			},
			{
				ID:            "sess-pend",
				ProjectID:     "proj-1",
				Title:         "Cleanup cache",
				Status:        "idle",
				Branch:        "main",
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
				PendingCount:  1,
				UpdatedAt:     nowMs,
			},
		},
	})
	seedPendingCommandRequest(a, "sess-pend", "req-1", "rm -rf ./tmp/cache", "Remove stale build cache")

	var responds []respondRPCCapture
	gw.Handle("agent.request.respond", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var capReq respondRPCCapture
		if err := json.Unmarshal(params, &capReq); err != nil {
			return nil, err
		}
		responds = append(responds, capReq)
		return map[string]any{}, nil
	})

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	a.wsCtrl().PhoneShell.TabAutoSeeded = false
	tt.Frame()
	if got := a.wsCtrl().PhoneShell.Tab; got != kit.PhoneTabPulse {
		t.Fatalf("expected cold-start auto-seed to open Pulse tab, got %v", got)
	}
	for _, lbl := range []string{tx.MobileTabPulse(), tx.MobileTabSessions(), tx.MobileTabBots(), tx.MobileTabNodes(), tx.MobileTabUsage()} {
		node, ok := tt.AccessByRole(ui.RoleTab, lbl)
		if !ok || node.Bounds.W < kit.MinTouchTarget || node.Bounds.H < kit.MinTouchTarget {
			t.Fatalf("dock tab %q touch target invalid: found=%v bounds=%+v", lbl, ok, node.Bounds)
		}
		if lbl == tx.MobileTabPulse() {
			bottomY := node.Bounds.Y + node.Bounds.H
			if bottomY < 812 || bottomY > 834 {
				t.Fatalf("expected bottom dock snug above home indicator (812..834 on 844pt viewport), got bottomY=%.1f bounds=%+v", bottomY, node.Bounds)
			}
		}
	}
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	a.winLifecycle.fullScreen = true
	tt.Frame()
	if titleBtn, ok := tt.AccessByRole(ui.RoleButton, tx.MobileTabSessions()); ok {
		if search, okSearch := tt.AccessByRole(ui.RoleTextField, tx.SidebarSearchPlaceholder()); okSearch {
			if gap := search.Bounds.Y - (titleBtn.Bounds.Y + titleBtn.Bounds.H); gap > 16 {
				t.Fatalf("expected no macOS traffic-light spacer below Sessions header on mobile fullscreen, got gap=%.1f (title=%+v search=%+v)", gap, titleBtn.Bounds, search.Bounds)
			}
		}
	} else {
		t.Fatalf("expected unified phone Sessions header button %q; texts=%v", tx.MobileTabSessions(), tt.Texts())
	}
	a.winLifecycle.fullScreen = false
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabPulse
	tt.Frame()
	orb, ok := tt.AccessByRole(ui.RoleButton, tx.MobileNewTaskOrb())
	if !ok || orb.Bounds.W < kit.MinTouchTarget || orb.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("new task orb touch target invalid: found=%v bounds=%+v", ok, orb.Bounds)
	}
	if _, ok := tt.Find("rm -rf ./tmp/cache"); !ok {
		t.Fatalf("expected dangerous command preview inside Pulse approval card; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-pulse", tt)
	darkPrevScheme := a.prefs.Interface.Scheme
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-pulse-dark", tt)
	a.prefs.Interface.Scheme = darkPrevScheme
	tt.Frame()

	// The dock keeps its places from tab to tab, with one button for something
	// new beside the tabs.
	dockPlaces := func() []ui.Rect {
		orb := tx.MobileNewTaskOrb()
		if a.wsCtrl().PhoneShell.Tab == kit.PhoneTabBots {
			orb = tx.BotsNewBot()
		}
		var out []ui.Rect
		for _, lbl := range []string{tx.MobileTabPulse(), tx.MobileTabSessions(), tx.MobileTabBots(), tx.MobileTabNodes(), tx.MobileTabUsage()} {
			tab, _ := tt.AccessByRole(ui.RoleTab, lbl)
			out = append(out, tab.Bounds)
		}
		btn, ok := tt.AccessByRole(ui.RoleButton, orb)
		if !ok {
			t.Fatalf("missing %q beside the tabs", orb)
		}
		return append(out, btn.Bounds)
	}
	places := dockPlaces()

	// Switch dock tabs and verify unified top-bar theme/settings utilities across all five tabs.
	for _, tc := range []struct {
		lbl string
		tab kit.PhoneRootTab
	}{
		{tx.MobileTabSessions(), kit.PhoneTabSessions},
		{tx.MobileTabBots(), kit.PhoneTabBots},
		{tx.MobileTabNodes(), kit.PhoneTabNodes},
		{tx.MobileTabUsage(), kit.PhoneTabUsage},
		{tx.MobileTabPulse(), kit.PhoneTabPulse},
	} {
		clickAccessCenter(t, tt, ui.RoleTab, tc.lbl)
		if a.wsCtrl().PhoneShell.Tab != tc.tab {
			t.Fatalf("expected tab %v active, got %v", tc.tab, a.wsCtrl().PhoneShell.Tab)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarToggleAppearance()); !ok {
			t.Fatalf("expected unified appearance toggle button on %q tab", tc.lbl)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarOpenSettings()); !ok {
			t.Fatalf("expected unified settings button on %q tab", tc.lbl)
		}
		if got := dockPlaces(); !slices.Equal(got, places) {
			t.Fatalf("the dock moved on the %q tab: %+v, was %+v", tc.lbl, got, places)
		}
	}

	// Soft keyboard hides the bottom dock; closing keyboard restores it.
	tt.SetInsets(59, 0, 300, 0)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileNewTaskOrb()); ok {
		t.Fatal("expected bottom dock orb to hide when software keyboard is open")
	}
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileNewTaskOrb()); !ok {
		t.Fatal("expected bottom dock orb to reappear when keyboard closes")
	}

	// Verify Pulse top bar theme and settings buttons.
	prevScheme := a.prefs.Interface.Scheme
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarToggleAppearance())
	if a.prefs.Interface.Scheme == prevScheme {
		t.Fatalf("expected appearance toggle to flip scheme from %d", prevScheme)
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarOpenSettings())
	if !a.settings.Window.InWindowOpen {
		t.Fatal("expected Pulse settings button to open in-window settings")
	}
	a.settings.Window.InWindowOpen = false
	tt.Frame()

	// Inline approve request.
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobilePulseApprove())
	if len(responds) != 1 || responds[0].RequestID != "req-1" || responds[0].Decision.Action != "accept" {
		t.Fatalf("unexpected approve RPC capture: %+v", responds)
	}
	if len(a.chatCtrl().State.EnsureSessionView("sess-pend").PendingRequests) != 0 {
		t.Fatal("expected approved pending request to clear")
	}

	// Inline reject request.
	seedPendingCommandRequest(a, "sess-pend", "req-2", "git reset --hard", "Reset local tree")
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobilePulseReject())
	if len(responds) != 2 || responds[1].RequestID != "req-2" || responds[1].Decision.Action != "decline" {
		t.Fatalf("unexpected reject RPC capture: %+v", responds)
	}

	// Open approval thread directly from Pulse card.
	seedPendingCommandRequest(a, "sess-pend", "req-3", "ls -la", "Inspect folder")
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobilePulseOpenThread())
	wl := a.wsCtrl().EnsureLayout()
	activeBlk := a.chatCtrl().PrimaryChatBlockInWindow(wl.ActiveWindow())
	if !a.wsCtrl().PhoneShell.EnteredFromPulse || a.wsCtrl().NavA.PhoneOnSessionList || activeBlk == nil || activeBlk.SessionID != "sess-pend" {
		t.Fatalf("open thread from approval failed: enteredFromPulse=%v onList=%v blk=%+v",
			a.wsCtrl().PhoneShell.EnteredFromPulse, a.wsCtrl().NavA.PhoneOnSessionList, activeBlk)
	}

	// Open running session row from Pulse feed.
	a.wsCtrl().PhoneShell.EnteredFromPulse = false
	a.chatCtrl().State.EnsureSessionView("sess-pend").PendingRequests = nil
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	tt.Frame()
	if err := tt.Click("Streaming refactor"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	activeBlk = a.chatCtrl().PrimaryChatBlockInWindow(a.wsCtrl().EnsureLayout().ActiveWindow())
	if !a.wsCtrl().PhoneShell.EnteredFromPulse || a.wsCtrl().NavA.PhoneOnSessionList || activeBlk == nil || activeBlk.SessionID != "sess-run" {
		t.Fatalf("open running session from Pulse failed: enteredFromPulse=%v onList=%v blk=%+v",
			a.wsCtrl().PhoneShell.EnteredFromPulse, a.wsCtrl().NavA.PhoneOnSessionList, activeBlk)
	}

	// Clear active items and confirm Pulse renders the centered empty state.
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 2,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{{ID: "sess-run", ProjectID: "proj-1", Title: "Done", Status: "idle", UpdatedAt: nowMs}},
	})
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabPulse
	tt.Frame()
	if _, ok := tt.Find(tx.MobilePulseEmptyTitle()); !ok {
		t.Fatalf("missing Pulse empty title %q; texts=%v", tx.MobilePulseEmptyTitle(), tt.Texts())
	}
	if _, ok := tt.Find(tx.MobilePulseEmptyDesc()); !ok {
		t.Fatalf("missing Pulse empty description %q", tx.MobilePulseEmptyDesc())
	}
}

func TestMobileHomePulseShowsUnreadResults(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabPulse
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{
			{
				ID: "sess-unread", ProjectID: "proj-1", Title: "Unread result", Status: "idle",
				Branch: "feat/unread", HasUnread: true, UpdatedAt: nowMs - 2*60*1000,
			},
			{
				ID: "sess-fail", ProjectID: "proj-1", Title: "Failed result", Status: "error",
				HasUnread: true, LastError: "go test ./... failed", UpdatedAt: nowMs - 3*60*1000,
			},
			{
				ID: "sess-plan", ProjectID: "proj-1", Title: "Plan result", Status: "idle",
				HasUnread: true, Triage: &agentproto.SessionTriageState{PlanReady: true},
				UpdatedAt: nowMs - 4*60*1000,
			},
			{
				ID: "sess-run", ProjectID: "proj-1", Title: "Running now", Status: "running",
				TurnStartedAt: &nowMs, UpdatedAt: nowMs,
			},
			{
				ID: "sess-stall", ProjectID: "proj-1", Title: "Stalled run", Status: "running",
				TurnStartedAt: &nowMs, TurnStall: &agentproto.SessionStallState{
					Kind: agentproto.StallKindSilentOutput, SinceMs: nowMs - 10*60*1000,
				}, UpdatedAt: nowMs,
			},
			{
				ID: "sess-read", ProjectID: "proj-1", Title: "Already read", Status: "idle",
				UpdatedAt: nowMs - 1000,
			},
		},
	})
	tt.Frame()

	for _, want := range []string{
		tx.MobilePulseUnreadHeading(), "Unread result", "Failed result", "Plan result",
		tx.MobilePulseRunningHeading(), "Running now", "Stalled run",
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("missing %q in Pulse; texts=%v", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("Already read"); ok {
		t.Fatalf("read session must not appear in Pulse; texts=%v", tt.Texts())
	}

	unreadHdr, ok := tt.Find(tx.MobilePulseUnreadHeading())
	if !ok {
		t.Fatal("missing unread section header")
	}
	runningHdr, ok := tt.Find(tx.MobilePulseRunningHeading())
	if !ok {
		t.Fatal("missing running section header")
	}
	if unreadHdr.Y >= runningHdr.Y {
		t.Fatalf("expected unread results above running sessions, unreadY=%.1f runningY=%.1f", unreadHdr.Y, runningHdr.Y)
	}

	sawFailedLabel, sawPlanLabel, sawStalledLabel := false, false, false
	for _, text := range tt.Texts() {
		if strings.Contains(text, tx.MobileLiveActivityTurnFailed()) {
			sawFailedLabel = true
		}
		if strings.Contains(text, tx.SidebarStatusPlanReady()) {
			sawPlanLabel = true
		}
		if strings.Contains(text, tx.SidebarStalled()) {
			sawStalledLabel = true
		}
	}
	if !sawFailedLabel || !sawPlanLabel || !sawStalledLabel {
		t.Fatalf("missing attention labels: failed=%v plan=%v stalled=%v texts=%v",
			sawFailedLabel, sawPlanLabel, sawStalledLabel, tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pulse-unread-light", tt)
	lightScheme := a.prefs.Interface.Scheme
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pulse-unread-dark", tt)
	a.prefs.Interface.Scheme = lightScheme
	tt.Frame()

	if err := tt.Click("Unread result"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	wl := a.wsCtrl().EnsureLayout()
	activeBlk := a.chatCtrl().PrimaryChatBlockInWindow(wl.ActiveWindow())
	if !a.wsCtrl().PhoneShell.EnteredFromPulse || a.wsCtrl().NavA.PhoneOnSessionList ||
		activeBlk == nil || activeBlk.SessionID != "sess-unread" {
		t.Fatalf("open unread result from Pulse failed: enteredFromPulse=%v onList=%v blk=%+v",
			a.wsCtrl().PhoneShell.EnteredFromPulse, a.wsCtrl().NavA.PhoneOnSessionList, activeBlk)
	}
}

func TestMobileHomePulsePullToRefresh(t *testing.T) {
	a, _, tt, _ := newMobileHomeTestApp(t)
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
	nowMs := time.Now().UnixMilli()

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabPulse
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	sessions := make([]agentproto.Session, 0, 14)
	for i := 0; i < 14; i++ {
		sessions = append(sessions, agentproto.Session{
			ID: fmt.Sprintf("sess-unread-%02d", i), ProjectID: "proj-1",
			Title: fmt.Sprintf("Unread result %02d", i), Status: "idle",
			HasUnread: true, UpdatedAt: nowMs - int64(i)*60_000,
		})
	}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: sessions,
	})
	settle := func() {
		for range 30 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	rowY := func() float32 {
		t.Helper()
		n, ok := tt.Find("Unread result 00")
		if !ok {
			t.Fatalf("missing unread row; texts=%v", tt.Texts())
		}
		return n.Y
	}
	settle()
	restY := rowY()

	h := &workspaceHost{a: a}
	rc := h.MobileRefreshControl()
	if rc != &a.chatCtrl().State.SidebarShelves.SidebarRefresh {
		t.Fatal("Pulse must share the sidebar pull-to-refresh state")
	}

	// A completed pull holds the feed down and shows the indicator. Only a
	// scroll container that installed PullToRefresh reacts to this state.
	rc.Refreshing = true
	settle()
	if heldY := rowY(); heldY < restY+40 {
		t.Fatalf("refresh hold did not move the feed down: rest y=%.1f held y=%.1f", restY, heldY)
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pulse-pull-refresh", tt)

	a.wsCtrl().PhoneShell.PulseScroll.Y = 120
	tt.Frame()
	if rc.Refreshing {
		t.Fatal("refresh indicator stayed pinned after the feed scrolled away from the top")
	}
	a.wsCtrl().PhoneShell.PulseScroll.Y = 0
	settle()
	if afterY := rowY(); afterY > restY+2 {
		t.Fatalf("feed kept the refresh hold after finishing: rest y=%.1f after y=%.1f", restY, afterY)
	}

	seqBefore := a.chatCtrl().State.SidebarShelves.SidebarRefreshSeq
	h.MobileTriggerRefresh()
	if seq := a.chatCtrl().State.SidebarShelves.SidebarRefreshSeq; seq != seqBefore+1 {
		t.Fatalf("Pulse pull must start one refresh, seq before=%d after=%d", seqBefore, seq)
	}
}

func TestMobileHomeNodesPullToRefresh(t *testing.T) {
	a, _, tt, _ := newMobileHomeTestApp(t)
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabNodes
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{{
			ID:        "mac-studio",
			HostID:    "host:mac-studio",
			Label:     "Mac Studio",
			Endpoints: []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("5c", 32))},
		}},
	})
	a.gw.Mu.Lock()
	if st := a.gw.Nodes["mac-studio"]; st != nil {
		st.Connected = true
		st.LinkPath = "direct"
	}
	a.gw.Mu.Unlock()

	settle := func() {
		for range 30 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	rowY := func() float32 {
		t.Helper()
		n, ok := tt.Find("Mac Studio")
		if !ok {
			t.Fatalf("missing paired device row; texts=%v", tt.Texts())
		}
		return n.Y
	}
	settle()
	restY := rowY()

	h := &workspaceHost{a: a}
	rc := h.MobileRefreshControl()
	if rc != &a.chatCtrl().State.SidebarShelves.SidebarRefresh {
		t.Fatal("Devices must share the sidebar pull-to-refresh state")
	}

	// The completed pull holds the device list down and shows the indicator.
	rc.Refreshing = true
	settle()
	if heldY := rowY(); heldY < restY+40 {
		t.Fatalf("refresh hold did not move the device list down: rest y=%.1f held y=%.1f", restY, heldY)
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "nodes-pull-refresh", tt)

	a.wsCtrl().PhoneShell.NodesScroll.Y = 120
	tt.Frame()
	if rc.Refreshing {
		t.Fatal("refresh indicator stayed pinned after the device list scrolled away from the top")
	}
	a.wsCtrl().PhoneShell.NodesScroll.Y = 0
	settle()
	if afterY := rowY(); afterY > restY+2 {
		t.Fatalf("device list kept the refresh hold after finishing: rest y=%.1f after y=%.1f", restY, afterY)
	}

	seqBefore := a.chatCtrl().State.SidebarShelves.SidebarRefreshSeq
	h.MobileTriggerRefresh()
	if seq := a.chatCtrl().State.SidebarShelves.SidebarRefreshSeq; seq != seqBefore+1 {
		t.Fatalf("Devices pull must start one refresh, seq before=%d after=%d", seqBefore, seq)
	}
}

func TestMobileHomeTabsSessionsStatusFilterPills(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()
	settledMs := nowMs - 60_000
	pinnedMs := nowMs - 10_000

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	a.chatCtrl().State.SidebarShelves.SettledExpanded = false
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{
			{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"},
		},
		Sessions: []agentproto.Session{
			{ID: "s-pin", ProjectID: "proj-1", Title: "Pinned Session", Status: "idle", HasUnread: true, PinnedAt: &pinnedMs, UpdatedAt: nowMs - 3000},
			{ID: "s-idle", ProjectID: "proj-1", Title: "Idle Session", Status: "idle", UpdatedAt: nowMs},
			{ID: "s-unread", ProjectID: "proj-1", Title: "Unread Session", Status: "idle", HasUnread: true, UpdatedAt: nowMs - 500},
			{ID: "s-run", ProjectID: "proj-1", Title: "Running Session", Status: "running", UpdatedAt: nowMs - 1000},
			{ID: "s-appr", ProjectID: "proj-1", Title: "Approval Session", Status: "idle", PendingCount: 1, UpdatedAt: nowMs - 2000},
			{ID: "s-done", ProjectID: "proj-1", Title: "Settled Session", Status: "idle", SettledAt: &settledMs, UpdatedAt: settledMs},
		},
	})

	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarOpenUsage()); ok {
		t.Fatal("legacy sidebar footer usage button must be hidden when bottom dock is active")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarNewChat()); ok {
		t.Fatal("duplicate top-right SidebarNewChat button must be hidden on mobile Sessions tab (use Floating Task Orb)")
	}
	prevScheme := a.prefs.Interface.Scheme
	if themeBtn, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarToggleAppearance()); !ok || themeBtn.Bounds.W < kit.MinTouchTarget || themeBtn.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected touch-sized theme toggle button in Sessions header, ok=%v %+v", ok, themeBtn)
	}
	if settingsBtn, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarOpenSettings()); !ok || settingsBtn.Bounds.W < kit.MinTouchTarget || settingsBtn.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected touch-sized settings button in Sessions header, ok=%v %+v", ok, settingsBtn)
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarToggleAppearance())
	if a.prefs.Interface.Scheme == prevScheme {
		t.Fatalf("expected Sessions header appearance toggle to flip scheme from %d", prevScheme)
	}
	a.prefs.Interface.Scheme = prevScheme
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarOpenSettings())
	if !a.settings.Window.InWindowOpen {
		t.Fatal("expected Sessions header settings button to open in-window settings")
	}
	a.settings.Window.InWindowOpen = false
	tt.Frame()
	for _, lbl := range []string{tx.MobileFilterAll(), tx.MobileFilterUnread(), tx.MobileFilterRunning(), tx.MobileFilterApproval(), tx.MobileFilterSettled()} {
		if _, ok := tt.AccessByRole(ui.RoleTab, lbl); !ok {
			t.Fatalf("missing session status filter pill %q; texts=%v", lbl, tt.Texts())
		}
	}
	if !tt.HasText(tx.SidebarPinnedShelf()) || !tt.HasText(tx.SidebarRecentsShelf()) {
		t.Fatalf("expected Pinned and Recents sections under All; texts=%v", tt.Texts())
	}
	for _, label := range []string{tx.SidebarWorkingShelf(), tx.SidebarSettledShelf()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, label); !ok {
			t.Fatalf("expected %q drawer under All; texts=%v", label, tt.Texts())
		}
	}
	for _, hidden := range []string{tx.SidebarScheduledShelf(), tx.SidebarOlderShelf()} {
		if tt.HasText(hidden) {
			t.Fatalf("did not expect empty %q section under All; texts=%v", hidden, tt.Texts())
		}
	}
	for _, shown := range []string{"Pinned Session", "Idle Session", "Unread Session", "Approval Session"} {
		if !tt.HasText(shown) {
			t.Fatalf("expected %q in its section under All; texts=%v", shown, tt.Texts())
		}
	}
	for _, hidden := range []string{"Running Session", "Settled Session"} {
		if tt.HasText(hidden) {
			t.Fatalf("did not expect %q before opening its drawer; texts=%v", hidden, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-sessions-all", tt)

	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarWorkingShelf())
	if !tt.HasText("Running Session") {
		t.Fatalf("expected Running Session after opening Working drawer; texts=%v", tt.Texts())
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarSettledShelf())
	if !tt.HasText("Settled Session") {
		t.Fatalf("expected Settled Session after opening Settled drawer; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-sessions-all-expanded", tt)

	// Unread filter shows only sessions with unread results.
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterUnread())
	if a.chatCtrl().State.SidebarSearch.PhoneStatusFilter != kit.PhoneFilterUnread {
		t.Fatalf("expected PhoneFilterUnread, got %v", a.chatCtrl().State.SidebarSearch.PhoneStatusFilter)
	}
	for _, shown := range []string{"Pinned Session", "Unread Session"} {
		if !tt.HasText(shown) {
			t.Fatalf("expected %q under unread filter; texts=%v", shown, tt.Texts())
		}
	}
	for _, hidden := range []string{"Idle Session", "Running Session", "Approval Session", "Settled Session"} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("did not expect %q under unread filter", hidden)
		}
	}
	if countTestText(tt, tx.SidebarPinnedShelf()) != 1 || countTestText(tt, tx.SidebarRecentsShelf()) != 1 {
		t.Fatalf("expected only populated Pinned and Recents sections under unread filter; texts=%v", tt.Texts())
	}
	if countTestText(tt, tx.SidebarWorkingShelf()) != 2 {
		t.Fatalf("did not expect an empty Working section under unread filter; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{tx.SidebarScheduledShelf(), tx.SidebarOlderShelf(), tx.SidebarSettledShelf()} {
		if tt.HasText(hidden) {
			t.Fatalf("did not expect empty %q section under unread filter; texts=%v", hidden, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-sessions-unread", tt)

	// Running filter shows only Running Session.
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterRunning())
	if a.chatCtrl().State.SidebarSearch.PhoneStatusFilter != kit.PhoneFilterRunning {
		t.Fatalf("expected PhoneFilterRunning, got %v", a.chatCtrl().State.SidebarSearch.PhoneStatusFilter)
	}
	if _, ok := tt.Find("Running Session"); !ok {
		t.Fatalf("expected Running Session under running filter; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{"Idle Session", "Unread Session", "Approval Session", "Settled Session"} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("did not expect %q under running filter", hidden)
		}
	}
	if countTestText(tt, tx.SidebarWorkingShelf()) != 3 {
		t.Fatalf("expected one Working section header plus its tab under running filter; texts=%v", tt.Texts())
	}
	if countTestText(tt, tx.SidebarRecentsShelf()) != 0 {
		t.Fatalf("did not expect an empty Recents section under running filter; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{tx.SidebarScheduledShelf(), tx.SidebarOlderShelf(), tx.SidebarSettledShelf()} {
		if tt.HasText(hidden) {
			t.Fatalf("did not expect empty %q section under running filter; texts=%v", hidden, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-sessions-running", tt)

	// Approval filter shows only Approval Session.
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterApproval())
	if a.chatCtrl().State.SidebarSearch.PhoneStatusFilter != kit.PhoneFilterApproval {
		t.Fatalf("expected PhoneFilterApproval, got %v", a.chatCtrl().State.SidebarSearch.PhoneStatusFilter)
	}
	if _, ok := tt.Find("Approval Session"); !ok {
		t.Fatalf("expected Approval Session under approval filter; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{"Idle Session", "Unread Session", "Running Session", "Settled Session"} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("did not expect %q under approval filter", hidden)
		}
	}
	if countTestText(tt, tx.SidebarRecentsShelf()) != 1 {
		t.Fatalf("expected the populated Recents section under approval filter; texts=%v", tt.Texts())
	}
	if countTestText(tt, tx.SidebarWorkingShelf()) != 2 {
		t.Fatalf("did not expect an empty Working section under approval filter; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{tx.SidebarScheduledShelf(), tx.SidebarOlderShelf(), tx.SidebarSettledShelf()} {
		if tt.HasText(hidden) {
			t.Fatalf("did not expect empty %q section under approval filter; texts=%v", hidden, tt.Texts())
		}
	}

	// Settled filter shows Settled Session even with SettledExpanded == false.
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterSettled())
	if a.chatCtrl().State.SidebarSearch.PhoneStatusFilter != kit.PhoneFilterSettled {
		t.Fatalf("expected PhoneFilterSettled, got %v", a.chatCtrl().State.SidebarSearch.PhoneStatusFilter)
	}
	if _, ok := tt.Find("Settled Session"); !ok {
		t.Fatalf("expected Settled Session under settled filter; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{"Idle Session", "Unread Session", "Running Session", "Approval Session"} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("did not expect %q under settled filter", hidden)
		}
	}
	if countTestText(tt, tx.SidebarSettledShelf()) != 1 {
		t.Fatalf("expected one Settled section header under settled filter; texts=%v", tt.Texts())
	}
	if countTestText(tt, tx.SidebarRecentsShelf()) != 0 {
		t.Fatalf("did not expect an empty Recents section under settled filter; texts=%v", tt.Texts())
	}
	if countTestText(tt, tx.SidebarWorkingShelf()) != 2 {
		t.Fatalf("did not expect an empty Working section under settled filter; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{tx.SidebarScheduledShelf(), tx.SidebarOlderShelf()} {
		if tt.HasText(hidden) {
			t.Fatalf("did not expect empty %q section under settled filter; texts=%v", hidden, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-sessions-settled", tt)

	// Back to All restores every populated section and its drawer.
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = false
	a.chatCtrl().State.SidebarShelves.SettledExpanded = false
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterAll())
	if a.chatCtrl().State.SidebarSearch.PhoneStatusFilter != kit.PhoneFilterAll || a.chatCtrl().State.SidebarShelves.SettledExpanded {
		t.Fatalf("unexpected state returning to All filter: filter=%v settledExpanded=%v",
			a.chatCtrl().State.SidebarSearch.PhoneStatusFilter, a.chatCtrl().State.SidebarShelves.SettledExpanded)
	}
	for _, shown := range []string{"Pinned Session", "Idle Session", "Unread Session", "Approval Session"} {
		if !tt.HasText(shown) {
			t.Fatalf("expected %q restored under All filter; texts=%v", shown, tt.Texts())
		}
	}
	for _, hidden := range []string{"Running Session", "Settled Session"} {
		if tt.HasText(hidden) {
			t.Fatalf("did not expect %q while its drawer is collapsed; texts=%v", hidden, tt.Texts())
		}
	}
	for _, label := range []string{tx.SidebarWorkingShelf(), tx.SidebarSettledShelf()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, label); !ok {
			t.Fatalf("expected %q drawer after returning to All; texts=%v", label, tt.Texts())
		}
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarWorkingShelf())
	if !tt.HasText("Running Session") {
		t.Fatalf("expected Running Session after reopening the Working drawer; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-sessions-all-restored", tt)

	// Empty filter results show the centered empty state without empty section headers.
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 2,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{{ID: "s-idle", ProjectID: "proj-1", Title: "Idle Session", Status: "idle", UpdatedAt: nowMs}},
	})
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterUnread())
	if _, ok := tt.Find(tx.MobileFilterUnreadEmpty()); !ok {
		t.Fatalf("expected unread empty hint; texts=%v", tt.Texts())
	}
	if tt.HasText(tx.SidebarPinnedShelf()) || tt.HasText(tx.SidebarRecentsShelf()) || tt.HasText(tx.SidebarSettledShelf()) {
		t.Fatalf("did not expect section headers in the empty unread state; texts=%v", tt.Texts())
	}
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterRunning())
	if _, ok := tt.Find(tx.MobileFilterRunningEmpty()); !ok {
		t.Fatalf("expected running empty hint; texts=%v", tt.Texts())
	}
	if tt.HasText(tx.SidebarRecentsShelf()) || tt.HasText(tx.SidebarSettledShelf()) {
		t.Fatalf("did not expect section headers in the empty running state; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-sessions-running-empty", tt)
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterSettled())
	if _, ok := tt.Find(tx.AgentSettledEmpty()); !ok {
		t.Fatalf("expected settled empty hint; texts=%v", tt.Texts())
	}
	if tt.HasText(tx.SidebarRecentsShelf()) || tt.HasText(tx.SidebarPinnedShelf()) {
		t.Fatalf("did not expect section headers in the empty settled state; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-sessions-settled-empty", tt)
}

type nodesRecordingWorkspaceHost struct {
	*workspaceHost
	residents       []kit.MobileResidentRDInfo
	forceNoCards    bool
	openedHostID    string
	openedViewMode  string
	toggledPiPKey   string
	disconnectedKey string
}

func (h *nodesRecordingWorkspaceHost) MobileHostCards(tx locales.Messages) []kit.MobileHostCardItem {
	if h.forceNoCards {
		return nil
	}
	return h.workspaceHost.MobileHostCards(tx)
}

func (h *nodesRecordingWorkspaceHost) MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo {
	return h.residents
}

func (h *nodesRecordingWorkspaceHost) MobileOpenRemoteDesktopHost(hostID, viewMode string) {
	h.openedHostID = hostID
	h.openedViewMode = viewMode
}

func (h *nodesRecordingWorkspaceHost) MobileToggleRemoteDesktopPiP(sessionKey string) {
	h.toggledPiPKey = sessionKey
}

func (h *nodesRecordingWorkspaceHost) MobileDisconnectRemoteDesktop(sessionKey string) {
	h.disconnectedKey = sessionKey
}

func TestMobileHomeTabsNodesCardsAndRemoteDesktopCallbacks(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	recHost := &nodesRecordingWorkspaceHost{workspaceHost: &workspaceHost{a: a}}
	a.ws = workspace.New(recHost)
	a.wsCtrl().EnsureLayout()
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabNodes
	a.wsCtrl().PhoneShell.TabAutoSeeded = true

	// Empty remote host state renders hint and pair action works.
	tt.Frame()
	if _, ok := tt.Find(tx.MobileNodesEmptyHint()); !ok {
		t.Fatalf("expected empty remote hosts hint %q; texts=%v", tx.MobileNodesEmptyHint(), tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-nodes-single-device", tt)
	isDesktop := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &isDesktop
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNodesPairScan())
	if !a.settings.Window.InWindowOpen {
		t.Fatal("expected Pair Scan action to open settings on desktop-emulated phone width")
	}
	a.settings.Window.InWindowOpen = false
	isDesktop = false
	a.wsCtrl().NavB.PlatformDesktopOverride = &isDesktop

	// Populate paired remote hosts (including lowercase platform & verbose Intel chip),
	// online state, running remote session, and resident RD entry.
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{
			{
				ID:        "mac-studio",
				HostID:    "host:mac-studio",
				Label:     "Mac Studio",
				Endpoints: []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("5a", 32))},
				Card: &kongproto.NodeCard{
					Platform: "macos",
					Hardware: &kongproto.DeviceHardware{
						Chip:        "Apple M4 Max",
						MemoryBytes: 64 << 30,
					},
				},
			},
			{
				ID:        "win-box",
				HostID:    "host:win-box",
				Label:     "build-pc",
				Endpoints: []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("5b", 32))},
				Card: &kongproto.NodeCard{
					Platform: "windows",
					Hardware: &kongproto.DeviceHardware{
						Chip:        "13th Gen Intel(R) Core(TM) i7-13700K CPU @ 3.40GHz",
						MemoryBytes: 32 << 30,
					},
				},
			},
		},
	})
	a.gw.Mu.Lock()
	if st := a.gw.Nodes["mac-studio"]; st != nil {
		st.Connected = true
		st.LinkPath = "direct"
	}
	if st := a.gw.Nodes["win-box"]; st != nil {
		st.Connected = true
		st.LinkPath = "lan"
	}
	a.gw.Mu.Unlock()
	a.gwMgr().RecordServerAgentIndex("mac-studio", agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-r1", Name: "Remote Studio", RootPath: "/Users/dev/studio"}},
		Sessions: []agentproto.Session{{ID: "sess-r1", ProjectID: "proj-r1", Title: "Remote Build", Status: "running", UpdatedAt: time.Now().UnixMilli()}},
	})
	recHost.residents = []kit.MobileResidentRDInfo{
		{
			Key:    "mac-studio",
			HostID: "mac-studio",
			Label:  "Mac Studio",
			Phase:  "live",
			Active: true,
			PiP:    true,
		},
	}

	tt.Frame()
	if _, ok := tt.Find(tx.MobileNodesEmptyHint()); ok {
		t.Fatal("expected empty remote hosts hint to disappear once remote host is present")
	}
	for _, expected := range []string{
		"Mac Studio",
		"macOS · Apple M4 Max · 64 GB",
		"build-pc",
		"Windows · Core i7-13700K · 32 GB",
		kit.TransportBadgeText(tx, "direct"),
		tx.MobileNodesRunningCountFmt(1),
		tx.MobileNodesInPiP(),
		tx.MobileNodesOnlineFmt(3, 3),
	} {
		if _, ok := tt.Find(expected); !ok {
			t.Fatalf("missing Nodes text %q; texts=%v", expected, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-nodes", tt)

	// Host row control mode callbacks: the row opens App Mode, and the
	// trailing more button raises the explicit mode action sheet.
	specR, ok := tt.Find("macOS · Apple M4 Max · 64 GB")
	if !ok {
		t.Fatalf("missing Mac Studio spec bounds; texts=%v", tt.Texts())
	}
	rowTargetY := specR.Y + specR.H/2
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNodesSnugControl())
	if recHost.openedHostID != localServerID || recHost.openedViewMode != "app" {
		t.Fatalf("expected ingress gateway app-mode remote desktop callback, got host=%q mode=%q", recHost.openedHostID, recHost.openedViewMode)
	}
	clickAccessCoveringY(t, tt, ui.RoleButton, tx.MobileNodesSnugControl(), rowTargetY)
	if recHost.openedHostID != "mac-studio" || recHost.openedViewMode != "app" {
		t.Fatalf("expected app-mode remote desktop callback, got host=%q mode=%q", recHost.openedHostID, recHost.openedViewMode)
	}
	clickAccessCoveringY(t, tt, ui.RoleButton, tx.FilePreviewMoreActions(), rowTargetY)
	if _, ok := tt.Find(tx.MobileNodesDesktopControl()); !ok {
		t.Fatalf("expected device action sheet with desktop mode; texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.ChatDevicePage()) || tt.HasText(tx.ConnMonitorTitle()) {
		t.Fatalf("expected device action sheet with Device Page, not the connection monitor; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-nodes-actions", tt)
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNodesDesktopControl())
	if recHost.openedHostID != "mac-studio" || recHost.openedViewMode != "desktop" {
		t.Fatalf("expected desktop-mode remote desktop callback, got host=%q mode=%q", recHost.openedHostID, recHost.openedViewMode)
	}

	// Resident Remote Desktop card callbacks.
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileRDPiPExpand())
	if recHost.openedHostID != "mac-studio" || recHost.openedViewMode != "" {
		t.Fatalf("expected resident Expand to preserve active mode with empty viewMode, got host=%q mode=%q",
			recHost.openedHostID, recHost.openedViewMode)
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.RemoteDesktopMiniMonitor())
	if recHost.toggledPiPKey != "mac-studio" {
		t.Fatalf("expected PiP toggle key mac-studio, got %q", recHost.toggledPiPKey)
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.RemoteDesktopDisconnect())
	if recHost.disconnectedKey != "mac-studio" {
		t.Fatalf("expected disconnect key mac-studio, got %q", recHost.disconnectedKey)
	}

	// Verify dark-mode rendering snapshot too when KONG_RENDER_DIR is active.
	if os.Getenv("KONG_RENDER_DIR") != "" {
		recHost.residents = nil
		clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarToggleAppearance())
		savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-nodes-dark", tt)
	}
}

func TestMobileHomeTabsNodesEmptyState(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	recHost := &nodesRecordingWorkspaceHost{workspaceHost: &workspaceHost{a: a}, forceNoCards: true}
	a.ws = workspace.New(recHost)
	a.wsCtrl().EnsureLayout()
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabNodes
	a.wsCtrl().PhoneShell.TabAutoSeeded = true

	tt.Frame()
	for _, want := range []string{
		tx.MobileNodesEmptyTitle(),
		tx.MobileNodesEmptyHint(),
		tx.MobileNodesPairScan(),
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("missing Nodes empty state text %q; texts=%v", want, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-nodes-empty", tt)
}

func TestMobileHomeTabsNewTaskSheetOpensNewSession(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	gw.Handle("provider.status", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		_ = json.Unmarshal(raw, &in)
		if agentproto.NormalizeEngine(in.Driver) != agentproto.EngineCodex {
			return agentproto.ProviderStatusSnapshot{Driver: in.Driver}, nil
		}
		return agentproto.BuildCodexProviderStatusSnapshot(agentproto.DaemonStatus{
			Running:   true,
			CodexPath: "/usr/local/bin/codex",
		}), nil
	})
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{
			{
				ID:        "mac-studio",
				HostID:    "host:mac-studio",
				Label:     "Mac Studio",
				Endpoints: []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("5a", 32))},
			},
		},
	})
	a.gw.Mu.Lock()
	if st := a.gw.Nodes["mac-studio"]; st != nil {
		st.Connected = true
	}
	a.gw.Mu.Unlock()
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-local", Name: "Kong Local", RootPath: "/tmp/local"}},
	})
	a.gwMgr().RecordServerAgentIndex("mac-studio", agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-remote", Name: "Kong Studio", RootPath: "/Users/dev/studio"}},
	})

	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNewTaskOrb())
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalNewTask {
		t.Fatalf("expected ActiveModal=PhoneModalNewTask, got %v", a.wsCtrl().PhoneShell.ActiveModal)
	}
	if _, ok := tt.AccessByRole(ui.RoleDialog, tx.MobileNewTaskTitle()); !ok {
		t.Fatalf("expected New Task dialog %q; texts=%v", tx.MobileNewTaskTitle(), tt.Texts())
	}
	if a.wsCtrl().PhoneShell.NewTask.ProjectID != "proj-local" {
		t.Fatalf("expected initial project preselected as proj-local, got %q", a.wsCtrl().PhoneShell.NewTask.ProjectID)
	}
	if _, ok := tt.Find("Mac Studio"); ok {
		t.Fatal("expected the collapsed New Task project card to hide unselected host badges")
	}
	clickAccessCenter(t, tt, ui.RoleButton, "Kong Local")
	tt.Frame()
	if _, ok := tt.Find("Mac Studio"); !ok {
		t.Fatalf("expected remote host badge on the expanded New Task project row; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-new-task-sheet", tt)

	// The project used last comes first, on whichever device it is.
	rowY := func(name string) float32 {
		y := float32(-1)
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == name {
				y = max(y, info.Bounds.Y)
			}
		}
		return y
	}
	if rowY("Kong Studio") <= rowY("Kong Local") {
		t.Fatal("projects never used should keep their order")
	}
	a.prefs.Composer.NoteProjectUsed("@mac-studio/proj-remote", time.Now())
	tt.Frame()
	if rowY("Kong Studio") >= rowY("Kong Local") {
		t.Fatal("the project used last should come first in New Task")
	}

	// Select remote project, enable worktree, set branch, then continue into the new session page.
	clickAccessCenter(t, tt, ui.RoleButton, "Kong Studio")
	if got := a.wsCtrl().PhoneShell.NewTask.ProjectID; got != "@mac-studio/proj-remote" {
		t.Fatalf("expected selected project @mac-studio/proj-remote, got %q", got)
	}

	clickAccessCenter(t, tt, ui.RoleSwitch, tx.MobileNewTaskWorktree())
	if !a.wsCtrl().PhoneShell.NewTask.UseWorktree {
		t.Fatal("expected Isolated Git Worktree switch to turn on")
	}

	clickAccessCenter(t, tt, ui.RoleTextField, tx.WtReposBaseInputPlaceholder())
	tt.Type("feat/wt1-test")
	tt.Frame()

	clickAccessCenter(t, tt, ui.RoleButton, tx.AgentNewSession())
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalNone {
		t.Fatalf("expected sheet modal closed after continuing, got %v", a.wsCtrl().PhoneShell.ActiveModal)
	}
	if a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("expected New Task continuation to navigate into the new session page")
	}
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	blk := a.chatCtrl().PrimaryChatBlockInWindow(win)
	if blk == nil {
		t.Fatal("expected an active chat block for the new session page")
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	if pv.TargetProjectID != "@mac-studio/proj-remote" {
		t.Fatalf("expected new session page bound to @mac-studio/proj-remote, got %q", pv.TargetProjectID)
	}
	if pv.WtPicker.Mode != agentproto.WorkspaceStrategyWorktree || pv.WtPicker.BaseBranch != "feat/wt1-test" {
		t.Fatalf("unexpected worktree picker state: mode=%q base=%q", pv.WtPicker.Mode, pv.WtPicker.BaseBranch)
	}
	if pv.Draft != "" || pv.PickerUI.EngineOverride != "" {
		t.Fatalf("expected a blank session composer, got draft=%q engine=%q", pv.Draft, pv.PickerUI.EngineOverride)
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-new-session-page", tt)
}

func TestMobileNewTaskSheetRemoteGitBranchesAndCurrentBranch(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	gw.Handle("fs.git_info", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return kongrpc.FSGitInfoOutput{
			IsRepo: true,
			Root:   "/Users/dev/studio",
			Branch: "main",
		}, nil
	})
	gw.Handle("fs.git_branches", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return kongrpc.FSGitBranchesOutput{
			IsRepo:  true,
			Root:    "/Users/dev/studio",
			Current: "main",
			Branches: []kongrpc.FSGitBranchItem{
				{Name: "main", Current: true},
				{Name: "release/0.3"},
				{Name: "origin/main", Remote: true},
			},
		}, nil
	})
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{
			{
				ID:        "mac-studio",
				HostID:    "host:mac-studio",
				Label:     "Mac Studio",
				Endpoints: []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("5a", 32))},
			},
		},
	})
	a.gw.Mu.Lock()
	if st := a.gw.Nodes["mac-studio"]; st != nil {
		st.Connected = true
	}
	a.gw.Mu.Unlock()
	a.gwMgr().RecordServerAgentIndex("mac-studio", agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-remote", Name: "Kong Studio", RootPath: "/Users/dev/studio"}},
	})

	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNewTaskOrb())
	tt.Frame()

	// Current branch is shown when Worktree is OFF.
	if !tt.HasText(tx.MobileNewTaskCurrentBranch()) || !tt.HasText("main") {
		t.Fatalf("expected current branch main shown when worktree is off; texts=%v", tt.Texts())
	}

	// Enable Worktree, open dropdown, select release/0.3, and start session.
	clickAccessCenter(t, tt, ui.RoleSwitch, tx.MobileNewTaskWorktree())
	tt.Frame()
	if !tt.HasText(tx.MobileNewTaskBaseBranchCurrentFmt("main")) {
		t.Fatalf("expected base branch placeholder to show current branch main; texts=%v", tt.Texts())
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNewTaskBranchPicker())
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleButton, "release/0.3")
	tt.Frame()
	if got := a.wsCtrl().PhoneShell.NewTask.Branch; got != "release/0.3" {
		t.Fatalf("expected picked branch release/0.3, got %q", got)
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.AgentNewSession())

	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	blk := a.chatCtrl().PrimaryChatBlockInWindow(win)
	if blk == nil {
		t.Fatal("expected active chat block")
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	if pv.WtPicker.Mode != agentproto.WorkspaceStrategyWorktree || pv.WtPicker.BaseBranch != "release/0.3" {
		t.Fatalf("expected worktree base branch release/0.3, got mode=%q base=%q", pv.WtPicker.Mode, pv.WtPicker.BaseBranch)
	}
}

func TestMobileOpenSessionInThreadHydratesSession(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()

	sessions := []agentproto.Session{
		{
			ID:            "sess-run",
			ProjectID:     "proj-1",
			Title:         "Merge Workspaces Into Main",
			Status:        "running",
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
			UpdatedAt:     nowMs,
		},
		{
			ID:            "sess-pend",
			ProjectID:     "proj-1",
			Title:         "Pending approval thread",
			Status:        "idle",
			PendingCount:  1,
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
			UpdatedAt:     nowMs - 500,
		},
		{
			ID:            "sess-side",
			ProjectID:     "proj-1",
			Title:         "Side question",
			Status:        "idle",
			Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "sess-run"},
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
			UpdatedAt:     nowMs - 1000,
		},
	}
	sessByID := make(map[string]agentproto.Session, len(sessions))
	for _, s := range sessions {
		sessByID[s.ID] = s
	}

	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{
			{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"},
		},
		Sessions: sessions,
	})
	seedPendingCommandRequest(a, "sess-pend", "req-open-1", "git status", "Inspect workspace")

	type attachCall struct {
		SessionID string `json:"session_id"`
		Hydrate   bool   `json:"hydrate"`
	}
	var attachCalls []attachCall
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req attachCall
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		attachCalls = append(attachCalls, req)
		s := sessByID[req.SessionID]
		return agentproto.HydrateResult{
			Session: s,
			LastSeq: 5,
			Turns: []agentproto.HydrateTurn{
				{
					TurnID: "turn-" + req.SessionID,
					Status: "completed",
					Items: []agentproto.TurnItem{
						{ID: "user-" + req.SessionID, Kind: "user", Status: "completed", Text: "User prompt for " + req.SessionID},
						{ID: "asst-" + req.SessionID, Kind: "assistant", Status: "completed", Text: "Hydrated thread reply for " + req.SessionID},
					},
				},
			},
		}, nil
	})

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabPulse
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	tt.Frame()

	// 1. Clicking a running session row in Pulse must attach & hydrate immediately.
	if err := tt.Click("Merge Workspaces Into Main"); err != nil {
		t.Fatal(err)
	}
	if !a.chatCtrl().State.Attached["sess-run"] {
		t.Fatal("expected sess-run to be marked attached when opening from Pulse")
	}
	sawRunHydrate := false
	for _, call := range attachCalls {
		if call.SessionID == "sess-run" && call.Hydrate {
			sawRunHydrate = true
			break
		}
	}
	if !sawRunHydrate {
		t.Fatalf("expected agent.session.attach(hydrate=true) for sess-run, got %+v", attachCalls)
	}
	svRun := a.chatCtrl().State.EnsureSessionView("sess-run")
	if !svRun.Hydration.Hydrated || len(svRun.Items) == 0 {
		t.Fatalf("expected sess-run view hydrated with items, hydrated=%v items=%d", svRun.Hydration.Hydrated, len(svRun.Items))
	}

	tt.Frame()
	if a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("expected phone shell to navigate into thread view")
	}
	if !tt.HasText("Hydrated thread reply for sess-run") {
		t.Fatalf("expected hydrated assistant reply in thread view; texts=%v", tt.Texts())
	}
	if tt.HasText(tx.AgentEmptySessionReady()) {
		t.Fatalf("did not expect empty-session placeholder %q after hydrating thread; texts=%v", tx.AgentEmptySessionReady(), tt.Texts())
	}

	// 2. Direct MobileOpenSessionInThread must attach & hydrate before any render frame.
	attachCalls = nil
	(&workspaceHost{a: a}).MobileOpenSessionInThread("sess-pend")
	if !a.chatCtrl().State.Attached["sess-pend"] {
		t.Fatal("expected sess-pend to be attached immediately by MobileOpenSessionInThread")
	}
	sawPendHydrate := false
	for _, call := range attachCalls {
		if call.SessionID == "sess-pend" && call.Hydrate {
			sawPendHydrate = true
			break
		}
	}
	if !sawPendHydrate {
		t.Fatalf("expected agent.session.attach(hydrate=true) for sess-pend before render, got %+v", attachCalls)
	}
	svPend := a.chatCtrl().State.EnsureSessionView("sess-pend")
	if !svPend.Hydration.Hydrated || len(svPend.Items) == 0 {
		t.Fatalf("expected sess-pend view hydrated before render, hydrated=%v items=%d", svPend.Hydration.Hydrated, len(svPend.Items))
	}

	// 3. Opening a SideChat via MobileOpenSessionInThread preserves parent on primary block and attaches+hydrates sidechat.
	attachCalls = nil
	(&workspaceHost{a: a}).MobileOpenSessionInThread("sess-side")
	wl := a.wsCtrl().EnsureLayout()
	primaryBlk := a.chatCtrl().PrimaryChatBlockInWindow(wl.ActiveWindow())
	if primaryBlk == nil || primaryBlk.SessionID != "sess-run" {
		t.Fatalf("expected primary chat block to remain on parent sess-run, got %+v", primaryBlk)
	}
	if !a.chatCtrl().State.Attached["sess-side"] {
		t.Fatal("expected sidechat sess-side to be attached")
	}
	sawSideHydrate := false
	for _, call := range attachCalls {
		if call.SessionID == "sess-side" && call.Hydrate {
			sawSideHydrate = true
			break
		}
	}
	if !sawSideHydrate {
		t.Fatalf("expected agent.session.attach(hydrate=true) for sess-side, got %+v", attachCalls)
	}
	svSide := a.chatCtrl().State.EnsureSessionView("sess-side")
	if !svSide.Hydration.Hydrated || len(svSide.Items) == 0 {
		t.Fatalf("expected sess-side view hydrated with items, hydrated=%v items=%d", svSide.Hydration.Hydrated, len(svSide.Items))
	}
}

func TestMobilePulseHydratesPendingApprovalWithoutOpeningSession(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()

	sessions := []agentproto.Session{
		{
			ID:            "sess-open",
			ProjectID:     "proj-1",
			Title:         "Opened thread",
			Status:        "idle",
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
			UpdatedAt:     nowMs,
		},
		{
			ID:            "sess-pend",
			ProjectID:     "proj-1",
			Title:         "Unopened approval thread",
			Status:        "idle",
			PendingCount:  1,
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
			UpdatedAt:     nowMs - 200,
		},
	}
	sessByID := make(map[string]agentproto.Session, len(sessions))
	for _, s := range sessions {
		sessByID[s.ID] = s
	}

	type attachCall struct {
		SessionID string  `json:"session_id"`
		Hydrate   bool    `json:"hydrate"`
		AfterSeq  *uint64 `json:"after_seq"`
	}
	var attachCalls []attachCall
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req attachCall
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		attachCalls = append(attachCalls, req)
		s := sessByID[req.SessionID]
		res := agentproto.HydrateResult{
			Session: s,
			LastSeq: 6,
		}
		if req.SessionID == "sess-pend" {
			res.PendingRequests = []agentproto.PendingRequest{{
				ID:        "req-pend-1",
				SessionID: "sess-pend",
				Kind:      agentproto.PendingRequestCommandExecution,
				Command:   "go test ./...",
				Reason:    "Run repository checks",
				Cwd:       "/tmp/kong",
			}}
		}
		if req.Hydrate {
			res.Turns = []agentproto.HydrateTurn{{
				TurnID: "turn-" + req.SessionID,
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "asst-" + req.SessionID, Kind: "assistant", Status: "completed", Text: "Full history for " + req.SessionID},
				},
			}}
		}
		return res, nil
	})

	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: sessions,
	})
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	primaryBlk := a.chatCtrl().PrimaryChatBlockInWindow(win)
	primaryBlk.SessionID = "sess-open"

	a.chatCtrl().SyncAgentAttachments()

	var sawMetaAttach bool
	for _, call := range attachCalls {
		if call.SessionID == "sess-pend" && !call.Hydrate && call.AfterSeq == nil {
			sawMetaAttach = true
		}
	}
	if !sawMetaAttach {
		t.Fatalf("expected metadata-only attach(hydrate=false, after_seq=nil) for unopened pending session, got %+v", attachCalls)
	}
	svPend := a.chatCtrl().State.EnsureSessionView("sess-pend")
	if svPend.Hydration.Hydrated || len(svPend.Items) != 0 {
		t.Fatalf("metadata-only attach must not download turn history yet, hydrated=%v items=%d", svPend.Hydration.Hydrated, len(svPend.Items))
	}

	items := (&workspaceHost{a: a}).MobilePendingApprovalItems(tx)
	if len(items) != 1 || items[0].SessionID != "sess-pend" || items[0].RequestID != "req-pend-1" {
		t.Fatalf("expected 1 approval card for unopened sess-pend, got %+v", items)
	}

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabPulse
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	tt.Frame()
	if !tt.HasText("go test ./...") {
		t.Fatalf("expected approval card command rendered in Pulse before opening thread, texts=%v", tt.Texts())
	}

	// Opening sess-pend afterward must still trigger full history hydration.
	attachCalls = nil
	(&workspaceHost{a: a}).MobileOpenSessionInThread("sess-pend")
	var sawFullHydrate bool
	for _, call := range attachCalls {
		if call.SessionID == "sess-pend" && call.Hydrate {
			sawFullHydrate = true
		}
	}
	if !sawFullHydrate {
		t.Fatalf("expected full hydrate attach when opening metadata-attached sess-pend, got %+v", attachCalls)
	}
	if !svPend.Hydration.Hydrated || len(svPend.Items) == 0 {
		t.Fatalf("expected sess-pend fully hydrated after opening, hydrated=%v items=%d", svPend.Hydration.Hydrated, len(svPend.Items))
	}
}

func TestMobileHomeTabsUsageTabRenderingAndInteractions(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	a.prefs.Usage.Metric = "cost"
	a.prefs.Usage.WindowDays = 30
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	a.wsCtrl().PhoneShell.TabAutoSeeded = true

	now := time.Now()
	today := now.Format("2006-01-02")
	sinceDay := now.AddDate(0, 0, -29).Format("2006-01-02")

	var summaryCalls, limitsCalls int
	gw.Handle("usage.summary", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		summaryCalls++
		return kongproto.Summary{
			ContractVersion: kongproto.ContractVersion,
			ReadAt:          now.UTC().Format(time.RFC3339),
			TimeZone:        "UTC",
			SinceDay:        sinceDay,
			UntilDay:        today,
			Resolution:      kongproto.ResolutionDay,
			Buckets: []kongproto.UsageBucket{
				{
					Day:      today,
					Provider: kongproto.ProviderCodex,
					Model:    "gpt-5.2-codex",
					Totals: kongproto.TokenTotals{
						UncachedInputTokens: 120_000,
						CachedInputTokens:   280_000,
						OutputTokens:        45_000,
					},
					CostUSD:         12.40,
					CacheSavingsUSD: 3.10,
					CostSource:      kongproto.CostSourceModelPriced,
					Records:         8,
					Sessions:        3,
				},
				{
					Day:      today,
					Provider: kongproto.ProviderClaude,
					Model:    "claude-sonnet-4-6",
					Totals: kongproto.TokenTotals{
						UncachedInputTokens: 85_000,
						CachedInputTokens:   150_000,
						OutputTokens:        24_000,
					},
					CostUSD:         6.25,
					CacheSavingsUSD: 1.40,
					CostSource:      kongproto.CostSourceModelPriced,
					Records:         5,
					Sessions:        2,
				},
			},
		}, nil
	})
	gw.Handle("usage.limits", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		limitsCalls++
		return kongproto.LimitsSnapshot{
			HostID: localServerID,
			ReadAt: now.UTC().Format(time.RFC3339),
			Accounts: []kongproto.ProviderAccountLimits{
				{
					Driver:     kongproto.ProviderCodex,
					AccountKey: "codex-main",
					Email:      "dev@example.com",
					PlanType:   "plus",
					CheckedAt:  now.UTC().Format(time.RFC3339),
					Windows: []kongproto.LimitWindow{
						{
							ID:                 "primary",
							Kind:               kongproto.LimitWindowSession,
							Label:              "5-hour",
							UsedPercent:        18,
							WindowDurationMins: 300,
							ResetsAt:           now.Add(2 * time.Hour).UTC().Format(time.RFC3339),
						},
					},
				},
			},
		}, nil
	})

	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabUsage())
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabUsage {
		t.Fatalf("expected PhoneTabUsage active, got %v", a.wsCtrl().PhoneShell.Tab)
	}
	if a.usage.Open {
		t.Fatal("embedded Usage tab must keep a.usage.Open == false")
	}
	if summaryCalls != 1 {
		t.Fatalf("expected exactly 1 usage.summary RPC on entering Usage tab, got %d", summaryCalls)
	}
	// Idle re-renders must not trigger extra RPCs.
	tt.Frame()
	tt.Frame()
	if summaryCalls != 1 {
		t.Fatalf("idle frames triggered extra usage.summary RPCs: got %d", summaryCalls)
	}

	// Close button is hidden when embedded, while Refresh + bottom dock + orb stay visible.
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.UsageClose()); ok {
		t.Fatal("embedded Usage tab must not render modal Close button")
	}
	if _, ok := tt.AccessByRole(ui.RoleTab, tx.MobileTabUsage()); !ok {
		t.Fatal("expected bottom dock Usage tab to remain visible")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileNewTaskOrb()); !ok {
		t.Fatal("expected floating New Task orb to remain visible")
	}
	if _, ok := tt.Find("gpt-5.2-codex"); !ok {
		t.Fatalf("expected model breakdown row in Usage tab; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-usage-cost", tt)

	// Refresh button triggers forced refresh.
	clickAccessCenter(t, tt, ui.RoleButton, tx.UsageRefresh())
	if summaryCalls != 2 {
		t.Fatalf("expected UsageRefresh to trigger forced usage.summary (count=2), got %d", summaryCalls)
	}

	// Switch to Tokens and Limits metric segments.
	if err := tt.Click(tx.UsageMetricTokens()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.prefs.Usage.Metric != "tokens" {
		t.Fatalf("expected Usage metric 'tokens', got %q", a.prefs.Usage.Metric)
	}
	if !tt.HasText(tx.UsageDailyTokensTitle()) {
		t.Fatalf("expected daily tokens title %q; texts=%v", tx.UsageDailyTokensTitle(), tt.Texts())
	}

	if err := tt.Click(tx.UsageMetricLimits()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if limitsCalls != 1 {
		t.Fatalf("expected 1 usage.limits RPC on Limits metric, got %d", limitsCalls)
	}
	if !tt.HasText(tx.UsageLimitsRemaining("82")) {
		t.Fatalf("expected remaining 82%% limit summary; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-usage-limits", tt)

	prevScheme := a.prefs.Interface.Scheme
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-usage-dark", tt)
	a.prefs.Interface.Scheme = prevScheme
	tt.Frame()

	// Switching away from Usage clears LimitPopoverOpen via DeactivateEmbedded.
	a.usage.LimitPopoverOpen = true
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabSessions())
	if a.usage.LimitPopoverOpen {
		t.Fatal("expected leaving Usage tab to clear LimitPopoverOpen")
	}

	// Verify the five-tab English dock layout on a compact 375x667 viewport.
	a.prefs.Interface.Language = "en"
	txEn := a.msg()
	tt.SetSize(375, 667)
	tt.SetInsets(20, 0, 0, 0)
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleTab, txEn.MobileTabUsage())

	tabLabels := []string{
		txEn.MobileTabPulse(),
		txEn.MobileTabSessions(),
		txEn.MobileTabBots(),
		txEn.MobileTabNodes(),
		txEn.MobileTabUsage(),
	}
	var prevBounds ui.Rect
	for i, lbl := range tabLabels {
		node, ok := tt.AccessByRole(ui.RoleTab, lbl)
		if !ok {
			t.Fatalf("missing English 375x667 dock tab %q; texts=%v", lbl, tt.Texts())
		}
		if node.Bounds.W < kit.MinTouchTarget || node.Bounds.H < kit.MinTouchTarget {
			t.Fatalf("English 375x667 dock tab %q below min touch target: %+v", lbl, node.Bounds)
		}
		if i > 0 && prevBounds.X+prevBounds.W > node.Bounds.X+0.5 {
			t.Fatalf("dock tab %q overlaps previous tab: prev=%+v cur=%+v", lbl, prevBounds, node.Bounds)
		}
		prevBounds = node.Bounds
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-usage-en-375", tt)
}

func TestMobileHomeTabsGlobalUsageFeedbackPaletteAndScroll(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()

	sessions := make([]agentproto.Session, 0, 14)
	for i := range 14 {
		sessions = append(sessions, agentproto.Session{
			ID:        fmt.Sprintf("search-sess-%02d", i),
			ProjectID: "proj-1",
			Title:     fmt.Sprintf("Search Match %02d", i),
			Status:    "idle",
			UpdatedAt: nowMs - int64(i)*1000,
		})
	}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: sessions,
	})
	gw.Handle("usage.summary", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		day := time.Now().Format("2006-01-02")
		return kongproto.Summary{
			ContractVersion: kongproto.ContractVersion,
			ReadAt:          time.Now().UTC().Format(time.RFC3339),
			TimeZone:        "UTC",
			SinceDay:        day,
			UntilDay:        day,
			Resolution:      kongproto.ResolutionDay,
			Buckets: []kongproto.UsageBucket{{
				Day:        day,
				Provider:   kongproto.ProviderCodex,
				Model:      "gpt-5.2-codex-extra-long-model-name-truncation-check",
				CostUSD:    2.5,
				CostSource: kongproto.CostSourceModelPriced,
				Totals:     kongproto.TokenTotals{UncachedInputTokens: 1000, OutputTokens: 500},
			}},
		}, nil
	})
	gw.Handle("usage.limits", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return kongproto.LimitsSnapshot{HostID: localServerID, ReadAt: time.Now().UTC().Format(time.RFC3339)}, nil
	})

	// 1. Phone Sessions search results must clear the bottom floating dock.
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	a.chatCtrl().State.SearchQuery = "Search Match"
	tt.Frame()
	if a.chatCtrl().State.SidebarShelves.SidebarSearchScroll.MaxY <= 0 {
		t.Fatalf("expected scrollable search results, got MaxY=%v", a.chatCtrl().State.SidebarShelves.SidebarSearchScroll.MaxY)
	}
	a.chatCtrl().State.SidebarShelves.SidebarSearchScroll.Y = a.chatCtrl().State.SidebarShelves.SidebarSearchScroll.MaxY
	tt.Frame()
	dockTab, dOk := tt.AccessByRole(ui.RoleTab, tx.MobileTabSessions())
	lastSearchRect, lOk := tt.Find("Search Match 13")
	if !dOk || !lOk {
		t.Fatalf("missing dock tab or last search result: dOk=%v lOk=%v", dOk, lOk)
	}
	if lastSearchRect.Y+lastSearchRect.H > dockTab.Bounds.Y {
		t.Fatalf("expected scrolled bottom search result above dock (lastBottom=%.1f <= dockTop=%.1f)",
			lastSearchRect.Y+lastSearchRect.H, dockTab.Bounds.Y)
	}
	// Re-tapping active Sessions tab scrolls search results back to top.
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabSessions())
	if a.chatCtrl().State.SidebarShelves.SidebarSearchScroll.Y != 0 {
		t.Fatalf("expected active Sessions tab tap to scroll search results to top, got Y=%.1f", a.chatCtrl().State.SidebarShelves.SidebarSearchScroll.Y)
	}
	a.chatCtrl().State.SearchQuery = ""
	tt.Frame()

	// 2. OpenUsageModal / Cmd+U on Phone Home switches to PhoneTabUsage instead of stacking modal.
	a.usage.OpenModal()
	tt.Frame()
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabUsage || a.usage.Open {
		t.Fatalf("OpenUsageModal from Phone Home must activate PhoneTabUsage cleanly: tab=%v open=%v", a.wsCtrl().PhoneShell.Tab, a.usage.Open)
	}
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabPulse
	tt.Frame()
	a.shortcuts().Execute("client.usage.open")
	tt.Frame()
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabUsage || a.usage.Open {
		t.Fatalf("client.usage.open shortcut on Phone Home must switch to PhoneTabUsage cleanly: tab=%v open=%v", a.wsCtrl().PhoneShell.Tab, a.usage.Open)
	}

	// Re-tapping active Usage, Pulse, and Nodes tabs scrolls each to top.
	a.usage.Scroll.Y = 180
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabUsage())
	if a.usage.Scroll.Y != 0 {
		t.Fatalf("expected active Usage tab tap to scroll to top, got Y=%.1f", a.usage.Scroll.Y)
	}
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabPulse())
	a.wsCtrl().PhoneShell.PulseScroll.Y = 180
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabPulse())
	if a.wsCtrl().PhoneShell.PulseScroll.Y != 0 {
		t.Fatalf("expected active Pulse tab tap to scroll to top, got Y=%.1f", a.wsCtrl().PhoneShell.PulseScroll.Y)
	}
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabNodes())
	a.wsCtrl().PhoneShell.NodesScroll.Y = 180
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabNodes())
	if a.wsCtrl().PhoneShell.NodesScroll.Y != 0 {
		t.Fatalf("expected active Nodes tab tap to scroll to top, got Y=%.1f", a.wsCtrl().PhoneShell.NodesScroll.Y)
	}

	// 3. Usage sub-dialog / filter sheet blocks navigation and clears on EnterPhoneThreadView;
	// inside a thread, OpenModal opens the modal overlay.
	wsHost := &workspaceHost{a: a}
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabUsage())
	a.usage.HostData.ActiveFilterSheet = usageui.UsageFilterSheetHosts
	if !wsHost.OverlaysBlockingNavigation() {
		t.Fatal("expected open Usage filter sheet to report OverlaysBlockingNavigation")
	}
	a.chatCtrl().BindActivePaneToSession("search-sess-00")
	a.wsCtrl().EnterPhoneThreadView()
	tt.Frame()
	if a.usage.HostData.ActiveFilterSheet != usageui.UsageFilterSheetNone {
		t.Fatalf("expected EnterPhoneThreadView from Usage tab to clear ActiveFilterSheet, got %v", a.usage.HostData.ActiveFilterSheet)
	}
	a.usage.OpenModal()
	tt.Frame()
	if !a.usage.Open {
		t.Fatal("expected OpenModal inside phone thread to open standalone modal overlay")
	}
	a.usage.Close()
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	tt.Frame()

	// 4. Quick Palette on Phone Home includes Feedback, omits desktop/hidden-thread commands,
	// and routes Open Usage to PhoneTabUsage without stacking a modal.
	a.sidebarUI().OpenQuickPalette(true)
	a.chatCtrl().State.PaletteNav.PaletteQuery = ">"
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleOption, tx.SidebarSendFeedback()); !ok {
		t.Fatalf("expected Feedback command in Phone Home palette; texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleOption, tx.PaletteCmdOpenUsage()); !ok {
		t.Fatalf("expected Open Usage command in Phone Home palette; texts=%v", tt.Texts())
	}
	for _, forbidden := range []string{
		tx.PaletteCmdToggleSidebar(),
		tx.PaletteCmdWidenContent(),
		tx.PaletteCmdNarrowContent(),
		tx.PaletteCmdToggleTerminal(),
		tx.WorkspaceToggleChangesTooltip(),
	} {
		if _, ok := tt.AccessByRole(ui.RoleOption, forbidden); ok {
			t.Fatalf("did not expect %q in Phone Home Quick Palette", forbidden)
		}
	}
	a.chatCtrl().State.PaletteNav.PaletteQuery = tx.PaletteCmdOpenUsage()
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleOption, tx.PaletteCmdOpenUsage())
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabUsage || a.usage.Open {
		t.Fatalf("expected Quick Palette Open Usage to switch to PhoneTabUsage cleanly: tab=%v open=%v", a.wsCtrl().PhoneShell.Tab, a.usage.Open)
	}

	// 5. Phone Settings -> System & Creation exposes Feedback (even without PendingCrash),
	// hides Reveal in Finder on non-desktop, and Feedback blocks navigation overlays.
	a.shell().Feedback.Capture.PendingCrash = nil
	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	a.settings.Nav.ShowCategories = false
	a.settings.Window.InWindowOpen = true
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.LogsRevealAction()); ok {
		t.Fatal("expected Reveal in Finder hidden on non-desktop Settings")
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarSendFeedback())
	if !a.shell().Feedback.Open {
		t.Fatal("expected Settings Logs & System Feedback button to open feedback dialog")
	}
	if !wsHost.OverlaysBlockingNavigation() {
		t.Fatal("expected open Feedback dialog to block workspace navigation")
	}
	a.shell().Feedback.Open = false
	a.settings.Window.InWindowOpen = false
	tt.Frame()
}

func TestMobileHomePulseShowsBranchAndWorktree(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()

	gitInfoCalls := 0
	gw.Handle("fs.git_info", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongrpc.FSGitInfoInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		if !in.BranchOnly {
			t.Fatalf("expected BranchOnly=true for Pulse branch fetch, got %+v", in)
		}
		gitInfoCalls++
		return kongrpc.FSGitInfoOutput{
			IsRepo: true,
			Root:   in.Path,
			Branch: "release/2.0",
		}, nil
	})

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabPulse
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{
			{ID: "proj-kong", Name: "Kong", RootPath: "/srv/kong"},
			{ID: "@peer-game/proj-vote", Name: "web-portal", RootPath: "/srv/web-portal"},
		},
		Sessions: []agentproto.Session{
			{
				ID:            "sess-wt-pend",
				ProjectID:     "proj-kong",
				Title:         "Approve worktree migration",
				Status:        "idle",
				WorktreePath:  "/tmp/wt/kong/feat-migrate-a1b2c3d4",
				Branch:        "feat/migrate",
				PendingCount:  1,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
				UpdatedAt:     nowMs,
			},
			{
				ID:            "sess-proj-branch",
				ProjectID:     "proj-kong",
				Title:         "Publish New Version",
				Status:        "running",
				TurnStartedAt: &nowMs,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
				UpdatedAt:     nowMs - 1000,
			},
			{
				ID:            "sess-wt-branch",
				ProjectID:     "proj-kong",
				Title:         "Check Session Status And Output",
				Status:        "running",
				WorktreePath:  "/tmp/wt/kong/feat-status-99887766",
				Branch:        "feat/session-status",
				TurnStartedAt: &nowMs,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineAntigravity},
				UpdatedAt:     nowMs - 2000,
			},
			{
				ID:            "@peer-game/sess-wt-detached",
				ProjectID:     "@peer-game/proj-vote",
				Title:         "重写示例网站的订单接口",
				Status:        "running",
				WorktreePath:  `D:\worktrees\web-portal\wt-vote-service`,
				TurnStartedAt: &nowMs,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
				UpdatedAt:     nowMs - 3000,
			},
		},
	})
	seedPendingCommandRequest(a, "sess-wt-pend", "req-wt-1", "git status", "Check worktree status")
	tt.Frame()

	for _, want := range []string{
		"release/2.0",
		"feat/session-status",
		"wt-vote-service",
		"feat/migrate",
		"wt",
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected %q in Pulse branch/worktree meta; texts=%v", want, tt.Texts())
		}
	}
	// Ensure hashed worktree dir is NOT shown when sess.Branch is available.
	if _, ok := tt.Find("feat-status-99887766"); ok {
		t.Fatalf("did not expect raw hashed worktree dirname when branch is set; texts=%v", tt.Texts())
	}
	// Agent must render as brand logo only (no visible "Claude Code" text label).
	if _, ok := tt.AccessByRole(ui.RoleText, "Claude Code"); ok {
		t.Fatalf("expected agent to render logo only without visible text label; texts=%v", tt.Texts())
	}
	if gitInfoCalls != 1 {
		t.Fatalf("expected exactly 1 cached fs.git_info call for proj-kong, got %d", gitInfoCalls)
	}

	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pulse-branch-wt-light", tt)
	prevScheme := a.prefs.Interface.Scheme
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pulse-branch-wt-dark", tt)
	a.prefs.Interface.Scheme = prevScheme
	tt.Frame()

	// Verify Sessions tab also renders checkout metadata consistently.
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabSessions())
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarWorkingShelf())
	for _, want := range []string{"release/2.0", "feat/session-status", "wt-vote-service", "wt"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected %q in Sessions list; texts=%v", want, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "sessions-branch-wt-light", tt)
}

func TestMobileHomePulseLayoutAlignmentAndLongTitleTruncation(t *testing.T) {
	a, _, tt, _ := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()
	t32s := nowMs - 32*1000
	t1m := nowMs - 65*1000
	t3m := nowMs - 3*60*1000 - 15*1000

	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{
			{
				ID:        "game",
				HostID:    "host:game",
				Label:     "game",
				Endpoints: []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("6c", 32))},
			},
		},
	})
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabPulse
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{
			{ID: "proj-kong", Name: "Kong", RootPath: "/srv/kong"},
		},
		Sessions: []agentproto.Session{
			{
				ID:            "sess-opt",
				ProjectID:     "proj-kong",
				Title:         "Optimize UI Display Layout",
				Status:        "running",
				Branch:        "main",
				TurnStartedAt: &t32s,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineAntigravity},
				UpdatedAt:     nowMs,
			},
			{
				ID:            "sess-long",
				ProjectID:     "proj-kong",
				Title:         "0-IMG_6670.png 第二行水平没对齐 发现了吗",
				Status:        "running",
				Branch:        "main",
				TurnStartedAt: &t1m,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EnginePi},
				UpdatedAt:     nowMs - 1000,
			},
		},
	})
	a.gwMgr().RecordServerAgentIndex("game", agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{
			{ID: "proj-voice", Name: "web-audio", RootPath: "/srv/web-audio"},
		},
		Sessions: []agentproto.Session{
			{
				ID:            "sess-rust",
				ProjectID:     "proj-voice",
				Title:         "重构示例服务并核对其行为",
				Status:        "running",
				Branch:        "develop",
				TurnStartedAt: &t3m,
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
				UpdatedAt:     nowMs - 2000,
			},
		},
	})
	tt.Frame()
	tt.Frame()

	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pulse-alignment-repro-light", tt)

	dur1m, ok := tt.Find("1m")
	if !ok {
		t.Fatalf("missing 1m duration label; texts=%v", tt.Texts())
	}
	img := tt.Image()
	// Verify a clean gap exists immediately left of the "1m" duration label (no title glyph bleed).
	for y := int(dur1m.Y); y < int(dur1m.Y+dur1m.H); y++ {
		for x := int(dur1m.X) - 5; x <= int(dur1m.X)-2; x++ {
			c := img.RGBAAt(x, y)
			if c.R < 220 && c.G < 220 && c.B < 220 {
				t.Fatalf("long title glyph bled into gap before 1m at (%d,%d): rgb=(%d,%d,%d) dur=%+v", x, y, c.R, c.G, c.B, dur1m)
			}
		}
	}

	projVoice, ok := tt.Find("web-audio")
	if !ok {
		t.Fatalf("missing web-audio label; texts=%v", tt.Texts())
	}
	branchDev, ok := tt.Find("develop")
	if !ok {
		t.Fatalf("missing develop branch label; texts=%v", tt.Texts())
	}
	hostGame, ok := tt.Find("game")
	if !ok {
		t.Fatalf("missing game host label; texts=%v", tt.Texts())
	}

	centerY := func(r ui.Rect) float32 { return r.Y + r.H/2 }
	if diff := centerY(projVoice) - centerY(branchDev); diff < -1.5 || diff > 1.5 {
		t.Fatalf("project and branch centers misaligned: proj=%+v branch=%+v diff=%.2f", projVoice, branchDev, diff)
	}
	if diff := centerY(projVoice) - centerY(hostGame); diff < -1.5 || diff > 1.5 {
		t.Fatalf("project and host centers misaligned: proj=%+v host=%+v diff=%.2f", projVoice, hostGame, diff)
	}
	if !(hostGame.X < projVoice.X && projVoice.X < branchDev.X) {
		t.Fatalf("expected row 2 order device -> project -> branch, got host=%+v proj=%+v branch=%+v", hostGame, projVoice, branchDev)
	}
}

func TestMobileSessionsWorkingKeepsReturnedRunningSessionInWorkingDrawer(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()
	t38s := nowMs - 38*1000
	t32m := nowMs - 32*60*1000

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{
			{ID: "proj-kong", Name: "Kong", RootPath: "/tmp/kong"},
		},
		Sessions: []agentproto.Session{
			{ID: "sess-rec-0", ProjectID: "proj-kong", Title: "Cloudflare Invoices", Status: "idle", UpdatedAt: nowMs - 31*60*1000},
			{ID: "sess-rec-1", ProjectID: "proj-kong", Title: "Kong Bots vs Grok", Status: "idle", UpdatedAt: nowMs - 40*60*1000},
			{ID: "sess-run-2", ProjectID: "proj-kong", Title: "Pull Latest Code", Status: "running", TurnStartedAt: &t32m, UpdatedAt: nowMs - 1000},
		},
	})
	tt.Frame()

	// Open row 2 in Recents (records SidebarRecentPosition=1), start it running, then return to list.
	clickAccessCenter(t, tt, ui.RoleButton, "Kong Bots vs Grok")
	if a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("expected tapping session row to navigate into thread view")
	}
	a.chatCtrl().SetAgentSessionStatus("sess-rec-1", "running", "")
	idx := a.chatCtrl().State.Index
	for i := range idx.Sessions {
		if idx.Sessions[i].ID == "sess-rec-1" {
			idx.Sessions[i].TurnStartedAt = &t38s
		}
	}
	a.chatCtrl().ApplyAgentIndex(idx)
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	tt.Frame()

	if tt.HasText("Kong Bots vs Grok") {
		t.Fatalf("returned running session must stay inside collapsed Working drawer, not Recents; texts=%v", tt.Texts())
	}
	if got := (&sidebarHost{a: a}).ActiveSidebarSessionID(); got != "" {
		t.Fatalf("expected phone session list ActiveSidebarSessionID empty, got %q", got)
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarWorkingShelf())
	workHdr, okWork := tt.Find(tx.SidebarWorkingShelf())
	run1Rect, okRun1 := tt.Find("Kong Bots vs Grok")
	run2Rect, okRun2 := tt.Find("Pull Latest Code")
	if !okWork || !okRun1 || !okRun2 || run1Rect.Y <= workHdr.Y || run2Rect.Y <= workHdr.Y {
		t.Fatalf("expected both running sessions under Working header (work=%.1f run1=%.1f run2=%.1f ok=%v,%v,%v)",
			workHdr.Y, run1Rect.Y, run2Rect.Y, okWork, okRun1, okRun2)
	}
}
