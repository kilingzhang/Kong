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
	shellui "kong/internal/ui/shell"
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

func TestFeedbackReportSubmitAndUIModalDesktopAndMobile(t *testing.T) {
	var (
		gotPath    string
		gotToken   string
		gotPayload shellui.FeedbackReportPayload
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
		_ = json.NewEncoder(w).Encode(shellui.FeedbackSubmitResponse{OK: true, ID: "GH-101", IssueNumber: 101})
	}))
	defer srv.Close()

	tmp := t.TempDir()
	t.Setenv("KONG_STATE_DIR", filepath.Join(tmp, "Kong"))
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(tmp, "Kong", "preferences.json"))

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.server.cfg.StateDir = filepath.Join(tmp, "Kong")
	a.shell().Feedback.EndpointOverride = srv.URL
	a.shell().Feedback.TokenOverride = "client-test-token"
	a.shell().Feedback.Capture.PendingCrash = &shellui.PendingCrashReport{
		Key:       "go-crash.log.1|42|1700000000",
		Source:    "go-crash.log.1",
		SizeBytes: 42,
		Signature: "a1b2c3d4e5f6",
		Trace:     "panic: test crash",
	}
	a.shell().Feedback.Capture.CrashBannerVisible = true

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
	if !a.shell().Feedback.Open || a.shell().Feedback.Kind != shellui.FeedbackKindCrash {
		t.Fatalf("expected feedback dialog open in crash mode, got open=%v kind=%d", a.shell().Feedback.Open, a.shell().Feedback.Kind)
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
	a.shell().Feedback.Message = "打开多台设备后闪退"
	a.shell().Feedback.Contact = "tester@example.com"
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
	if a.shell().Feedback.Open || a.shell().Feedback.Capture.PendingCrash != nil || a.prefs.Developer.LastReportedCrashKey != "go-crash.log.1|42|1700000000" {
		t.Fatalf("expected dialog closed and crash key recorded, got open=%v pending=%v key=%q",
			a.shell().Feedback.Open, a.shell().Feedback.Capture.PendingCrash, a.prefs.Developer.LastReportedCrashKey)
	}

	// Verify mobile (iPhone Pro Max 440x956) renders feedback sheet cleanly as well.
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	am, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	am.prefs.Interface.Language = "zh-Hans"
	am.shell().OpenFeedbackDialog(false, false)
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
	a.shell().Feedback.Capture.PendingCrash = nil // No anomaly/crash present

	// Tray menu always exposes Send Feedback on macOS.
	if item := a.shell().TrayMenu().ItemByID("tray-send-feedback"); item == nil || item.Label != "反馈问题…" {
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
	if !a.shell().Feedback.Open || a.shell().Feedback.Capture.SubmitTrigger != "sidebar" {
		t.Fatalf("expected feedback dialog opened from sidebar, got open=%v trigger=%q", a.shell().Feedback.Open, a.shell().Feedback.Capture.SubmitTrigger)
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
	ai.mobileRuntime().KeepAlive.Backend = fakeKA
	ai.prefs.Interface.Language = "zh-Hans"
	ti := ui.NewTesterWith(ai.view, 440, 956, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	ti.SetScale(2)
	ti.SetInsets(62, 0, 34, 0)
	ti.Frame()

	ai.mobileRuntime().HandleKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "user_screenshot"})
	ti.Frame()
	if !ai.shell().Feedback.Capture.CapturePromptVisible || ai.shell().Feedback.Capture.CaptureTrigger != "screenshot" {
		t.Fatalf("expected screenshot prompt visible, got visible=%v trigger=%q", ai.shell().Feedback.Capture.CapturePromptVisible, ai.shell().Feedback.Capture.CaptureTrigger)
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
	if ttl := ai.shell().Feedback.Capture.CapturePromptExpiresAt.Sub(time.Now()); ttl <= 4*time.Second || ttl > 7*time.Second {
		t.Fatalf("expected ~6s auto-dismiss TTL, got %v", ttl)
	}

	// Clicking "反馈问题" opens the feedback sheet pre-set to Bug mode with trigger="screenshot"
	// AND automatically imports the screenshot into the feedback images list!
	if err := ti.Click(ai.msg().FeedbackCaptureReportAction()); err != nil {
		t.Fatalf("click screenshot prompt report button: %v", err)
	}
	ti.Frame()
	if !ai.shell().Feedback.Open || ai.shell().Feedback.Kind != shellui.FeedbackKindBug || ai.shell().Feedback.Capture.SubmitTrigger != "screenshot" || !ai.shell().Feedback.IncludeDiagnostics {
		t.Fatalf("expected feedback sheet opened in bug mode from screenshot, got open=%v kind=%d trigger=%q diag=%v",
			ai.shell().Feedback.Open, ai.shell().Feedback.Kind, ai.shell().Feedback.Capture.SubmitTrigger, ai.shell().Feedback.IncludeDiagnostics)
	}
	if len(ai.shell().Feedback.Attachments) != 1 || !ai.shell().Feedback.Attachments[0].IsImage || ai.shell().Feedback.Attachments[0].Name != "kong-screenshot-auto.png" {
		t.Fatalf("expected auto-attached screenshot in feedback dialog, got %+v", ai.shell().Feedback.Attachments)
	}
	if err := ti.Click(ai.msg().ServerCancel()); err != nil {
		t.Fatalf("close feedback dialog: %v", err)
	}
	ti.Frame()

	// 2. iPad screen recording & universal-page trigger flow:
	//    - Screenshots must still trigger even while screen recording / mirroring is active.
	//    - Recording stopped triggers cleanly on any page (including Settings, Onboarding, Screensaver)
	//      and auto-attaches the screen recording video into attachments when opening feedback!
	//    - Dismissing does NOT lock out immediate subsequent screenshots.
	ap, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	ap.mobileRuntime().KeepAlive.Backend = fakeKA
	ap.prefs.Interface.Language = "zh-Hans"
	tp := ui.NewTesterWith(ap.view, 1024, 768, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tp.SetScale(2)
	tp.SetInsets(24, 0, 20, 0)
	tp.Frame()

	ap.mobileRuntime().HandleKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "screen_recording_started"})
	ap.mobileRuntime().HandleKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "user_screenshot"})
	tp.Frame()
	if !ap.shell().Feedback.Capture.CapturePromptVisible || ap.shell().Feedback.Capture.CaptureTrigger != "screenshot" {
		t.Fatalf("expected screenshot prompt even while screen capture is active, got visible=%v trigger=%q",
			ap.shell().Feedback.Capture.CapturePromptVisible, ap.shell().Feedback.Capture.CaptureTrigger)
	}

	ap.mobileRuntime().HandleKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "screen_recording_stopped"})
	tp.Frame()
	if !ap.shell().Feedback.Capture.CapturePromptVisible || ap.shell().Feedback.Capture.CaptureTrigger != "screen_recording" {
		t.Fatalf("expected screen_recording prompt visible after recording stopped, got visible=%v trigger=%q",
			ap.shell().Feedback.Capture.CapturePromptVisible, ap.shell().Feedback.Capture.CaptureTrigger)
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
	if ap.shell().Feedback.Capture.CapturePromptVisible {
		t.Fatal("expected capture prompt dismissed after clicking dismiss")
	}

	// Must trigger & render visibly on top of in-window Settings, Onboarding, and Screensaver.
	ap.settings.Window.InWindowOpen = true
	ap.mobileRuntime().HandleKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "user_screenshot"})
	tp.Frame()
	if !ap.shell().Feedback.Capture.CapturePromptVisible || !tp.HasText(ap.msg().FeedbackCaptureScreenshotTitle()) {
		t.Fatalf("expected capture prompt visible over mobile Settings, visible=%v texts=%v", ap.shell().Feedback.Capture.CapturePromptVisible, tp.Texts())
	}
	ap.settings.Window.InWindowOpen = false
	_ = tp.Click(ap.msg().FeedbackCrashBannerDismiss())
	tp.Frame()

	ap.shell().Onboarding.Open = true
	ap.mobileRuntime().HandleKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "user_screenshot"})
	tp.Frame()
	if !ap.shell().Feedback.Capture.CapturePromptVisible || !tp.HasText(ap.msg().FeedbackCaptureScreenshotTitle()) {
		t.Fatalf("expected capture prompt visible during Onboarding, visible=%v texts=%v", ap.shell().Feedback.Capture.CapturePromptVisible, tp.Texts())
	}
	ap.shell().Onboarding.Open = false
	_ = tp.Click(ap.msg().FeedbackCrashBannerDismiss())
	tp.Frame()

	ap.shell().Screensaver.Open = true
	ap.mobileRuntime().HandleKeepAliveStatus(mobilekeepalive.Status{Supported: true, LastEvent: "screen_recording_stopped"})
	tp.Frame()
	if !ap.shell().Feedback.Capture.CapturePromptVisible || !tp.HasText(ap.msg().FeedbackCaptureRecordingTitle()) {
		t.Fatalf("expected capture prompt visible during Screensaver, visible=%v texts=%v", ap.shell().Feedback.Capture.CapturePromptVisible, tp.Texts())
	}
	// Clicking "反馈问题" from the screen recording prompt auto-attaches the screen recording video!
	if err := tp.Click(ap.msg().FeedbackCaptureReportAction()); err != nil {
		t.Fatalf("click recording prompt report button: %v", err)
	}
	tp.Frame()
	if !ap.shell().Feedback.Open || len(ap.shell().Feedback.Attachments) != 1 || ap.shell().Feedback.Attachments[0].Name != "kong-recording-auto.mp4" {
		t.Fatalf("expected auto-attached screen recording in feedback dialog, open=%v atts=%+v", ap.shell().Feedback.Open, ap.shell().Feedback.Attachments)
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
		gotPayload  shellui.FeedbackReportPayload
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
			_ = json.NewEncoder(w).Encode(shellui.FeedbackAttachmentUploadResponse{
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
			_ = json.NewEncoder(w).Encode(shellui.FeedbackSubmitResponse{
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
	a.shell().Feedback.EndpointOverride = srv.URL
	a.shell().OpenFeedbackDialog(false, false)

	// Add 2 images + 2 attachments (duplicate path must be deduplicated).
	added := a.shell().AddFeedbackAttachments(img1, img2, img1, logFile, zipFile)
	if added != 4 || len(a.shell().Feedback.Attachments) != 4 {
		t.Fatalf("expected 4 unique attachments, added=%d len=%d err=%s", added, len(a.shell().Feedback.Attachments), a.shell().Feedback.ErrKind)
	}
	img3 := filepath.Join(tmp, "shot-3.png")
	if err := os.WriteFile(img3, png1, 0o600); err != nil {
		t.Fatal(err)
	}
	// Add a 3rd PNG file too -> 5 total.
	if added := a.shell().AddFeedbackAttachments(img3); added != 1 || len(a.shell().Feedback.Attachments) != 5 {
		t.Fatalf("expected 5th image added, added=%d len=%d", added, len(a.shell().Feedback.Attachments))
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
	pastedName := a.shell().Feedback.Attachments[4].Name
	if err := td.Click(a.msg().FeedbackRemoveAttachmentLabelFmt(pastedName)); err != nil {
		t.Fatalf("click remove pasted attachment: %v", err)
	}
	td.Frame()
	if len(a.shell().Feedback.Attachments) != 4 {
		t.Fatalf("expected 4 attachments after remove, got %d", len(a.shell().Feedback.Attachments))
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
	if addedExtra := a.shell().AddFeedbackAttachments(extraPaths...); addedExtra != 8 || len(a.shell().Feedback.Attachments) != 12 {
		t.Fatalf("expected 12 attachments with no count limit, added=%d len=%d err=%s", addedExtra, len(a.shell().Feedback.Attachments), a.shell().Feedback.ErrKind)
	}

	// Verify mobile (iPhone Pro Max) renders attachments sheet cleanly without clipping footer.
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	am, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	am.prefs.Interface.Language = "zh-Hans"
	am.shell().OpenFeedbackDialog(false, false)
	am.shell().AddFeedbackAttachments(img1, img2, logFile)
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
	a.shell().Feedback.Message = ""
	if err := td.Click(a.msg().FeedbackSendAction()); err != nil {
		t.Fatalf("click send feedback with 12 attachments: %v", err)
	}
	td.Frame()
	if len(gotPayload.UploadedAttachments) != 12 {
		t.Fatalf("expected 12 uploaded attachments in submitted payload, got %d", len(gotPayload.UploadedAttachments))
	}
	if rawLog, ok := uploadedRaw["session.log"]; !ok || strings.Contains(string(rawLog), "sk-secret-token") {
		t.Fatalf("expected secret redacted from streamed text log attachment, ok=%v got=%q", ok, string(rawLog))
	}
	if rawZip, ok := uploadedRaw["trace-bundle.zip"]; !ok || string(rawZip) != "PK\x03\x04fake-zip-bytes" {
		t.Fatalf("expected binary zip attachment streamed verbatim, ok=%v got=%q", ok, string(rawZip))
	}
	if len(a.shell().Feedback.Attachments) != 0 || a.shell().Feedback.Open {
		t.Fatalf("expected attachments cleared and dialog closed after submit, len=%d open=%v", len(a.shell().Feedback.Attachments), a.shell().Feedback.Open)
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
	a.shell().OpenFeedbackDialog(false, false)
	if added := a.shell().AddFeedbackAttachments(imgPath); added != 1 {
		t.Fatalf("expected 1 image attached, got %d", added)
	}
	attID := a.shell().Feedback.Attachments[0].ID

	tt := testpreview.NewTester(t, a.view, 1180, 780)
	tt.SetDark(true)
	tt.Frame()

	// 1. Clicking the image thumbnail opens Kong's Lightbox Preview with the Edit action.
	if err := tt.Click(a.msg().AgentPreviewFileTooltip("bug-shot.png")); err != nil {
		t.Fatalf("click feedback thumbnail to preview: %v", err)
	}
	tt.Frame()
	if !a.media().ImagePreview.Open || a.media().ImagePreview.EditTarget == nil || a.media().ImagePreview.EditTarget.FeedbackAttID != attID {
		t.Fatalf("expected lightbox preview open for feedback attachment %q, got open=%v target=%+v",
			attID, a.media().ImagePreview.Open, a.media().ImagePreview.EditTarget)
	}

	// 2. Clicking Edit in the preview toolbar opens Kong's full Image Editor for that attachment.
	if err := tt.Click(a.msg().AgentImageEdit()); err != nil {
		t.Fatalf("click edit inside preview toolbar: %v", err)
	}
	tt.Frame()
	if !a.media().Editor.Open || a.media().Editor.Target.FeedbackAttID != attID || a.media().Editor.WorkingRGBA == nil {
		t.Fatalf("expected image editor open and decoded for %q, got open=%v target=%+v rgba=%v",
			attID, a.media().Editor.Open, a.media().Editor.Target, a.media().Editor.WorkingRGBA != nil)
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
	click(t, tt, a.msg().AgentImageEditorRotate())
	tt.Frame()
	click(t, tt, a.msg().AgentImageEditorDone())
	tt.Frame()
	if a.media().Editor.Open {
		t.Fatal("expected image editor closed after save")
	}
	if !a.shell().Feedback.Open {
		t.Fatal("expected feedback dialog to remain open after saving edited image")
	}
	updated := a.shell().Feedback.Attachments[0]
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
