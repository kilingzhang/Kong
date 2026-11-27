package main

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/testpreview"
)

func TestBundleServerDomainReadsInfoPlist(t *testing.T) {
	dir := t.TempDir()
	plist := filepath.Join(dir, "Info.plist")
	raw := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
	<key>KongServerDomainSHA256</key>
	<string>domain-from-plist</string>
</dict></plist>`
	if err := os.WriteFile(plist, []byte(raw), 0644); err != nil {
		t.Fatal(err)
	}
	if got := bundleServerDomain(plist); got != "domain-from-plist" {
		t.Fatalf("domain = %q, want domain-from-plist", got)
	}
	if got := bundleServerDomain(filepath.Join(dir, "missing.plist")); got != "" {
		t.Fatalf("missing plist must yield an empty domain, got %q", got)
	}
}

func TestServerUpdateActionPolicy(t *testing.T) {
	s := &serverRuntime{}
	if got := s.updateAction(0); got != serverUpdateHold {
		t.Fatalf("no pending update must hold, got %v", got)
	}
	s.domainUpd.updatePending = true
	if got := s.updateAction(0); got != serverUpdateRestart {
		t.Fatalf("idle pending update must restart, got %v", got)
	}
	if got := s.updateAction(3); got != serverUpdateAsk {
		t.Fatalf("busy pending update must ask once, got %v", got)
	}
	s.domainUpd.updatePrompted = true
	if got := s.updateAction(3); got != serverUpdateHold {
		t.Fatalf("an already asked update must not ask again, got %v", got)
	}
	s.domainUpd.updateManual = true
	if got := s.updateAction(0); got != serverUpdateHold {
		t.Fatalf("Later must stop the automatic restart, got %v", got)
	}
	s.domainUpd.updateManual = false
	s.domainUpd.updatePending = false
	s.domainUpd.updatePrompted = false
	if got := s.updateAction(1); got != serverUpdateHold {
		t.Fatalf("applied update must hold, got %v", got)
	}
}

func TestServerUpdateWaitsForAgentIndexBeforeIdleRestart(t *testing.T) {
	a := newApp()
	a.server.domainUpd.updatePending = true
	a.server.connected = true
	a.server.status.ActiveTurns = 0
	a.agent.indexLoaded = false

	// A cold start has no session list yet; an empty list must not read as idle.
	if _, known := a.serverUpdateTurns(); known {
		t.Fatal("cold start without the codex index must not be treated as idle")
	}
	a.maybeAdvanceServerUpdate()
	if a.server.domainUpd.updateRestarting || a.server.connLife.stopRequested {
		t.Fatal("must not restart a server before the codex index arrives")
	}

	a.agent.indexLoaded = true
	if n, known := a.serverUpdateTurns(); !known || n != 0 {
		t.Fatalf("hydrated idle server must be known idle, got n=%d known=%v", n, known)
	}

	// The server's ActiveTurns stays authoritative once the index is loaded.
	a.server.status.ActiveTurns = 2
	if n, known := a.serverUpdateTurns(); !known || n != 2 {
		t.Fatalf("server ActiveTurns must be authoritative, got n=%d known=%v", n, known)
	}

	// A local session with an active finite background task also blocks idle restarts.
	a.server.status.ActiveTurns = 0
	a.agent.index.Sessions = []agentsvc.Session{{ID: "s-bg", Status: "idle", BackgroundTaskCount: 1}}
	if n, known := a.serverUpdateTurns(); !known || n != 1 {
		t.Fatalf("expected BackgroundTaskCount=1 to report 1 active turn, got n=%d known=%v", n, known)
	}
	if !a.hasActiveAgentTurn() {
		t.Fatal("expected hasActiveAgentTurn() == true when BackgroundTaskCount > 0")
	}
	if got := a.serverStopDetail(); got != a.msg().ServerStopDetailActive(1) {
		t.Fatalf("serverStopDetail() with BackgroundTaskCount=1 = %q, want %q", got, a.msg().ServerStopDetailActive(1))
	}
}

func TestAgentIndexLoadedTracksLocalIndex(t *testing.T) {
	a := newApp()
	if a.agent.indexLoaded {
		t.Fatal("a fresh app must not report a loaded codex index")
	}
	a.recordLocalAgentIndex(agentsvc.IndexSnapshot{Revision: 1})
	if !a.agent.indexLoaded {
		t.Fatal("recording the local codex index must mark it loaded")
	}
	a.onAgentServerDisconnected()
	if a.agent.indexLoaded {
		t.Fatal("disconnecting from the server must clear the loaded index")
	}
}

func TestServerUpdateDetectionComparesDomains(t *testing.T) {
	a := newApp()
	a.server.domainUpd.localDomain = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	a.server.domainUpd.localDomainReady = true
	// Keep the connection down so detection never tries to restart a server.
	a.server.connected = false

	a.noteServerUpdateStatus(kongd.ServerStatus{ServerDomain: ""})
	if !a.server.domainUpd.updatePending {
		t.Fatal("a server without a build domain must be restarted once")
	}
	a.noteServerUpdateStatus(kongd.ServerStatus{ServerDomain: "bbbb"})
	if !a.server.domainUpd.updatePending {
		t.Fatal("a different server build must be pending")
	}
	if a.server.domainUpd.updatePrompted || a.server.domainUpd.updateManual {
		t.Fatal("a new pending update must re-arm the prompt and the idle policy")
	}

	// An app that cannot identify its own server build must do nothing.
	b := newApp()
	b.server.domainUpd.localDomain = ""
	b.server.domainUpd.localDomainReady = true
	b.server.connected = false
	b.noteServerUpdateStatus(kongd.ServerStatus{ServerDomain: "bbbb"})
	if b.server.domainUpd.updatePending {
		t.Fatal("an app without a build domain must not restart the server")
	}

	a.server.domainUpd.updatePrompted = true
	a.server.domainUpd.updateManual = true
	a.noteServerUpdateStatus(kongd.ServerStatus{ServerDomain: a.server.domainUpd.localDomain})
	if a.server.domainUpd.updatePending {
		t.Fatal("matching domains must clear the pending update")
	}
	if a.server.domainUpd.updatePrompted || a.server.domainUpd.updateManual {
		t.Fatal("clearing the update must reset its prompt state")
	}
}

func TestServerUpdatePromptOffersIdleAndLater(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.domainUpd.updatePending = true
	a.server.domainUpd.updatePromptOpen = true
	a.server.status.ActiveTurns = 2

	tt := testpreview.NewTester(t, func(c *ui.Context) {
		a.serverUpdateOverlay(c, uiColors(false))
	}, 760, 520)
	if !tt.HasText("Kong Server Update") {
		t.Fatal("missing server update title")
	}
	if !tt.HasText("Restart Now") || !tt.HasText("When Idle") || !tt.HasText("Later") {
		t.Fatal("missing one of the server update choices")
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "server-update-prompt.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}

	if err := tt.Click("Later"); err != nil {
		t.Fatalf("click Later: %v", err)
	}
	if a.server.domainUpd.updatePromptOpen {
		t.Fatal("Later must close the prompt")
	}
	if !a.server.domainUpd.updateManual {
		t.Fatal("Later must keep the update manual")
	}
}

func TestServerUpdatePromptRendersInChinese(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.server.domainUpd.updatePending = true
	a.server.domainUpd.updatePromptOpen = true
	a.server.status.ActiveTurns = 12

	tt := testpreview.NewTester(t, func(c *ui.Context) {
		a.serverUpdateOverlay(c, uiColors(false))
	}, 760, 520)
	if !tt.HasText("Kong Server 更新") {
		t.Fatal("missing Chinese server update title")
	}
	if !tt.HasText("现在重启会中断 12 个正在执行的会话；重启后可以从各自线程继续。") {
		t.Fatal("missing Chinese server update detail")
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "server-update-prompt-zh.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
}

func TestServerSettingsShowsPendingUpdateRow(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	a.server.connLife.adopted = true
	// A pending build-domain update also implies an older running version;
	// the two conditions must collapse into one row instead of two buttons.
	a.server.domainUpd.localDomain = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	a.server.domainUpd.localDomainReady = true
	a.server.status = kongd.ServerStatus{
		Running: true, PID: 4242, InstanceID: "inst-pending",
		Version: "0.0.1", APIRevision: 0,
	}
	a.server.domainUpd.updatePending = true
	a.settings.navigate(settingsCategoryIndex("devices"))

	tt := testpreview.NewTester(t, a.settingsView, 893, 960)
	if !tt.HasText("Server update ready") {
		t.Fatal("missing pending server update row")
	}
	if tt.HasText("New API features are available") {
		t.Fatal("the version row duplicates the pending build-domain update row")
	}
	if err := tt.Click("Update Server…"); err != nil {
		t.Fatalf("click Update Server…: %v", err)
	}
	if !a.server.domainUpd.updatePromptOpen {
		t.Fatal("the pending row must open the update prompt")
	}
}

func TestServerSettingsFallsBackToVersionRowWithoutBuildDomain(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	a.server.connLife.adopted = true
	// Source runs and bundles built without the build script cannot compare
	// server domains, so the version comparison remains the only update signal.
	a.server.domainUpd.localDomain = ""
	a.server.domainUpd.localDomainReady = true
	a.server.status = kongd.ServerStatus{
		Running: true, PID: 4242, InstanceID: "inst-version",
		Version: "0.0.1", APIRevision: 0,
	}
	a.settings.navigate(settingsCategoryIndex("devices"))

	tt := testpreview.NewTester(t, a.settingsView, 893, 960)
	if !tt.HasText("New API features are available") {
		t.Fatal("missing the version fallback update row")
	}
	if tt.HasText("Server update ready") {
		t.Fatal("an unbundled app must not show the build-domain update row")
	}
}

func TestServerUpdateWhenIdleRearmsAutomaticRestart(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.domainUpd.updatePending = true
	a.server.domainUpd.updateManual = true
	a.server.domainUpd.updatePromptOpen = true
	a.server.connected = false

	a.applyServerUpdateWhenIdle()
	if a.server.domainUpd.updateManual {
		t.Fatal("When Idle must re-arm the automatic restart")
	}
	if a.server.domainUpd.updatePromptOpen {
		t.Fatal("When Idle must close the prompt")
	}
}

func TestServerUpdateAutomaticRestartDoesNotForce(t *testing.T) {
	prev := serverUpdateStop
	t.Cleanup(func() { serverUpdateStop = prev })
	var forced []bool
	serverUpdateStop = func(_ *app, force bool) { forced = append(forced, force) }

	a := newApp()
	a.server.domainUpd.updatePending = true
	a.server.connected = true
	a.applyServerUpdateAutomatically()
	a.applyServerUpdateNow()

	if len(forced) != 2 {
		t.Fatalf("restart calls = %v, want two", forced)
	}
	if forced[0] {
		t.Fatal("the idle automatic update must not force a stop")
	}
	if !forced[1] {
		t.Fatal("the explicit Restart Now action must force a stop")
	}
}

func TestServerUpdateIgnoresRemoteRunningSessions(t *testing.T) {
	prev := serverUpdateStop
	t.Cleanup(func() { serverUpdateStop = prev })
	var autoCalls int
	serverUpdateStop = func(_ *app, force bool) {
		if !force {
			autoCalls++
		}
	}

	a := newApp()
	a.server.domainUpd.updatePending = true
	a.server.connected = true
	a.server.status.ActiveTurns = 0
	a.agent.indexLoaded = true
	a.agent.index.Sessions = []agentsvc.Session{
		{ID: "@kong-lab-pc-01/s-remote-1", Status: "running"},
		{ID: "@kong-lab-pc-01/s-remote-2", Status: "idle", BackgroundTaskCount: 1},
		{ID: "s-local-idle", Status: "idle"},
	}

	if got := a.runningSessionCount(); got != 0 {
		t.Fatalf("runningSessionCount() with only remote active sessions = %d, want 0", got)
	}
	if n, known := a.serverUpdateTurns(); !known || n != 0 {
		t.Fatalf("serverUpdateTurns() = (%d, %v), want (0, true)", n, known)
	}
	if got := a.serverStopDetail(); got != a.msg().ServerStopDetail() {
		t.Fatalf("serverStopDetail() with only remote active sessions = %q, want %q", got, a.msg().ServerStopDetail())
	}

	a.maybeAdvanceServerUpdate()
	if autoCalls != 1 || !a.server.domainUpd.updateRestarting {
		t.Fatalf("expected automatic restart to fire when only remote sessions are active, got autoCalls=%d restarting=%v", autoCalls, a.server.domainUpd.updateRestarting)
	}
}

func TestServerUpdatePromptMatchesLocalBusyCountAndSharing(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.server.domainUpd.updatePending = true
	a.server.domainUpd.updatePromptOpen = true
	a.server.status.ActiveTurns = 0
	a.agent.indexLoaded = true
	a.agent.index.Sessions = []agentsvc.Session{
		{ID: "@kong-lab-pc-01/s-remote", Status: "running"},
		{ID: "s-local-bg", Status: "idle", BackgroundTaskCount: 1},
	}

	tt := testpreview.NewTester(t, func(c *ui.Context) {
		a.serverUpdateOverlay(c, uiColors(false))
	}, 760, 520)
	if !tt.HasText("现在重启会中断 1 个正在执行的会话；重启后可以从各自线程继续。") {
		t.Fatal("expected serverUpdateOverlay to count local background task instead of showing 0")
	}

	a.server.status.ScreenViewers = 2
	ttShare := testpreview.NewTester(t, func(c *ui.Context) {
		a.serverUpdateOverlay(c, uiColors(false))
	}, 760, 520)
	if !ttShare.HasText(a.msg().ServerStopDetailSharing(2)) {
		t.Fatalf("expected serverUpdateOverlay to show sharing warning %q", a.msg().ServerStopDetailSharing(2))
	}
}
