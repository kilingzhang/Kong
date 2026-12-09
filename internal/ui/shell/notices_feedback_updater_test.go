package shell

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestNotificationPermissionDeniedIsRecognized(t *testing.T) {
	if !notificationPermissionDenied(errors.New("mygo: the user does not allow notifications")) {
		t.Fatal("expected notification permission denial")
	}
	if notificationPermissionDenied(errors.New("notification image is invalid")) {
		t.Fatal("unrelated failures must stay visible")
	}
	if notificationPermissionDenied(nil) {
		t.Fatal("nil error must not count as a denial")
	}
}

func TestTerminalNotifications(t *testing.T) {
	for _, tt := range []struct {
		input, title, body string
		ok                 bool
	}{
		{"\x1b]9;Finished\a", "Terminal", "Finished", true},
		{"\x1b]777;notify;Build;Complete\x1b\\", "Build", "Complete", true},
		{"777;notify;Build;Complete;extra", "Build", "Complete;extra", true},
		{"777;notify;missing", "", "", false},
		{"9;", "Terminal", "", false},
		{"8;url", "", "", false},
	} {
		e, ok := parseTerminalNotification(tt.input)
		if ok != tt.ok || e.Title != tt.title || e.Body != tt.body {
			t.Errorf("%q: %+v %v", tt.input, e, ok)
		}
	}
}

func TestEphemeralActivityExpiresFromDockCount(t *testing.T) {
	fh := newFakeHost()
	ctl := New(fh)
	ctl.HandleActivity(ActivityEvent{ID: "ephemeral", Title: "Done", Status: "done"})
	deadline, ok := ctl.Notices.EventUntil["ephemeral"]
	if !ok {
		t.Fatal("ephemeral activity has no expiry")
	}
	ctl.expireActivity("ephemeral", deadline)
	if len(ctl.Notices.Events) != 0 || ctl.Notices.Toast != nil {
		t.Fatal("expired activity still counts or renders")
	}
}

func TestComputeCrashSignatureStableAcrossHexAddresses(t *testing.T) {
	traceA := "panic: runtime error: invalid memory address or nil pointer dereference\n" +
		"goroutine 41 [running]:\n" +
		"kong/internal/kongd.(*Client).Close(0x0, {0x104a01230, 0x105b02340})\n" +
		"\tkong/internal/kongd/client.go:968 +0x24\n" +
		"created by main.(*app).probeHigherRoutesForHost.func3 in goroutine 12\n" +
		"\tkong/server_hub.go:1786 +0x1a0\n"
	traceB := "panic: runtime error: invalid memory address or nil pointer dereference\n" +
		"goroutine 99 [running]:\n" +
		"kong/internal/kongd.(*Client).Close(0x0, {0x109c11110, 0x10ad22220})\n" +
		"\tkong/internal/kongd/client.go:968 +0x24\n" +
		"created by main.(*app).probeHigherRoutesForHost.func3 in goroutine 4\n" +
		"\tkong/server_hub.go:1786 +0x1a0\n"
	sigA := computeCrashSignature(traceA)
	sigB := computeCrashSignature(traceB)
	if len(sigA) != 12 {
		t.Fatalf("expected 12-hex crash signature, got %q", sigA)
	}
	if sigA != sigB {
		t.Fatalf("expected identical crash signatures across pointer addresses: %q vs %q", sigA, sigB)
	}
}

func TestDetectPendingCrashReportRedactsAndDeduplicates(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "Kong")
	diagDir := filepath.Join(stateDir, "diagnostics")
	if err := os.MkdirAll(diagDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeHome := "/Users/alice"
	fakeProj := "/Users/alice/work/secret-repo"
	crashPath := filepath.Join(diagDir, "go-crash.log.1")
	rawTrace := "panic: nil pointer in " + fakeProj + "/server_hub.go\nAuthorization: Bearer sk-secret-token-12345678901234567890\n"
	if err := os.WriteFile(crashPath, []byte(rawTrace), 0o600); err != nil {
		t.Fatal(err)
	}

	projects := []ProjectRedaction{{ID: "proj-1", RootPath: fakeProj}}
	found := detectPendingCrashReport(DetectCrashOpts{
		StateDir: stateDir, Home: fakeHome, Projects: projects, CurrentAppVersion: "0.2.29", Now: time.Now(),
	})
	if found == nil {
		t.Fatal("expected pending crash report from go-crash.log.1")
	}
	if found.Source != "go-crash.log.1" || found.Signature == "" {
		t.Fatalf("unexpected pending crash metadata: %+v", found)
	}
	if strings.Contains(found.Trace, fakeProj) || strings.Contains(found.Trace, "sk-secret-token") {
		t.Fatalf("expected crash trace paths and secrets to be redacted, got %q", found.Trace)
	}

	if dup := detectPendingCrashReport(DetectCrashOpts{
		StateDir: stateDir, Home: fakeHome, Projects: projects, LastReportedKey: found.Key, CurrentAppVersion: "0.2.29", Now: time.Now(),
	}); dup != nil {
		t.Fatalf("expected already-reported crash key to be suppressed, got %+v", dup)
	}
}

func makeSyntheticIPSReport(appVer, bundleID, excSignal, procPath, extraPad string) []byte {
	return makeSyntheticIPSReportFor("Kong", appVer, bundleID, excSignal, procPath, extraPad)
}

func makeSyntheticIPSReportFor(appName, appVer, bundleID, excSignal, procPath, extraPad string) []byte {
	hdr := fmt.Sprintf(`{"app_name":%q,"timestamp":"2026-11-23 18:49:33.00 +0800","app_version":%q,"build_version":"1","bundleID":%q,"os_version":"macOS 27.2 (26B123)","incident_id":"11111111-2222-3333-4444-555555555555"}`, appName, appVer, bundleID)
	body := fmt.Sprintf(`{
  "captureTime": "2026-11-23 18:49:33.1234 +0800",
  "procName": %q,
  "procPath": %q,
  "pid": 4242,
  "parentProc": "launchd",
  "codeSigningID": %q,
  "codeSigningTeamID": "SD58V5WA54",
  "exception": {"type": "EXC_CRASH", "signal": %q, "codes": "0x0, 0x0"},
  "termination": {"flags": 0, "code": 6, "namespace": "SIGNAL", "indicator": "Abort trap: 6", "byProc": "Kong"},
  "faultingThread": 1,
  "threads": [
    {"id": 100, "queue": "com.apple.main-thread", "frames": [
      {"imageIndex": 1, "imageOffset": 17676, "symbol": "__psynch_cvwait", "symbolLocation": 8}
    ]},
    {"id": 200, "triggered": true, "frames": [
      {"imageIndex": 1, "imageOffset": 38480, "symbol": "__pthread_kill", "symbolLocation": 8},
      {"imageIndex": 2, "imageOffset": 556660}
    ]}
  ],
  "usedImages": [
    {"name": "Kong", "CFBundleShortVersionString": %q, "CFBundleIdentifier": %q, "uuid": "aaaa-bbbb", "path": "/Applications/Kong.app/Contents/MacOS/Kong"},
    {"name": "libsystem_kernel.dylib", "uuid": "cccc-dddd", "path": "/usr/lib/system/libsystem_kernel.dylib"},
    {"name": "libKongCore.dylib", "uuid": "eeee-ffff", "path": "/Applications/Kong.app/Contents/Frameworks/libKongCore.dylib"}
  ],
  "vmSummary": %q
}`, appName, procPath, bundleID, excSignal, appVer, bundleID, extraPad)
	return []byte(hdr + "\n" + body)
}

func TestDetectPendingCrashReportParsesLargeIPSAndFiltersOlderVersion(t *testing.T) {
	tmp := t.TempDir()
	crashDir := filepath.Join(tmp, "DiagnosticReports")
	if err := os.MkdirAll(crashDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeHome := "/Users/alice"
	fakeProj := "/Users/alice/work/secret-repo"
	projects := []ProjectRedaction{{ID: "proj-1", RootPath: fakeProj}}
	bigPad := strings.Repeat("REGION_PADDING_LINE_0123456789ABCDEF\n", 1800)

	oldPath := filepath.Join(crashDir, "Kong-2026-11-23-184933.ips")
	oldBytes := makeSyntheticIPSReport("0.2.25", "app.kong", "SIGABRT", fakeHome+"/Applications/Kong.app/Contents/MacOS/Kong", bigPad)
	if len(oldBytes) <= maxFeedbackCrashTraceBytes {
		t.Fatalf("expected synthetic .ips > %d bytes, got %d", maxFeedbackCrashTraceBytes, len(oldBytes))
	}
	if err := os.WriteFile(oldPath, oldBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if found := detectPendingCrashReport(DetectCrashOpts{
		CrashDir: crashDir, Home: fakeHome, Projects: projects, CurrentAppVersion: "0.2.29", Now: time.Now(),
	}); found != nil {
		t.Fatalf("expected older-version 0.2.25 .ips crash to be filtered out under 0.2.29, got %+v", found)
	}

	curPath := filepath.Join(crashDir, "Kong-2026-11-24-015832.ips")
	curBytesA := makeSyntheticIPSReport("0.2.29", "app.kong", "SIGABRT", fakeProj+"/Kong.app/Contents/MacOS/Kong", bigPad)
	curBytesB := makeSyntheticIPSReport("0.2.29", "app.kong", "SIGABRT", fakeProj+"/Kong.app/Contents/MacOS/Kong", bigPad+"DIFFERENT_TAIL_NOISE_999")
	if err := os.WriteFile(curPath, curBytesA, 0o600); err != nil {
		t.Fatal(err)
	}
	foundA := detectPendingCrashReport(DetectCrashOpts{
		CrashDir: crashDir, Home: fakeHome, Projects: projects, CurrentAppVersion: "0.2.29", Now: time.Now(),
	})
	if foundA == nil {
		t.Fatal("expected current-version 0.2.29 .ips crash to be detected")
	}
	if foundA.IncidentID != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("expected incident ID from .ips header, got %q", foundA.IncidentID)
	}
	for _, want := range []string{
		"=== macOS Crash Report (.ips) ===",
		"App: Kong 0.2.29",
		"Exception: EXC_CRASH / SIGABRT",
		"Termination: SIGNAL 6 (Abort trap: 6)",
		"Faulting Thread (thread 1",
		"__pthread_kill",
		"libKongCore.dylib",
	} {
		if !strings.Contains(foundA.Trace, want) {
			t.Fatalf("expected summarized .ips trace to contain %q, got:\n%s", want, foundA.Trace)
		}
	}
	if strings.Contains(foundA.Trace, fakeProj) || strings.Contains(foundA.Trace, fakeHome) {
		t.Fatalf("expected home/project paths redacted in .ips summary, got:\n%s", foundA.Trace)
	}
	if len(foundA.Trace) > maxFeedbackCrashTraceBytes {
		t.Fatalf("expected summarized .ips trace <= %d bytes, got %d", maxFeedbackCrashTraceBytes, len(foundA.Trace))
	}

	parsedA, okA := parseAndSummarizeIPSCrash(curBytesA)
	parsedB, okB := parseAndSummarizeIPSCrash(curBytesB)
	if !okA || !okB || parsedA.signature == "" || parsedA.signature != parsedB.signature {
		t.Fatalf("expected identical deterministic .ips signatures, got (%v %q) vs (%v %q)", okA, parsedA.signature, okB, parsedB.signature)
	}
}

func TestDetectPendingCrashReportFiltersOlderIPSAcrossReadCap(t *testing.T) {
	tmp := t.TempDir()
	crashDir := filepath.Join(tmp, "DiagnosticReports")
	if err := os.MkdirAll(crashDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeHome := "/Users/alice"
	hugePad := strings.Repeat("A", int(maxIPSReadBytes)+1)
	oldPath := filepath.Join(crashDir, "Kong-2026-11-23-184933.ips")
	oldBytes := makeSyntheticIPSReport("0.2.25", "app.kong", "SIGABRT", fakeHome+"/Applications/Kong.app/Contents/MacOS/Kong", hugePad)
	if len(oldBytes) <= maxIPSReadBytes {
		t.Fatalf("expected synthetic .ips to exceed %d-byte read cap, got %d", maxIPSReadBytes, len(oldBytes))
	}
	if err := os.WriteFile(oldPath, oldBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	head, err := readRegularHeadNoFollow(oldPath, maxIPSReadBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parseAndSummarizeIPSCrash(head); ok {
		t.Fatal("expected capped .ips body to be incomplete JSON")
	}
	if found := detectPendingCrashReport(DetectCrashOpts{
		CrashDir: crashDir, Home: fakeHome, CurrentAppVersion: "0.2.29", Now: time.Now(),
	}); found != nil {
		t.Fatalf("expected older-version .ips beyond read cap to be filtered, got %+v", found)
	}
}

func TestDetectPendingCrashReportKeepsVerifiedIPSBeyondReadCap(t *testing.T) {
	tmp := t.TempDir()
	crashDir := filepath.Join(tmp, "DiagnosticReports")
	if err := os.MkdirAll(crashDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hugePad := strings.Repeat("A", int(maxIPSReadBytes)+1)
	raw := makeSyntheticIPSReport(
		"0.2.61",
		"app.kong",
		"SIGABRT",
		"/Applications/Kong.app/Contents/MacOS/Kong",
		hugePad,
	)
	if len(raw) <= maxIPSReadBytes {
		t.Fatalf("expected synthetic .ips to exceed %d-byte read cap, got %d", maxIPSReadBytes, len(raw))
	}
	if err := os.WriteFile(filepath.Join(crashDir, "Kong-2026-12-09-145002.ips"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	found := detectPendingCrashReport(DetectCrashOpts{
		CrashDir: crashDir, Home: "/Users/alice", CurrentAppVersion: "0.2.61", Now: time.Now(),
	})
	if found == nil {
		t.Fatal("expected a verified Kong .ips crash beyond the read cap to be detected")
	}
	if found.IncidentID != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("expected incident ID from truncated report, got %q", found.IncidentID)
	}
	if found.Signature == "" {
		t.Fatal("expected a signature for the incomplete report")
	}
	for _, want := range []string{
		"=== macOS Crash Report (.ips, incomplete) ===",
		"Process: Kong",
		"Incident: 11111111-2222-3333-4444-555555555555",
		"read limit",
	} {
		if !strings.Contains(found.Trace, want) {
			t.Fatalf("expected incomplete .ips summary to contain %q, got:\n%s", want, found.Trace)
		}
	}
}

func TestDetectPendingCrashReportIgnoresNonKongProcessIPS(t *testing.T) {
	tmp := t.TempDir()
	crashDir := filepath.Join(tmp, "DiagnosticReports")
	if err := os.MkdirAll(crashDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Regression for kong-feedback#34: ReportCrash wrote an .ips file for an
	// ad-hoc benchmark binary named kong_wsbench. It is not a Kong crash.
	benchBytes := makeSyntheticIPSReportFor("kong_wsbench", "", "", "SIGABRT", "/private/tmp/kong_wsbench", "")
	if err := os.WriteFile(filepath.Join(crashDir, "kong_wsbench-2026-12-06-050307.ips"), benchBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if found := detectPendingCrashReport(DetectCrashOpts{
		CrashDir: crashDir, Home: "/Users/alice", CurrentAppVersion: "0.2.61", Now: time.Now(),
	}); found != nil {
		t.Fatalf("expected kong_wsbench crash to be ignored, got %+v", found)
	}

	// A Kong-looking filename must not override the report's process identity.
	if err := os.WriteFile(filepath.Join(crashDir, "Kong-2026-12-06-050307.ips"), benchBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if found := detectPendingCrashReport(DetectCrashOpts{
		CrashDir: crashDir, Home: "/Users/alice", CurrentAppVersion: "0.2.61", Now: time.Now(),
	}); found != nil {
		t.Fatalf("expected non-Kong .ips with a Kong-like filename to be ignored, got %+v", found)
	}

	// Even with the real bundle ID, a different process name or executable
	// path is not the Kong app.
	for name, spoof := range map[string][]byte{
		"Kong-2026-12-06-050308.ips": makeSyntheticIPSReportFor(
			"Kong", "0.2.61", "app.kong", "SIGABRT",
			"/Applications/Kong.app/Contents/MacOS/KongHelper", "",
		),
		"Kong-2026-12-06-050309.ips": makeSyntheticIPSReportFor(
			"KongHelper", "0.2.61", "app.kong", "SIGABRT",
			"/Applications/Kong.app/Contents/MacOS/Kong", "",
		),
		"Kong-2026-12-06-050310.ips": makeSyntheticIPSReportFor(
			"Kong", "0.2.61", "app.kong", "SIGABRT",
			"/Applications/KongHelper.app/Contents/MacOS/Kong", "",
		),
	} {
		if err := os.WriteFile(filepath.Join(crashDir, name), spoof, 0o600); err != nil {
			t.Fatal(err)
		}
		if found := detectPendingCrashReport(DetectCrashOpts{
			CrashDir: crashDir, Home: "/Users/alice", CurrentAppVersion: "0.2.61", Now: time.Now(),
		}); found != nil {
			t.Fatalf("expected spoofed process identity in %s to be ignored, got %+v", name, found)
		}
	}
}

func TestAddRecentCrashReportsSkipsNonKongProcessIPS(t *testing.T) {
	tmp := t.TempDir()
	crashDir := filepath.Join(tmp, "DiagnosticReports")
	if err := os.MkdirAll(crashDir, 0o700); err != nil {
		t.Fatal(err)
	}
	benchBytes := makeSyntheticIPSReportFor("kong_wsbench", "", "", "SIGABRT", "/private/tmp/kong_wsbench", "")
	if err := os.WriteFile(filepath.Join(crashDir, "kong_wsbench-2026-12-06-050307.ips"), benchBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	kongBytes := makeSyntheticIPSReport("0.2.61", "app.kong", "SIGABRT", "/Applications/Kong.app/Contents/MacOS/Kong", "")
	if err := os.WriteFile(filepath.Join(crashDir, "Kong-2026-12-06-050307.ips"), kongBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	addRecentCrashReports(zw, crashDir, "/Users/alice", nil, time.Now())
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if len(names) != 1 || names[0] != "crashes/Kong-2026-12-06-050307.ips" {
		t.Fatalf("expected only the Kong crash report in diagnostics, got %v", names)
	}
}

func TestFeedbackPastedImageAndErrorText(t *testing.T) {
	ctl := New(newFakeHost())
	img := image.NewNRGBA(image.Rect(0, 0, 20, 20))
	img.Set(0, 0, color.RGBA{R: 58, G: 130, B: 246, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if !ctl.addFeedbackPastedImage(buf.Bytes()) || len(ctl.Feedback.Attachments) != 1 {
		t.Fatalf("expected pasted image added, len=%d", len(ctl.Feedback.Attachments))
	}
	if ctl.addFeedbackPastedImage(nil) {
		t.Fatal("expected empty clipboard PNG ignored")
	}
	ctl.Feedback.ErrKind = "send_failed"
	ctl.Feedback.ErrDetail = "HTTP 502"
	if got := ctl.feedbackErrorText(ctl.host.Messages(nil)); !strings.Contains(got, "HTTP 502") {
		t.Fatalf("unexpected error text: %q", got)
	}
}

func TestBuildFeedbackPayloadCarriesCrashIncidentID(t *testing.T) {
	ctl := New(newFakeHost())
	ctl.Feedback.IncludeCrashTrace = true
	ctl.Feedback.Capture.PendingCrash = &PendingCrashReport{
		IncidentID: "11111111-2222-3333-4444-555555555555",
		Signature:  "a1b2c3d4e5f6",
		Source:     "Kong-2026-12-09-145002.ips",
		Trace:      "panic: nil pointer dereference",
	}
	payload := ctl.buildFeedbackPayload()
	if payload.CrashIncidentID != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("unexpected crash incident ID: %q", payload.CrashIncidentID)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"crash_incident_id":"11111111-2222-3333-4444-555555555555"`) {
		t.Fatalf("expected crash_incident_id in JSON payload, got %s", raw)
	}
}

func TestAutoUpdateDelayHonorsStartupAndInterval(t *testing.T) {
	fh := newFakeHost()
	ctl := New(fh)
	ctl.Updater.StartupCheck = false
	fh.prefs.Updates.IntervalHours = 4
	ctl.Updater.LastCheck = time.Now().Add(-time.Hour)
	if d := ctl.autoUpdateDelay(); d < 2*time.Hour+55*time.Minute || d > 3*time.Hour+2*time.Minute {
		t.Fatalf("4h interval after 1h = %v, want about 3h", d)
	}

	ctl.Updater.StartupCheck = true
	if d := ctl.autoUpdateDelay(); d != updateInitialCheckDelay {
		t.Fatalf("startup delay = %v, want %v", d, updateInitialCheckDelay)
	}

	ctl.Updater.StartupCheck = false
	fh.prefs.Updates.IntervalHours = 1
	ctl.Updater.LastCheck = time.Now().Add(-30 * time.Minute)
	if d := ctl.autoUpdateDelay(); d < 28*time.Minute || d > 31*time.Minute {
		t.Fatalf("1h interval after 30m = %v, want about 30m", d)
	}

	ctl.Updater.LastCheck = time.Now().Add(-2 * time.Hour)
	if d := ctl.autoUpdateDelay(); d != updateInitialCheckDelay {
		t.Fatalf("overdue delay = %v, want %v", d, updateInitialCheckDelay)
	}
}

type fakeShellUpdaterBackend struct {
	enabled     bool
	prereleases []bool
	checkFn     func(ctx context.Context) (*UpdateCandidate, error)
	installFn   func(ctx context.Context, cand *UpdateCandidate, progress func(downloaded, total int64)) error
	relaunched  int
}

func (f *fakeShellUpdaterBackend) Enabled() bool          { return f.enabled }
func (f *fakeShellUpdaterBackend) SetPrereleases(on bool) { f.prereleases = append(f.prereleases, on) }
func (f *fakeShellUpdaterBackend) Check(ctx context.Context) (*UpdateCandidate, error) {
	if f.checkFn != nil {
		return f.checkFn(ctx)
	}
	return nil, nil
}
func (f *fakeShellUpdaterBackend) Install(ctx context.Context, cand *UpdateCandidate, p func(downloaded, total int64)) error {
	if f.installFn != nil {
		return f.installFn(ctx, cand, p)
	}
	return nil
}
func (f *fakeShellUpdaterBackend) Relaunch() { f.relaunched++ }

func TestIsPrereleaseVersion(t *testing.T) {
	cases := map[string]bool{
		"0.2.52-beta.1": true,
		"0.2.52-rc.2":   true,
		"0.2.43":        false,
		"":              false,
		"-":             false,
	}
	for version, want := range cases {
		if got := isPrereleaseVersion(version); got != want {
			t.Errorf("isPrereleaseVersion(%q) = %v, want %v", version, got, want)
		}
	}
}

func TestPrereleaseBuildOnStableChannelOffersBetaSwitch(t *testing.T) {
	fh := newFakeHost()
	ctl := New(fh)
	fb := &fakeShellUpdaterBackend{enabled: true}
	ctl.Updater.Backend = fb
	if !ctl.prereleaseOnStableChannel() {
		t.Fatal("a pre-release build on the stable channel must be flagged")
	}

	ctl.Updater.Phase = UpdatePhaseUpToDate
	tx := fh.Messages(nil)
	if got := ctl.UpdateStatusDetail(tx); got != tx.UpdatesStatusUpToDateStable() {
		t.Fatalf("status detail = %q, want the stable-channel explanation", got)
	}
	ctl.postUpdatePillForPhase()
	toast := ctl.Notices.Toast
	if toast == nil || toast.OnAction == nil || toast.ActionLabel != tx.UpdatesSwitchToBeta() {
		t.Fatalf("up-to-date pill must offer the Beta switch: %+v", toast)
	}

	ctl.switchToUpdateChannelBeta()
	if fh.prefs.Updates.Channel != "beta" || ctl.prereleaseOnStableChannel() {
		t.Fatalf("switchToUpdateChannelBeta left channel=%q", fh.prefs.Updates.Channel)
	}
	if len(fb.prereleases) == 0 || !fb.prereleases[len(fb.prereleases)-1] {
		t.Fatal("switching to Beta must enable prereleases on the updater backend")
	}
}

func TestStableBuildOrBetaChannelHasNoPrereleaseNotice(t *testing.T) {
	fh := newFakeHost()
	ctl := New(fh)
	fh.appVersion = "0.2.43"
	if ctl.prereleaseOnStableChannel() {
		t.Fatal("a stable release on the stable channel needs no warning")
	}

	fh.appVersion = "0.2.52-beta.1"
	fh.prefs.Updates.Channel = "beta"
	if ctl.prereleaseOnStableChannel() {
		t.Fatal("a pre-release build on the Beta channel needs no warning")
	}
}

func TestUpdaterBackgroundCheckAndChannelReset(t *testing.T) {
	fh := newFakeHost()
	fh.prefs.Updates.Automation = "check"
	fh.prefs.Updates.SkippedVersion = "0.2.3"
	ctl := New(fh)
	if (mygoUpdaterBackend{}).Enabled() {
		t.Fatal("expected mygo.Updater.Enabled() == false in dev/test build")
	}
	ctl.runUpdateCheck(false)
	if ctl.Updater.Phase != UpdatePhaseIdle || len(ctl.Notices.Events) != 0 {
		t.Fatalf("background check in dev build should stay silent idle, got phase=%v events=%d", ctl.Updater.Phase, len(ctl.Notices.Events))
	}

	done := make(chan func(), 8)
	ctl.Updater.DispatchMain = func(fn func()) { done <- fn }
	fb := &fakeShellUpdaterBackend{
		enabled: true,
		checkFn: func(context.Context) (*UpdateCandidate, error) {
			return &UpdateCandidate{Version: "0.2.3", Notes: "- Fix"}, nil
		},
	}
	ctl.Updater.Backend = fb
	ctl.runUpdateCheck(false)
	select {
	case fn := <-done:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background check")
	}
	if ctl.Updater.Phase != UpdatePhaseIdle || ctl.Notices.Toast != nil {
		t.Fatalf("skipped version background check should stay silent idle, got phase=%v toast=%+v", ctl.Updater.Phase, ctl.Notices.Toast)
	}

	fh.prefs.Updates.Channel = "beta"
	ctl.updateChannelChanged()
	if len(fb.prereleases) == 0 || !fb.prereleases[len(fb.prereleases)-1] || fh.prefs.Updates.SkippedVersion != "" {
		t.Fatalf("updateChannelChanged did not update prereleases/skipped: pre=%v skipped=%q", fb.prereleases, fh.prefs.Updates.SkippedVersion)
	}

	ctl.Updater.Phase = UpdatePhaseAvailable
	ctl.Updater.AvailableVersion = "0.2.3"
	ctl.postUpdatePillForPhase()
	if ctl.Notices.Toast == nil || ctl.Notices.Toast.Status != "available" {
		t.Fatalf("expected available pill toast, got %+v", ctl.Notices.Toast)
	}
	ctl.skipAvailableUpdate()
	if fh.prefs.Updates.SkippedVersion != "0.2.3" || ctl.Updater.Phase != UpdatePhaseIdle {
		t.Fatalf("skipAvailableUpdate failed: skipped=%q phase=%v", fh.prefs.Updates.SkippedVersion, ctl.Updater.Phase)
	}

	// Verify updater markdown options pick up UI & mono fonts from Host.
	fh.uiFont = "Hiragino Sans GB"
	fh.monoFont = "Menlo, monospace"
	var gotFont, gotCodeFont string
	tt := ui.NewTesterWith(func(c *ui.Context) {
		opts := ctl.updaterMarkdownOptions(c, kit.Colors(false))
		gotFont = opts.Theme.Font
		gotCodeFont = opts.Theme.CodeFont
	}, 300, 200, ui.TesterOptions{})
	tt.Frame()
	if gotFont != "Hiragino Sans GB" || gotCodeFont != "Menlo, monospace" {
		t.Fatalf("unexpected updater markdown fonts: font=%q code=%q", gotFont, gotCodeFont)
	}
}
