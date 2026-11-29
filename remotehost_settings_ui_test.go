//go:build !ios && !android

package main

import (
	"kong/internal/ui/workspace"
	"kong/internal/client/prefs"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	threaddetails "kong/internal/ui/threaddetails"
)

func newRemoteHostUITestApp(t *testing.T) *app {
	t.Helper()
	a := newApp()
	a.prefs.Interface.Language = "en"
	return a
}

func countExactText(texts []string, want string) int {
	n := 0
	for _, s := range texts {
		if s == want {
			n++
		}
	}
	return n
}

func TestRemoteHostDeviceControlsShowSwitchesForAnyPairedDevice(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	device := kongproto.PairedClientSummary{ID: "pc_1", Label: "Paired iPad"}
	tt := ui.NewTester(func(c *ui.Context) {
		a.subsystems.devices.RenderRemoteHostDeviceControls(c, kit.Colors(false), device)
	}, 420, 200)
	tt.Frame()
	if !tt.HasText("View") || !tt.HasText("Control") {
		t.Fatalf("every paired device must expose View and Control switches directly; texts: %v", tt.Texts())
	}
}

func TestRemoteHostDeviceControlsDesktopSwitches(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	device := kongproto.PairedClientSummary{
		ID:                 "pc_2",
		Label:              "iPad",
		HostScreenView:     true,
		HostDesktopControl: false,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		a.subsystems.devices.RenderRemoteHostDeviceControls(c, kit.Colors(false), device)
	}, 420, 200)
	tt.Frame()
	if !tt.HasText("View") || !tt.HasText("Control") {
		t.Fatalf("a paired device must show both switches; texts: %v", tt.Texts())
	}
}

func TestRemoteHostPermissionBusyDoesNotLockOtherSettingsActions(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.server.Connected = true
	a.setTestGateway(newFakeGateway("host:local"))
	a.subsystems.devices.RemoteHost.Loaded = true
	a.subsystems.devices.RemoteHost.Status.ActiveSessions = 1
	a.subsystems.devices.RemoteHost.BusyPerm = "screen_recording:guide"
	p := kit.Colors(false)
	tt := ui.NewTester(func(c *ui.Context) {
		a.subsystems.devices.RenderRemoteHostSettingsSection(c, p, ui.RGB(255, 255, 255))
	}, 720, 420)
	tt.Frame()
	authBtn, ok := tt.AccessByRole(ui.RoleButton, "Authorize")
	if !ok || !authBtn.Disabled {
		t.Fatalf("expected Authorize button disabled while BusyPerm is active (found=%v disabled=%v)", ok, authBtn.Disabled)
	}
	stopBtn, ok := tt.AccessByRole(ui.RoleButton, "Stop sharing")
	if !ok || stopBtn.Disabled {
		t.Fatalf("expected Stop sharing button to remain enabled while BusyPerm is active (found=%v disabled=%v)", ok, stopBtn.Disabled)
	}
}

func TestRemoteHostPermissionRowsExposeOneActionEach(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.server.Connected = true
	a.subsystems.devices.RemoteHost.Loaded = true
	a.subsystems.devices.RemoteHost.Status.ScreenRecording = kongproto.RemoteHostPermissionDenied
	a.subsystems.devices.RemoteHost.Status.Accessibility = kongproto.RemoteHostPermissionDenied
	p := kit.Colors(false)
	render := func() *ui.Tester {
		return ui.NewTester(func(c *ui.Context) {
			a.subsystems.devices.RenderRemoteHostSettingsSection(c, p, ui.RGB(255, 255, 255))
		}, 720, 420)
	}

	tt := render()
	tt.Frame()
	texts := tt.Texts()
	if got := countExactText(texts, "Authorize"); got != 4 {
		t.Fatalf("denied rows show %d Authorize labels, want one button per permission; texts=%v", got, texts)
	}
	if got := countExactText(texts, "Open Settings"); got != 0 {
		t.Fatalf("denied rows show %d Open Settings labels, want none; texts=%v", got, texts)
	}

	a.subsystems.devices.RemoteHost.Status.ScreenRecording = kongproto.RemoteHostPermissionGranted
	tt = render()
	tt.Frame()
	texts = tt.Texts()
	if got := countExactText(texts, "Authorize"); got != 2 {
		t.Fatalf("one denied row shows %d Authorize labels, want one button; texts=%v", got, texts)
	}
	if got := countExactText(texts, "Open Settings"); got != 2 {
		t.Fatalf("one granted row shows %d Open Settings labels, want one button; texts=%v", got, texts)
	}
}

func TestRemoteHostAutoUnlockAndKeepAwakeSettingsRows(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.server.Connected = true
	a.setTestGateway(newFakeGateway("host:local"))
	a.subsystems.devices.RemoteHost.Loaded = true
	a.subsystems.devices.RemoteHost.Status.KeepAwake = true
	p := kit.Colors(false)
	render := func() *ui.Tester {
		tt := ui.NewTester(func(c *ui.Context) {
			a.subsystems.devices.RenderRemoteHostSettingsSection(c, p, ui.RGB(255, 255, 255))
		}, 760, 720)
		tt.Frame()
		return tt
	}

	tt := render()
	texts := tt.Texts()
	for _, want := range []string{"Keep Mac awake", "Auto-unlock when locked", "Enable"} {
		if countExactText(texts, want) == 0 {
			t.Fatalf("missing expected settings label %q; texts=%v", want, texts)
		}
	}
	for _, unwanted := range []string{"Install", "LoginWindow service", "macOS Screen Sharing", "Save", "Disable"} {
		if countExactText(texts, unwanted) != 0 {
			t.Fatalf("unexpected label %q in off state; texts=%v", unwanted, texts)
		}
	}

	if _, ok := tt.AccessByRole(ui.RoleButton, "Enable"); !ok {
		t.Fatalf("Enable button not found")
	}
	tt.Click("Enable")
	tt.Frame()
	if !a.subsystems.devices.RemoteHost.UnlockEditing {
		t.Fatal("clicking Enable must open the password prompt dialog")
	}
	texts = tt.Texts()
	for _, want := range []string{"Enable auto-unlock", "Mac login password", "Cancel"} {
		if countExactText(texts, want) == 0 {
			t.Fatalf("missing password modal label %q; texts=%v", want, texts)
		}
	}

	a.subsystems.devices.RemoteHost.UnlockEditing = false
	a.subsystems.devices.RemoteHost.Status.AutoUnlockEnabled = true
	a.subsystems.devices.RemoteHost.Status.AutoUnlockPasswordSet = true
	a.subsystems.devices.RemoteHost.Status.ScreenSharingEnabled = true
	tt = render()
	texts = tt.Texts()
	for _, want := range []string{
		"Enabled · password saved in this Mac's Keychain",
		"Password",
		"Disable",
	} {
		if countExactText(texts, want) == 0 {
			t.Fatalf("missing enabled-state label %q; texts=%v", want, texts)
		}
	}
}

func TestApplyHostsListOutputPreservesSecrets(t *testing.T) {
	desktopApp := newApp()
	desktopApp.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{{
			ID:        "h-desk",
			HostID:    "host-desk-peer",
			Label:     "Desk Peer",
			Endpoints: []string{"https://10.0.0.8:48800"},
			Token:     "tok-desktop-secret",
			RelayURL:  "https://relay.example.com/r/desk",
		}},
		Hash: "h1",
	})
	desktopApp.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{{
			ID:        "h-desk",
			HostID:    "host-desk-peer",
			Label:     "Desk Peer",
			Endpoints: []string{"https://10.0.0.8:48800"},
			Token:     "", // redacted by broadcastHostsChanged
			RelayURL:  "",
		}},
		Hash: "h2",
	})
	snaps := desktopApp.gwMgr().RemoteHostsSnapshot()
	if len(snaps) != 1 || snaps[0].Token != "tok-desktop-secret" || snaps[0].RelayURL != "https://relay.example.com/r/desk" {
		t.Fatalf("expected applyHostsListOutput to preserve cached secrets across redacted hosts_changed, got %+v", snaps)
	}
}

func TestRemoteDesktopPreferencesNormalize(t *testing.T) {
	for _, tc := range []struct{ in, want int }{{60, 60}, {120, 120}, {144, 144}, {90, 0}, {-1, 0}} {
		p := prefs.RemoteDesktopPreferences{MaxFPS: tc.in}
		p.Normalize()
		if p.MaxFPS != tc.want {
			t.Fatalf("normalize(%d) = %d, want %d", tc.in, p.MaxFPS, tc.want)
		}
	}
}

func TestRemoteDesktopSessionQuickEntryAndHostPicker(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.gw.Hosts = []kongproto.HostRecord{
		{ID: "host:studio", HostID: "hostid:studio", Label: "Studio Mac", Endpoints: []string{"p2p://studio"}},
		{ID: "host:mini", HostID: "hostid:mini", Label: "Mac mini", Endpoints: []string{"p2p://mini"}},
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	remoteBlk := wl.CreateBlock(blockKindAgentChat)
	remoteBlk.ServerID = "host:studio"

	rd := a.remoteDesktop()
	rec, ok := rd.SessionHost(remoteBlk.ID)
	if !ok || rec.ID != "host:studio" {
		t.Fatalf("SessionHost = (%+v, %v), want host:studio", rec, ok)
	}
	if !rd.CanQuickOpen(remoteBlk.ID) {
		t.Fatalf("expected CanQuickOpen true for remote session")
	}

	// Desktop session header keeps top chrome minimal (Remote desktop is managed in the Right Panel).
	ttDesktop := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		tx := a.tx(c)
		a.threadDetails().RenderHeaderActions(c, a.fillTDHeaderActionsArgs(wl, win, remoteBlk, threaddetails.HeaderActionsArgs{
			Theme: c.Theme(), Palette: p, Tx: tx, HeaderActionTone: p.Muted, ActionGap: 6, LeafW: 420,
		}))
	}, 420, 44)
	ttDesktop.Frame()
	if _, found := ttDesktop.AccessByRole(ui.RoleButton, "Open Studio Mac desktop"); found {
		t.Fatalf("did not expect remote desktop button in desktop session header")
	}

	// Right Panel "Open a surface" launcher exposes Remote desktop and opens the bound host.
	win.Layers[0].Layout = &SplitNode{BlockID: remoteBlk.ID}
	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(remoteBlk.ID)
	rpBlk := wl.Blocks[rpID]
	ttRightPanel := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		a.wsCtrl().RenderRightPanelBlock(c, rpBlk, workspace.RightPanelBlockOpts{Theme: c.Theme(), Pal: p, Met: kit.Metrics(false), ContentPaneW: 420})
	}, 420, 640)
	ttRightPanel.Frame()
	rdBtn, found := ttRightPanel.AccessByRole(ui.RoleButton, a.msg().RpSurfaceRemoteDesktop())
	if !found {
		t.Fatalf("right panel launcher missing Remote desktop surface button; texts=%v", ttRightPanel.Texts())
	}
	ttRightPanel.ClickAt(rdBtn.Bounds.X+rdBtn.Bounds.W/2, rdBtn.Bounds.Y+rdBtn.Bounds.H/2)
	ttRightPanel.Frame()
	if !rd.IsOpen() || rd.RecordID() != "host:studio" {
		t.Fatalf("expected clicking Remote desktop in right panel to open host:studio, got open=%v recordID=%q",
			rd.IsOpen(), rd.RecordID())
	}
	rd.Close(false)

	// Local session with multiple remote hosts opens the host picker dialog.
	localBlk := wl.CreateBlock(blockKindAgentChat)
	localBlk.ServerID = localServerID
	win.Layers[0].Layout = &SplitNode{BlockID: localBlk.ID}
	win.FocusedBlockID = localBlk.ID
	rd.OpenForBlock(localBlk.ID)
	if !rd.IsPickerOpen() {
		t.Fatalf("expected host picker to open for local session with multiple remote hosts")
	}
	ttPicker := ui.NewTester(func(c *ui.Context) {
		rd.RenderGlobalOverlays(c, kit.Colors(false), false, false)
	}, 420, 640)
	ttPicker.Frame()
	for _, want := range []string{"Choose a Mac to control", "Studio Mac", "Mac mini", "Manage devices"} {
		if !ttPicker.HasText(want) {
			t.Fatalf("host picker missing %q; texts=%v", want, ttPicker.Texts())
		}
	}
}

func TestRemoteDesktopEmbeddedInRightPanelSplit(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.setLanguage("zh-Hans")
	a.gw.Hosts = []kongproto.HostRecord{
		{ID: "host:studio", HostID: "hostid:studio", Label: "Studio Mac", Endpoints: []string{"p2p://studio"}},
		{ID: "host:mini", HostID: "hostid:mini", Label: "Mac mini", Endpoints: []string{"p2p://mini"}},
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	remoteBlk := wl.CreateBlock(blockKindAgentChat)
	remoteBlk.ServerID = "host:studio"
	win.Layers[0].Layout = &SplitNode{BlockID: remoteBlk.ID}
	win.FocusedBlockID = remoteBlk.ID

	rd := a.remoteDesktop()
	rd.OpenForBlock(remoteBlk.ID)
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, remoteBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel split block to open for embedded Remote Desktop")
	}
	rp := a.wsCtrl().RightPanels[rpBlk.ID]
	if !rd.IsOpen() || rd.RecordID() != "host:studio" {
		t.Fatalf("expected embedded remote desktop open for host:studio, got open=%v recordID=%q", rd.IsOpen(), rd.RecordID())
	}
	if rp == nil || len(rp.Surfaces) != 1 || rp.Surfaces[0].Kind != rpKindRemoteDesktop || !rd.IsEmbeddedAt(rpBlk.ID, rp.ActiveSurfaceID) {
		t.Fatalf("expected active rpKindRemoteDesktop tab in Right Panel, got %+v", rp)
	}
	surfID := rp.ActiveSurfaceID

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		a.wsCtrl().RenderRightPanelBlock(c, rpBlk, workspace.RightPanelBlockOpts{Theme: c.Theme(), Pal: p, Met: kit.Metrics(false), ContentPaneW: 520})
		rd.RenderGlobalOverlays(c, p, false, false)
	}, 520, 680)
	tt.Frame()
	if !tt.HasText("Studio Mac") {
		t.Fatalf("expected embedded Remote Desktop tab/header to show host label Studio Mac; texts=%v", tt.Texts())
	}
	if _, found := tt.AccessByRole(ui.RoleButton, a.msg().RemoteDesktopPopOutWindow()); !found {
		t.Fatalf("expected pop-out to separate window button in embedded Remote Desktop toolbar; texts=%v", tt.Texts())
	}

	// Focus coordination: when chat pane is focused, embedded RD is unfocused; focusing Right Panel re-enables it.
	win.FocusedBlockID = remoteBlk.ID
	if rd.IsEmbeddedFocused() {
		t.Fatal("expected IsEmbeddedFocused=false while left chat pane is focused")
	}
	win.FocusedBlockID = rpBlk.ID
	if !rd.IsEmbeddedFocused() {
		t.Fatal("expected IsEmbeddedFocused=true while Right Panel with active RD tab is focused")
	}

	// Pop-out transfers the live session out of the Right Panel tab without closing it,
	// and standalone window view exposes "Move to right panel" to dock back cleanly.
	rd.PopOutToWindow()
	if !rd.IsOpen() || rd.IsEmbeddedAt(rpBlk.ID, surfID) {
		t.Fatalf("expected pop-out to keep session open and clear embedded bindings, got open=%v embedded=%v",
			rd.IsOpen(), rd.IsEmbeddedAt(rpBlk.ID, surfID))
	}
	if len(rp.Surfaces) != 0 {
		t.Fatalf("expected pop-out to remove embedded tab from Right Panel, got %d surfaces", len(rp.Surfaces))
	}
	if a.wsCtrl().FindOwnedRightPanelBlock(win, remoteBlk) != nil {
		t.Fatal("expected popping out the only Right Panel tab to auto-close the Right Panel")
	}
	ttWin := ui.NewTester(func(c *ui.Context) {
		rd.WindowView(c)
	}, 1024, 680)
	ttWin.Frame()
	if _, found := ttWin.AccessByRole(ui.RoleButton, a.msg().RemoteDesktopDockInSidebar()); !found {
		t.Fatalf("expected Move to right panel button in standalone Remote Desktop window; texts=%v", ttWin.Texts())
	}
	ttWin.Click(a.msg().RemoteDesktopDockInSidebar())
	dockedRP := a.wsCtrl().FindOwnedRightPanelBlock(win, remoteBlk)
	if dockedRP == nil {
		t.Fatal("expected clicking Move to right panel to reopen Right Panel")
	}
	dockedPane := a.wsCtrl().RightPanels[dockedRP.ID]
	if !rd.IsOpen() || dockedPane == nil || len(dockedPane.Surfaces) != 1 || !rd.IsEmbeddedAt(dockedRP.ID, dockedPane.ActiveSurfaceID) {
		t.Fatalf("expected dock to re-embed live session in Right Panel, got open=%v pane=%+v", rd.IsOpen(), dockedPane)
	}
	rd.Close(false)
	if a.wsCtrl().FindOwnedRightPanelBlock(win, remoteBlk) != nil {
		t.Fatal("expected closing embedded Remote Desktop as the only tab to auto-close the Right Panel")
	}

	// Picking a host from the Host Picker dialog embeds it in the Right Panel split on desktop.
	localBlk := wl.CreateBlock(blockKindAgentChat)
	localBlk.ServerID = localServerID
	win.Layers[0].Layout = &SplitNode{BlockID: localBlk.ID}
	win.FocusedBlockID = localBlk.ID
	rd.OpenForBlock(localBlk.ID)
	if !rd.IsPickerOpen() {
		t.Fatal("expected host picker dialog to open for local session with multiple hosts")
	}
	ttPicker := ui.NewTester(func(c *ui.Context) {
		rd.RenderGlobalOverlays(c, kit.Colors(false), false, false)
	}, 460, 620)
	ttPicker.Frame()
	miniBtn, ok := ttPicker.AccessByRole(ui.RoleButton, "Mac mini")
	if !ok {
		t.Fatalf("host picker missing Mac mini button; texts=%v", ttPicker.Texts())
	}
	ttPicker.ClickAt(miniBtn.Bounds.X+miniBtn.Bounds.W/2, miniBtn.Bounds.Y+miniBtn.Bounds.H/2)
	ttPicker.Frame()
	pickedRP := a.wsCtrl().FindOwnedRightPanelBlock(win, localBlk)
	if !rd.IsOpen() || rd.RecordID() != "host:mini" || pickedRP == nil {
		t.Fatalf("expected host picker choice to open Mac mini embedded in Right Panel, got open=%v recordID=%q rp=%v",
			rd.IsOpen(), rd.RecordID(), pickedRP)
	}

	// Closing the Right Panel Remote Desktop tab disconnects Remote Desktop cleanly and closes the Right Panel.
	rp2 := a.wsCtrl().RightPanels[pickedRP.ID]
	a.wsCtrl().CloseRightPanelSurface(pickedRP.ID, rp2, rp2.ActiveSurfaceID)
	if rd.IsOpen() {
		t.Fatal("expected closing Right Panel Remote Desktop tab to close Remote Desktop session")
	}
	if a.wsCtrl().FindOwnedRightPanelBlock(win, localBlk) != nil {
		t.Fatal("expected closing the last Remote Desktop tab to auto-close the Right Panel")
	}
}
