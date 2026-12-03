//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
	"kong/locales"
)

func scrubMobileHomeTestEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"KONG_SERVER_SOCK",
		"KONG_SERVER",
		"KONG_STATE_DIR",
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_BASE_URL",
		"CLAUDE_CODE_MODEL_CATALOG",
	} {
		t.Setenv(key, "")
	}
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
	for _, lbl := range []string{tx.MobileTabPulse(), tx.MobileTabSessions(), tx.MobileTabNodes()} {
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
	if brand, ok := tt.Find("Kong"); ok {
		if search, okSearch := tt.AccessByRole(ui.RoleTextField, tx.SidebarSearchPlaceholder()); okSearch {
			if gap := search.Bounds.Y - (brand.Y + brand.H); gap > 16 {
				t.Fatalf("expected no macOS traffic-light spacer below Kong header on mobile fullscreen, got gap=%.1f (brand=%+v search=%+v)", gap, brand, search.Bounds)
			}
		}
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

	// Switch dock tabs and verify state transitions.
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabSessions())
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabSessions {
		t.Fatalf("expected Sessions tab active, got %v", a.wsCtrl().PhoneShell.Tab)
	}
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabNodes())
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabNodes {
		t.Fatalf("expected Nodes tab active, got %v", a.wsCtrl().PhoneShell.Tab)
	}
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabPulse())
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabPulse {
		t.Fatalf("expected Pulse tab active, got %v", a.wsCtrl().PhoneShell.Tab)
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

func TestMobileHomeTabsSessionsStatusFilterPills(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	nowMs := time.Now().UnixMilli()
	settledMs := nowMs - 60_000

	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	a.chatCtrl().State.SidebarShelves.SettledExpanded = false
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{
			{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"},
		},
		Sessions: []agentproto.Session{
			{ID: "s-idle", ProjectID: "proj-1", Title: "Idle Session", Status: "idle", UpdatedAt: nowMs},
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
	for _, lbl := range []string{tx.MobileFilterAll(), tx.MobileFilterRunning(), tx.MobileFilterApproval(), tx.MobileFilterSettled()} {
		if _, ok := tt.AccessByRole(ui.RoleTab, lbl); !ok {
			t.Fatalf("missing session status filter pill %q; texts=%v", lbl, tt.Texts())
		}
	}
	if settledBtn, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarSettledShelf()); ok {
		if dockTab, dOk := tt.AccessByRole(ui.RoleTab, tx.MobileTabSessions()); dOk && settledBtn.Bounds.Y+settledBtn.Bounds.H > dockTab.Bounds.Y {
			t.Fatalf("expected bottom drawer above dock, got settled=%+v dock=%+v", settledBtn.Bounds, dockTab.Bounds)
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-sessions-all", tt)

	// Running filter shows only Running Session.
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterRunning())
	if a.chatCtrl().State.SidebarSearch.PhoneStatusFilter != kit.PhoneFilterRunning {
		t.Fatalf("expected PhoneFilterRunning, got %v", a.chatCtrl().State.SidebarSearch.PhoneStatusFilter)
	}
	if _, ok := tt.Find("Running Session"); !ok {
		t.Fatalf("expected Running Session under running filter; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{"Idle Session", "Approval Session", "Settled Session"} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("did not expect %q under running filter", hidden)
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
	for _, hidden := range []string{"Idle Session", "Running Session", "Settled Session"} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("did not expect %q under approval filter", hidden)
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
	for _, hidden := range []string{"Idle Session", "Running Session", "Approval Session"} {
		if _, ok := tt.Find(hidden); ok {
			t.Fatalf("did not expect %q under settled filter", hidden)
		}
	}

	// Back to All restores active rows and collapsible drawers without altering SettledExpanded.
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileFilterAll())
	if a.chatCtrl().State.SidebarSearch.PhoneStatusFilter != kit.PhoneFilterAll || a.chatCtrl().State.SidebarShelves.SettledExpanded {
		t.Fatalf("unexpected state returning to All filter: filter=%v settledExpanded=%v",
			a.chatCtrl().State.SidebarSearch.PhoneStatusFilter, a.chatCtrl().State.SidebarShelves.SettledExpanded)
	}
	for _, shown := range []string{"Idle Session", "Approval Session", tx.SidebarWorkingShelf()} {
		if _, ok := tt.Find(shown); !ok {
			t.Fatalf("expected %q restored under All filter; texts=%v", shown, tt.Texts())
		}
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarWorkingShelf())
	if _, ok := tt.Find("Running Session"); !ok {
		t.Fatalf("expected Running Session when opening restored Working drawer; texts=%v", tt.Texts())
	}
}

type nodesRecordingWorkspaceHost struct {
	*workspaceHost
	residents       []kit.MobileResidentRDInfo
	openedHostID    string
	openedViewMode  string
	toggledPiPKey   string
	disconnectedKey string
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
	isDesktop := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &isDesktop
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNodesPairScan())
	if !a.settings.Window.InWindowOpen {
		t.Fatal("expected Pair Scan action to open settings on desktop-emulated phone width")
	}
	a.settings.Window.InWindowOpen = false
	isDesktop = false
	a.wsCtrl().NavB.PlatformDesktopOverride = &isDesktop

	// Populate a paired remote host, online state, running remote session, and resident RD entry.
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{
			{
				ID:        "mac-studio",
				HostID:    "host:mac-studio",
				Label:     "Mac Studio",
				Endpoints: []string{"https://mac-studio.tail.ts.net:9480"},
				Card: &kongproto.NodeCard{
					Platform: "macOS",
					Hardware: &kongproto.DeviceHardware{
						Chip:        "Apple M4 Max",
						MemoryBytes: 64 << 30,
					},
				},
			},
		},
	})
	a.gw.Mu.Lock()
	if st := a.gw.Nodes["mac-studio"]; st != nil {
		st.Connected = true
		st.TransportKind = "p2p"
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
		kit.TransportBadgeText(tx, "p2p"),
		tx.MobileNodesRunningCountFmt(1),
		tx.MobileNodesInPiP(),
	} {
		if _, ok := tt.Find(expected); !ok {
			t.Fatalf("missing Nodes text %q; texts=%v", expected, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt1-phone-nodes", tt)

	// Host card control mode callbacks ("app" vs "desktop").
	specR, ok := tt.Find("macOS · Apple M4 Max · 64 GB")
	if !ok {
		t.Fatalf("missing Mac Studio spec bounds; texts=%v", tt.Texts())
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNodesSnugControl())
	if recHost.openedHostID != localServerID || recHost.openedViewMode != "app" {
		t.Fatalf("expected ingress gateway app-mode remote desktop callback, got host=%q mode=%q", recHost.openedHostID, recHost.openedViewMode)
	}
	clickAccessBelow(t, tt, ui.RoleButton, tx.MobileNodesSnugControl(), specR.Y)
	if recHost.openedHostID != "mac-studio" || recHost.openedViewMode != "app" {
		t.Fatalf("expected app-mode remote desktop callback, got host=%q mode=%q", recHost.openedHostID, recHost.openedViewMode)
	}
	clickAccessBelow(t, tt, ui.RoleButton, tx.MobileNodesDesktopControl(), specR.Y)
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
}

type capturedCreateRPC struct {
	NodeID            string `json:"-"`
	ProjectID         string `json:"project_id"`
	Engine            string `json:"engine"`
	WorkspaceStrategy *struct {
		Type    string `json:"type"`
		BaseRef string `json:"base_ref"`
	} `json:"workspace_strategy"`
	InitialTurn *struct {
		Prompt string `json:"prompt"`
	} `json:"initial_turn"`
}

func TestMobileHomeTabsNewTaskSheetSubmit(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{
			{
				ID:        "mac-studio",
				HostID:    "host:mac-studio",
				Label:     "Mac Studio",
				Endpoints: []string{"https://mac-studio.tail.ts.net:9480"},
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

	var created capturedCreateRPC
	var createCalls int
	gw.Handle("agent.session.create", func(_ context.Context, nodeID string, params json.RawMessage) (any, error) {
		createCalls++
		if err := json.Unmarshal(params, &created); err != nil {
			return nil, err
		}
		created.NodeID = nodeID
		return map[string]any{
			"session": agentproto.Session{
				ID:            "sess-created",
				ProjectID:     "proj-remote",
				Title:         "Ship mobile tabs",
				Status:        "running",
				UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
				UpdatedAt:     time.Now().UnixMilli(),
			},
			"attached":     true,
			"last_seq":     1,
			"turn_started": true,
			"turn_id":      "turn-1",
		}, nil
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

	// Select remote project, enable worktree, set branch, pick Claude engine, enter prompt, submit.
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

	claudeLbl := a.settingsCtrl().EngineDisplayLabel(tx, agentproto.EngineClaude)
	clickAccessCenter(t, tt, ui.RoleButton, claudeLbl)
	if a.wsCtrl().PhoneShell.NewTask.Engine != agentproto.EngineClaude {
		t.Fatalf("expected EngineClaude selected, got %q", a.wsCtrl().PhoneShell.NewTask.Engine)
	}

	clickAccessCenter(t, tt, ui.RoleTextField, tx.MobileNewTaskPromptPlaceholder())
	tt.Type("Ship mobile tabs")
	tt.Frame()

	clickAccessCenter(t, tt, ui.RoleButton, tx.MobileNewTaskStart())
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalNone {
		t.Fatalf("expected sheet modal closed after submit, got %v", a.wsCtrl().PhoneShell.ActiveModal)
	}
	if a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("expected New Task submission to navigate into thread view")
	}
	if createCalls != 1 {
		t.Fatalf("expected 1 agent.session.create RPC call, got %d", createCalls)
	}
	if created.NodeID != "mac-studio" || created.ProjectID != "proj-remote" || created.Engine != agentproto.EngineClaude {
		t.Fatalf("unexpected create target metadata: %+v", created)
	}
	if created.WorkspaceStrategy == nil || created.WorkspaceStrategy.Type != agentproto.WorkspaceStrategyWorktree || created.WorkspaceStrategy.BaseRef != "feat/wt1-test" {
		t.Fatalf("unexpected worktree strategy sent: %+v", created.WorkspaceStrategy)
	}
	if created.InitialTurn == nil || created.InitialTurn.Prompt != "Ship mobile tabs" {
		t.Fatalf("unexpected initial prompt sent: %+v", created.InitialTurn)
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
