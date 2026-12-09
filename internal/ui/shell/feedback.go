package shell

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	FeedbackKindFeedback = 0
	FeedbackKindBug      = 1
	FeedbackKindCrash    = 2

	maxFeedbackCrashTraceBytes  = 40 << 10 // 40 KiB redacted trace
	maxIPSReadBytes             = 2 << 20  // 2 MiB safety cap for reading full macOS .ips JSON reports
	feedbackThumbDecodeMaxBytes = 32 << 20 // decode UI thumbnails for images <= 32 MiB; larger images still upload intact
	feedbackTextRedactMaxBytes  = 4 << 20  // redact secrets/paths in text/log attachments <= 4 MiB before upload
	feedbackHTTPTimeout         = 45 * time.Second
	feedbackUploadTimeout       = 10 * time.Minute // generous per-attachment streaming timeout for large recordings
	mobileCapturePromptTTL      = 6 * time.Second
)

type FeedbackAttachment struct {
	ID        string
	Path      string
	Name      string
	MimeType  string
	SizeBytes int64
	IsImage   bool
	Data      []byte // populated only for in-memory pasted or edited images; file-backed attachments stream from Path
	Thumb     ui.ImageSource
}

type PendingCrashReport struct {
	Key        string
	Source     string
	SizeBytes  int64
	ModTime    time.Time
	IncidentID string
	Signature  string
	Trace      string
}

type FeedbackReportState struct {
	Open               bool
	OpenInSettings     bool
	Kind               int // 0=feedback, 1=bug, 2=crash
	Message            string
	Contact            string
	IncludeDiagnostics bool
	IncludeCrashTrace  bool
	Attachments        []FeedbackAttachment
	NextAttachmentSeq  int
	Sending            bool
	UploadIndex        int
	UploadTotal        int
	Capture            FeedbackCapturePromptState
	ErrKind            string // "", "message_required", "not_configured", "send_failed", "attachment_read_failed"
	ErrDetail          string
	LastReportID       string
	// Optional test hooks:
	EndpointOverride string
	TokenOverride    string
	HTTPClient       *http.Client
}

type FeedbackCapturePromptState struct {
	CapturingMedia     bool
	PendingCrash       *PendingCrashReport
	CrashBannerVisible bool
	StartupChecked     bool
	// Mobile (iPhone/iPad) screenshot & screen-recording prompt state:
	CaptureTrigger         string // "", "screenshot", "screen_recording"
	CapturePromptVisible   bool
	CapturePromptExpiresAt time.Time
	ScreenRecordingActive  bool
	SubmitTrigger          string // "manual", "sidebar", "tray", "screenshot", "screen_recording", "crash_prompt"
}

type FeedbackUploadedAttachment struct {
	Name      string `json:"name"`
	MimeType  string `json:"mime_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	IsImage   bool   `json:"is_image,omitempty"`
	URL       string `json:"url"`
	RawURL    string `json:"raw_url,omitempty"`
}

type FeedbackAttachmentUploadResponse struct {
	OK        bool   `json:"ok"`
	Name      string `json:"name,omitempty"`
	MimeType  string `json:"mime_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	IsImage   bool   `json:"is_image,omitempty"`
	URL       string `json:"url,omitempty"`
	RawURL    string `json:"raw_url,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type FeedbackReportPayload struct {
	Kind                string                       `json:"kind"`
	Trigger             string                       `json:"trigger,omitempty"`
	Title               string                       `json:"title,omitempty"`
	Message             string                       `json:"message,omitempty"`
	Contact             string                       `json:"contact,omitempty"`
	Platform            string                       `json:"platform"`
	AppVersion          string                       `json:"app_version,omitempty"`
	CoreBuildID         string                       `json:"core_build_id,omitempty"`
	OSVersion           string                       `json:"os_version,omitempty"`
	Arch                string                       `json:"arch,omitempty"`
	Locale              string                       `json:"locale,omitempty"`
	DeviceModel         string                       `json:"device_model,omitempty"`
	CrashSignature      string                       `json:"crash_signature,omitempty"`
	CrashIncidentID     string                       `json:"crash_incident_id,omitempty"`
	CrashSource         string                       `json:"crash_source,omitempty"`
	CrashTrace          string                       `json:"crash_trace,omitempty"`
	DiagnosticsSummary  string                       `json:"diagnostics_summary,omitempty"`
	UploadedAttachments []FeedbackUploadedAttachment `json:"uploaded_attachments,omitempty"`
}

type FeedbackSubmitResponse struct {
	OK                  bool   `json:"ok"`
	ID                  string `json:"id,omitempty"`
	IssueNumber         int    `json:"issueNumber,omitempty"`
	Deduplicated        bool   `json:"deduplicated,omitempty"`
	UploadedAttachments int    `json:"uploadedAttachments,omitempty"`
	Reason              string `json:"reason,omitempty"`
}

func (ctl *Controller) feedbackEndpointURL() string {
	if s := strings.TrimSpace(ctl.Feedback.EndpointOverride); s != "" {
		return strings.TrimRight(s, "/")
	}
	if s := strings.TrimSpace(os.Getenv("KONG_FEEDBACK_URL")); s != "" {
		return strings.TrimRight(s, "/")
	}
	defURL, _ := ctl.host.FeedbackEndpointDefaults()
	return strings.TrimRight(strings.TrimSpace(defURL), "/")
}

func (ctl *Controller) feedbackAuthToken() string {
	if s := strings.TrimSpace(ctl.Feedback.TokenOverride); s != "" {
		return s
	}
	if s := strings.TrimSpace(os.Getenv("KONG_FEEDBACK_TOKEN")); s != "" {
		return s
	}
	_, defTok := ctl.host.FeedbackEndpointDefaults()
	return strings.TrimSpace(defTok)
}

func (ctl *Controller) feedbackPlatformName() string {
	switch runtime.GOOS {
	case "darwin":
		if !ctl.host.IsDesktopPlatform() {
			if ctl.host.Viewport().WindowW >= 740 {
				return "ipados"
			}
			return "ios"
		}
		return "macos"
	case "ios":
		if ctl.host.Viewport().WindowW >= 740 {
			return "ipados"
		}
		return "ios"
	case "android":
		return "android"
	case "windows":
		return "windows"
	default:
		return "linux"
	}
}

func feedbackKindString(kind int) string {
	switch kind {
	case FeedbackKindBug:
		return "bug"
	case FeedbackKindCrash:
		return "crash"
	default:
		return "feedback"
	}
}

// CheckPendingCrashOnStartup performs a single bounded check off the main thread
// for an unreported crash from the previous session. Zero timers or polling loops.
func (ctl *Controller) CheckPendingCrashOnStartup() {
	if ctl == nil || ctl.host.IsCanary() || ctl.Feedback.Capture.StartupChecked {
		return
	}
	ctl.Feedback.Capture.StartupChecked = true
	crashCtx := ctl.crashEnvContext()
	if crashCtx.StateDir == "" {
		return
	}
	lastKey := ctl.host.Prefs().Developer.LastReportedCrashKey
	currentVersion := ctl.AppVersion()

	go func() {
		found := detectPendingCrashReport(DetectCrashOpts{
			StateDir:          crashCtx.StateDir,
			CrashDir:          crashCtx.CrashDir,
			Home:              crashCtx.Home,
			Projects:          crashCtx.Projects,
			LastReportedKey:   lastKey,
			CurrentAppVersion: currentVersion,
			Now:               time.Now(),
		})
		if found == nil {
			return
		}
		mygo.RunOnMain(func() {
			if ctl.host.AllowQuit() || ctl.host.Prefs().Developer.LastReportedCrashKey == found.Key {
				return
			}
			ctl.Feedback.Capture.PendingCrash = found
			ctl.Feedback.Capture.CrashBannerVisible = true
			tx := ctl.host.Messages(nil)
			ctl.QueueToast("warning", tx.FeedbackCrashDetectedTitle(), tx.FeedbackCrashDetectedDetail())
			ctl.host.InvalidateAllWindows()
		})
	}()
}

func (ctl *Controller) OpenFeedbackDialog(crashMode bool, fromSettings bool) {
	trigger := "settings"
	if crashMode {
		trigger = "crash_prompt"
	} else if !fromSettings {
		trigger = "menu"
	}
	ctl.OpenFeedbackDialogWithTrigger(crashMode, fromSettings, trigger)
}

func (ctl *Controller) OpenFeedbackDialogWithTrigger(crashMode bool, fromSettings bool, trigger string) {
	f := &ctl.Feedback
	f.Open = true
	f.OpenInSettings = fromSettings
	f.Capture.CapturePromptVisible = false
	f.Capture.SubmitTrigger = strings.TrimSpace(trigger)
	f.ErrKind = ""
	f.ErrDetail = ""
	f.Sending = false
	if !f.IncludeDiagnostics && f.Message == "" {
		f.IncludeDiagnostics = true
	}
	if crashMode && f.Capture.PendingCrash != nil {
		f.Kind = FeedbackKindCrash
		f.IncludeCrashTrace = true
		f.IncludeDiagnostics = true
	} else {
		if f.Kind == FeedbackKindCrash && f.Capture.PendingCrash == nil {
			f.Kind = FeedbackKindFeedback
		}
		f.IncludeCrashTrace = f.Capture.PendingCrash != nil && f.Kind == FeedbackKindCrash
	}
	ctl.host.InvalidateAllWindows()
}

// OnMobileCaptureEvent responds to native iOS/iPadOS screenshot and screen-recording
// notifications across every page and state. While the feedback dialog itself is
// already open, the prompt card is omitted so it does not cover the active composer.
func (ctl *Controller) OnMobileCaptureEvent(event string, now time.Time) {
	if ctl == nil || ctl.host.AllowQuit() || ctl.host.IsDesktopPlatform() {
		return
	}
	f := &ctl.Feedback
	switch event {
	case "screen_recording_started":
		f.Capture.ScreenRecordingActive = true
	case "screen_recording_stopped":
		f.Capture.ScreenRecordingActive = false
		if f.Open {
			return
		}
		f.Capture.CaptureTrigger = "screen_recording"
		f.Capture.CapturePromptVisible = true
		f.Capture.CapturePromptExpiresAt = now.Add(mobileCapturePromptTTL)
		ctl.host.InvalidateAllWindows()
	case "user_screenshot":
		if f.Open {
			return
		}
		f.Capture.CaptureTrigger = "screenshot"
		f.Capture.CapturePromptVisible = true
		f.Capture.CapturePromptExpiresAt = now.Add(mobileCapturePromptTTL)
		ctl.host.InvalidateAllWindows()
	}
}

func (ctl *Controller) dismissCapturePrompt(_ time.Time) {
	f := &ctl.Feedback
	f.Capture.CapturePromptVisible = false
	f.Capture.CapturePromptExpiresAt = time.Time{}
	ctl.host.InvalidateAllWindows()
}

func (ctl *Controller) openFeedbackFromCapturePrompt() {
	f := &ctl.Feedback
	trig := f.Capture.CaptureTrigger
	if trig == "" {
		trig = "screenshot"
	}
	f.Capture.CapturePromptVisible = false
	f.Capture.CapturePromptExpiresAt = time.Time{}
	f.Kind = FeedbackKindBug
	f.IncludeDiagnostics = true
	ctl.OpenFeedbackDialogWithTrigger(false, false, trig)
	ctl.attachRecentMobileCaptureAsync(trig)
}

func (ctl *Controller) attachRecentMobileCaptureAsync(kind string) {
	if ctl == nil || ctl.host.IsDesktopPlatform() {
		return
	}
	ctl.Feedback.Capture.CapturingMedia = true
	ctl.host.InvalidateAllWindows()

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		path, err := ctl.host.ExportMobileCapture(ctx, kind)
		ctl.host.RunHubUIUpdate(func() {
			ctl.Feedback.Capture.CapturingMedia = false
			if err == nil && strings.TrimSpace(path) != "" {
				ctl.AddFeedbackAttachments(path)
			} else {
				ctl.host.InvalidateAllWindows()
			}
		})
	}

	if !ctl.host.RuntimeReady() {
		run()
		return
	}
	go run()
}

func (ctl *Controller) closeFeedbackDialog() {
	ctl.Feedback.Open = false
	ctl.Feedback.ErrKind = ""
	ctl.Feedback.ErrDetail = ""
	ctl.host.InvalidateAllWindows()
}

func (ctl *Controller) dismissPendingCrashReport() {
	if ctl.Feedback.Capture.PendingCrash != nil {
		ctl.host.Prefs().Developer.LastReportedCrashKey = ctl.Feedback.Capture.PendingCrash.Key
		ctl.host.PreferencesChanged()
	}
	ctl.Feedback.Capture.PendingCrash = nil
	ctl.Feedback.Capture.CrashBannerVisible = false
	ctl.host.InvalidateAllWindows()
}

func feedbackAttachmentMIME(ext string) (mimeType string, isImage bool) {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".webp":
		return "image/webp", true
	case ".gif":
		return "image/gif", true
	case ".heic", ".heif":
		return "image/heic", true
	case ".svg":
		return "image/svg+xml", true
	case ".mp4", ".m4v":
		return "video/mp4", false
	case ".mov":
		return "video/quicktime", false
	case ".webm":
		return "video/webm", false
	case ".pdf":
		return "application/pdf", false
	case ".zip":
		return "application/zip", false
	case ".json", ".jsonl":
		return "application/json", false
	case ".txt", ".log", ".md", ".ips", ".crash", ".diff", ".patch", ".yaml", ".yml", ".toml", ".csv", ".xml", ".ini", ".conf":
		return "text/plain", false
	default:
		return "application/octet-stream", false
	}
}

func isFeedbackTextAttachment(ext string) bool {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".txt", ".log", ".json", ".jsonl", ".md", ".ips", ".crash", ".diff", ".patch", ".yaml", ".yml", ".toml", ".csv", ".xml", ".ini", ".conf":
		return true
	default:
		return false
	}
}

func ReadFeedbackAttachmentBytes(att *FeedbackAttachment) ([]byte, error) {
	if att == nil {
		return nil, os.ErrNotExist
	}
	if len(att.Data) > 0 {
		return append([]byte(nil), att.Data...), nil
	}
	if strings.TrimSpace(att.Path) == "" {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(att.Path)
}

func decodeFeedbackThumbnail(ext string, data []byte) ui.ImageSource {
	if len(data) == 0 {
		return nil
	}
	if strings.EqualFold(ext, ".svg") {
		src, _ := ui.ParseSVG(data)
		return src
	}
	src, _ := ui.DecodeBitmap(data)
	return src
}

func (ctl *Controller) AddFeedbackAttachments(paths ...string) int {
	if len(paths) == 0 {
		return 0
	}
	f := &ctl.Feedback
	added := 0

	for _, rawPath := range paths {
		clean := strings.TrimSpace(rawPath)
		if clean == "" {
			continue
		}
		clean = filepath.Clean(clean)
		if abs, err := filepath.Abs(clean); err == nil {
			clean = abs
		}
		dup := false
		for _, existing := range f.Attachments {
			if existing.Path != "" && existing.Path == clean {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		info, err := os.Stat(clean)
		name := filepath.Base(clean)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
			f.ErrKind = "attachment_read_failed"
			f.ErrDetail = name
			continue
		}
		ext := filepath.Ext(name)
		mimeType, isImage := feedbackAttachmentMIME(ext)

		var thumb ui.ImageSource
		if isImage && info.Size() <= feedbackThumbDecodeMaxBytes {
			if raw, rErr := os.ReadFile(clean); rErr == nil && len(raw) > 0 {
				thumb = decodeFeedbackThumbnail(ext, raw)
			}
		}

		f.NextAttachmentSeq++
		f.Attachments = append(f.Attachments, FeedbackAttachment{
			ID:        fmt.Sprintf("att-%d", f.NextAttachmentSeq),
			Path:      clean,
			Name:      name,
			MimeType:  mimeType,
			SizeBytes: info.Size(),
			IsImage:   isImage,
			Thumb:     thumb,
		})
		added++
	}
	if added > 0 && f.ErrKind == "message_required" {
		f.ErrKind = ""
		f.ErrDetail = ""
	}
	ctl.host.InvalidateAllWindows()
	return added
}

func (ctl *Controller) addFeedbackPastedImage(pngBytes []byte) bool {
	if len(pngBytes) == 0 {
		return false
	}
	f := &ctl.Feedback
	data := append([]byte(nil), pngBytes...)
	name := fmt.Sprintf("screenshot-%s.png", time.Now().Format("150405"))
	thumb := decodeFeedbackThumbnail(".png", data)
	f.NextAttachmentSeq++
	f.Attachments = append(f.Attachments, FeedbackAttachment{
		ID:        fmt.Sprintf("att-%d", f.NextAttachmentSeq),
		Name:      name,
		MimeType:  "image/png",
		SizeBytes: int64(len(data)),
		IsImage:   true,
		Data:      data,
		Thumb:     thumb,
	})
	if f.ErrKind == "message_required" {
		f.ErrKind = ""
		f.ErrDetail = ""
	}
	ctl.host.InvalidateAllWindows()
	return true
}

func (ctl *Controller) removeFeedbackAttachment(index int) {
	f := &ctl.Feedback
	if index < 0 || index >= len(f.Attachments) {
		return
	}
	f.Attachments = append(f.Attachments[:index], f.Attachments[index+1:]...)
	if len(f.Attachments) == 0 {
		f.Attachments = nil
	}
	if f.ErrKind == "attachment_read_failed" {
		f.ErrKind = ""
		f.ErrDetail = ""
	}
	ctl.host.InvalidateAllWindows()
}

func (ctl *Controller) FindFeedbackAttachmentByID(attID string) (int, *FeedbackAttachment) {
	if attID == "" {
		return -1, nil
	}
	for i := range ctl.Feedback.Attachments {
		if ctl.Feedback.Attachments[i].ID == attID {
			return i, &ctl.Feedback.Attachments[i]
		}
	}
	return -1, nil
}

func (ctl *Controller) previewFeedbackAttachment(attID string) {
	_, att := ctl.FindFeedbackAttachmentByID(attID)
	if att == nil || !att.IsImage {
		return
	}
	raw, err := ReadFeedbackAttachmentBytes(att)
	if err != nil && att.Thumb == nil {
		return
	}
	src := att.Thumb
	if src == nil {
		src = decodeFeedbackThumbnail(filepath.Ext(att.Name), raw)
	}
	if src == nil {
		return
	}
	w, h := ui.ImageSize(src)
	var gifData []byte
	if att.MimeType == "image/gif" && len(raw) > 0 {
		gifData = raw
	}
	ctl.host.OpenFeedbackImagePreview(FeedbackPreviewRequest{
		AttID:            att.ID,
		AttName:          att.Name,
		Src:              src,
		Width:            int(w),
		Height:           int(h),
		Size:             att.SizeBytes,
		GIFData:          gifData,
		InSettingsWindow: ctl.Feedback.OpenInSettings,
	})
}

func (ctl *Controller) ReplaceFeedbackAttachmentImage(attID string, pngBytes []byte, previewBmp *ui.Bitmap) bool {
	if len(pngBytes) == 0 {
		return false
	}
	idx, att := ctl.FindFeedbackAttachmentByID(attID)
	if idx < 0 || att == nil {
		return false
	}
	baseName := att.Name
	if ext := filepath.Ext(baseName); !strings.EqualFold(ext, ".png") {
		stem := strings.TrimSuffix(baseName, ext)
		if stem == "" {
			stem = "image"
		}
		baseName = stem + ".png"
	}
	data := append([]byte(nil), pngBytes...)
	var thumb ui.ImageSource
	if decoded, err := ui.DecodeBitmap(data); err == nil && decoded != nil {
		thumb = decoded
	} else if previewBmp != nil {
		thumb = previewBmp
	}
	att.Name = baseName
	att.Path = "" // edited bytes now supersede the original on-disk file
	att.MimeType = "image/png"
	att.SizeBytes = int64(len(data))
	att.Data = data
	att.Thumb = thumb
	att.IsImage = true
	ctl.host.InvalidateAllWindows()
	return true
}

func (ctl *Controller) OpenFeedbackFilePicker() {
	tx := ctl.host.Messages(nil)
	parentWin := ctl.host.MainWindow()
	settingsWin := ctl.host.SettingsWindow()
	if ctl.Feedback.OpenInSettings && settingsWin != nil && !settingsWin.IsDestroyed() {
		parentWin = settingsWin
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   parentWin,
			Title:    tx.FeedbackAddAttachmentsAction(),
			Multiple: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		ctl.host.RunOnMain(func() {
			ctl.AddFeedbackAttachments(paths...)
		})
	}()
}
