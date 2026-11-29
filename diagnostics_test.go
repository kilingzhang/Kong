package main

import (
	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/redact"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/resourcediag"
	"kong/internal/testpreview"
	"kong/locales"
)

func TestDiagnosticResourceLogUsageAndClearRespectAllowlist(t *testing.T) {
	stateDir := t.TempDir()
	a := newApp()
	a.server.cfg.StateDir = stateDir
	a.prefs.Developer.Enabled = false
	resourceDir := filepath.Join(stateDir, "resource-diagnostics")
	if err := os.Mkdir(resourceDir, 0700); err != nil {
		t.Fatal(err)
	}
	const record = "{}\n"
	names := []string{"server.jsonl", "server.previous.jsonl", "ui.jsonl", "ui.previous.jsonl", "unrelated.jsonl"}
	knownCount := len(names) - 1
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(resourceDir, name), []byte(record), 0600); err != nil {
			t.Fatal(err)
		}
	}
	expired := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(filepath.Join(resourceDir, "ui.previous.jsonl"), expired, expired); err != nil {
		t.Fatal(err)
	}
	if bytes, count := diagnosticsUsage(stateDir); bytes != int64(knownCount*len(record)) || count != knownCount {
		t.Fatalf("expected usage for all four known files, got %d bytes in %d files", bytes, count)
	}
	if files := resourcediag.Files(stateDir); len(files) != knownCount-1 {
		t.Fatalf("export included an expired or unrelated resource log: %v", files)
	}
	if removed := a.clearDiagnosticLogs(); removed != knownCount {
		t.Fatalf("clear removed %d files, want %d", removed, knownCount)
	}
	if bytes, count := diagnosticsUsage(stateDir); bytes != 0 || count != 0 {
		t.Fatalf("expected cleared resource usage, got %d bytes in %d files", bytes, count)
	}
	if data, err := os.ReadFile(filepath.Join(resourceDir, "unrelated.jsonl")); err != nil || string(data) != record {
		t.Fatalf("clear modified an unrelated log: %q, %v", data, err)
	}

	linkedStateDir := t.TempDir()
	a.server.cfg.StateDir = linkedStateDir
	if err := os.WriteFile(filepath.Join(resourceDir, "ui.jsonl"), []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(resourceDir, filepath.Join(linkedStateDir, "resource-diagnostics")); err != nil {
		if errors.Is(err, os.ErrPermission) {
			t.Skipf("creating a directory symlink is unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if bytes, count := diagnosticsUsage(linkedStateDir); bytes != 0 || count != 0 {
		t.Fatalf("usage traversed a linked directory: %d bytes in %d files", bytes, count)
	}
	if removed := a.clearDiagnosticLogs(); removed != 0 {
		t.Fatalf("clear traversed a linked directory and removed %d files", removed)
	}
	if data, err := os.ReadFile(filepath.Join(resourceDir, "ui.jsonl")); err != nil || string(data) != record {
		t.Fatalf("clear modified a file through a linked directory: %q, %v", data, err)
	}
}

func TestDiagnosticBundleRecoversStalledUIAfterKill(t *testing.T) {
	const helperEnv = "KONG_TEST_UI_DISPATCH_HELPER"
	if os.Getenv(helperEnv) == "1" {
		a := newApp()
		a.winLifecycle.runtimeReady = true
		a.subsystems.uiDispatch.evidence.stateDir = os.Getenv("KONG_STATE_DIR")
		stalled := make(chan struct{})
		a.subsystems.uiDispatch.runOnMain = func(func()) { <-stalled }
		defer close(stalled)
		a.postHubUIUpdate(func() { t.Error("blocked update unexpectedly executed") })
		<-time.After(15 * time.Second)
		t.Fatal("parent did not terminate the stalled helper")
	}

	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDiagnosticBundleRecoversStalledUIAfterKill$")
	cmd.Dir = root
	cmd.Env = []string{
		"CI=true", "HOME=" + root, "USERPROFILE=" + root, "XDG_CONFIG_HOME=" + root,
		"KONG_STATE_DIR=" + stateDir, "KONG_PREFERENCES_PATH=" + filepath.Join(stateDir, "preferences.json"),
		helperEnv + "=1",
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	resourceDir := filepath.Join(stateDir, "resource-diagnostics")
	pending := waitForUIDispatchRecord(t, filepath.Join(resourceDir, "ui.jsonl"), "pending", 5*time.Second)
	if pending.PID != cmd.Process.Pid || pending.Kind != "ui_dispatch" || pending.PendingUpdates != 1 ||
		pending.PendingWaitMS < uiDispatchSlowWait.Milliseconds() || pending.MaxWaitMS != 0 {
		t.Fatalf("unexpected stalled helper record: %+v", pending)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exitErr *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exitErr) {
		t.Fatalf("expected a terminated helper process, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(resourceDir, "other.log"), []byte("unrelated log\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "bundle.zip")
	a := newApp()
	a.diag.hostProbed = true
	a.diag.osVersion = "test"
	if err := a.writeDiagnosticBundleZip(dst, diagnosticAppSnapshot{CapturedAt: time.Now(), StateDir: stateDir}); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var resourceFiles []string
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "resource-diagnostics/") {
			resourceFiles = append(resourceFiles, f.Name)
		}
	}
	if len(resourceFiles) != 1 || resourceFiles[0] != "resource-diagnostics/ui.jsonl" {
		t.Fatalf("unexpected resource files: %v", resourceFiles)
	}
	entry, err := zr.Open(resourceFiles[0])
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	var record uiDispatchRecord
	if err := json.NewDecoder(entry).Decode(&record); err != nil || record != pending {
		t.Fatalf("unexpected diagnostic record: %+v, %v", record, err)
	}
}

func TestControlRPCDiagnosticOmitsRawError(t *testing.T) {
	logFile, err := os.Create(filepath.Join(t.TempDir(), "client.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	var a app
	a.diag.logFile = logFile
	a.diag.enabled.Store(true)
	const rawError = "provider error contains request content"
	a.recordControlFailure(localServerID, kongrpc.ClientFailure{
		Method: "agent.sidechat.create", Stage: "response_error",
		RequestID: "17", ClientID: "client-42", Duration: time.Second,
		Err: kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, rawError),
	})
	data, err := os.ReadFile(logFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatalf("invalid JSON diagnostic: %v", err)
	}
	if event["category"] != "control_rpc" || event["event"] != "request_failed" ||
		event["method"] != "agent.sidechat.create" || event["stage"] != "response_error" ||
		event["request_id"] != "17" || event["client_id"] != "client-42" ||
		event["code"] != kongproto.ErrCodeBadRequest || event["status"] != float64(400) {
		t.Fatalf("missing RPC fields: %+v", event)
	}
	if strings.Contains(string(data), rawError) {
		t.Fatal("diagnostic included the raw RPC error body")
	}
}

func TestDiagnosticLoggingGateCollectionAndBundleExport(t *testing.T) {
	tmpRoot := t.TempDir()
	fakeHome := filepath.Join(tmpRoot, "Users", "alice-secret")
	stateDir := filepath.Join(fakeHome, "Library", "Application Support", "Kong")
	prefPath := filepath.Join(stateDir, "preferences.json")
	crashDir := filepath.Join(fakeHome, "Library", "Logs", "DiagnosticReports")
	if err := os.MkdirAll(crashDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)
	t.Setenv("KONG_STATE_DIR", stateDir)
	t.Setenv("KONG_PREFERENCES_PATH", prefPath)

	gw := newFakeGateway("host:diag-gate")
	gw.bootstrap.MeshProfile.Developer.Enabled = false

	a := newApp()
	a.server.cfg.StateDir = stateDir
	a.diag.crashDir = crashDir
	a.setTestGateway(gw)
	defer a.closeDiagnostics()

	if a.prefs.Developer.Enabled {
		t.Fatal("expected diagnostic logging to stay off when MeshProfile disables it")
	}

	// Render both main view and Logs & Diagnostics settings while diagnostic logging is OFF:
	// zero diagnostic files may be created.
	ttMain := newTester(t, a)
	a.settings.Navigate(logsCategoryIndex())
	a.settings.NavigateSubpage("system_advanced")
	ttSettings := testpreview.NewTester(t, a.settingsView, 900, 900)
	ttMain.Frame()
	ttSettings.Frame()
	for range 6 {
		if info, ok := ttSettings.AccessByRole(ui.RoleButton, "Export Bundle…"); ok && info.Bounds.Y >= 40 && info.Bounds.Y+info.Bounds.H <= 575 {
			break
		}
		ttSettings.Scroll(500, 300, 0, 500)
		ttSettings.Frame()
	}

	diagLogPath := filepath.Join(stateDir, "diagnostics", "client.log")
	if _, err := os.Stat(diagLogPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no diagnostic log when Developer mode is disabled, stat err=%v", err)
	}

	// Export Bundle button must be disabled when Developer mode is OFF.
	expBtn, ok := ttSettings.AccessByRole(ui.RoleButton, "Export Bundle…")
	if !ok || !expBtn.Disabled {
		t.Fatalf("expected Export Bundle… button disabled when Developer mode is off: ok=%v info=%+v", ok, expBtn)
	}
	a.exportDiagnosticsInteractive()
	if a.diag.lastExportPath != "" {
		t.Fatalf("exportDiagnosticsInteractive must not run while Developer mode is off")
	}

	// Toggle diagnostic logging ON via UI switch.
	swInfo, ok := ttSettings.AccessByRole(ui.RoleSwitch, "Diagnostic logging")
	if !ok {
		// Fallback to checkbox role if SwitchBase exposes RoleCheckBox in current MyGo build.
		swInfo, ok = ttSettings.AccessByRole(ui.RoleCheckBox, "Diagnostic logging")
	}
	if !ok {
		t.Fatalf("missing Diagnostic logging switch in Settings -> Logs & Diagnostics")
	}
	ttSettings.ClickAt(swInfo.Bounds.X+swInfo.Bounds.W/2, swInfo.Bounds.Y+swInfo.Bounds.H/2)
	ttSettings.Advance(300 * time.Millisecond)
	ttSettings.Frame()
	ttMain.Frame()

	if !a.prefs.Developer.Enabled {
		t.Fatal("clicking Diagnostic logging switch did not enable diagnostic logging")
	}

	// Reload preferences in a second app instance to confirm persistence.
	reloadedPrefs, err := readPreferences(prefPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reloadedPrefs.Developer.Enabled {
		t.Fatal("Developer.Enabled was not persisted to preferences.json")
	}

	logBytes1, err := os.ReadFile(diagLogPath)
	if err != nil {
		t.Fatalf("expected client.log to be created when Developer mode is turned on: %v", err)
	}
	if !strings.Contains(string(logBytes1), `"collection_started"`) || !strings.Contains(string(logBytes1), `"state_changed"`) {
		t.Fatalf("expected collection_started and render state_changed in client.log:\n%s", string(logBytes1))
	}

	// Steady-state frames must NOT write duplicate render state entries (0 idle log spam).
	sizeBeforeIdle := len(logBytes1)
	for range 5 {
		ttMain.Frame()
	}
	logBytesIdle, err := os.ReadFile(diagLogPath)
	if err != nil {
		t.Fatal(err)
	}
	// Allow async host_environment one-shot to land, then check steady frames again.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(diagLogPath)
		if strings.Contains(string(b), `"host_environment"`) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	logBytesAfterProbe, _ := os.ReadFile(diagLogPath)
	sizeSteady := len(logBytesAfterProbe)
	for range 5 {
		ttMain.Frame()
	}
	logBytesSteadyAfter, _ := os.ReadFile(diagLogPath)
	_ = sizeBeforeIdle
	_ = logBytesIdle
	if len(logBytesSteadyAfter) != sizeSteady {
		t.Fatalf("steady frames wrote unexpected log entries: grew from %d to %d bytes", sizeSteady, len(logBytesSteadyAfter))
	}

	// Changing material from Classic to Glass logs a render transition.
	a.material = 0
	ttMain.Frame()
	logBytesGlass, _ := os.ReadFile(diagLogPath)
	if len(logBytesGlass) <= sizeSteady || !strings.Contains(string(logBytesGlass), `"material":"glass"`) {
		t.Fatalf("expected material change to glass to be recorded in client.log:\n%s", string(logBytesGlass))
	}

	// Seed realistic state files, server log, crash reports, and sensitive session data to verify redaction.
	a.prefs.Terminal.CustomShell = filepath.Join(fakeHome, "bin", "zsh")
	cfg, _ := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err := os.MkdirAll(filepath.Dir(cfg.LogPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.LogPath(), []byte("2026/11/16 server listening "+fakeHome+"/Library/Application Support/Kong/server.sock\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "window-state.json"), []byte(`{"main":{"w":1360,"h":840}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stateDir, "creation"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "creation", "active.json"), []byte(`{"active_slot":"factory"}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Recent Kong crash + old Kong crash + unrelated app crash.
	recentCrash := filepath.Join(crashDir, "Kong-2026-11-16.ips")
	if err := os.WriteFile(recentCrash, []byte("crash path: "+fakeHome+"/Kong\n"), 0600); err != nil {
		t.Fatal(err)
	}
	oldCrash := filepath.Join(crashDir, "Kong-2020-01-01.ips")
	if err := os.WriteFile(oldCrash, []byte("stale crash"), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-30 * 24 * time.Hour)
	_ = os.Chtimes(oldCrash, oldTime, oldTime)
	_ = os.WriteFile(filepath.Join(crashDir, "Safari-2026-11-16.ips"), []byte("other app"), 0600)

	// Seed a session containing sensitive user prompt/code/path that MUST NOT leak into bundle.
	secretProjPath := filepath.Join(fakeHome, "SecretCustomerProject")
	a.agent.index.Projects = []agentproto.Project{
		{ID: "proj-1", Name: "SecretCustomerProject", RootPath: secretProjPath},
	}
	diagBugSess := agentproto.Session{
		ID:        "sess-render-bug-1",
		ProjectID: "proj-1",
		Title:     "PRIVATE_SESSION_TITLE_DO_NOT_EXPORT",
		UserSelection: agentproto.ExecutionProfile{
			ID:     agentproto.ProfileSlotInherit,
			Driver: agentproto.DriverCodex,
			Model:  "gpt-5.4",
		},
		Status:    "error",
		LastError: "failed reading " + secretProjPath + "/secret.env",
	}
	diagBugSess.SetActiveNativeThreadID("019a8888-1111-2222-3333-444455556666")
	a.agent.index.Sessions = []agentproto.Session{diagBugSess}
	sv := a.agent.ensureSessionView("sess-render-bug-1")
	sv.hydration.hydrated = true
	sv.items = []*agentRenderItem{
		{ID: "it-1", Kind: "user", Text: "TOP_SECRET_USER_PROMPT_999"},
		{ID: "it-2", Kind: "command", Command: "cat secret.env", Output: "SECRET_TOKEN_XYZ_987"},
		{ID: "it-3", Kind: "assistant", Text: "Here is your secret"},
	}

	outZip := filepath.Join(tmpRoot, "exported", "diag-bundle.zip")
	var dialogCalled bool
	a.diag.saveDialog = func(opts mygo.SaveDialogOptions) (string, error) {
		dialogCalled = true
		if opts.Title == "" || len(opts.Filters) == 0 {
			t.Fatalf("unexpected SaveDialogOptions: %+v", opts)
		}
		return outZip, nil
	}
	var revealedPath string
	a.diag.revealInPlace = func(p string) {
		revealedPath = p
	}

	ttSettings.Frame()
	if err := ttSettings.Click("Export Bundle…"); err != nil {
		t.Fatalf("Click Export Bundle… failed: %v", err)
	}
	ttSettings.Frame()
	if !dialogCalled || a.diag.lastExportPath != outZip {
		t.Fatalf("expected bundle export to save %q, got called=%v last=%q", outZip, dialogCalled, a.diag.lastExportPath)
	}
	if !ttSettings.HasText("Saved diag-bundle.zip") {
		t.Fatal("expected Saved diag-bundle.zip subtitle after export")
	}
	if err := ttSettings.Click("Reveal in Finder"); err != nil {
		t.Fatalf("Click Reveal in Finder failed: %v", err)
	}
	if revealedPath != outZip {
		t.Fatalf("Reveal in Finder got %q, want %q", revealedPath, outZip)
	}

	// Inspect ZIP archive entries and enforce strict privacy redaction.
	zr, err := zip.OpenReader(outZip)
	if err != nil {
		t.Fatalf("open exported zip: %v", err)
	}
	defer zr.Close()

	files := make(map[string]string)
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		files[zf.Name] = text
		for _, forbidden := range []string{
			"alice-secret",
			"SecretCustomerProject",
			"PRIVATE_SESSION_TITLE_DO_NOT_EXPORT",
			"TOP_SECRET_USER_PROMPT_999",
			"SECRET_TOKEN_XYZ_987",
		} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("zip entry %q leaked sensitive string %q:\n%s", zf.Name, forbidden, text)
			}
		}
	}

	for _, required := range []string{
		"summary.json",
		"preferences.sanitized.json",
		"sessions.sanitized.json",
		"window-state.json",
		"creation/active.json",
		"logs/client.log",
		"logs/server.log",
		"crashes/Kong-2026-11-16.ips",
	} {
		if _, ok := files[required]; !ok {
			t.Fatalf("missing required zip entry %q; got keys=%v", required, keysOfMap(files))
		}
	}
	if _, ok := files["crashes/Kong-2020-01-01.ips"]; ok {
		t.Fatal("stale crash report older than 7 days must not be included")
	}
	if _, ok := files["crashes/Safari-2026-11-16.ips"]; ok {
		t.Fatal("other application crash report must not be included")
	}

	// Verify sessions.sanitized.json has both session_id, thread_id, copy_id, and item_kind_counts.
	var sessDoc struct {
		Count    int                  `json:"count"`
		Sessions []diagSessionSummary `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(files["sessions.sanitized.json"]), &sessDoc); err != nil {
		t.Fatalf("unmarshal sessions.sanitized.json: %v", err)
	}
	if sessDoc.Count != 1 || len(sessDoc.Sessions) != 1 {
		t.Fatalf("unexpected session count in bundle: %+v", sessDoc)
	}
	gotSess := sessDoc.Sessions[0]
	if gotSess.SessionID != "sess-render-bug-1" ||
		gotSess.ThreadID != "019a8888-1111-2222-3333-444455556666" ||
		gotSess.CopyID != "019a8888-1111-2222-3333-444455556666" ||
		gotSess.ItemCount != 3 ||
		gotSess.ItemKindCounts["command"] != 1 {
		t.Fatalf("unexpected sanitized session metadata: %+v", gotSess)
	}
	if !strings.Contains(gotSess.LastError, "<project:proj-1>/secret.env") {
		t.Fatalf("expected project path redacted in last_error: %q", gotSess.LastError)
	}

	// Copy Debug Info button writes summary and reverts ✓ Copied timer cleanly.
	if err := ttSettings.Click("Copy Debug Info"); err != nil {
		t.Fatalf("Click Copy Debug Info failed: %v", err)
	}
	ttSettings.Frame()
	if !strings.Contains(ttSettings.Clipboard(), "Diagnostic Logging true") || !strings.Contains(ttSettings.Clipboard(), "Appearance Glass") {
		t.Fatalf("unexpected debug summary clipboard: %q", ttSettings.Clipboard())
	}
	if !ttSettings.HasText("✓ Copied") {
		t.Fatal("expected ✓ Copied feedback label on Copy Debug Info")
	}
	ttSettings.Advance(1500 * time.Millisecond)
	ttSettings.Frame()
	if ttSettings.HasText("✓ Copied") {
		t.Fatal("expected ✓ Copied feedback to revert after timer")
	}

	// Live switch to zh-Hans and test Animation Style: Off / Reduce Motion + error re-translation.
	a.motion = int(kit.MotionOff)
	ttSettings.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.diag.saveDialog = func(mygo.SaveDialogOptions) (string, error) {
		return "", errors.New("disk full")
	}
	a.exportDiagnosticsInteractive()
	a.setLanguage("zh-Hans")
	ttSettings.Frame()
	if !ttSettings.HasText("诊断日志") || !ttSettings.HasText("诊断包") || !ttSettings.HasText("导出诊断包失败：disk full") {
		t.Fatalf("expected live zh-Hans re-translation on Developer settings, texts=%v", ttSettings.Texts())
	}

	// Turn Developer mode OFF and verify subsequent state changes do NOT append to client.log.
	a.setDeveloperMode(false)
	ttSettings.Frame()
	afterStopBytes, err := os.ReadFile(diagLogPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterStopBytes), `"collection_stopped"`) {
		t.Fatalf("expected collection_stopped in client.log:\n%s", string(afterStopBytes))
	}
	stoppedSize := len(afterStopBytes)
	a.material = 1
	ttMain.Frame()
	finalBytes, _ := os.ReadFile(diagLogPath)
	if len(finalBytes) != stoppedSize {
		t.Fatalf("expected 0 writes after disabling Developer mode, grew from %d to %d", stoppedSize, len(finalBytes))
	}
}

func TestSessionContextMenuCopySessionIDAcrossAllSurfaces(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	nowMs := time.Now().UnixMilli()
	pinnedTs := nowMs - 2000
	settledTs := nowMs - 1000
	archivedTs := nowMs - 500

	a.agent.index.Projects = []agentproto.Project{
		{ID: "proj-alpha", Name: "alpha", RootPath: "/tmp/alpha"},
	}
	testThreadBindings := func(tid string) []agentproto.ProviderThreadBinding {
		if tid == "" {
			return nil
		}
		return []agentproto.ProviderThreadBinding{{
			Ref:                "pt-1",
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			NativeThreadID:     tid,
		}}
	}
	a.agent.index.Sessions = []agentproto.Session{
		{
			ID:              "sess-active-1",
			ProjectID:       "proj-alpha",
			ProviderThreads: testThreadBindings("019a1111-aaaa-bbbb-cccc-000000000001"),
			ActiveThreadRef: "pt-1",
			Title:           "Main Render Session",
			Status:          "idle",
			CreatedAt:       nowMs - 5000,
			UpdatedAt:       nowMs - 5000,
		},
		{
			ID:        "sess-draft-local",
			ProjectID: "proj-alpha",
			Title:     "Draft Local Session",
			Status:    "idle",
			PinnedAt:  &pinnedTs,
			CreatedAt: nowMs - 4000,
			UpdatedAt: nowMs - 4000,
		},
		{
			ID:              "sess-recent-3",
			ProjectID:       "proj-alpha",
			ProviderThreads: testThreadBindings("019a3333-aaaa-bbbb-cccc-000000000003"),
			ActiveThreadRef: "pt-1",
			Title:           "Recent Session",
			Status:          "idle",
			CreatedAt:       nowMs - 3000,
			UpdatedAt:       nowMs - 3000,
		},
		{
			ID:              "sess-settled-4",
			ProjectID:       "proj-alpha",
			ProviderThreads: testThreadBindings("019a4444-aaaa-bbbb-cccc-000000000004"),
			ActiveThreadRef: "pt-1",
			Title:           "Settled Session",
			SettledAt:       &settledTs,
			Status:          "idle",
			CreatedAt:       nowMs - 2000,
			UpdatedAt:       nowMs - 2000,
		},
	}
	a.agent.index.ArchivedSessions = []agentproto.Session{
		{
			ID:              "sess-archived-5",
			ProjectID:       "proj-alpha",
			ProviderThreads: testThreadBindings("019a5555-aaaa-bbbb-cccc-000000000005"),
			ActiveThreadRef: "pt-1",
			Title:           "Archived Session",
			ArchivedAt:      &archivedTs,
			Status:          "idle",
			CreatedAt:       nowMs - 6000,
			UpdatedAt:       nowMs - 6000,
		},
	}
	a.agent.sidebarShelves.settledExpanded = true

	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	rightClickByText := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing session label %q in view (texts=%v)", label, tt.Texts())
		}
		tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
	}

	// 1. Main session row with upstream ThreadID -> copies ThreadID.
	rightClickByText("Main Render Session")
	for _, item := range tt.Menu() {
		if strings.Contains(item, "Section") {
			t.Fatalf("session context menu must not contain section actions, got %v", tt.Menu())
		}
	}
	if err := tt.ChooseMenuItem("Copy Session ID"); err != nil {
		t.Fatalf("Main Render Session Copy Session ID failed: %v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != "019a1111-aaaa-bbbb-cccc-000000000001" {
		t.Fatalf("clipboard = %q, want 019a1111-aaaa-bbbb-cccc-000000000001", got)
	}

	// 2. Pinned unstarted session without ThreadID -> falls back to local sess.ID.
	rightClickByText("Draft Local Session")
	if err := tt.ChooseMenuItem("Copy Session ID"); err != nil {
		t.Fatalf("Draft Local Session Copy Session ID failed: %v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != "sess-draft-local" {
		t.Fatalf("clipboard = %q, want sess-draft-local", got)
	}

	// 3. Regular recents session row.
	rightClickByText("Recent Session")
	if err := tt.ChooseMenuItem("Copy Session ID"); err != nil {
		t.Fatalf("Recent Session Copy Session ID failed: %v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != "019a3333-aaaa-bbbb-cccc-000000000003" {
		t.Fatalf("clipboard = %q, want 019a3333-aaaa-bbbb-cccc-000000000003", got)
	}

	// 4. Settled drawer session row.
	rightClickByText("Settled Session")
	if err := tt.ChooseMenuItem("Copy Session ID"); err != nil {
		t.Fatalf("Settled Session Copy Session ID failed: %v", err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != "019a4444-aaaa-bbbb-cccc-000000000004" {
		t.Fatalf("clipboard = %q, want 019a4444-aaaa-bbbb-cccc-000000000004", got)
	}

	// 5. Archived settings row (in zh-Hans too!).
	a.setLanguage("zh-Hans")
	tt.Frame()
	archiveSettingsTester := testpreview.NewTester(t, a.settingsView, 900, 580)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("archive")
	archiveSettingsTester.Frame()
	archivedRow, ok := archiveSettingsTester.Find("Archived Session")
	if !ok {
		t.Fatalf("missing archived settings row (texts=%v)", archiveSettingsTester.Texts())
	}
	archiveSettingsTester.RightClickAt(archivedRow.X+archivedRow.W/2, archivedRow.Y+archivedRow.H/2)
	archiveSettingsTester.Frame()
	if err := archiveSettingsTester.ChooseMenuItem(locales.In("zh-Hans").AgentCopySessionID()); err != nil {
		t.Fatalf("Archived Session Copy Session ID (zh-Hans) failed: %v", err)
	}
	archiveSettingsTester.Frame()
	if got := archiveSettingsTester.Clipboard(); got != "019a5555-aaaa-bbbb-cccc-000000000005" {
		t.Fatalf("clipboard = %q, want 019a5555-aaaa-bbbb-cccc-000000000005", got)
	}

	// 6. Searching by pasted Session ID in sidebar search finds the session!
	a.agent.searchQuery = "019a3333-aaaa"
	tt.Frame()
	matches := a.agentMatchingSessions(a.agent.searchQuery)
	if len(matches) != 1 || matches[0].ID != "sess-recent-3" {
		t.Fatalf("expected sidebar search by ThreadID to match sess-recent-3, got %+v", matches)
	}

	// 7. Quick Palette (Cmd+K) session row right-click also supports Copy Session ID.
	a.agent.searchQuery = ""
	a.setLanguage("en")
	a.openQuickPalette(false)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleOption && info.Name == "Main Render Session" {
			tt.RightClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			if err := tt.ChooseMenuItem("Copy Session ID"); err != nil {
				t.Fatalf("Palette session Copy Session ID failed: %v", err)
			}
			tt.Frame()
			if got := tt.Clipboard(); got != "019a1111-aaaa-bbbb-cccc-000000000001" {
				t.Fatalf("palette clipboard = %q", got)
			}
			break
		}
	}
}

func TestDiagnosticsAndSessionCopyRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	savePNG := func(name string, tt *testpreview.Tester) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	tmp := t.TempDir()
	t.Setenv("KONG_STATE_DIR", tmp)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(tmp, "preferences.json"))

	a := newApp()
	a.server.cfg.StateDir = tmp
	defer a.closeDiagnostics()

	a.settings.Navigate(logsCategoryIndex())
	ttDev := testpreview.NewTester(t, a.settingsView, 900, 580)
	ttDev.Scroll(500, 300, 0, 500)
	savePNG("developer-diagnostics-off-en", ttDev)

	a.setDeveloperMode(true)
	a.diag.lastExportPath = filepath.Join(tmp, "kong-diagnostics-20261116-180000.zip")
	ttDev.Frame()
	ttDev.Advance(250 * time.Millisecond)
	savePNG("developer-diagnostics-on-exported-en", ttDev)

	a.setLanguage("zh-Hans")
	a.prefs.Interface.Scheme = 2
	ttDev.SetDark(true)
	ttDev.Frame()
	ttDev.Advance(250 * time.Millisecond)
	savePNG("developer-diagnostics-on-dark-zh", ttDev)

	// Session context menu snapshot with Copy Session ID in zh-Hans.
	a.agent.index.Projects = []agentproto.Project{{ID: "p1", Name: "Kong", RootPath: "/Users/example/Kong"}}
	a.agent.index.Sessions = []agentproto.Session{{
		ID:        "sess-demo-1",
		ProjectID: "p1",
		ProviderThreads: []agentproto.ProviderThreadBinding{{
			Ref:                "pt-1",
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			NativeThreadID:     "019a9999-1111-2222-3333-abcdefabcdef",
		}},
		ActiveThreadRef: "pt-1",
		Title:           "排查毛玻璃渲染闪烁",
		Status:          "idle",
		CreatedAt:       time.Now().UnixMilli(),
		UpdatedAt:       time.Now().UnixMilli(),
	}}
	ttMain := testpreview.NewTester(t, a.view, 1280, 800)
	ttMain.SetDark(true)
	ttMain.Frame()
	if r, ok := ttMain.Find("排查毛玻璃渲染闪烁"); ok {
		ttMain.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
		savePNG("session-context-menu-copy-id-zh", ttMain)
	}

	// Reconnecting notice (light mode, zh-Hans) & local proxy 502 error card snapshots.
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.HeaderBehavior = "Always show"
	ttMain.SetDark(false)
	a.bindActivePaneToSession("sess-demo-1")
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: "sess-demo-1",
		TurnID:    "turn-reconn-1",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: "sess-demo-1",
		TurnID:    "turn-reconn-1",
		ItemID:    "item-user-1",
		Status:    "user",
		Text:      "还能干啥",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: "sess-demo-1",
		TurnID:    "turn-reconn-1",
		ItemID:    "item-thought-1",
		Status:    "thought",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "error",
		SessionID: "sess-demo-1",
		TurnID:    "turn-reconn-1",
		Error:     "Reconnecting... 5/5",
		WillRetry: true,
	})
	ttMain.Frame()
	savePNG("session-reconnecting-zh", ttMain)

	rawErr := "unexpected status 502 Bad Gateway: , url: http://127.0.0.1:3425/backend-api/codex/responses, cf-ray: 99f77b7e5f391069-LAX, request id: 3f0c8bf0-bc98-4fb3-9651-67f003996cb3"
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: "sess-demo-1",
		TurnID:    "turn-reconn-1",
		Status:    "failed",
		Error:     rawErr,
	})
	ttMain.Frame()
	savePNG("session-local-proxy-502-zh", ttMain)

	a.setLanguage("en")
	a.prefs.Interface.Scheme = 2
	ttMain.SetDark(true)
	ttMain.Frame()
	savePNG("session-local-proxy-502-dark-en", ttMain)
}

func TestAgentReconnectNoticeAndActionableTurnError(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("KONG_STATE_DIR", tmp)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(tmp, "preferences.json"))

	a := newApp()
	a.server.cfg.StateDir = tmp
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.HeaderBehavior = "Always show"
	defer a.closeDiagnostics()
	a.setDeveloperMode(true)

	nowMs := time.Now().UnixMilli()
	a.agent.index.Projects = []agentproto.Project{
		{ID: "p-kong", Name: "Kong", RootPath: "/Users/example/Kong"},
	}
	a.agent.index.Sessions = []agentproto.Session{
		{
			ID:        "sess-reconn-test",
			ProjectID: "p-kong",
			ProviderThreads: []agentproto.ProviderThreadBinding{{
				Ref:                "pt-1",
				Driver:             agentproto.DriverCodex,
				ProviderInstanceID: "codex:default",
				NativeThreadID:     "01a1e026-2990-7793-93f9-2b0b30639370",
			}},
			ActiveThreadRef: "pt-1",
			Title:           "Reconnect Lifecycle Check",
			Status:          "idle",
			CreatedAt:       nowMs - 10000,
			UpdatedAt:       nowMs - 5000,
		},
	}

	tt := testpreview.NewTester(t, a.view, 1280, 820)
	a.bindActivePaneToSession("sess-reconn-test")
	tt.Frame()

	// Seed an initial completed turn so the session is non-empty.
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-1",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-1",
		ItemID:    "u-1",
		Status:    "user",
		Text:      "hello",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-1",
		ItemID:    "a-1",
		Status:    "assistant",
		Text:      "hi there",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-1",
		Status:    "completed",
	})
	tt.Frame()

	// Start turn-2 and emit transient reconnect notification (WillRetry: true).
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-2",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-2",
		ItemID:    "u-2",
		Status:    "user",
		Text:      "what else can you do",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-2",
		ItemID:    "th-2",
		Status:    "thought",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "error",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-2",
		Error:     "Reconnecting... 3/5",
		WillRetry: true,
	})
	tt.Frame()

	sv := a.agent.ensureSessionView("sess-reconn-test")
	if sv.turnError != "" {
		t.Fatalf("expected transient WillRetry error NOT to populate sv.turnError, got %q", sv.turnError)
	}
	if !tt.HasText("Connection interrupted, reconnecting (3/5)…") {
		t.Fatalf("expected localized EN reconnect banner, texts=%v", tt.Texts())
	}

	// Diagnostic snapshot captures LastItemKind, LastItemStatus, and RetryNotice without leaking prompt text.
	snap := a.captureDiagnosticSnapshot()
	if len(snap.Sessions) != 1 {
		t.Fatalf("expected 1 session in diagnostic snapshot, got %d", len(snap.Sessions))
	}
	if snap.Sessions[0].LastItemKind != "thought" || snap.Sessions[0].LastItemStatus != "running" || snap.Sessions[0].RetryNotice != "Reconnecting... 3/5" {
		t.Fatalf("unexpected diagnostic session tail metadata: %+v", snap.Sessions[0])
	}

	// Live language switch updates reconnect notice immediately without restart.
	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText("连接中断，正在自动重连（3/5）…") {
		t.Fatalf("expected live zh-Hans reconnect banner, texts=%v", tt.Texts())
	}

	// Streaming resumes -> reconnect notice auto-clears immediately; turn_completed(completed) leaves zero stale banner.
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "agent_delta",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-2",
		ItemID:    "a-2",
		Delta:     "Recovered answer after retry.",
	})
	tt.Frame()
	if tt.HasText("连接中断，正在自动重连（3/5）…") || sv.hydration.retryNotice != "" {
		t.Fatalf("expected reconnect banner cleared once streaming delta arrives, retryNotice=%q", sv.hydration.retryNotice)
	}
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-2",
		Status:    "completed",
	})
	tt.Frame()
	if sv.turnError != "" || sv.hydration.retryNotice != "" {
		t.Fatalf("expected clean state after recovered turn completed, turnError=%q retryNotice=%q", sv.turnError, sv.hydration.retryNotice)
	}

	// Turn 3: Reconnect 5/5 exhausts retries and fails with local proxy 502 Bad Gateway.
	a.motion = int(kit.MotionOff)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-3",
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "error",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-3",
		Error:     "Reconnecting... 5/5",
		WillRetry: true,
	})
	tt.Frame()
	if !tt.HasText("连接中断，正在自动重连（5/5）…") {
		t.Fatalf("expected 5/5 reconnect notice before terminal failure, texts=%v", tt.Texts())
	}

	raw502 := "unexpected status 502 Bad Gateway: , url: http://127.0.0.1:3425/backend-api/codex/responses, cf-ray: 99f77b7e5f391069-LAX, request id: 3f0c8bf0-bc98-4fb3-9651-67f003996cb3"
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: "sess-reconn-test",
		TurnID:    "turn-3",
		Status:    "failed",
		Error:     raw502,
	})
	tt.Frame()

	if tt.HasText("连接中断，正在自动重连（5/5）…") {
		t.Fatal("expected transient reconnect notice cleared on terminal failure")
	}
	if !tt.HasText("本地代理（127.0.0.1:3425）返回 502 Bad Gateway，请检查本地代理进程及其上游连接。") {
		t.Fatalf("expected actionable zh-Hans local proxy 502 headline, texts=%v", tt.Texts())
	}
	if !tt.HasText(raw502) {
		t.Fatalf("expected raw technical error preserved for troubleshooting, texts=%v", tt.Texts())
	}

	// Simulate >5s of zero-redraw idle time before clicking Copy Error button:
	// ensures copiedAt is stamped on the post-click frame rather than a stale pre-idle frame.
	tt.Advance(5 * time.Second)
	if err := tt.Click("复制错误信息"); err != nil {
		t.Fatalf("Click Copy Error failed: %v", err)
	}
	tt.Frame()
	if tt.Clipboard() != raw502 {
		t.Fatalf("expected clipboard %q, got %q", raw502, tt.Clipboard())
	}
	foundCopiedBtn := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "已复制" {
			foundCopiedBtn = true
			break
		}
	}
	if !foundCopiedBtn {
		t.Fatal("expected Copy Error button label to flip to 已复制")
	}
	tt.Advance(1400 * time.Millisecond)
	tt.Frame()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "已复制" {
			t.Fatal("expected 已复制 state to revert cleanly with 0 lingering timer")
		}
	}

	// Unit checks for remote upstream HTTP status, local proxy connection refused, and hydrate non-leakage.
	enMsg := a.msg()
	a.setLanguage("en")
	enMsg = a.msg()
	if got := summarizeAgentTurnError(enMsg, "unexpected status 503 Service Unavailable: upstream overloaded, url: https://api.openai.com/v1/responses"); got != "Upstream service (api.openai.com) returned 503 Service Unavailable." {
		t.Fatalf("unexpected upstream summary: %q", got)
	}
	if got := summarizeAgentTurnError(enMsg, "error sending request for url (http://localhost:3425/v1/responses): tcp connect error: Connection refused"); got != "Cannot connect to local proxy (localhost:3425). Check whether the local proxy is running." {
		t.Fatalf("unexpected unreachable proxy summary: %q", got)
	}

	// Hydrating a session where Turn 1 failed earlier but Turn 2 succeeded must NOT resurrect Turn 1's error.
	a.applyAgentHydrateResult(agentproto.HydrateResult{
		Session: agentproto.Session{
			ID:        "sess-reconn-test",
			ProjectID: "p-kong",
			Status:    "idle",
			LastError: "",
		},
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:       "old-failed",
				Status:       "failed",
				ErrorMessage: raw502,
				Items:        []agentproto.TurnItem{{ID: "u-old", Kind: "user", Text: "old", Status: "completed"}},
			},
			{
				TurnID: "latest-ok",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "u-new", Kind: "user", Text: "new", Status: "completed"},
					{ID: "a-new", Kind: "assistant", Text: "all good now", Status: "completed"},
				},
			},
		},
	})
	if sv.turnError != "" {
		t.Fatalf("expected historical failed turn error NOT to resurrect after newer turn succeeded, got %q", sv.turnError)
	}
}

func keysOfMap(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestDiagnosticLoggingDefaultsOn(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "Kong")
	t.Setenv("HOME", tmp)
	t.Setenv("KONG_STATE_DIR", stateDir)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(stateDir, "preferences.json"))

	a := newApp()
	a.server.cfg.StateDir = stateDir
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	defer a.closeDiagnostics()

	if !a.prefs.Developer.Enabled {
		t.Fatal("expected diagnostic logging to be enabled by default")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "diagnostics", "client.log")); err != nil {
		t.Fatalf("expected client.log to start on launch: %v", err)
	}
}

func TestPrepareGoCrashOutputRotatesPreviousTrace(t *testing.T) {
	stateDir := t.TempDir()
	f1, path1, err := prepareGoCrashOutputFile(stateDir)
	if err != nil {
		t.Fatalf("first prepareGoCrashOutputFile: %v", err)
	}
	if _, err := f1.WriteString("panic: simulated trace\n"); err != nil {
		_ = f1.Close()
		t.Fatalf("write simulated crash: %v", err)
	}
	_ = f1.Close()

	f2, path2, err := prepareGoCrashOutputFile(stateDir)
	if err != nil {
		t.Fatalf("second prepareGoCrashOutputFile: %v", err)
	}
	_ = f2.Close()
	if path1 != path2 {
		t.Fatalf("crash output path changed: %q vs %q", path1, path2)
	}
	rotated, err := os.ReadFile(path1 + ".1")
	if err != nil {
		t.Fatalf("expected rotated go-crash.log.1: %v", err)
	}
	if string(rotated) != "panic: simulated trace\n" {
		t.Fatalf("unexpected rotated content: %q", string(rotated))
	}
	fresh, err := os.ReadFile(path2)
	if err != nil {
		t.Fatalf("read fresh go-crash.log: %v", err)
	}
	if len(fresh) != 0 {
		t.Fatalf("expected fresh go-crash.log to be empty, got %d bytes", len(fresh))
	}
}

func (a *app) setDeveloperMode(enabled bool) {
	if a.prefs.Developer.Enabled == enabled {
		a.syncDiagnosticsCollection()
		return
	}
	a.prefs.Developer.Enabled = enabled
	a.preferencesChanged()
	a.syncDiagnosticsCollection()
}

func redactSecrets(s string) string {
	return redact.Secrets(s)
}
