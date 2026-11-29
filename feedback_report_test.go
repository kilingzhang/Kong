package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	settingsui "kong/internal/ui/settings"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/mobilekeepalive"
	"kong/internal/testpreview"
)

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

	projects := []diagProjectRedaction{{ID: "proj-1", RootPath: fakeProj}}
	found := detectPendingCrashReport(stateDir, "", fakeHome, projects, "", "0.2.29", time.Now())
	if found == nil {
		t.Fatal("expected pending crash report from go-crash.log.1")
	}
	if found.Source != "go-crash.log.1" || found.Signature == "" {
		t.Fatalf("unexpected pending crash metadata: %+v", found)
	}
	if strings.Contains(found.Trace, fakeProj) || strings.Contains(found.Trace, "sk-secret-token") {
		t.Fatalf("expected crash trace paths and secrets to be redacted, got %q", found.Trace)
	}

	// Same crash key must not be surfaced again.
	if dup := detectPendingCrashReport(stateDir, "", fakeHome, projects, found.Key, "0.2.29", time.Now()); dup != nil {
		t.Fatalf("expected already-reported crash key to be suppressed, got %+v", dup)
	}
}

func TestFeedbackReportSubmitAndUIModalDesktopAndMobile(t *testing.T) {
	var (
		gotPath    string
		gotToken   string
		gotPayload feedbackReportPayload
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get("X-Kong-Feedback-Token")
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(feedbackSubmitResponse{OK: true, ID: "GH-101", IssueNumber: 101})
	}))
	defer srv.Close()

	tmp := t.TempDir()
	t.Setenv("KONG_STATE_DIR", filepath.Join(tmp, "Kong"))
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(tmp, "Kong", "preferences.json"))

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.server.cfg.StateDir = filepath.Join(tmp, "Kong")
	a.subsystems.feedback.endpointOverride = srv.URL
	a.subsystems.feedback.tokenOverride = "client-test-token"
	a.subsystems.feedback.capture.pendingCrash = &pendingCrashReport{
		Key:       "go-crash.log.1|42|1700000000",
		Source:    "go-crash.log.1",
		SizeBytes: 42,
		Signature: "a1b2c3d4e5f6",
		Trace:     "panic: test crash",
	}
	a.subsystems.feedback.capture.crashBannerVisible = true

	// Verify macOS menu item exists.
	if item := a.applicationMenu().ItemByID("send-feedback"); item == nil || item.Label != "反馈问题…" {
		t.Fatalf("expected localized send-feedback menu item, got %+v", item)
	}

	// Render Settings -> Advanced & Developer on desktop and open crash report dialog.
	a.settings.Nav.Selected = settingsui.CategoryIndex("advanced")
	st := testpreview.NewTester(t, a.settingsView, 920, 680)
	st.SetDark(true)
	st.Frame()
	if !st.HasText(a.msg().FeedbackCrashDetectedTitle()) {
		t.Fatalf("expected pending crash banner in Settings -> Advanced, texts=%v", st.Texts())
	}
	if err := st.Click(a.msg().FeedbackCrashBannerReport()); err != nil {
		t.Fatalf("click crash banner report: %v", err)
	}
	st.Frame()
	if !a.subsystems.feedback.open || a.subsystems.feedback.kind != feedbackKindCrash {
		t.Fatalf("expected feedback dialog open in crash mode, got open=%v kind=%d", a.subsystems.feedback.open, a.subsystems.feedback.kind)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "desktop-feedback-crash-dialog.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, st.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}

	// Submit the crash report via the dialog's primary Send Report button.
	a.subsystems.feedback.message = "打开多台设备后闪退"
	a.subsystems.feedback.contact = "tester@example.com"
	if err := st.Click(a.msg().FeedbackSendAction()); err != nil {
		t.Fatalf("click send report: %v", err)
	}
	st.Frame()

	if gotPath != "/v1/crash" || gotToken != "client-test-token" {
		t.Fatalf("unexpected worker request: path=%q token=%q", gotPath, gotToken)
	}
	if gotPayload.Kind != "crash" || gotPayload.CrashSignature != "a1b2c3d4e5f6" || gotPayload.Message != "打开多台设备后闪退" {
		t.Fatalf("unexpected submitted payload: %+v", gotPayload)
	}
	if a.subsystems.feedback.open || a.subsystems.feedback.capture.pendingCrash != nil || a.prefs.Developer.LastReportedCrashKey != "go-crash.log.1|42|1700000000" {
		t.Fatalf("expected dialog closed and crash key recorded, got open=%v pending=%v key=%q",
			a.subsystems.feedback.open, a.subsystems.feedback.capture.pendingCrash, a.prefs.Developer.LastReportedCrashKey)
	}

	// Verify mobile (iPhone Pro Max 440x956) renders feedback sheet cleanly as well.
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	am, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	am.prefs.Interface.Language = "zh-Hans"
	am.openFeedbackDialog(false, false)
	tm := ui.NewTesterWith(am.view, 440, 956, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tm.SetScale(2)
	tm.SetInsets(62, 0, 34, 0)
	tm.Frame()
	tm.Frame()
	if !tm.HasText(am.msg().FeedbackDialogTitle()) {
		t.Fatalf("expected mobile feedback sheet title, texts=%v", tm.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "mobile-feedback-sheet.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tm.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}
}

func TestDesktopAlwaysVisibleSidebarAndTrayFeedbackEntry(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.subsystems.feedback.capture.pendingCrash = nil // No anomaly/crash present

	// Tray menu always exposes Send Feedback on macOS.
	if item := a.trayMenu().ItemByID("tray-send-feedback"); item == nil || item.Label != "反馈问题…" {
		t.Fatalf("expected persistent tray-send-feedback item, got %+v", item)
	}

	// Main desktop window sidebar footer always exposes Send Feedback button even with no crash.
	tt := testpreview.NewTester(t, a.view, 1200, 780)
	tt.SetDark(true)
	tt.Frame()
	fbBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().SidebarSendFeedback())
	if !ok || fbBtn.Bounds.W < 24 || fbBtn.Bounds.H < 24 {
		t.Fatalf("expected always-visible desktop sidebar feedback button, ok=%v bounds=%+v", ok, fbBtn.Bounds)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "desktop-sidebar-feedback-btn.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}
	if err := tt.Click(a.msg().SidebarSendFeedback()); err != nil {
		t.Fatalf("click desktop sidebar feedback button: %v", err)
	}
	tt.Frame()
	if !a.subsystems.feedback.open || a.subsystems.feedback.capture.submitTrigger != "sidebar" {
		t.Fatalf("expected feedback dialog opened from sidebar, got open=%v trigger=%q", a.subsystems.feedback.open, a.subsystems.feedback.capture.submitTrigger)
	}
}

func TestMobileScreenshotAndScreenRecordingCapturePrompts(t *testing.T) {
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}

	// 1. iPhone screenshot prompt flow (auto-attaches the captured screenshot into images!)
	tmpCap := t.TempDir()
	capShot := filepath.Join(tmpCap, "kong-screenshot-auto.png")
	capVid := filepath.Join(tmpCap, "kong-recording-auto.mp4")
	if err := os.WriteFile(capShot, makeTestPNGBytes(t, 120, 80, color.RGBA{R: 239, G: 68, B: 68, A: 255}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(capVid, []byte("ftypmp42-fake-screen-recording-stream"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeKA := newFakeMobileKeepAliveService()
	fakeKA.exportCaptureFn = func(kind string) (string, error) {
		if kind == "screen_recording" {
			return capVid, nil
		}
		return capShot, nil
	}

	ai, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	ai.subsystems.mobileKeepAlive.backend = fakeKA
	ai.prefs.Interface.Language = "zh-Hans"
	ti := ui.NewTesterWith(ai.view, 440, 956, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	ti.SetScale(2)
	ti.SetInsets(62, 0, 34, 0)
	ti.Frame()

	ai.handleMobileKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "user_screenshot"})
	ti.Frame()
	if !ai.subsystems.feedback.capture.capturePromptVisible || ai.subsystems.feedback.capture.captureTrigger != "screenshot" {
		t.Fatalf("expected screenshot prompt visible, got visible=%v trigger=%q", ai.subsystems.feedback.capture.capturePromptVisible, ai.subsystems.feedback.capture.captureTrigger)
	}
	if !ti.HasText(ai.msg().FeedbackCaptureScreenshotTitle()) {
		t.Fatalf("expected screenshot prompt title in UI, texts=%v", ti.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "iphone-screenshot-feedback-prompt-dark.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, ti.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
		// Also capture Light mode snapshot for visual polish inspection.
		ti.SetDark(false)
		ai.prefs.Interface.Scheme = 1
		ti.Frame()
		fl, err := os.Create(filepath.Join(dir, "iphone-screenshot-feedback-prompt-light.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(fl, ti.Image()); err != nil {
			_ = fl.Close()
			t.Fatal(err)
		}
		_ = fl.Close()
		ti.SetDark(true)
		ai.prefs.Interface.Scheme = 2
		ti.Frame()
	}
	// Verify default 6s auto-dismiss TTL (prompt auto-hides after 6s).
	if ttl := ai.subsystems.feedback.capture.capturePromptExpiresAt.Sub(time.Now()); ttl <= 4*time.Second || ttl > 7*time.Second {
		t.Fatalf("expected ~6s auto-dismiss TTL, got %v", ttl)
	}

	// Clicking "反馈问题" opens the feedback sheet pre-set to Bug mode with trigger="screenshot"
	// AND automatically imports the screenshot into the feedback images list!
	if err := ti.Click(ai.msg().FeedbackCaptureReportAction()); err != nil {
		t.Fatalf("click screenshot prompt report button: %v", err)
	}
	ti.Frame()
	if !ai.subsystems.feedback.open || ai.subsystems.feedback.kind != feedbackKindBug || ai.subsystems.feedback.capture.submitTrigger != "screenshot" || !ai.subsystems.feedback.includeDiagnostics {
		t.Fatalf("expected feedback sheet opened in bug mode from screenshot, got open=%v kind=%d trigger=%q diag=%v",
			ai.subsystems.feedback.open, ai.subsystems.feedback.kind, ai.subsystems.feedback.capture.submitTrigger, ai.subsystems.feedback.includeDiagnostics)
	}
	if len(ai.subsystems.feedback.attachments) != 1 || !ai.subsystems.feedback.attachments[0].IsImage || ai.subsystems.feedback.attachments[0].Name != "kong-screenshot-auto.png" {
		t.Fatalf("expected auto-attached screenshot in feedback dialog, got %+v", ai.subsystems.feedback.attachments)
	}
	ai.closeFeedbackDialog()
	ti.Frame()

	// 2. iPad screen recording & universal-page trigger flow:
	//    - Screenshots must still trigger even while screen recording / mirroring is active.
	//    - Recording stopped triggers cleanly on any page (including Settings, Onboarding, Screensaver)
	//      and auto-attaches the screen recording video into attachments when opening feedback!
	//    - Dismissing does NOT lock out immediate subsequent screenshots.
	ap, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	ap.subsystems.mobileKeepAlive.backend = fakeKA
	ap.prefs.Interface.Language = "zh-Hans"
	tp := ui.NewTesterWith(ap.view, 1024, 768, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tp.SetScale(2)
	tp.SetInsets(24, 0, 20, 0)
	tp.Frame()

	ap.handleMobileKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "screen_recording_started"})
	ap.handleMobileKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "user_screenshot"})
	tp.Frame()
	if !ap.subsystems.feedback.capture.capturePromptVisible || ap.subsystems.feedback.capture.captureTrigger != "screenshot" {
		t.Fatalf("expected screenshot prompt even while screen capture is active, got visible=%v trigger=%q",
			ap.subsystems.feedback.capture.capturePromptVisible, ap.subsystems.feedback.capture.captureTrigger)
	}

	ap.handleMobileKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "screen_recording_stopped"})
	tp.Frame()
	if !ap.subsystems.feedback.capture.capturePromptVisible || ap.subsystems.feedback.capture.captureTrigger != "screen_recording" {
		t.Fatalf("expected screen_recording prompt visible after recording stopped, got visible=%v trigger=%q",
			ap.subsystems.feedback.capture.capturePromptVisible, ap.subsystems.feedback.capture.captureTrigger)
	}
	if !tp.HasText(ap.msg().FeedbackCaptureRecordingTitle()) {
		t.Fatalf("expected screen recording prompt title on iPad, texts=%v", tp.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "ipad-recording-feedback-prompt.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tp.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}

	// Dismissing clears the prompt, and an immediate follow-up screenshot still triggers (no cooldown lockout).
	if err := tp.Click(ap.msg().FeedbackCrashBannerDismiss()); err != nil {
		t.Fatalf("click dismiss capture prompt: %v", err)
	}
	tp.Frame()
	if ap.subsystems.feedback.capture.capturePromptVisible {
		t.Fatal("expected capture prompt dismissed after clicking dismiss")
	}

	// Must trigger & render visibly on top of in-window Settings, Onboarding, and Screensaver.
	ap.settings.Window.InWindowOpen = true
	ap.handleMobileKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "user_screenshot"})
	tp.Frame()
	if !ap.subsystems.feedback.capture.capturePromptVisible || !tp.HasText(ap.msg().FeedbackCaptureScreenshotTitle()) {
		t.Fatalf("expected capture prompt visible over mobile Settings, visible=%v texts=%v", ap.subsystems.feedback.capture.capturePromptVisible, tp.Texts())
	}
	ap.settings.Window.InWindowOpen = false
	ap.dismissCapturePrompt(time.Now())

	ap.subsystems.onboarding.open = true
	ap.handleMobileKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "user_screenshot"})
	tp.Frame()
	if !ap.subsystems.feedback.capture.capturePromptVisible || !tp.HasText(ap.msg().FeedbackCaptureScreenshotTitle()) {
		t.Fatalf("expected capture prompt visible during Onboarding, visible=%v texts=%v", ap.subsystems.feedback.capture.capturePromptVisible, tp.Texts())
	}
	ap.subsystems.onboarding.open = false
	ap.dismissCapturePrompt(time.Now())

	ap.subsystems.screensaver.open = true
	ap.handleMobileKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "screen_recording_stopped"})
	tp.Frame()
	if !ap.subsystems.feedback.capture.capturePromptVisible || !tp.HasText(ap.msg().FeedbackCaptureRecordingTitle()) {
		t.Fatalf("expected capture prompt visible during Screensaver, visible=%v texts=%v", ap.subsystems.feedback.capture.capturePromptVisible, tp.Texts())
	}
	// Clicking "反馈问题" from the screen recording prompt auto-attaches the screen recording video!
	if err := tp.Click(ap.msg().FeedbackCaptureReportAction()); err != nil {
		t.Fatalf("click recording prompt report button: %v", err)
	}
	tp.Frame()
	if !ap.subsystems.feedback.open || len(ap.subsystems.feedback.attachments) != 1 || ap.subsystems.feedback.attachments[0].Name != "kong-recording-auto.mp4" {
		t.Fatalf("expected auto-attached screen recording in feedback dialog, open=%v atts=%+v", ap.subsystems.feedback.open, ap.subsystems.feedback.attachments)
	}
}

func makeTestPNGBytes(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFeedbackMultipleImagesAndAttachmentsUploadAndUI(t *testing.T) {
	var (
		gotPayload  feedbackReportPayload
		uploadedRaw = make(map[string][]byte)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/attachments":
			name, _ := url.PathUnescape(r.Header.Get("X-Kong-Filename"))
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "read err", http.StatusBadRequest)
				return
			}
			uploadedRaw[name] = raw
			ct := r.Header.Get("Content-Type")
			isImg := strings.HasPrefix(ct, "image/")
			assetURL := fmt.Sprintf("https://github.com/kilingzhang/kong-feedback/blob/main/attachments/%s", url.PathEscape(name))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(feedbackAttachmentUploadResponse{
				OK:        true,
				Name:      name,
				MimeType:  ct,
				SizeBytes: int64(len(raw)),
				IsImage:   isImg,
				URL:       assetURL,
				RawURL:    assetURL + "?raw=1",
			})
		case "/v1/feedback":
			if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(feedbackSubmitResponse{
				OK:                  true,
				ID:                  "GH-202",
				IssueNumber:         202,
				UploadedAttachments: len(gotPayload.UploadedAttachments),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	img1 := filepath.Join(tmp, "shot-1.png")
	img2 := filepath.Join(tmp, "shot-2.png")
	logFile := filepath.Join(tmp, "session.log")
	zipFile := filepath.Join(tmp, "trace-bundle.zip")

	png1 := makeTestPNGBytes(t, 120, 80, color.RGBA{R: 58, G: 130, B: 246, A: 255})
	png2 := makeTestPNGBytes(t, 120, 80, color.RGBA{R: 34, G: 197, B: 94, A: 255})
	if err := os.WriteFile(img1, png1, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img2, png2, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logFile, []byte("token=Bearer sk-secret-token-12345678901234567890\nerror: layout clipped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zipFile, []byte("PK\x03\x04fake-zip-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.subsystems.feedback.endpointOverride = srv.URL
	a.openFeedbackDialog(false, false)

	// Add 2 images + 2 attachments (duplicate path must be deduplicated).
	added := a.addFeedbackAttachments(img1, img2, img1, logFile, zipFile)
	if added != 4 || len(a.subsystems.feedback.attachments) != 4 {
		t.Fatalf("expected 4 unique attachments, added=%d len=%d err=%s", added, len(a.subsystems.feedback.attachments), a.subsystems.feedback.errKind)
	}
	// Add a pasted clipboard PNG too -> 5 total.
	if !a.addFeedbackPastedImage(png1) || len(a.subsystems.feedback.attachments) != 5 {
		t.Fatalf("expected pasted image added, len=%d", len(a.subsystems.feedback.attachments))
	}

	// Render desktop dialog with image thumbnails and file chips.
	td := testpreview.NewTester(t, a.view, 1180, 780)
	td.SetDark(true)
	td.Frame()
	if !td.HasText("5") || !td.HasText("session.log") || !td.HasText("trace-bundle.zip") {
		t.Fatalf("expected attachment counter and file chips in desktop feedback dialog, texts=%v", td.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "desktop-feedback-attachments.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, td.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}

	// Remove the pasted image via UI remove button, leaving 4 attachments.
	pastedName := a.subsystems.feedback.attachments[4].Name
	if err := td.Click(a.msg().FeedbackRemoveAttachmentLabelFmt(pastedName)); err != nil {
		t.Fatalf("click remove pasted attachment: %v", err)
	}
	td.Frame()
	if len(a.subsystems.feedback.attachments) != 4 {
		t.Fatalf("expected 4 attachments after remove, got %d", len(a.subsystems.feedback.attachments))
	}

	// Verify unlimited attachment count: attach 8 more files -> 12 total with zero error.
	extraPaths := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		p := filepath.Join(tmp, fmt.Sprintf("extra-%d.bin", i+1))
		if err := os.WriteFile(p, []byte("extra-binary-data"), 0o600); err != nil {
			t.Fatal(err)
		}
		extraPaths = append(extraPaths, p)
	}
	if addedExtra := a.addFeedbackAttachments(extraPaths...); addedExtra != 8 || len(a.subsystems.feedback.attachments) != 12 {
		t.Fatalf("expected 12 attachments with no count limit, added=%d len=%d err=%s", addedExtra, len(a.subsystems.feedback.attachments), a.subsystems.feedback.errKind)
	}

	// Verify mobile (iPhone Pro Max) renders attachments sheet cleanly without clipping footer.
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	am, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	am.prefs.Interface.Language = "zh-Hans"
	am.openFeedbackDialog(false, false)
	am.addFeedbackAttachments(img1, img2, logFile)
	tm := ui.NewTesterWith(am.view, 440, 956, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tm.SetScale(2)
	tm.SetInsets(62, 0, 34, 0)
	tm.Frame()
	tm.Frame()
	if !tm.HasText("3") || !tm.HasText(am.msg().FeedbackSendAction()) {
		t.Fatalf("expected mobile feedback attachments + send button visible, texts=%v", tm.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "mobile-feedback-attachments.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tm.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}

	// Submit with 12 attachments even when message is empty -> must stream all 12 via /v1/attachments,
	// redact .log, preserve .zip binary verbatim, and clear dialog on success.
	a.subsystems.feedback.message = ""
	a.submitFeedbackReportAsync()
	if len(gotPayload.UploadedAttachments) != 12 {
		t.Fatalf("expected 12 uploaded attachments in submitted payload, got %d", len(gotPayload.UploadedAttachments))
	}
	if rawLog, ok := uploadedRaw["session.log"]; !ok || strings.Contains(string(rawLog), "sk-secret-token") {
		t.Fatalf("expected secret redacted from streamed text log attachment, ok=%v got=%q", ok, string(rawLog))
	}
	if rawZip, ok := uploadedRaw["trace-bundle.zip"]; !ok || string(rawZip) != "PK\x03\x04fake-zip-bytes" {
		t.Fatalf("expected binary zip attachment streamed verbatim, ok=%v got=%q", ok, string(rawZip))
	}
	if len(a.subsystems.feedback.attachments) != 0 || a.subsystems.feedback.open {
		t.Fatalf("expected attachments cleared and dialog closed after submit, len=%d open=%v", len(a.subsystems.feedback.attachments), a.subsystems.feedback.open)
	}
}

func TestFeedbackAttachmentImagePreviewAndEditorRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "bug-shot.png")
	origPNG := makeTestPNGBytes(t, 240, 160, color.RGBA{R: 58, G: 130, B: 246, A: 255})
	if err := os.WriteFile(imgPath, origPNG, 0o600); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.openFeedbackDialog(false, false)
	if added := a.addFeedbackAttachments(imgPath); added != 1 {
		t.Fatalf("expected 1 image attached, got %d", added)
	}
	attID := a.subsystems.feedback.attachments[0].ID

	tt := testpreview.NewTester(t, a.view, 1180, 780)
	tt.SetDark(true)
	tt.Frame()

	// 1. Clicking the image thumbnail opens Kong's Lightbox Preview with the Edit action.
	if err := tt.Click(a.msg().AgentPreviewFileTooltip("bug-shot.png")); err != nil {
		t.Fatalf("click feedback thumbnail to preview: %v", err)
	}
	tt.Frame()
	if !a.agent.mediaModals.imagePreview.open || a.agent.mediaModals.imagePreview.editTarget == nil || a.agent.mediaModals.imagePreview.editTarget.feedbackAttID != attID {
		t.Fatalf("expected lightbox preview open for feedback attachment %q, got open=%v target=%+v",
			attID, a.agent.mediaModals.imagePreview.open, a.agent.mediaModals.imagePreview.editTarget)
	}

	// 2. Clicking Edit in the preview toolbar opens Kong's full Image Editor for that attachment.
	if err := tt.Click(a.msg().AgentImageEdit()); err != nil {
		t.Fatalf("click edit inside preview toolbar: %v", err)
	}
	tt.Frame()
	if !a.agent.mediaModals.imageEditor.open || a.agent.mediaModals.imageEditor.target.feedbackAttID != attID || a.agent.mediaModals.imageEditor.workingRGBA == nil {
		t.Fatalf("expected image editor open and decoded for %q, got open=%v target=%+v rgba=%v",
			attID, a.agent.mediaModals.imageEditor.open, a.agent.mediaModals.imageEditor.target, a.agent.mediaModals.imageEditor.workingRGBA != nil)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "desktop-feedback-image-editor.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}

	// 3. Apply a real edit (rotate 90° CW + save) and verify the feedback attachment bytes & dimensions updated in-place.
	a.agent.mediaModals.imageEditor.rotate90CW()
	a.saveImageEditor()
	tt.Frame()
	if a.agent.mediaModals.imageEditor.open {
		t.Fatal("expected image editor closed after save")
	}
	if !a.subsystems.feedback.open {
		t.Fatal("expected feedback dialog to remain open after saving edited image")
	}
	updated := a.subsystems.feedback.attachments[0]
	if bytes.Equal(updated.Data, origPNG) {
		t.Fatal("expected edited PNG bytes to replace original attachment data")
	}
	imgCfg, _, err := image.DecodeConfig(bytes.NewReader(updated.Data))
	if err != nil {
		t.Fatalf("decode edited feedback attachment: %v", err)
	}
	if imgCfg.Width != 160 || imgCfg.Height != 240 {
		t.Fatalf("expected 90° rotated dimensions 160x240, got %dx%d", imgCfg.Width, imgCfg.Height)
	}
}

func makeSyntheticIPSReport(appVer, bundleID, excSignal, procPath, extraPad string) []byte {
	hdr := fmt.Sprintf(`{"app_name":"Kong","timestamp":"2026-11-23 18:49:33.00 +0800","app_version":%q,"build_version":"1","bundleID":%q,"os_version":"macOS 27.2 (26B123)","incident_id":"11111111-2222-3333-4444-555555555555"}`, appVer, bundleID)
	body := fmt.Sprintf(`{
  "captureTime": "2026-11-23 18:49:33.1234 +0800",
  "procName": "Kong",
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
}`, procPath, bundleID, excSignal, appVer, bundleID, extraPad)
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
	projects := []diagProjectRedaction{{ID: "proj-1", RootPath: fakeProj}}

	// Build a >60 KiB .ips report (larger than maxFeedbackCrashTraceBytes = 40 KiB)
	// so the old tail-read code would have truncated the version/exception header.
	bigPad := strings.Repeat("REGION_PADDING_LINE_0123456789ABCDEF\n", 1800)

	// 1. Stale older-version .ips (0.2.25) must be skipped when running 0.2.29.
	oldPath := filepath.Join(crashDir, "Kong-2026-11-23-184933.ips")
	oldBytes := makeSyntheticIPSReport("0.2.25", "app.kong", "SIGABRT", fakeHome+"/Applications/Kong.app/Contents/MacOS/Kong", bigPad)
	if len(oldBytes) <= maxFeedbackCrashTraceBytes {
		t.Fatalf("expected synthetic .ips > %d bytes, got %d", maxFeedbackCrashTraceBytes, len(oldBytes))
	}
	if err := os.WriteFile(oldPath, oldBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if found := detectPendingCrashReport("", crashDir, fakeHome, projects, "", "0.2.29", time.Now()); found != nil {
		t.Fatalf("expected older-version 0.2.25 .ips crash to be filtered out under 0.2.29, got %+v", found)
	}

	// 2. Current-version .ips (0.2.29) must be detected with FULL header + faulting thread,
	// redacted paths, and a deterministic signature independent of vmSummary / register noise.
	curPath := filepath.Join(crashDir, "Kong-2026-11-24-015832.ips")
	curBytesA := makeSyntheticIPSReport("0.2.29", "app.kong", "SIGABRT", fakeProj+"/Kong.app/Contents/MacOS/Kong", bigPad)
	curBytesB := makeSyntheticIPSReport("0.2.29", "app.kong", "SIGABRT", fakeProj+"/Kong.app/Contents/MacOS/Kong", bigPad+"DIFFERENT_TAIL_NOISE_999")
	if err := os.WriteFile(curPath, curBytesA, 0o600); err != nil {
		t.Fatal(err)
	}
	foundA := detectPendingCrashReport("", crashDir, fakeHome, projects, "", "0.2.29", time.Now())
	if foundA == nil {
		t.Fatal("expected current-version 0.2.29 .ips crash to be detected")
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

	// Verify deterministic .ips signature across differing non-stack tail content.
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
	oldBytes := makeSyntheticIPSReport(
		"0.2.25",
		"app.kong",
		"SIGABRT",
		fakeHome+"/Applications/Kong.app/Contents/MacOS/Kong",
		hugePad,
	)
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
	if found := detectPendingCrashReport("", crashDir, fakeHome, nil, "", "0.2.29", time.Now()); found != nil {
		t.Fatalf("expected older-version .ips beyond read cap to be filtered, got %+v", found)
	}
}
