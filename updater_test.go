package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	shortcutsui "kong/internal/ui/shortcuts"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

type fakeUpdaterBackend struct {
	mu           sync.Mutex
	enabled      bool
	prereleases  []bool
	checkFn      func(ctx context.Context) (*shellui.UpdateCandidate, error)
	installFn    func(ctx context.Context, cand *shellui.UpdateCandidate, progress func(downloaded, total int64)) error
	checkCalls   int
	installCalls int
	relaunchCnt  int
}

func (f *fakeUpdaterBackend) Enabled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enabled
}

func (f *fakeUpdaterBackend) SetPrereleases(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prereleases = append(f.prereleases, on)
}

func (f *fakeUpdaterBackend) Check(ctx context.Context) (*shellui.UpdateCandidate, error) {
	f.mu.Lock()
	f.checkCalls++
	fn := f.checkFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (f *fakeUpdaterBackend) Install(ctx context.Context, cand *shellui.UpdateCandidate, progress func(downloaded, total int64)) error {
	f.mu.Lock()
	f.installCalls++
	fn := f.installFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, cand, progress)
	}
	return nil
}

func (f *fakeUpdaterBackend) Relaunch() {
	f.mu.Lock()
	f.relaunchCnt++
	f.mu.Unlock()
}

func (f *fakeUpdaterBackend) counts() (checks, installs, relaunches int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.checkCalls, f.installCalls, f.relaunchCnt
}

func setupIsolatedUpdaterApp(t *testing.T) (*app, chan func()) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_DISABLE_AUTO_UPDATE_CHECK", "1")
	a := newApp()
	a.prefs.Interface.Language = "en"
	q := make(chan func(), 64)
	a.shell().Updater.DispatchMain = func(fn func()) {
		q <- fn
	}
	t.Cleanup(func() { a.shell().StopUpdaterRuntime() })
	return a, q
}

func pumpMainQueueUntil(t *testing.T, q chan func(), pred func() bool) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for !pred() {
		select {
		case fn := <-q:
			fn()
		case <-deadline.C:
			t.Fatal("timed out waiting for updater main-queue transition")
		}
	}
	for {
		select {
		case fn := <-q:
			fn()
		default:
			return
		}
	}
}

func TestUpdaterConfigAndKey(t *testing.T) {
	raw, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatalf("read mygo.json: %v", err)
	}
	var cfg struct {
		Version string `json:"version"`
		Updates struct {
			PublicKey  string `json:"publicKey"`
			PrivateKey string `json:"privateKey"`
			GitHub     string `json:"github"`
		} `json:"updates"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse mygo.json: %v", err)
	}
	if cfg.Version != kongproto.Version {
		t.Fatalf("mygo.json version = %q, want kongd.Version (%q)", cfg.Version, kongproto.Version)
	}
	if cfg.Updates.GitHub != "kilingzhang/kong-releases" {
		t.Fatalf("updates.github = %q, want kilingzhang/kong-releases", cfg.Updates.GitHub)
	}
	const wantPub = "5wtW/PrttYQRz019EM618VN3eO/FNkciUmcAAoLE7OM="
	if cfg.Updates.PublicKey != wantPub {
		t.Fatalf("updates.publicKey = %q, want %q", cfg.Updates.PublicKey, wantPub)
	}
	if cfg.Updates.PrivateKey != "" {
		t.Fatal("mygo.json must never embed updates.privateKey")
	}
	pubBytes, err := base64.StdEncoding.DecodeString(cfg.Updates.PublicKey)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		t.Fatalf("invalid Ed25519 public key: len=%d err=%v", len(pubBytes), err)
	}

	// Verify SHA-256 + Ed25519 round-trip and tamper rejection matching MyGo's update signing format.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("kong-update-payload"))
	sig := ed25519.Sign(priv, sum[:])
	if !ed25519.Verify(pub, sum[:], sig) {
		t.Fatal("expected valid Ed25519 SHA-256 digest signature to verify")
	}
	tampered := sha256.Sum256([]byte("kong-tampered-payload"))
	if ed25519.Verify(pub, tampered[:], sig) {
		t.Fatal("expected tampered digest signature verification to fail")
	}

	// Verify dev/test build reports updates disabled gracefully on manual check.
	a, _ := setupIsolatedUpdaterApp(t)
	a.shell().CheckForUpdatesInteractive(nil)
	if a.shell().Updater.Phase != shellui.UpdatePhaseError || a.shell().Updater.ErrKind != shellui.UpdateErrDisabled {
		t.Fatalf("manual check in dev build should enter shellui.UpdateErrDisabled, got phase=%v kind=%v", a.shell().Updater.Phase, a.shell().Updater.ErrKind)
	}
	if a.shell().Notices.Toast == nil || a.shell().Notices.Toast.ID != shellui.UpdatePillID || a.shell().Notices.Toast.Status != "danger" {
		t.Fatalf("expected danger pill toast on dev-disabled manual check, got %#v", a.shell().Notices.Toast)
	}
}

func TestUpdatePreferencesNormalizationAndPersistence(t *testing.T) {
	prefPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefPath)

	def := prefs.Default()
	if def.Updates.Automation != "auto" || def.Updates.Channel != "stable" {
		t.Fatalf("unexpected default update prefs: %+v", def.Updates)
	}

	// Legacy JSON without an "updates" object must populate defaults cleanly.
	if err := os.WriteFile(prefPath, []byte(`{"version":1,"interface":{"language":"en"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readPreferences(prefPath)
	if err != nil {
		t.Fatalf("readPreferences legacy: %v", err)
	}
	if loaded.Updates.Automation != "auto" || loaded.Updates.Channel != "stable" {
		t.Fatalf("legacy load did not default updates prefs: %+v", loaded.Updates)
	}

	// Invalid automation/channel values normalize; SkippedVersion & LastCheckedAt persist round-trip.
	loaded.Updates.Automation = "invalid-mode"
	loaded.Updates.Channel = "PreRelease"
	loaded.Updates.SkippedVersion = " 0.2.3 "
	loaded.Updates.LastCheckedAt = " 2026-11-16T01:00:00Z "
	loaded.Updates.Normalize()
	if loaded.Updates.Automation != "auto" {
		t.Fatalf("expected invalid automation to normalize to auto, got %q", loaded.Updates.Automation)
	}
	if loaded.Updates.Channel != "beta" {
		t.Fatalf("expected PreRelease channel to normalize to beta, got %q", loaded.Updates.Channel)
	}
	if loaded.Updates.SkippedVersion != "0.2.3" || loaded.Updates.LastCheckedAt != "2026-11-16T01:00:00Z" {
		t.Fatalf("trimmed update fields mismatch: %+v", loaded.Updates)
	}
	if err := writePreferences(prefPath, loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := readPreferences(prefPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Updates != loaded.Updates {
		t.Fatalf("persisted updates mismatch: got %+v want %+v", reloaded.Updates, loaded.Updates)
	}
}

func TestUpdaterStateMachineAndIdleRelaunch(t *testing.T) {
	t.Run("skipped_version_background_vs_manual", func(t *testing.T) {
		a, q := setupIsolatedUpdaterApp(t)
		a.prefs.Updates.Automation = "check"
		a.prefs.Updates.SkippedVersion = "0.2.3"
		fb := &fakeUpdaterBackend{
			enabled: true,
			checkFn: func(context.Context) (*shellui.UpdateCandidate, error) {
				return &shellui.UpdateCandidate{Version: "0.2.3", Notes: "- Fix", Date: time.Now()}, nil
			},
		}
		a.shell().Updater.Backend = fb

		// Manual check overrides skipped version.
		a.shell().CheckForUpdatesInteractive(nil)
		pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseAvailable })
		if a.shell().Notices.Toast == nil || a.shell().Notices.Toast.Status != "available" || !a.shell().Notices.Toast.KeepOpenOnAction {
			t.Fatalf("manual check did not post KeepOpen available toast: %#v", a.shell().Notices.Toast)
		}
		if a.shell().Notices.Toast.ActionLabel != "Download Update" {
			t.Fatalf("unexpected available toast action label: %q", a.shell().Notices.Toast.ActionLabel)
		}
	})

	t.Run("auto_download_progress_throttle_and_relaunch", func(t *testing.T) {
		a, q := setupIsolatedUpdaterApp(t)
		a.prefs.Updates.Automation = "auto"
		fb := &fakeUpdaterBackend{
			enabled: true,
			checkFn: func(context.Context) (*shellui.UpdateCandidate, error) {
				return &shellui.UpdateCandidate{
					Version: "0.2.3",
					Notes:   "## Highlights\n- Faster updates",
					Date:    time.Date(2026, 11, 16, 1, 0, 0, 0, time.UTC),
				}, nil
			},
			installFn: func(_ context.Context, _ *shellui.UpdateCandidate, progress func(downloaded, total int64)) error {
				// Burst fractional updates that collapse to distinct whole percentages: 0, 12, 12, 65, 100.
				progress(0, 1000)
				progress(121, 1000)
				progress(124, 1000)
				progress(654, 1000)
				progress(1000, 1000)
				return nil
			},
		}
		a.shell().Updater.Backend = fb

		a.shell().CheckForUpdatesInteractive(nil)
		var pcts []int
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		for a.shell().Updater.Phase != shellui.UpdatePhaseReady {
			select {
			case fn := <-q:
				prev := a.shell().Updater.ProgressPct
				prevPhase := a.shell().Updater.Phase
				fn()
				if a.shell().Updater.Phase == shellui.UpdatePhaseDownloading && (prevPhase != shellui.UpdatePhaseDownloading || a.shell().Updater.ProgressPct != prev) {
					pcts = append(pcts, a.shell().Updater.ProgressPct)
				}
			case <-deadline.C:
				t.Fatalf("timed out waiting for ready phase; stuck in %v", a.shell().Updater.Phase)
			}
		}
		if len(pcts) < 3 {
			t.Fatalf("expected integer progress updates to flow, saw %v", pcts)
		}
		if a.shell().Updater.StagedVersion != "0.2.3" || a.shell().Notices.Toast == nil || a.shell().Notices.Toast.Status != "success" {
			t.Fatalf("unexpected ready state: staged=%q toast=%#v", a.shell().Updater.StagedVersion, a.shell().Notices.Toast)
		}

		// Relaunch sets allowQuit so OnBeforeQuit does not hide to tray instead of exiting.
		if a.shouldAllowQuit(&mygo.QuitEvent{}) {
			t.Fatal("expected tray hide-on-quit before relaunch")
		}
		a.shell().AcceptOrInstallUpdate(nil)
		if !a.shouldAllowQuit(&mygo.QuitEvent{}) {
			t.Fatal("relaunch must set allowQuit=true so OnBeforeQuit permits exit")
		}
		_, _, relaunches := fb.counts()
		if relaunches != 1 {
			t.Fatalf("expected Relaunch() count=1, got %d", relaunches)
		}
	})

	t.Run("accept_when_idle_waits_for_codex_turn_completion", func(t *testing.T) {
		a, q := setupIsolatedUpdaterApp(t)
		a.prefs.Updates.Automation = "check"
		svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		a.setTestAgentService(svc)
		proj, _, err := svc.AddProject("demo", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		sess, snap, err := svc.CreateSession(proj.ID, "Active Agent", "", "")
		if err != nil {
			t.Fatal(err)
		}
		a.chatCtrl().ApplyAgentIndex(snap)

		// Mark session running via real event path.
		a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
			SessionID: sess.ID,
			Type:      "turn_started",
			TurnID:    "turn-1",
		})
		if !a.hasActiveAgentTurn() {
			t.Fatal("expected active Codex turn while running")
		}

		fb := &fakeUpdaterBackend{
			enabled: true,
			installFn: func(context.Context, *shellui.UpdateCandidate, func(int64, int64)) error {
				return nil
			},
		}
		a.shell().Updater.Backend = fb
		a.shell().Updater.Phase = shellui.UpdatePhaseAvailable
		a.shell().Updater.AvailableVersion = "0.2.3"
		a.shell().Updater.Candidate = &shellui.UpdateCandidate{Version: "0.2.3"}

		a.shell().AcceptUpdateWhenIdle(nil)
		pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseReady })
		_, _, relaunches := fb.counts()
		if relaunches != 0 || !a.shell().Updater.ApplyWhenIdle {
			t.Fatalf("expected relaunch deferred while turn active; relaunches=%d applyWhenIdle=%v", relaunches, a.shell().Updater.ApplyWhenIdle)
		}

		// Completing the active turn triggers maybeApplyUpdateWhenIdle() automatically.
		a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
			SessionID: sess.ID,
			Type:      "turn_completed",
			TurnID:    "turn-1",
			Status:    "completed",
		})
		_, _, relaunches = fb.counts()
		if relaunches != 1 || !a.allowQuit {
			t.Fatalf("expected relaunch after turn_completed; relaunches=%d allowQuit=%v", relaunches, a.allowQuit)
		}
	})

	t.Run("errors_and_channel_switching", func(t *testing.T) {
		a, q := setupIsolatedUpdaterApp(t)
		fb := &fakeUpdaterBackend{
			enabled: true,
			checkFn: func(context.Context) (*shellui.UpdateCandidate, error) {
				return nil, errors.New("network timeout")
			},
		}
		a.shell().Updater.Backend = fb
		a.shell().CheckForUpdatesInteractive(nil)
		pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseError })
		if a.shell().Updater.ErrKind != shellui.UpdateErrCheck || !strings.Contains(a.shell().Updater.ErrDetail, "network timeout") {
			t.Fatalf("unexpected check error state: kind=%v detail=%q", a.shell().Updater.ErrKind, a.shell().Updater.ErrDetail)
		}
		if a.shell().Notices.Toast == nil || a.shell().Notices.Toast.ActionLabel != "Retry" {
			t.Fatalf("expected Retry pill toast on check error, got %#v", a.shell().Notices.Toast)
		}

		// Install error clears applyWhenIdle and sets shellui.UpdateErrInstall.
		fb.installFn = func(context.Context, *shellui.UpdateCandidate, func(int64, int64)) error {
			return errors.New("signature mismatch")
		}
		a.shell().Updater.Phase = shellui.UpdatePhaseAvailable
		a.shell().Updater.AvailableVersion = "0.2.3"
		a.shell().Updater.Candidate = &shellui.UpdateCandidate{Version: "0.2.3"}
		a.shell().Updater.ApplyWhenIdle = true
		a.shell().AcceptOrInstallUpdate(nil)
		pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseError })
		if a.shell().Updater.ErrKind != shellui.UpdateErrInstall || a.shell().Updater.ApplyWhenIdle {
			t.Fatalf("unexpected install error state: kind=%v applyWhenIdle=%v", a.shell().Updater.ErrKind, a.shell().Updater.ApplyWhenIdle)
		}
	})
}

func TestUpdaterShortcutsMenusAndTray(t *testing.T) {
	a, q := setupIsolatedUpdaterApp(t)
	a.prefs.Updates.Automation = "check"
	fb := &fakeUpdaterBackend{
		enabled: true,
		checkFn: func(context.Context) (*shellui.UpdateCandidate, error) {
			return &shellui.UpdateCandidate{Version: "0.2.3", Notes: "- Update notes"}, nil
		},
	}
	a.shell().Updater.Backend = fb

	for _, id := range []string{
		"client.update.check",
		"client.update.install",
		"client.update.accept",
		"client.update.accept_when_idle",
		"client.update.status",
		"client.update.set_automation",
		"client.update.set_channel",
	} {
		if !shortcutsui.Supported(id) {
			t.Fatalf("shortcutSupported(%q) = false, want true", id)
		}
	}

	// Execute client.update.check and verify app menu, fallback tray menu, and custom tray panel labels.
	appMenu := a.applicationMenu()
	checkMenuItem := appMenu.ItemByID("check-updates")
	if checkMenuItem == nil || checkMenuItem.Label != "Check for Updates…" {
		t.Fatalf("unexpected app menu update item: %#v", checkMenuItem)
	}
	trayMenu := a.shell().TrayMenu()
	trayUpdateItem := trayMenu.ItemByID("tray-check-updates")
	if trayUpdateItem == nil || trayUpdateItem.Label != "Check for Updates…" {
		t.Fatalf("unexpected tray menu update item: %#v", trayUpdateItem)
	}

	if !a.executeShortcut("client.update.check") {
		t.Fatal("executeShortcut(client.update.check) returned false")
	}
	pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseAvailable })

	// Transition to ready and check EN + zh-Hans live menu/tray labels + click relaunch.
	a.shell().Updater.Phase = shellui.UpdatePhaseReady
	a.shell().Updater.StagedVersion = "0.2.3"
	a.shell().UpdatePreferencesChanged()
	if checkMenuItem.Label != "Restart to Update…" {
		t.Fatalf("app menu label when ready = %q, want Restart to Update…", checkMenuItem.Label)
	}
	if got := a.shell().TrayMenu().ItemByID("tray-check-updates").Label; got != "Restart to Update…" {
		t.Fatalf("tray menu label when ready = %q, want Restart to Update…", got)
	}

	a.prefs.Interface.Language = "zh-Hans"
	a.shell().UpdatePreferencesChanged()
	if checkMenuItem.Label != "重启以完成更新…" {
		t.Fatalf("zh-Hans app menu label when ready = %q, want 重启以完成更新…", checkMenuItem.Label)
	}

	// Tray panel renders localized restart action and invokes relaunch when clicked.
	a.prefs.Interface.Language = "en"
	a.shell().UpdatePreferencesChanged()
	panelTester := testpreview.NewTester(t, a.shell().TrayPanelView, shellui.TrayPanelWidth, shellui.TrayPanelRootHeight)
	if _, ok := panelTester.AccessByRole(ui.RoleButton, "Restart to Update…"); !ok {
		t.Fatalf("tray panel missing Restart to Update… button: %v", panelTester.Texts())
	}
	if err := panelTester.Click("Restart to Update…"); err != nil {
		t.Fatalf("click tray Restart to Update…: %v", err)
	}
	_, _, relaunches := fb.counts()
	if relaunches != 1 {
		t.Fatalf("expected tray panel restart click to relaunch, got %d", relaunches)
	}

	// Verify status and set_channel shortcuts open Settings General -> Updates.
	if !a.executeShortcut("client.update.set_channel") || a.settings.Nav.Selected != settingsui.CategoryIndex("general") || a.settings.Nav.Subpage != "updates" {
		t.Fatalf("set_channel shortcut did not navigate to updates subpage: selected=%d subpage=%q", a.settings.Nav.Selected, a.settings.Nav.Subpage)
	}
}

func TestUpdaterSettingsUIAndPillAnimations(t *testing.T) {
	t.Run("settings_search_inline_card_subpage_and_locale_switch", func(t *testing.T) {
		a, q := setupIsolatedUpdaterApp(t)
		a.prefs.Updates.Automation = "check"
		fb := &fakeUpdaterBackend{
			enabled: true,
			checkFn: func(context.Context) (*shellui.UpdateCandidate, error) {
				return &shellui.UpdateCandidate{
					Version: "0.2.3",
					Notes:   "### Release Highlights\n- Native **MyGo** auto-updater\n- Instant pill status transitions",
					Date:    time.Date(2026, 11, 16, 1, 0, 0, 0, time.UTC),
				}, nil
			},
		}
		a.shell().Updater.Backend = fb

		// Search matches auto-update and 自动更新 in both locales.
		generalIdx := settingsui.CategoryIndex("general")
		st := settingsui.New(nil)
		st.Nav.Query = "auto-update"
		if !st.Matches(settingsui.Categories[generalIdx], a.msg()) {
			t.Fatal("expected settings search 'auto-update' to match General category")
		}
		a.prefs.Interface.Language = "zh-Hans"
		st.Nav.Query = "自动更新"
		if !st.Matches(settingsui.Categories[generalIdx], a.msg()) {
			t.Fatal("expected zh-Hans search '自动更新' to match General category")
		}
		a.prefs.Interface.Language = "en"

		// Open Updates subpage and verify full interactive flow.
		a.shell().OpenUpdateSettings()
		tt := testpreview.NewTester(t, a.settingsView, 900, 620)
		tt.Frame()
		if !tt.HasText("Updates") || !tt.HasText("Kong "+a.shell().AppVersion()) || !tt.HasText("Check for Updates") {
			t.Fatalf("updates subpage missing initial texts: %v", tt.Texts())
		}

		// Click Check for Updates -> Available + Release Notes + Skip + Download.
		click(t, tt, "Check for Updates")
		pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseAvailable })
		tt.Frame()
		if !tt.HasText("Release Notes — 0.2.3") || !tt.HasText("Skip This Version") || !tt.HasText("Download Update") {
			t.Fatalf("updates available UI missing notes/actions: %v", tt.Texts())
		}
		if !tt.HasText("Release Highlights") || !tt.HasText("Native MyGo auto-updater") {
			t.Fatalf("markdown release notes did not render expected content: %v", tt.Texts())
		}

		// Switch locale live to zh-Hans and confirm Settings card + active pill re-localize immediately.
		a.prefs.Interface.Language = "zh-Hans"
		a.shell().SyncUpdateActivityPill()
		tt.Frame()
		if !tt.HasText("软件更新") || !tt.HasText("跳过此版本") || !tt.HasText("下载更新") || !tt.HasText("更新说明 — 0.2.3") {
			t.Fatalf("zh-Hans live switch did not re-localize Updates card: %v", tt.Texts())
		}
		if a.shell().Notices.Toast == nil || !strings.Contains(a.shell().Notices.Toast.Title, "0.2.3") || a.shell().Notices.Toast.ActionLabel != "下载更新" {
			t.Fatalf("active pill did not re-localize to zh-Hans: %#v", a.shell().Notices.Toast)
		}

		// Switch back to EN and test Skip This Version -> Idle.
		a.prefs.Interface.Language = "en"
		a.shell().SyncUpdateActivityPill()
		tt.Frame()
		click(t, tt, "Skip This Version")
		tt.Frame()
		if a.prefs.Updates.SkippedVersion != "0.2.3" || a.shell().Updater.Phase != shellui.UpdatePhaseIdle {
			t.Fatalf("Skip This Version did not persist skipped version: %+v phase=%v", a.prefs.Updates, a.shell().Updater.Phase)
		}
		if !tt.HasText(a.msg().UpdatesVersionSkippedFmt("0.2.3")) {
			t.Fatalf("expected a skip confirmation toast, texts=%v", tt.Texts())
		}
	})

	t.Run("pill_toast_motion_and_reduce_motion_modes", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			motion       kit.MotionMode
			reduceMotion bool
		}{
			{name: "normal_motion", motion: kit.MotionSnappy, reduceMotion: false},
			{name: "animation_style_off", motion: kit.MotionOff, reduceMotion: false},
			{name: "reduce_motion", motion: kit.MotionSnappy, reduceMotion: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, q := setupIsolatedUpdaterApp(t)
				a.motion = int(tc.motion)
				a.prefs.Updates.Automation = "check"

				var releaseInstall func()
				fb := &fakeUpdaterBackend{
					enabled: true,
					checkFn: func(context.Context) (*shellui.UpdateCandidate, error) {
						return &shellui.UpdateCandidate{
							Version: "0.2.3",
							Notes:   "### What's New\n- Faster streaming timeline\n- Security fix",
						}, nil
					},
					installFn: func(ctx context.Context, _ *shellui.UpdateCandidate, progress func(downloaded, total int64)) error {
						ch := make(chan struct{})
						releaseInstall = func() { close(ch) }
						progress(45, 100)
						select {
						case <-ch:
						case <-ctx.Done():
							return ctx.Err()
						}
						progress(100, 100)
						return nil
					},
				}
				a.shell().Updater.Backend = fb

				tt := newTester(t, a)
				if tc.reduceMotion {
					tt.SetPreferences(ui.Preferences{ReduceMotion: true})
				}

				// 1. Checking (loading spinner) -> Available (disclosure expand/collapse + action).
				a.shell().CheckForUpdatesInteractive(nil)
				pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseAvailable })
				tt.Frame()
				tt.Advance(400 * time.Millisecond)
				tt.Frame()

				disclLabel := a.shell().Notices.Toast.Title + ". " + a.shell().Notices.Toast.Body
				disclBtn, ok := tt.AccessByRole(ui.RoleButton, disclLabel)
				if !ok {
					t.Fatalf("missing disclosure button %q", disclLabel)
				}
				tt.ClickAt(disclBtn.Bounds.X+disclBtn.Bounds.W/2, disclBtn.Bounds.Y+disclBtn.Bounds.H/2)
				tt.Advance(350 * time.Millisecond)
				tt.Frame()
				if !a.shell().Notices.Expanded {
					t.Fatal("expected pill disclosure click to expand release notes summary")
				}
				bodyRect, ok := tt.Find(a.shell().Notices.Toast.Body)
				if !ok || bodyRect.Y <= disclBtn.Bounds.Y {
					t.Fatalf("expected expanded pill body below header: discl=%+v body=%+v ok=%v", disclBtn.Bounds, bodyRect, ok)
				}

				// 2. Click Download Update -> progress ring + rolling digits (45%).
				click(t, tt, "Download Update")
				pumpMainQueueUntil(t, q, func() bool {
					return a.shell().Updater.Phase == shellui.UpdatePhaseDownloading && a.shell().Updater.ProgressPct == 45
				})
				tt.Frame()
				tt.Advance(350 * time.Millisecond)
				tt.Frame()
				if !tt.HasText("Downloading Kong 0.2.3") {
					t.Fatalf("missing downloading pill title: %v", tt.Texts())
				}

				// 3. Finish install -> Ready (Relaunch Now action).
				releaseInstall()
				pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseReady })
				tt.Frame()
				tt.Advance(350 * time.Millisecond)
				tt.Frame()
				if !tt.HasText("Kong 0.2.3 is ready") || !tt.HasText("Relaunch Now") {
					t.Fatalf("missing ready pill texts: %v", tt.Texts())
				}
				click(t, tt, "Relaunch Now")
				_, _, relaunches := fb.counts()
				if relaunches != 1 {
					t.Fatalf("expected pill Relaunch Now click to call Relaunch once, got %d", relaunches)
				}
			})
		}
	})

	t.Run("sidebar_footer_update_icon_lifecycle_and_motion", func(t *testing.T) {
		hasSidebarUpdateBtn := func(tt *testpreview.Tester) bool {
			for _, label := range []string{
				"Kong 0.2.3 available — Click to download",
				"Downloading Kong 0.2.3 (0%)",
				"Downloading Kong 0.2.3 (42%)",
				"Kong 0.2.3 ready — Click to restart and update",
				"Kong 0.2.3 download failed — Click to retry",
			} {
				if _, ok := tt.AccessByRole(ui.RoleButton, label); ok {
					return true
				}
			}
			return false
		}

		for _, tc := range []struct {
			name         string
			motion       kit.MotionMode
			reduceMotion bool
		}{
			{name: "normal_motion", motion: kit.MotionSnappy, reduceMotion: false},
			{name: "animation_style_off", motion: kit.MotionOff, reduceMotion: false},
			{name: "reduce_motion", motion: kit.MotionSnappy, reduceMotion: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, q := setupIsolatedUpdaterApp(t)
				a.motion = int(tc.motion)
				a.prefs.Updates.Automation = "check"

				var installMu sync.Mutex
				var failNext bool
				var releaseInstall func()
				fb := &fakeUpdaterBackend{
					enabled: true,
					checkFn: func(context.Context) (*shellui.UpdateCandidate, error) {
						return &shellui.UpdateCandidate{
							Version: "0.2.3",
							Notes:   "- Faster updates",
						}, nil
					},
					installFn: func(ctx context.Context, _ *shellui.UpdateCandidate, progress func(downloaded, total int64)) error {
						installMu.Lock()
						shouldFail := failNext
						failNext = false
						installMu.Unlock()
						if shouldFail {
							return errors.New("network timeout")
						}
						ch := make(chan struct{})
						installMu.Lock()
						releaseInstall = func() { close(ch) }
						installMu.Unlock()
						progress(42, 100)
						select {
						case <-ch:
						case <-ctx.Done():
							return ctx.Err()
						}
						progress(100, 100)
						return nil
					},
				}
				a.shell().Updater.Backend = fb

				tt := newTester(t, a)
				if tc.reduceMotion {
					tt.SetPreferences(ui.Preferences{ReduceMotion: true})
				}

				// Hidden in Idle, Checking, UpToDate.
				for _, ph := range []shellui.UpdatePhase{shellui.UpdatePhaseIdle, shellui.UpdatePhaseChecking, shellui.UpdatePhaseUpToDate} {
					a.shell().Updater.Phase = ph
					tt.Frame()
					if hasSidebarUpdateBtn(tt) {
						t.Fatalf("sidebar-update-btn must be hidden in phase %v", ph)
					}
				}

				// Check -> Available: appears to the left of Open Usage on the footer row.
				a.shell().CheckForUpdatesInteractive(nil)
				pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseAvailable })
				tt.Frame()
				tt.Advance(300 * time.Millisecond)
				tt.Frame()

				updBtn, ok := tt.AccessByRole(ui.RoleButton, "Kong 0.2.3 available — Click to download")
				if !ok {
					t.Fatalf("missing sidebar available button")
				}
				usageBtn, ok := tt.AccessByRole(ui.RoleButton, "Open Usage")
				if !ok {
					t.Fatalf("missing Open Usage footer button")
				}
				if updBtn.Bounds.X >= usageBtn.Bounds.X || updBtn.Bounds.Y != usageBtn.Bounds.Y {
					t.Fatalf("sidebar update button should sit immediately left of Open Usage: upd=%+v usage=%+v", updBtn.Bounds, usageBtn.Bounds)
				}

				// Skip hides button until re-checked.
				a.settings.Navigate(settingsui.CategoryIndex("general"))
				a.settings.NavigateSubpage("updates")
				ut := testpreview.NewTester(t, a.settingsView, 900, 620)
				ut.Frame()
				click(t, ut, "Skip This Version")
				tt.Frame()
				if hasSidebarUpdateBtn(tt) {
					t.Fatal("sidebar-update-btn should disappear after Skip This Version")
				}

				// Re-check -> Available, then click sidebar-update-btn to start download -> fail first -> Retry -> download 42%.
				installMu.Lock()
				failNext = true
				installMu.Unlock()
				a.shell().CheckForUpdatesInteractive(nil)
				pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseAvailable })
				tt.Frame()
				updBtn, ok = tt.AccessByRole(ui.RoleButton, "Kong 0.2.3 available — Click to download")
				if !ok {
					t.Fatal("missing sidebar available button before error test")
				}
				tt.ClickAt(updBtn.Bounds.X+updBtn.Bounds.W/2, updBtn.Bounds.Y+updBtn.Bounds.H/2)
				pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseError })
				tt.Frame()
				retryBtn, ok := tt.AccessByRole(ui.RoleButton, "Kong 0.2.3 download failed — Click to retry")
				if !ok {
					t.Fatal("missing sidebar retry button after install failure")
				}

				// Clicking retry starts real download to 42%.
				tt.ClickAt(retryBtn.Bounds.X+retryBtn.Bounds.W/2, retryBtn.Bounds.Y+retryBtn.Bounds.H/2)
				pumpMainQueueUntil(t, q, func() bool {
					return a.shell().Updater.Phase == shellui.UpdatePhaseDownloading && a.shell().Updater.ProgressPct == 42
				})
				tt.Frame()
				tt.Advance(300 * time.Millisecond)
				tt.Frame()
				dlBtn, ok := tt.AccessByRole(ui.RoleButton, "Downloading Kong 0.2.3 (42%)")
				if !ok {
					t.Fatal("missing sidebar downloading (42%) button")
				}

				// Clicking while downloading opens Settings -> updates without cancelling install.
				tt.ClickAt(dlBtn.Bounds.X+dlBtn.Bounds.W/2, dlBtn.Bounds.Y+dlBtn.Bounds.H/2)
				if a.shell().Updater.Phase != shellui.UpdatePhaseDownloading || a.settings.Nav.Subpage != "updates" {
					t.Fatalf("expected click during download to open updates settings without cancelling: phase=%v subpage=%q", a.shell().Updater.Phase, a.settings.Nav.Subpage)
				}

				// Live locale switch to zh-Hans updates label while downloading.
				a.prefs.Interface.Language = "zh-Hans"
				tt.Frame()
				if _, ok := tt.AccessByRole(ui.RoleButton, "正在下载 Kong 0.2.3（42%）"); !ok {
					t.Fatal("sidebar downloading button did not re-localize live to zh-Hans")
				}

				// Finish install -> Ready -> confirm zh-Hans ready label -> back to EN -> clear pill -> click relaunches.
				installMu.Lock()
				rel := releaseInstall
				installMu.Unlock()
				rel()
				pumpMainQueueUntil(t, q, func() bool { return a.shell().Updater.Phase == shellui.UpdatePhaseReady })
				tt.Frame()
				if _, ok := tt.AccessByRole(ui.RoleButton, "Kong 0.2.3 已就绪，点击立即重启更新"); !ok {
					t.Fatal("sidebar ready button missing zh-Hans label")
				}

				a.prefs.Interface.Language = "en"
				a.shell().ClearActivity(shellui.UpdatePillID)
				tt.Frame()
				readyBtn, ok := tt.AccessByRole(ui.RoleButton, "Kong 0.2.3 ready — Click to restart and update")
				if !ok {
					t.Fatal("sidebar ready button should stay visible after dismissing toast pill")
				}
				tt.ClickAt(readyBtn.Bounds.X+readyBtn.Bounds.W/2, readyBtn.Bounds.Y+readyBtn.Bounds.H/2)
				_, _, relaunches := fb.counts()
				if relaunches != 1 {
					t.Fatalf("expected sidebar ready click to call Relaunch once, got %d", relaunches)
				}
			})
		}
	})
}

func TestUpdaterRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	savePNG := func(name string, tt *testpreview.Tester) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	a, _ := setupIsolatedUpdaterApp(t)
	a.shell().Updater.Backend = &fakeUpdaterBackend{enabled: true}
	a.shell().OpenUpdateSettings()
	st := testpreview.NewTester(t, a.settingsView, 900, 620)
	savePNG("updater-settings-idle-light.png", st)

	a.shell().Updater.Phase = shellui.UpdatePhaseAvailable
	a.shell().Updater.AvailableVersion = "0.2.3"
	a.shell().Updater.ReleaseNotes = "### What's New in 0.2.3\n- Automatic signed updates via `kong-releases`\n- Interactive status pill progress & release notes\n- `Accept when idle` avoids interrupting active turns"
	a.shell().Updater.Candidate = &shellui.UpdateCandidate{Version: "0.2.3", Notes: a.shell().Updater.ReleaseNotes}
	savePNG("updater-settings-available-notes-light.png", st)

	a.prefs.Interface.Language = "zh-Hans"
	savePNG("updater-settings-available-zh.png", st)

	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	st.SetDark(true)
	a.shell().Updater.Phase = shellui.UpdatePhaseReady
	a.shell().Updater.StagedVersion = "0.2.3"
	savePNG("updater-settings-ready-dark.png", st)

	// Pill renders on main window canvas across Available, Downloading (64%), and Ready states.
	pa, _ := setupIsolatedUpdaterApp(t)
	pa.motion = int(kit.MotionOff)
	pa.shell().Updater.Backend = &fakeUpdaterBackend{enabled: true}
	pa.settings.Navigate(settingsui.CategoryIndex("general"))
	pa.settings.NavigateSubpage("updates")
	pt := newTester(t, pa)

	pa.shell().Updater.Phase = shellui.UpdatePhaseAvailable
	pa.shell().Updater.AvailableVersion = "0.2.3"
	pa.shell().Updater.ReleaseNotes = "- Signed release updates\n- Faster scroll physics"
	pa.shell().ShowUpdateStatus()
	pa.shell().Notices.Mu.Lock()
	pa.shell().Notices.Expanded = true
	pa.shell().Notices.Mu.Unlock()
	savePNG("updater-pill-available.png", pt)

	pa.shell().Notices.Mu.Lock()
	pa.shell().Notices.Expanded = false
	pa.shell().Notices.Mu.Unlock()
	pa.shell().Updater.Phase = shellui.UpdatePhaseDownloading
	pa.shell().Updater.ProgressPct = 64
	pa.shell().ShowUpdateStatus()
	savePNG("updater-pill-downloading.png", pt)

	pa.shell().Updater.Phase = shellui.UpdatePhaseReady
	pa.shell().Updater.StagedVersion = "0.2.3"
	pa.shell().ShowUpdateStatus()
	savePNG("updater-pill-ready.png", pt)

	// Sidebar bottom-right update icon across Available, Downloading (64%), Ready (pill dismissed), Error, and Dark mode.
	sa, _ := setupIsolatedUpdaterApp(t)
	sa.motion = int(kit.MotionOff)
	sa.shell().Updater.Backend = &fakeUpdaterBackend{enabled: true}
	stMain := newTester(t, sa)

	sa.shell().Updater.Phase = shellui.UpdatePhaseAvailable
	sa.shell().Updater.AvailableVersion = "0.2.3"
	sa.shell().ClearActivity(shellui.UpdatePillID)
	savePNG("updater-sidebar-available-light.png", stMain)

	sa.shell().Updater.Phase = shellui.UpdatePhaseDownloading
	sa.shell().Updater.ProgressPct = 64
	savePNG("updater-sidebar-downloading-light.png", stMain)

	sa.shell().Updater.Phase = shellui.UpdatePhaseReady
	sa.shell().Updater.StagedVersion = "0.2.3"
	sa.shell().ClearActivity(shellui.UpdatePillID)
	savePNG("updater-sidebar-ready-light.png", stMain)

	sa.shell().Updater.Phase = shellui.UpdatePhaseError
	sa.shell().Updater.ErrKind = shellui.UpdateErrInstall
	sa.shell().Updater.Candidate = &shellui.UpdateCandidate{Version: "0.2.3"}
	savePNG("updater-sidebar-retry-light.png", stMain)

	sa.prefs.Interface.Scheme = 2
	stMain.SetDark(true)
	sa.shell().Updater.Phase = shellui.UpdatePhaseDownloading
	sa.shell().Updater.ProgressPct = 64
	savePNG("updater-sidebar-downloading-dark.png", stMain)

	sa.shell().Updater.Phase = shellui.UpdatePhaseReady
	sa.shell().Updater.StagedVersion = "0.2.3"
	savePNG("updater-sidebar-ready-dark.png", stMain)
}
