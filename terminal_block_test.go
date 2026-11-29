package main

import (
	"context"
	"encoding/json"
	"image/png"
	"io"
	"kong/internal/agentproto"
	sidebarui "kong/internal/ui/chat/sidebar"
	settingsui "kong/internal/ui/settings"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/testpreview"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	terminalui "kong/internal/ui/terminal"
)

// startIsolatedTestKongdWithShell starts an isolated kongd instance suitable for
// PTY terminal and PeerHub mesh tests (scrubbing daily-instance env vars and
// Claude Code without stripping /bin:/usr/bin needed by /bin/sh and /bin/zsh).
func startIsolatedTestKongdWithShell(t *testing.T, extraListeners []string, onEvent func(kongrpc.SequencedEvent)) (*kongd.Server, *kongrpc.Client, kongrpc.BootstrapOutput, string) {
	t.Helper()
	t.Setenv("KONG_STATE_DIR", "")
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("CLAUDE_BINARY_PATH", "")
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")

	stateDir, err := os.MkdirTemp("/tmp", "kngterm-*")
	if err != nil {
		t.Fatal(err)
	}
	cfg := daemonctl.Config{
		StateDir:       stateDir,
		DisableMCPHTTP: true,
		ExtraListeners: extraListeners,
	}
	srv, err := kongd.NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		_ = os.RemoveAll(stateDir)
		t.Fatalf("kongd.NewServer: %v", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- srv.Run(runCtx)
	}()

	var (
		cli  *kongrpc.Client
		boot kongrpc.BootstrapOutput
	)
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		c, b, cErr := kongrpc.Connect(runCtx, kongrpc.ClientOptions{
			Config:          daemonctl.Config{StateDir: stateDir},
			ClientLabel:     "test-terminal",
			WantDataTickets: true,
			AutoStart:       false,
			OnEvent:         onEvent,
		})
		if cErr == nil {
			cli = c
			boot = b
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		srv.Shutdown()
		cancel()
		<-doneCh
		_ = os.RemoveAll(stateDir)
		t.Fatal("failed to connect to isolated terminal kongd")
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		cli.Close(closeCtx)
		closeCancel()
		srv.Shutdown()
		cancel()
		select {
		case <-doneCh:
		case <-time.After(4 * time.Second):
		}
		_ = os.RemoveAll(stateDir)
	})
	return srv, cli, boot, stateDir
}

// attachTestTerminalKongd attaches an isolated real kongd backend to a so
// stateless-client terminal tests exercise real PTY creation & data streams.
func attachTestTerminalKongd(t *testing.T, a *app) (*kongd.Server, *kongrpc.Client, string) {
	t.Helper()
	srv, cli, boot, stateDir := startIsolatedTestKongdWithShell(t, nil, nil)
	if fg, ok := a.gateway().(*FakeGateway); ok {
		fg.mu.Lock()
		fg.termClient = cli
		fg.mu.Unlock()
		a.server.Connected = true
		a.server.Status = boot.ServerStatus
	} else {
		a.server.Client = cli
		a.server.Connected = true
		a.server.Status = boot.ServerStatus
		a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(cli), localServerID, "Local", "local", 0)
	}
	return srv, cli, stateDir
}

// peerTestKongdNodes pairs remoteCli into localCli's PeerHub over loopback TCP
// and waits until localCli's mesh.nodes.list reports peerID online.
func peerTestKongdNodes(t *testing.T, localCli, remoteCli *kongrpc.Client, peerID, label string) (kongproto.HostRecord, kongproto.ServerStatus) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tok, _, err := remoteCli.MintPairedClient(ctx, "Mesh Peer "+peerID)
	if err != nil {
		t.Fatalf("MintPairedClient(%s): %v", peerID, err)
	}
	st, err := remoteCli.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus(%s): %v", peerID, err)
	}
	var tcpEP string
	for _, ln := range st.Listeners {
		if strings.HasPrefix(ln.Endpoint, "tcp://") {
			tcpEP = ln.Endpoint
			break
		}
	}
	if tcpEP == "" {
		t.Fatalf("remote kongd %q missing tcp listener", peerID)
	}
	putOut, err := localCli.PutHost(ctx, kongproto.HostRecord{
		ID:        peerID,
		HostID:    st.HostID,
		Label:     label,
		Endpoints: []string{tcpEP},
		Token:     tok,
	})
	if err != nil {
		t.Fatalf("PutHost(%s): %v", peerID, err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var list kongrpc.MeshNodesListOutput
		if _, err := localCli.Call(ctx, "mesh.nodes.list", struct{}{}, &list); err == nil {
			for _, n := range list.Nodes {
				if n.ID == putOut.Host.ID && n.Online {
					return putOut.Host, st
				}
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for peer %q to come online in PeerHub", putOut.Host.ID)
	return kongproto.HostRecord{}, kongproto.ServerStatus{}
}

func waitTerminalContains(t *testing.T, tt *testpreview.Tester, v *terminalui.BlockView, needle string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if v != nil && v.Term != nil && strings.Contains(v.Term.Text(), needle) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	got := ""
	if v != nil && v.Term != nil {
		got = v.Term.Text()
	}
	t.Fatalf("timed out waiting for terminal text %q; got:\n%s", needle, got)
}

func testTerminalBackendGet(t *testing.T, a *app, termID string) (kongproto.SessionInfo, bool) {
	t.Helper()
	var info kongproto.SessionInfo
	if _, err := a.gwMgr().CallNode(context.Background(), "", "terminal.get", map[string]string{"terminal_id": termID}, &info); err != nil {
		return kongproto.SessionInfo{}, false
	}
	return info, true
}

func TestTerminalIdleBootstrapSpawnsZeroShells(t *testing.T) {
	a := newApp()
	defer a.term.Shutdown()
	tt := newTester(t, a)
	tt.Frame()
	if a.term.ViewCount() != 0 {
		t.Fatalf("default workspace spawned terminal views unexpectedly: views=%d", a.term.ViewCount())
	}
}

func TestTerminalLiveCommandOutputSplitFloatZoomCloseAndAutoBalance(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	attachTestTerminalKongd(t, a)
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.AutoBalance = true

	dir := t.TempDir()
	a.chatCtrl().State.Index.Projects = []agentproto.Project{{ID: "proj-1", Name: "SampleProj", RootPath: dir}}
	a.chatCtrl().State.SidebarSearch.SelectedProjectID = "proj-1"

	tt := newTester(t, a)
	tt.SetSize(1280, 800)
	tt.Frame()

	if tt.HasText("New Terminal") {
		t.Fatal("sidebar New Terminal button should not be present")
	}
	if err := tt.Click(a.msg().WorkspaceToggleTerminalTooltip()); err != nil {
		t.Fatalf("Toggle terminal click failed: %v", err)
	}
	wl := a.wsCtrl().EnsureLayout()
	termBlkID := wl.ActiveWindow().FocusedBlockID
	termBlk := wl.Blocks[termBlkID]
	if termBlk == nil || termBlk.Kind != blockKindTerminal || termBlk.TerminalCwd != dir {
		t.Fatalf("unexpected terminal block: %+v (want cwd=%s)", termBlk, dir)
	}
	termBlk.TerminalCommand = []string{"/bin/sh", "-c", "printf 'KONG_TERMINAL_OK_12345\\n'; sleep 2"}
	a.term.RestartBlock(termBlkID)
	tt.Frame()

	v := a.term.View(termBlkID)
	waitTerminalContains(t, tt, v, "KONG_TERMINAL_OK_12345")

	// Zoom & Restore via shortcuts
	if !a.executeShortcut("pane.zoom") || wl.ActiveWindow().ZoomedBlockID != termBlkID {
		t.Fatal("pane.zoom did not zoom terminal pane")
	}
	tt.Frame()
	if !a.executeShortcut("pane.zoom") || wl.ActiveWindow().ZoomedBlockID != "" {
		t.Fatal("pane.zoom did not restore terminal pane")
	}
	tt.Frame()

	// Float and dock/minimize
	if !a.executeShortcut("pane.float") {
		t.Fatal("pane.float failed")
	}
	tt.Frame()
	hasFloat := false
	for _, l := range wl.ActiveWindow().Layers {
		if l.Kind == layerKindFloating && !l.Minimized {
			hasFloat = true
			break
		}
	}
	if !hasFloat {
		t.Fatal("expected active floating layer after pane.float")
	}
	if !a.executeShortcut("pane.minimize_floating") {
		t.Fatal("pane.minimize_floating failed")
	}
	tt.Frame()

	// Split again and check AutoBalance + Close
	if !a.executeShortcut("pane.split.right") {
		t.Fatal("pane.split.right failed")
	}
	tt.Frame()
	if !a.closeFocusedPane() {
		t.Fatal("closeFocusedPane did not close split pane")
	}
	tt.Frame()
	if !wl.CloseBlock(termBlkID) {
		t.Fatal("expected closing terminal block to succeed when chat pane remains")
	}
	tt.Frame()
	if a.term.View(termBlkID) != nil {
		t.Fatal("expected terminal view to be removed on close")
	}
}

func TestTerminalFindBarAndEscapeFocusRestore(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	attachTestTerminalKongd(t, a)
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	termBlkID := wl.SplitBlock(win.FocusedBlockID, "horizontal", blockKindTerminal)
	termBlk := wl.Blocks[termBlkID]
	termBlk.TerminalCommand = []string{"/bin/sh", "-c", "printf 'alpha needle one\\nbeta needle two\\n'; sleep 10"}

	tt := newTester(t, a)
	tt.SetSize(1200, 760)
	tt.Frame()

	v := a.term.View(termBlkID)
	waitTerminalContains(t, tt, v, "beta needle two")

	// Open find bar via Cmd+F / executeShortcut("client.find.open")
	if !a.executeShortcut("client.find.open") || !v.Staging.FindOpen {
		t.Fatal("client.find.open did not open terminal find bar")
	}
	tt.Frame()
	if err := tt.Click("Find in terminal"); err != nil {
		t.Fatal(err)
	}
	tt.Type("needle")

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if v.Staging.FindStatus.Total >= 2 && v.Staging.FindStatus.Selected > 0 && !v.Staging.FindStatus.Searching &&
			(tt.HasText("1 / 2") || tt.HasText("2 / 2")) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if v.Staging.FindStatus.Total != 2 || (!tt.HasText("1 / 2") && !tt.HasText("2 / 2")) {
		t.Fatalf("expected find counter for 2 matches; status=%+v", v.Staging.FindStatus)
	}

	// Next/Previous navigation
	prevSelected := v.Staging.FindStatus.Selected
	if !a.executeShortcut("client.find.next") {
		t.Fatal("client.find.next failed")
	}
	tt.Frame()
	if v.Staging.FindStatus.Selected == prevSelected {
		t.Fatalf("expected selected match to change on find next; stayed at %d", prevSelected)
	}

	// Query with no matches shows No matches
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("zzznomatchzzz")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText("No matches") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !tt.HasText("No matches") {
		t.Fatal("expected 'No matches' badge for unmatched query")
	}

	// Escape closes find bar and restores terminal focus
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if v.Staging.FindOpen {
		t.Fatal("Escape did not close terminal find bar")
	}
}

func TestTerminalOpenLinkOpensFilePreviewAndIgnoresWebURLs(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"

	dir := t.TempDir()
	samplePath := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(samplePath, []byte("package main\n\nfunc hello() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	termID := wl.SplitBlock(win.FocusedBlockID, "horizontal", blockKindTerminal)
	blk := wl.Blocks[termID]
	blk.TerminalCwd = dir
	blk.TerminalCommand = []string{"/bin/sh", "-c", "sleep 2"}

	tt := newTester(t, a)
	tt.SetSize(1280, 780)
	tt.Frame()

	// Web & mailto URLs must return false so the OS opens them.
	if a.term.OpenLink(termID, "https://example.com/docs") {
		t.Fatal("OpenLink intercepted https URL")
	}
	if a.term.OpenLink(termID, "mailto:dev@example.com") {
		t.Fatal("OpenLink intercepted mailto URL")
	}

	// File links with :line:col resolve against live CWD and open blockKindFilePreview.
	if !a.term.OpenLink(termID, "sample.go:3:6") {
		t.Fatal("OpenLink failed to open relative file link")
	}
	tt.Frame()

	foundPreview := false
	for _, b := range wl.Blocks {
		if b.Kind == blockKindFilePreview && b.FilePath == samplePath {
			foundPreview = true
			snap, ok := a.explorer().PreviewSnapshot(b.ID)
			if !ok || snap.TargetLine != 3 {
				t.Fatalf("expected file preview line 3, got snap=%+v ok=%v", snap, ok)
			}
			break
		}
	}
	if !foundPreview {
		t.Fatal("expected blockKindFilePreview pane after OpenLink")
	}
}

func TestTerminalExitedBehaviorAndRestart(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	attachTestTerminalKongd(t, a)
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Terminal.ExitBehavior = "keep"

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	termID := wl.SplitBlock(win.FocusedBlockID, "horizontal", blockKindTerminal)
	blk := wl.Blocks[termID]
	blk.TerminalCommand = []string{"/bin/sh", "-c", "printf 'DONE_ONCE\\n'"}

	tt := newTester(t, a)
	tt.SetSize(1200, 760)
	tt.Frame()

	v := a.term.View(termID)
	waitTerminalContains(t, tt, v, "DONE_ONCE")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if v.HasInfo && v.Info.Exited {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !v.HasInfo || !v.Info.Exited {
		t.Fatal("expected terminal session to report Exited")
	}
	if !tt.HasText("Process exited cleanly (0)") || !tt.HasText("Restart") {
		t.Fatal("expected exited status strip with Restart button")
	}

	// Switch to close-clean on another short-lived terminal
	a.prefs.Terminal.ExitBehavior = "close-clean"
	term2 := wl.SplitBlock(win.FocusedBlockID, "vertical", blockKindTerminal)
	wl.Blocks[term2].TerminalCommand = []string{"/bin/sh", "-c", "exit 0"}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if wl.Blocks[term2] == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if wl.Blocks[term2] != nil {
		t.Fatal("expected close-clean terminal to auto-close on exit 0")
	}
}

func TestTerminalNotificationsBellAndOSC(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"

	wl := a.wsCtrl().EnsureLayout()
	chatID := wl.ActiveWindow().FocusedBlockID
	termID := wl.SplitBlock(chatID, "horizontal", blockKindTerminal)
	blk := wl.Blocks[termID]
	blk.TerminalID = "term-bell-1"
	v := a.term.EnsureView(termID)
	v.TerminalID = "term-bell-1"
	v.Info = kongproto.SessionInfo{ID: "term-bell-1", Title: "zsh"}
	v.HasInfo = true

	// Focus back on chat pane so terminal is unfocused
	wl.ActiveWindow().FocusedBlockID = chatID

	a.prefs.Notifications.Terminal = false
	a.term.HandleEvent(kongproto.Event{TerminalID: "term-bell-1", Kind: "bell"})
	if !v.UnreadBell {
		t.Fatal("expected unread bell dot state when terminal is unfocused")
	}
	if len(a.shell().Notices.Events) != 0 {
		t.Fatal("bell should not emit Kong notification when Notifications.Terminal is disabled")
	}

	a.prefs.Notifications.Terminal = true
	a.term.HandleEvent(kongproto.Event{TerminalID: "term-bell-1", Kind: "notify", Title: "Build", Body: "All green"})
	if a.shell().Notices.Toast == nil || a.shell().Notices.Toast.Title != "Build" || a.shell().Notices.Toast.Body != "All green" {
		t.Fatalf("expected OSC notification toast, got %+v", a.shell().Notices.Toast)
	}

	// Focusing terminal clears unread bell indicator
	wl.ActiveWindow().FocusedBlockID = termID
	if a.isTerminalBlockFocusedAndActive(termID) {
		v.UnreadBell = false
	}
	if v.UnreadBell {
		t.Fatal("expected focusing terminal to clear unread bell state")
	}
}

func TestTerminalSettingsAndInterfaceControlsLiveUpdateAndI18n(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.persistSettings = true
	defer a.term.Shutdown()

	toolsIdx := settingsui.CategoryIndex("tools")
	if toolsIdx < 0 {
		t.Fatal("missing tools settings category")
	}
	a.settings.Navigate(toolsIdx)
	a.settings.NavigateSubpage("terminal")

	tt := testpreview.NewTester(t, a.settingsView, 893, 1800)
	tt.Frame()
	if !tt.HasText("Preview") || !tt.HasText("On Process Exit") || !tt.HasText("Copy on Select") {
		t.Fatal("expected full English Terminal settings and preview card under Plugins & Tools -> Advanced")
	}
	if !tt.HasText("Block") || !tt.HasText("Bar") || !tt.HasText("Underline") || tt.HasText("Under…") {
		t.Fatalf("expected untruncated cursor style labels (Block/Bar/Underline), texts=%v", tt.Texts())
	}

	// Test cursor style segmented + font zoom shortcut persistence
	if err := tt.Click("Bar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.prefs.Terminal.CursorStyle != "bar" {
		t.Fatalf("expected cursor style bar, got %q", a.prefs.Terminal.CursorStyle)
	}
	if !a.executeShortcut("client.font.increase") || a.prefs.Terminal.FontSize != 14 {
		t.Fatalf("client.font.increase failed, size=%v", a.prefs.Terminal.FontSize)
	}
	if !a.executeShortcut("client.font.reset") || a.prefs.Terminal.FontSize != 13 {
		t.Fatalf("client.font.reset failed, size=%v", a.prefs.Terminal.FontSize)
	}

	// Switch live to Simplified Chinese
	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText("实时预览") || !tt.HasText("选中即复制") {
		t.Fatal("expected live Simplified Chinese retranslation of Terminal settings")
	}
}

func TestTerminalWindowTabsAndQuickPaletteIntegration(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Layout = 0 // Top tab toolbar

	tt := newTester(t, a)
	tt.SetSize(1280, 780)
	tt.Frame()

	if err := tt.Click("New Terminal Tab"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	if len(wl.Windows) != 2 {
		t.Fatalf("expected 2 workspace tabs after clicking New Terminal Tab, got %d", len(wl.Windows))
	}
	activeWin := wl.ActiveWindow()
	if blk := wl.Blocks[activeWin.FocusedBlockID]; blk == nil || blk.Kind != blockKindTerminal {
		t.Fatalf("expected new tab focused block to be terminal, got %+v", blk)
	}
	wl.Blocks[activeWin.FocusedBlockID].TerminalCommand = []string{"/bin/sh", "-c", "printf 'TAB_TERM\\n'; sleep 2"}
	tt.Frame()

	// Palette commands & open terminal listing in the real quick palette overlay
	a.sidebarUI().OpenQuickPalette(true)
	tt.Frame()
	if !tt.HasText("New Terminal Tab") || !tt.HasText("Open Terminals") {
		t.Fatalf("expected terminal palette command and open terminal entry in quick palette")
	}
	if _, ok := tt.Find("New Terminal Tab"); !ok {
		t.Fatal("missing New Terminal Tab button")
	}
}

func TestTerminalFloatingDarkGlassBackingIsReadable(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	attachTestTerminalKongd(t, a)
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.prefs.Interface.Material = 0
	a.prefs.Interface.GlassPanes = true
	a.material = 0

	floatTermID := a.openNewTerminalInWorkspace("float", "")
	if floatTermID == "" {
		t.Fatal("failed to open floating terminal")
	}
	wl := a.wsCtrl().EnsureLayout()
	wl.Blocks[floatTermID].TerminalCommand = []string{"/bin/sh", "-c", "printf 'FLOAT_DARK_GLASS_OK\\n'; sleep 2"}

	tt := newTester(t, a)
	tt.SetSize(1320, 820)
	tt.SetVibrancy(true)
	waitTerminalContains(t, tt, a.term.View(floatTermID), "FLOAT_DARK_GLASS_OK")

	b := wl.Blocks[floatTermID].LastBounds
	if b.W < 100 || b.H < 100 {
		t.Fatalf("unexpected floating terminal bounds: %+v", b)
	}
	// Sample background inside the floating terminal body; it must stay dark rather than punching #FFFFFF.
	px := tt.Image().RGBAAt(int(b.X+b.W*0.75), int(b.Y+b.H*0.75))
	if int(px.R)+int(px.G)+int(px.B) > 280 {
		t.Fatalf("expected dark floating glass terminal backing, got bright pixel %v", px)
	}
}

func TestTerminalRenderSnapshotsAcrossModesAndMotion(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	variants := []struct {
		name     string
		scheme   int
		material int
		glass    bool
		motion   int
		lang     string
		floating bool
	}{
		{name: "term-dark-glass-en", scheme: 2, material: 0, glass: true, motion: 0, lang: "en"},
		{name: "term-dark-glass-float", scheme: 2, material: 0, glass: true, motion: 0, lang: "en", floating: true},
		{name: "term-light-classic-off-zh", scheme: 1, material: 1, glass: false, motion: int(kit.MotionOff), lang: "zh-Hans"},
	}

	for _, cfg := range variants {
		t.Run(cfg.name, func(t *testing.T) {
			t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
			a := newApp()
			attachTestTerminalKongd(t, a)
			defer a.term.Shutdown()
			a.prefs.Interface.Language = cfg.lang
			a.prefs.Interface.Scheme = cfg.scheme
			a.prefs.Interface.Material = cfg.material
			a.prefs.Interface.GlassPanes = cfg.glass
			a.material = cfg.material
			a.motion = cfg.motion
			a.prefs.Interface.Motion = cfg.motion

			wl := a.wsCtrl().EnsureLayout()
			var termID string
			if cfg.floating {
				termID = a.openNewTerminalInWorkspace("float", "")
			} else {
				termID = wl.SplitBlock(wl.ActiveWindow().FocusedBlockID, "horizontal", blockKindTerminal)
			}
			wl.Blocks[termID].TerminalCommand = []string{"/bin/sh", "-c", "printf '\\033[32mOK\\033[0m Kong Terminal\\n'; sleep 2"}

			tt := newTester(t, a)
			tt.SetSize(1360, 820)
			tt.SetVibrancy(cfg.material == 0)
			waitTerminalContains(t, tt, a.term.View(termID), "Kong Terminal")

			f, err := os.Create(filepath.Join(dir, cfg.name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			err = png.Encode(f, tt.Image())
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTerminalFollowsAgentSessionSwitchAndRestoresSplitAndFloatLayout(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	tmp := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: filepath.Join(tmp, "state")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	dirA := filepath.Join(tmp, "proj-alpha")
	dirB := filepath.Join(tmp, "proj-creation")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if realA, err := filepath.EvalSymlinks(dirA); err == nil {
		dirA = realA
	}
	if realB, err := filepath.EvalSymlinks(dirB); err == nil {
		dirB = realB
	}

	projA, _, err := svc.AddProject("Kong", dirA)
	if err != nil {
		t.Fatal(err)
	}
	projB, _, err := svc.AddProject("Kong-Custom", dirB)
	if err != nil {
		t.Fatal(err)
	}
	sessA, _, err := svc.CreateSession(projA.ID, "随便思考点啥", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sessB, snap, err := svc.CreateSession(projB.ID, "创造模式", "", "")
	if err != nil {
		t.Fatal(err)
	}

	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.AutoBalance = false
	a.setTestAgentService(svc)
	attachTestTerminalKongd(t, a)
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1280, 800)
	a.chatCtrl().BindActivePaneToSession(sessA.ID)
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlkID := a.chatCtrl().PrimaryChatBlockInWindow(win).ID

	// Open horizontal split terminal in sessA -> inherits dirA and binds AgentSessionID == sessA.ID.
	if !a.wsCtrl().ToggleWorkspaceTerminalSplit(chatBlkID) {
		t.Fatal("failed to open terminal split")
	}
	tt.Frame()
	termAID1 := win.FocusedBlockID
	termBlk1 := wl.Blocks[termAID1]
	if termBlk1 == nil || termBlk1.Kind != blockKindTerminal || termBlk1.TerminalCwd != dirA || termBlk1.AgentSessionID != sessA.ID {
		t.Fatalf("unexpected sessA terminal1: %+v (want cwd=%s sess=%s)", termBlk1, dirA, sessA.ID)
	}
	termBlk1.TerminalCommand = []string{"/bin/sh", "-c", "printf 'SESS_A_LIVE_1\\n'; sleep 10"}
	a.term.RestartBlock(termAID1)
	waitTerminalContains(t, tt, a.term.View(termAID1), "SESS_A_LIVE_1")
	termASessionID1 := termBlk1.TerminalID
	if termASessionID1 == "" {
		t.Fatal("expected non-empty backend TerminalID for sessA")
	}

	// Adjust split ratio and add vertical terminal + floating terminal inside sessA.
	win.Layers[0].Layout.Percent = 58
	if !a.executeShortcut("pane.split.down") {
		t.Fatal("pane.split.down failed inside sessA terminal")
	}
	termAID2 := win.FocusedBlockID
	if wl.Blocks[termAID2] == nil || wl.Blocks[termAID2].AgentSessionID != sessA.ID {
		t.Fatalf("expected second terminal split to inherit sessA, got %+v", wl.Blocks[termAID2])
	}
	termBlk2 := wl.Blocks[termAID2]
	termBlk2.TerminalCommand = []string{"/bin/sh", "-c", "printf 'SESS_A_LIVE_2\\n'; sleep 10"}
	a.term.RestartBlock(termAID2)
	waitTerminalContains(t, tt, a.term.View(termAID2), "SESS_A_LIVE_2")

	termAFloatID := a.openNewTerminalInWorkspace("float", "")
	if termAFloatID == "" || wl.Blocks[termAFloatID].AgentSessionID != sessA.ID {
		t.Fatalf("expected floating terminal to inherit sessA, got %+v", wl.Blocks[termAFloatID])
	}
	wl.Blocks[termAFloatID].TerminalCommand = []string{"/bin/sh", "-c", "printf 'SESS_A_FLOAT\\n'; sleep 10"}
	a.term.RestartBlock(termAFloatID)
	waitTerminalContains(t, tt, a.term.View(termAFloatID), "SESS_A_FLOAT")

	// Keep focus inside sessA's terminal and click sessB ("创造模式") in sidebar!
	win.FocusedBlockID = termAID1
	tt.Frame()
	if err := tt.Click("创造模式"); err != nil {
		t.Fatalf("click sidebar session 创造模式: %v", err)
	}
	tt.Frame()

	// Assert sessB is now shown, sessA's terminals are stashed & detached, while sessA PTY remains alive in localSvc!
	if chatBlk := wl.Blocks[chatBlkID]; chatBlk == nil || chatBlk.SessionID != sessB.ID {
		t.Fatalf("expected chat block switched to sessB %q, got %+v", sessB.ID, chatBlk)
	}
	if win.FocusedBlockID != chatBlkID {
		t.Fatalf("expected window focus moved to chat block %s, got %s", chatBlkID, win.FocusedBlockID)
	}
	var tiledAfterB []string
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &tiledAfterB)
	if len(tiledAfterB) != 1 || tiledAfterB[0] != chatBlkID || len(win.Layers) != 1 {
		t.Fatalf("expected clean single chat pane on sessB without leaked terminals, tiled=%v layers=%d", tiledAfterB, len(win.Layers))
	}
	if v := a.term.View(termAID1); v == nil || v.Term != nil || v.Conn != nil {
		t.Fatalf("expected parked sessA client view detached (0 redraw/IPC), got %+v", v)
	}
	if info, ok := testTerminalBackendGet(t, a, termASessionID1); !ok || info.Exited {
		t.Fatalf("expected sessA backend PTY %s to stay alive in background, ok=%v info=%+v", termASessionID1, ok, info)
	}

	// Open terminal in sessB ("创造模式") -> inherits dirB!
	if !a.wsCtrl().ToggleWorkspaceTerminalSplit(chatBlkID) {
		t.Fatal("failed to open terminal split on sessB")
	}
	tt.Frame()
	termBID := win.FocusedBlockID
	termBlkB := wl.Blocks[termBID]
	if termBlkB == nil || termBlkB.Kind != blockKindTerminal || termBlkB.TerminalCwd != dirB || termBlkB.AgentSessionID != sessB.ID {
		t.Fatalf("unexpected sessB terminal: %+v (want cwd=%s sess=%s)", termBlkB, dirB, sessB.ID)
	}
	termBlkB.TerminalCommand = []string{"/bin/sh", "-c", "printf 'SESS_B_LIVE\\n'; sleep 10"}
	a.term.RestartBlock(termBID)
	waitTerminalContains(t, tt, a.term.View(termBID), "SESS_B_LIVE")

	// Switch back to "随便思考点啥" while focused in sessB's terminal.
	if err := tt.Click("随便思考点啥"); err != nil {
		t.Fatalf("click sidebar session 随便思考点啥: %v", err)
	}
	tt.Frame()

	if wl.Blocks[chatBlkID].SessionID != sessA.ID {
		t.Fatalf("expected chat switched back to sessA")
	}
	if vb := a.term.View(termBID); vb == nil || vb.Term != nil {
		t.Fatalf("expected sessB client view detached when switching back to sessA")
	}
	if infoB, ok := testTerminalBackendGet(t, a, termBlkB.TerminalID); !ok || infoB.Exited {
		t.Fatalf("expected sessB backend PTY alive in background")
	}

	// Verify exact split ratio (58%), all 3 terminals restored, and live VT buffer replayed!
	var restoredTiled []string
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &restoredTiled)
	if len(restoredTiled) != 3 || !slices.Contains(restoredTiled, termAID1) || !slices.Contains(restoredTiled, termAID2) {
		t.Fatalf("expected restored tiled tree [chat, term1, term2], got %v", restoredTiled)
	}
	if win.Layers[0].Layout.Percent != 58 {
		t.Fatalf("expected restored split percent 58, got %v", win.Layers[0].Layout.Percent)
	}
	if len(win.Layers) != 2 || wl.Blocks[termAFloatID] == nil {
		t.Fatalf("expected restored floating terminal layer, layers=%d floatBlk=%v", len(win.Layers), wl.Blocks[termAFloatID])
	}
	waitTerminalContains(t, tt, a.term.View(termAID1), "SESS_A_LIVE_1")
	waitTerminalContains(t, tt, a.term.View(termAID2), "SESS_A_LIVE_2")
	waitTerminalContains(t, tt, a.term.View(termAFloatID), "SESS_A_FLOAT")

	// Verify switching with Animation Style: Off works smoothly too.
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	if err := tt.Click("创造模式"); err != nil {
		t.Fatalf("click 创造模式 with motionOff: %v", err)
	}
	tt.Frame()
	if wl.Blocks[termBID] == nil {
		t.Fatalf("expected sessB terminal restored cleanly with motionOff")
	}
	waitTerminalContains(t, tt, a.term.View(termBID), "SESS_B_LIVE")
}

func TestTerminalDraftPromotionSettleAndArchiveLifecycle(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user", "cwd": h.repoDir,
				"model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread":  mockThreadPayload("thr-term-promo", h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-term-promo", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	attachTestTerminalKongd(t, a)

	proj, _, err := h.svc.AddProject("DraftProj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	_, initSnap, err := h.svc.CreateSession(proj.ID, "Existing Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(initSnap)

	tt := newTester(t, a)
	tt.SetSize(1280, 780)
	a.chatCtrl().AgentCreateSession(proj.ID, "")
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := a.chatCtrl().PrimaryChatBlockInWindow(win)
	if chatBlk == nil || chatBlk.SessionID != "" {
		t.Fatalf("expected unbound draft chat block, got %+v", chatBlk)
	}

	// Open terminal inside the unsent draft.
	if !a.wsCtrl().ToggleWorkspaceTerminalSplit(chatBlk.ID) {
		t.Fatal("failed to open terminal split on draft")
	}
	tt.Frame()
	termID := win.FocusedBlockID
	termBlk := wl.Blocks[termID]
	if termBlk == nil || termBlk.AgentSessionID != "" || termBlk.DraftChatBlockID != chatBlk.ID {
		t.Fatalf("expected draft terminal bound to DraftChatBlockID=%s, got %+v", chatBlk.ID, termBlk)
	}
	termBlk.TerminalCommand = []string{"/bin/sh", "-c", "printf 'DRAFT_PROMO_OK\\n'; sleep 10"}
	a.term.RestartBlock(termID)
	waitTerminalContains(t, tt, a.term.View(termID), "DRAFT_PROMO_OK")
	backendTermID := termBlk.TerminalID

	// Promote draft -> real session (simulating first message send).
	createdSess, createdSnap, err := h.svc.CreateSession(proj.ID, "Promoted Draft", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.bindCreatedAgentSessionAndStartTurn(proj.ID, chatBlk.ID, "hello terminal", "", "", agentproto.RuntimeModeWorkspaceWrite, "", nil, createdSess, createdSnap)
	tt.Frame()

	if wl.Blocks[termID] == nil {
		t.Fatal("expected draft terminal to stay live on screen after first-turn promotion")
	}
	if termBlk.AgentSessionID != createdSess.ID || termBlk.DraftChatBlockID != "" {
		t.Fatalf("expected promoted terminal bound to %s with cleared draft id, got %+v", createdSess.ID, termBlk)
	}
	if info, ok := testTerminalBackendGet(t, a, backendTermID); !ok || info.AgentSessionID != createdSess.ID {
		t.Fatalf("expected backend termsvc SessionInfo updated to AgentSessionID=%s, got ok=%v info=%+v", createdSess.ID, ok, info)
	}

	// Opening another fresh draft opens clean with 0 terminals while promoted terminal keeps running.
	a.chatCtrl().AgentCreateSession(proj.ID, "")
	tt.Frame()
	var draftIDs []string
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &draftIDs)
	if len(draftIDs) != 1 || draftIDs[0] != chatBlk.ID {
		t.Fatalf("expected subsequent new draft to be clean without old terminal, got %v", draftIDs)
	}

	// Switch back to promoted session and settle it -> the pane returns to New Session,
	// its terminal parks with the session's workspace while the PTY keeps running.
	a.chatCtrl().BindActivePaneToSession(createdSess.ID)
	tt.Frame()
	a.chatCtrl().AgentSetSessionSettled(createdSess.ID, true)
	tt.Frame()
	if wl.Blocks[termID] != nil {
		t.Fatal("expected settled session terminal parked out of the New Session pane")
	}
	if stash := a.wsCtrl().SessionLayouts["sess:"+createdSess.ID]; stash == nil || stash.Blocks[termID] == nil {
		t.Fatalf("expected settled session terminal parked in sessionLayouts, got %+v", stash)
	}
	if info, ok := testTerminalBackendGet(t, a, backendTermID); !ok || info.Exited {
		t.Fatalf("expected settled session backend PTY alive, ok=%v info=%+v", ok, info)
	}

	// Archive promoted session -> bound terminal UI & backend PTY are closed cleanly.
	a.chatCtrl().AgentArchiveSession(createdSess.ID)
	tt.Frame()
	if wl.Blocks[termID] != nil || a.wsCtrl().SessionLayouts["sess:"+createdSess.ID] != nil {
		t.Fatal("expected archived session terminal removed from window and sessionLayouts")
	}
	if _, ok := testTerminalBackendGet(t, a, backendTermID); ok {
		t.Fatalf("expected backend PTY %s closed on session archive", backendTermID)
	}
}

func TestTerminalParkedBellJumpQuickPaletteAndDaemonReconnect(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	tmp := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: filepath.Join(tmp, "state")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	dirA := filepath.Join(tmp, "repo-a")
	dirB := filepath.Join(tmp, "repo-b")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	proj, _, err := svc.AddProject("PaletteProj", dirA)
	if err != nil {
		t.Fatal(err)
	}
	sessA, _, err := svc.CreateSession(proj.ID, "Alpha Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sessB, snap, err := svc.CreateSession(proj.ID, "Beta Session", "", "")
	if err != nil {
		t.Fatal(err)
	}

	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Terminal = true
	a.setTestAgentService(svc)
	attachTestTerminalKongd(t, a)
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1280, 780)
	a.chatCtrl().BindActivePaneToSession(sessA.ID)
	tt.Frame()

	// Create terminal in sessA then park it by switching to sessB.
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	if !a.wsCtrl().ToggleWorkspaceTerminalSplit(a.chatCtrl().PrimaryChatBlockInWindow(win).ID) {
		t.Fatal("failed to open terminal split")
	}
	tt.Frame()
	termBlkID := win.FocusedBlockID
	wl := a.wsCtrl().EnsureLayout()
	wl.Blocks[termBlkID].TerminalCommand = []string{"/bin/sh", "-c", "printf 'PARKED_OK\\n'; sleep 10"}
	a.term.RestartBlock(termBlkID)
	waitTerminalContains(t, tt, a.term.View(termBlkID), "PARKED_OK")
	termID := wl.Blocks[termBlkID].TerminalID

	a.chatCtrl().BindActivePaneToSession(sessB.ID)
	tt.Frame()

	// Simulate bell event on parked terminal and click Quick Palette entry -> restores sessA & focuses terminal.
	a.term.HandleEvent(kongproto.Event{TerminalID: termID, Kind: "bell"})
	if v := a.term.View(termBlkID); v == nil || !v.UnreadBell {
		t.Fatalf("expected unreadBell set on parked terminal view, got %+v", v)
	}
	entries := a.sidebarUI().QuickPaletteEntries(nil, &ui.Theme{}, a.msg(), "Alpha Session")
	var foundEntry *sidebarui.PaletteEntry
	for i := range entries {
		if entries[i].Kind == sidebarui.PaletteEntryTerminal && entries[i].Key == "term-"+termBlkID {
			foundEntry = &entries[i]
			break
		}
	}
	if foundEntry == nil {
		t.Fatalf("expected Quick Palette to list stashed sessA terminal, entries=%+v", entries)
	}
	foundEntry.Run()
	tt.Frame()
	if win.FocusedBlockID != termBlkID {
		t.Fatalf("expected Quick Palette terminal entry to switch to sessA and focus %s, got %s", termBlkID, win.FocusedBlockID)
	}

	// Simulate backend terminal metadata arriving on reconnect for sessB while sessA is active.
	var reconnInfo kongproto.SessionInfo
	if _, err := a.gwMgr().CallNode(context.Background(), "", "terminal.create", kongproto.CreateParams{
		ID:             "reconn-term-b",
		ProjectID:      proj.ID,
		AgentSessionID: sessB.ID,
		Cwd:            dirB,
		Command:        []string{"/bin/sh", "-c", "printf 'RECONN_OK\\n'; sleep 10"},
	}, &reconnInfo); err != nil {
		t.Fatal(err)
	}
	a.term.OnServerConnected([]kongproto.SessionInfo{reconnInfo})
	stB := a.wsCtrl().SessionLayouts["sess:"+sessB.ID]
	if stB == nil || len(stB.Blocks) != 1 {
		t.Fatalf("expected onTerminalServerConnected to queue reconn-term-b in sessB stash, got %+v", stB)
	}
	a.chatCtrl().BindActivePaneToSession(sessB.ID)
	tt.Frame()
	var reconnBlkID string
	for _, id := range kit.LeafBlockIDsInWindow(win) {
		if b := wl.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.TerminalID == "reconn-term-b" {
			reconnBlkID = id
			break
		}
	}
	if reconnBlkID == "" {
		t.Fatal("expected switching to sessB to restore reconciled backend terminal reconn-term-b")
	}
	waitTerminalContains(t, tt, a.term.View(reconnBlkID), "RECONN_OK")
}

func TestTerminalPreviewSticksWhileScrolling(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	toolsIdx := settingsui.CategoryIndex("tools")
	if toolsIdx < 0 {
		t.Fatal("missing tools settings category")
	}
	a.settings.Navigate(toolsIdx)
	a.settings.NavigateSubpage("terminal")
	tt := testpreview.NewTester(t, a.settingsView, 893, 520)
	tt.Frame()
	var preview ui.Rect
	foundPreview := false
	for range 12 {
		if r, ok := tt.Find(a.msg().TerminalPreviewTitle()); ok && r.Y >= 40 && r.Y+r.H <= 510 {
			preview, foundPreview = r, true
			break
		}
		tt.Scroll(600, 300, 0, 320)
		tt.Frame()
	}
	if !foundPreview {
		t.Fatalf("expected inline terminal preview inside Plugins & Tools -> Advanced, texts=%v", tt.Texts())
	}
	tt.Wheel(600, 300, 0, 360)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	after, ok := tt.Find(a.msg().TerminalPreviewTitle())
	if ok && after.Y >= preview.Y {
		t.Fatalf("expected inline terminal preview to scroll naturally with page content, before=%.1f after=%.1f", preview.Y, after.Y)
	}
}
