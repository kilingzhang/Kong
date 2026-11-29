package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"io"
	"kong/internal/redact"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/kit"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// checkPendingCrashOnStartup performs a single bounded check off the main thread
// for an unreported crash from the previous session. Zero timers or polling loops.
func (a *app) checkPendingCrashOnStartup() {
	if a == nil || a.subsystems.launchOpts.Canary || a.subsystems.feedback.capture.startupChecked {
		return
	}
	a.subsystems.feedback.capture.startupChecked = true
	stateDir := a.diagnosticsStateDir()
	if stateDir == "" {
		return
	}
	home, _ := os.UserHomeDir()
	crashDir := a.diag.crashDir
	if crashDir == "" && kit.PlatformDesktop && home != "" {
		crashDir = filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	}
	lastKey := a.prefs.Developer.LastReportedCrashKey
	currentVersion := a.appVersion()
	projects := a.diagProjectRedactionsSnapshot()

	go func() {
		found := detectPendingCrashReport(stateDir, crashDir, home, projects, lastKey, currentVersion, time.Now())
		if found == nil {
			return
		}
		mygo.RunOnMain(func() {
			if a.allowQuit || a.prefs.Developer.LastReportedCrashKey == found.Key {
				return
			}
			a.subsystems.feedback.capture.pendingCrash = found
			a.subsystems.feedback.capture.crashBannerVisible = true
			a.queueToast("warning", a.msg().FeedbackCrashDetectedTitle(), a.msg().FeedbackCrashDetectedDetail())
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) diagProjectRedactionsSnapshot() []diagProjectRedaction {
	var out []diagProjectRedaction
	for _, p := range a.agent.index.Projects {
		if strings.TrimSpace(p.RootPath) != "" {
			out = append(out, diagProjectRedaction{ID: p.ID, RootPath: p.RootPath})
		}
	}
	return out
}

func (a *app) openFeedbackDialog(crashMode bool, fromSettings bool) {
	trigger := "settings"
	if crashMode {
		trigger = "crash_prompt"
	} else if !fromSettings {
		trigger = "menu"
	}
	a.openFeedbackDialogWithTrigger(crashMode, fromSettings, trigger)
}

func (a *app) openFeedbackDialogWithTrigger(crashMode bool, fromSettings bool, trigger string) {
	f := &a.subsystems.feedback
	f.open = true
	f.openInSettings = fromSettings
	f.capture.capturePromptVisible = false
	f.capture.submitTrigger = strings.TrimSpace(trigger)
	f.errKind = ""
	f.errDetail = ""
	f.sending = false
	if !f.includeDiagnostics && f.message == "" {
		f.includeDiagnostics = true
	}
	if crashMode && f.capture.pendingCrash != nil {
		f.kind = feedbackKindCrash
		f.includeCrashTrace = true
		f.includeDiagnostics = true
	} else {
		if f.kind == feedbackKindCrash && f.capture.pendingCrash == nil {
			f.kind = feedbackKindFeedback
		}
		f.includeCrashTrace = f.capture.pendingCrash != nil && f.kind == feedbackKindCrash
	}
	a.invalidateAllWindows()
}

// onMobileCaptureEvent responds to native iOS/iPadOS screenshot and screen-recording
// notifications across every page and state (workspace, settings, onboarding,
// screensaver, modals, previews). While the feedback dialog itself is already open,
// the prompt card is omitted so it does not cover the active composer.
func (a *app) onMobileCaptureEvent(event string, now time.Time) {
	if a == nil || a.allowQuit || a.isDesktopPlatform() {
		return
	}
	f := &a.subsystems.feedback
	switch event {
	case "screen_recording_started":
		f.capture.screenRecordingActive = true
		return
	case "screen_recording_stopped":
		f.capture.screenRecordingActive = false
		if f.open {
			return
		}
		f.capture.captureTrigger = "screen_recording"
		f.capture.capturePromptVisible = true
		f.capture.capturePromptExpiresAt = now.Add(mobileCapturePromptTTL)
		a.invalidateAllWindows()
	case "user_screenshot":
		if f.open {
			return
		}
		f.capture.captureTrigger = "screenshot"
		f.capture.capturePromptVisible = true
		f.capture.capturePromptExpiresAt = now.Add(mobileCapturePromptTTL)
		a.invalidateAllWindows()
	}
}

func (a *app) dismissCapturePrompt(_ time.Time) {
	f := &a.subsystems.feedback
	f.capture.capturePromptVisible = false
	f.capture.capturePromptExpiresAt = time.Time{}
	a.invalidateAllWindows()
}

func (a *app) openFeedbackFromCapturePrompt() {
	f := &a.subsystems.feedback
	trig := f.capture.captureTrigger
	if trig == "" {
		trig = "screenshot"
	}
	f.capture.capturePromptVisible = false
	f.capture.capturePromptExpiresAt = time.Time{}
	f.kind = feedbackKindBug
	f.includeDiagnostics = true
	a.openFeedbackDialogWithTrigger(false, false, trig)
	a.attachRecentMobileCaptureAsync(trig)
}

// attachRecentMobileCaptureAsync exports the just-captured iOS/iPadOS screenshot
// or screen recording and automatically appends it to the open feedback dialog's
// images/attachments list without blocking the UI thread.
func (a *app) attachRecentMobileCaptureAsync(kind string) {
	if a == nil || a.isDesktopPlatform() {
		return
	}
	svc := a.ensureMobileKeepAliveBackend()
	if svc == nil {
		return
	}
	a.subsystems.feedback.capture.capturingMedia = true
	a.invalidateAllWindows()

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		// Request Photos read access just-in-time on this explicit user action so
		// full-res OS screenshots and ReplayKit screen recordings can be auto-imported.
		// If denied for a screenshot, ExportRecentCapture still falls back to the
		// zero-permission live window snapshot.
		_ = ensureMobilePhotosPermission(ctx)
		path, _ := svc.ExportRecentCapture(ctx, kind)
		a.runHubUIUpdate(func() {
			a.subsystems.feedback.capture.capturingMedia = false
			if strings.TrimSpace(path) != "" {
				a.addFeedbackAttachments(path)
			} else {
				a.invalidateAllWindows()
			}
		})
	}

	if !a.winLifecycle.runtimeReady {
		run()
		return
	}
	go run()
}

func (a *app) closeFeedbackDialog() {
	a.subsystems.feedback.open = false
	a.subsystems.feedback.errKind = ""
	a.subsystems.feedback.errDetail = ""
	a.invalidateAllWindows()
}

func (a *app) dismissPendingCrashReport() {
	if a.subsystems.feedback.capture.pendingCrash != nil {
		a.prefs.Developer.LastReportedCrashKey = a.subsystems.feedback.capture.pendingCrash.Key
		a.preferencesChanged()
	}
	a.subsystems.feedback.capture.pendingCrash = nil
	a.subsystems.feedback.capture.crashBannerVisible = false
	a.invalidateAllWindows()
}

func (a *app) buildFeedbackDiagnosticsText() string {
	home, _ := os.UserHomeDir()
	projects := a.diagProjectRedactionsSnapshot()
	var parts []string
	if summary := strings.TrimSpace(a.debugSummaryClipboardText()); summary != "" {
		parts = append(parts, summary)
	}
	if stateDir := a.diagnosticsStateDir(); stateDir != "" {
		clientLog := filepath.Join(stateDir, "diagnostics", "client.log")
		if raw, err := readRegularTailNoFollow(clientLog, maxFeedbackClientLogBytes); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			parts = append(parts, "--- recent client.log ---\n"+strings.TrimSpace(string(raw)))
		}
	}
	joined := strings.Join(parts, "\n\n")
	return strings.TrimSpace(redact.Secrets(redactDiagnosticPaths(joined, home, projects)))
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

func readFeedbackAttachmentBytes(att *feedbackAttachment) ([]byte, error) {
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

func (a *app) addFeedbackAttachments(paths ...string) int {
	if len(paths) == 0 {
		return 0
	}
	f := &a.subsystems.feedback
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
		for _, existing := range f.attachments {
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
			f.errKind = "attachment_read_failed"
			f.errDetail = name
			continue
		}
		ext := filepath.Ext(name)
		mimeType, isImage := feedbackAttachmentMIME(ext)

		// Decode a lightweight UI thumbnail for image attachments without retaining
		// arbitrarily large video/archive/photo payloads in RAM.
		var thumb ui.ImageSource
		if isImage && info.Size() <= feedbackThumbDecodeMaxBytes {
			if raw, rErr := os.ReadFile(clean); rErr == nil && len(raw) > 0 {
				thumb = decodeFeedbackThumbnail(ext, raw)
			}
		}

		f.nextAttachmentSeq++
		f.attachments = append(f.attachments, feedbackAttachment{
			ID:        fmt.Sprintf("att-%d", f.nextAttachmentSeq),
			Path:      clean,
			Name:      name,
			MimeType:  mimeType,
			SizeBytes: info.Size(),
			IsImage:   isImage,
			Thumb:     thumb,
		})
		added++
	}
	if added > 0 && f.errKind == "message_required" {
		f.errKind = ""
		f.errDetail = ""
	}
	a.invalidateAllWindows()
	return added
}

func (a *app) addFeedbackPastedImage(pngBytes []byte) bool {
	if len(pngBytes) == 0 {
		return false
	}
	f := &a.subsystems.feedback
	data := append([]byte(nil), pngBytes...)
	name := fmt.Sprintf("screenshot-%s.png", time.Now().Format("150405"))
	thumb := decodeFeedbackThumbnail(".png", data)
	f.nextAttachmentSeq++
	f.attachments = append(f.attachments, feedbackAttachment{
		ID:        fmt.Sprintf("att-%d", f.nextAttachmentSeq),
		Name:      name,
		MimeType:  "image/png",
		SizeBytes: int64(len(data)),
		IsImage:   true,
		Data:      data,
		Thumb:     thumb,
	})
	if f.errKind == "message_required" {
		f.errKind = ""
		f.errDetail = ""
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) removeFeedbackAttachment(index int) {
	f := &a.subsystems.feedback
	if index < 0 || index >= len(f.attachments) {
		return
	}
	f.attachments = append(f.attachments[:index], f.attachments[index+1:]...)
	if len(f.attachments) == 0 {
		f.attachments = nil
	}
	if f.errKind == "attachment_read_failed" {
		f.errKind = ""
		f.errDetail = ""
	}
	a.invalidateAllWindows()
}

func (a *app) findFeedbackAttachmentByID(attID string) (int, *feedbackAttachment) {
	if attID == "" {
		return -1, nil
	}
	for i := range a.subsystems.feedback.attachments {
		if a.subsystems.feedback.attachments[i].ID == attID {
			return i, &a.subsystems.feedback.attachments[i]
		}
	}
	return -1, nil
}

func (a *app) previewFeedbackAttachment(attID string) {
	_, att := a.findFeedbackAttachmentByID(attID)
	if att == nil || !att.IsImage {
		return
	}
	raw, err := readFeedbackAttachmentBytes(att)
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
	a.media().OpenImagePreview(mediaui.ImagePreviewOpenOpts{
		Label:            att.Name,
		Src:              src,
		Width:            int(w),
		Height:           int(h),
		Size:             att.SizeBytes,
		GIFData:          gifData,
		EditTarget:       &mediaui.EditTarget{FeedbackAttID: att.ID},
		InSettingsWindow: a.subsystems.feedback.openInSettings,
	})
}

func (a *app) replaceFeedbackAttachmentImage(attID string, pngBytes []byte, previewBmp *ui.Bitmap) bool {
	if len(pngBytes) == 0 {
		return false
	}
	idx, att := a.findFeedbackAttachmentByID(attID)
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
	a.invalidateAllWindows()
	return true
}

func (a *app) openFeedbackFilePicker() {
	tx := a.msg()
	parentWin := a.win
	if a.subsystems.feedback.openInSettings && a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
		parentWin = a.winLifecycle.settingsWin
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
		a.agentRunOnMain(func() {
			a.addFeedbackAttachments(paths...)
		})
	}()
}

func (a *app) buildFeedbackPayload() feedbackReportPayload {
	f := &a.subsystems.feedback
	a.diag.mu.Lock()
	osVer := a.diag.osVersion
	a.diag.mu.Unlock()
	if osVer == "" && kit.PlatformDesktop {
		osVer = probeMacOSVersion()
	}

	p := feedbackReportPayload{
		Kind:        feedbackKindString(f.kind),
		Trigger:     strings.TrimSpace(f.capture.submitTrigger),
		Message:     strings.TrimSpace(f.message),
		Contact:     strings.TrimSpace(f.contact),
		Platform:    a.feedbackPlatformName(),
		AppVersion:  a.appVersion(),
		CoreBuildID: CoreBuildID,
		OSVersion:   osVer,
		Arch:        runtime.GOARCH,
		Locale:      a.currentLocale(),
	}
	if f.includeCrashTrace && f.capture.pendingCrash != nil {
		p.CrashSignature = f.capture.pendingCrash.Signature
		p.CrashSource = f.capture.pendingCrash.Source
		p.CrashTrace = f.capture.pendingCrash.Trace
	}
	if f.includeDiagnostics {
		p.DiagnosticsSummary = a.buildFeedbackDiagnosticsText()
	}
	return p
}

type feedbackUploadArgs struct {
	client       *http.Client
	endpointBase string
	authToken    string
	appVersion   string
	att          feedbackAttachment
	home         string
	projects     []diagProjectRedaction
}

func uploadFeedbackAttachment(ctx context.Context, args feedbackUploadArgs) (feedbackUploadedAttachment, error) {
	client, endpointBase, authToken, appVersion, att, home, projects :=
		args.client, args.endpointBase, args.authToken, args.appVersion, args.att, args.home, args.projects
	base := strings.TrimRight(strings.TrimSpace(endpointBase), "/")
	if base == "" {
		return feedbackUploadedAttachment{}, errors.New("feedback endpoint not configured")
	}

	var bodyReader io.Reader
	var closer io.Closer
	var contentLength int64

	if len(att.Data) > 0 {
		bodyReader = bytes.NewReader(att.Data)
		contentLength = int64(len(att.Data))
	} else {
		ext := filepath.Ext(att.Name)
		if isFeedbackTextAttachment(ext) && att.SizeBytes > 0 && att.SizeBytes <= feedbackTextRedactMaxBytes {
			raw, err := os.ReadFile(att.Path)
			if err != nil {
				return feedbackUploadedAttachment{}, err
			}
			redacted := []byte(redact.Secrets(redactDiagnosticPaths(string(raw), home, projects)))
			bodyReader = bytes.NewReader(redacted)
			contentLength = int64(len(redacted))
		} else {
			f, err := os.Open(att.Path)
			if err != nil {
				return feedbackUploadedAttachment{}, err
			}
			closer = f
			if info, sErr := f.Stat(); sErr == nil && info.Mode().IsRegular() {
				contentLength = info.Size()
			}
			bodyReader = f
		}
	}
	if closer != nil {
		defer closer.Close()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/attachments", bodyReader)
	if err != nil {
		return feedbackUploadedAttachment{}, err
	}
	if contentLength > 0 {
		req.ContentLength = contentLength
	}
	mimeType := strings.TrimSpace(att.MimeType)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", mimeType)
	req.Header.Set("X-Kong-Filename", url.PathEscape(att.Name))
	req.Header.Set("User-Agent", "Kong/"+appVersion)
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("X-Kong-Feedback-Token", tok)
	}
	if client == nil {
		client = &http.Client{Timeout: feedbackUploadTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return feedbackUploadedAttachment{}, err
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var out feedbackAttachmentUploadResponse
	_ = json.Unmarshal(bodyBytes, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !out.OK || strings.TrimSpace(out.URL) == "" {
		reason := strings.TrimSpace(out.Reason)
		if reason == "" {
			reason = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return feedbackUploadedAttachment{}, fmt.Errorf("%s: %s", att.Name, reason)
	}
	return feedbackUploadedAttachment{
		Name:      firstNonEmptyString(out.Name, att.Name),
		MimeType:  firstNonEmptyString(out.MimeType, mimeType),
		SizeBytes: out.SizeBytes,
		IsImage:   out.IsImage,
		URL:       out.URL,
		RawURL:    out.RawURL,
	}, nil
}

func (a *app) formatFeedbackClipboardText() string {
	p := a.buildFeedbackPayload()
	var b strings.Builder
	fmt.Fprintf(&b, "Kong Report (%s / %s)\n", p.Kind, p.Platform)
	fmt.Fprintf(&b, "Version: %s (core=%s, arch=%s, os=%s, locale=%s)\n",
		p.AppVersion, p.CoreBuildID, p.Arch, p.OSVersion, p.Locale)
	if p.Contact != "" {
		fmt.Fprintf(&b, "Contact: %s\n", p.Contact)
	}
	if len(a.subsystems.feedback.attachments) > 0 {
		var names []string
		for _, att := range a.subsystems.feedback.attachments {
			names = append(names, fmt.Sprintf("%s (%s)", att.Name, formatDiagnosticSize(att.SizeBytes)))
		}
		fmt.Fprintf(&b, "Attachments: %s\n", strings.Join(names, ", "))
	}
	if p.Message != "" {
		fmt.Fprintf(&b, "\n%s\n", p.Message)
	}
	if p.CrashTrace != "" {
		fmt.Fprintf(&b, "\n--- Crash Trace (%s, sig=%s) ---\n%s\n", p.CrashSource, p.CrashSignature, p.CrashTrace)
	}
	if p.DiagnosticsSummary != "" {
		fmt.Fprintf(&b, "\n--- Diagnostics ---\n%s\n", p.DiagnosticsSummary)
	}
	return b.String()
}

func sendFeedbackPayload(ctx context.Context, client *http.Client, endpointBase, authToken string, payload feedbackReportPayload) (feedbackSubmitResponse, error) {
	base := strings.TrimRight(strings.TrimSpace(endpointBase), "/")
	if base == "" {
		return feedbackSubmitResponse{}, errors.New("feedback endpoint not configured")
	}
	path := "/v1/feedback"
	if payload.Kind == "crash" {
		path = "/v1/crash"
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return feedbackSubmitResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(raw))
	if err != nil {
		return feedbackSubmitResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Kong/"+payload.AppVersion)
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("X-Kong-Feedback-Token", tok)
	}
	if client == nil {
		client = &http.Client{Timeout: feedbackHTTPTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return feedbackSubmitResponse{}, err
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var out feedbackSubmitResponse
	_ = json.Unmarshal(bodyBytes, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !out.OK {
		reason := strings.TrimSpace(out.Reason)
		if reason == "" {
			reason = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return out, errors.New(reason)
	}
	if strings.TrimSpace(out.ID) == "" && out.IssueNumber > 0 {
		out.ID = fmt.Sprintf("GH-%d", out.IssueNumber)
	}
	return out, nil
}

func (a *app) submitFeedbackReportAsync() {
	f := &a.subsystems.feedback
	if f.sending {
		return
	}
	hasCrash := f.includeCrashTrace && f.capture.pendingCrash != nil && strings.TrimSpace(f.capture.pendingCrash.Trace) != ""
	if strings.TrimSpace(f.message) == "" && len(f.attachments) == 0 && !(f.kind == feedbackKindCrash && hasCrash) {
		f.errKind = "message_required"
		f.errDetail = ""
		a.invalidateAllWindows()
		return
	}
	endpoint := a.feedbackEndpointURL()
	if endpoint == "" {
		f.errKind = "not_configured"
		f.errDetail = ""
		a.invalidateAllWindows()
		return
	}

	payload := a.buildFeedbackPayload()
	attachmentsSnap := slices.Clone(f.attachments)
	home, _ := os.UserHomeDir()
	projects := a.diagProjectRedactionsSnapshot()
	token := a.feedbackAuthToken()
	client := f.httpClient
	var crashKey string
	if hasCrash && f.capture.pendingCrash != nil {
		crashKey = f.capture.pendingCrash.Key
	}

	f.sending = true
	f.uploadIndex = 0
	f.uploadTotal = len(attachmentsSnap)
	f.errKind = ""
	f.errDetail = ""
	a.invalidateAllWindows()

	finish := func(res feedbackSubmitResponse, err error) {
		a.subsystems.feedback.sending = false
		a.subsystems.feedback.uploadIndex = 0
		a.subsystems.feedback.uploadTotal = 0
		if err != nil {
			a.subsystems.feedback.errKind = "send_failed"
			a.subsystems.feedback.errDetail = err.Error()
			a.invalidateAllWindows()
			return
		}
		a.subsystems.feedback.lastReportID = res.ID
		a.subsystems.feedback.message = ""
		a.subsystems.feedback.attachments = nil
		a.subsystems.feedback.open = false
		a.subsystems.feedback.errKind = ""
		a.subsystems.feedback.errDetail = ""
		if crashKey != "" {
			a.prefs.Developer.LastReportedCrashKey = crashKey
			a.preferencesChanged()
			if a.subsystems.feedback.capture.pendingCrash != nil && a.subsystems.feedback.capture.pendingCrash.Key == crashKey {
				a.subsystems.feedback.capture.pendingCrash = nil
				a.subsystems.feedback.capture.crashBannerVisible = false
			}
		}
		idLabel := res.ID
		if idLabel == "" {
			idLabel = "ok"
		}
		a.pushFeedbackToast(a.msg().FeedbackSentToastFmt(idLabel))
		a.invalidateAllWindows()
	}

	runSubmit := func() (feedbackSubmitResponse, error) {
		if len(attachmentsSnap) > 0 {
			uploaded := make([]feedbackUploadedAttachment, 0, len(attachmentsSnap))
			for i, att := range attachmentsSnap {
				idx := i + 1
				a.runHubUIUpdate(func() {
					a.subsystems.feedback.uploadIndex = idx
					a.invalidateAllWindows()
				})
				upCtx, upCancel := context.WithTimeout(context.Background(), feedbackUploadTimeout)
				meta, upErr := uploadFeedbackAttachment(upCtx, feedbackUploadArgs{
					client: client, endpointBase: endpoint, authToken: token,
					appVersion: payload.AppVersion, att: att, home: home, projects: projects,
				})
				upCancel()
				if upErr != nil {
					return feedbackSubmitResponse{}, upErr
				}
				uploaded = append(uploaded, meta)
			}
			payload.UploadedAttachments = uploaded
		}
		ctx, cancel := context.WithTimeout(context.Background(), feedbackHTTPTimeout)
		defer cancel()
		return sendFeedbackPayload(ctx, client, endpoint, token, payload)
	}

	if !a.winLifecycle.runtimeReady {
		res, err := runSubmit()
		finish(res, err)
		return
	}

	go func() {
		res, err := runSubmit()
		mygo.RunOnMain(func() { finish(res, err) })
	}()
}

func (a *app) pushFeedbackToast(title string) {
	a.queueToast("success", title, "")
}
