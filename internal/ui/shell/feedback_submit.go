package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"kong/internal/redact"
	"kong/internal/silence"
)

func (ctl *Controller) buildFeedbackPayload() FeedbackReportPayload {
	f := &ctl.Feedback
	p := FeedbackReportPayload{
		Kind:        feedbackKindString(f.Kind),
		Trigger:     strings.TrimSpace(f.Capture.SubmitTrigger),
		Message:     strings.TrimSpace(f.Message),
		Contact:     strings.TrimSpace(f.Contact),
		Platform:    ctl.feedbackPlatformName(),
		AppVersion:  ctl.AppVersion(),
		CoreBuildID: ctl.host.CoreBuildID(),
		OSVersion:   ctl.diagOSVersion(),
		Arch:        runtime.GOARCH,
		Locale:      ctl.host.CurrentLocale(),
	}
	if f.IncludeCrashTrace && f.Capture.PendingCrash != nil {
		p.CrashSignature = f.Capture.PendingCrash.Signature
		p.CrashIncidentID = f.Capture.PendingCrash.IncidentID
		p.CrashSource = f.Capture.PendingCrash.Source
		p.CrashTrace = f.Capture.PendingCrash.Trace
	}
	if f.IncludeDiagnostics {
		p.DiagnosticsSummary = ctl.buildFeedbackDiagnosticsText()
	}
	return p
}

type feedbackUploadArgs struct {
	client       *http.Client
	endpointBase string
	authToken    string
	appVersion   string
	att          FeedbackAttachment
	home         string
	projects     []ProjectRedaction
}

func uploadFeedbackAttachment(ctx context.Context, args feedbackUploadArgs) (FeedbackUploadedAttachment, error) {
	client, endpointBase, authToken, appVersion, att, home, projects :=
		args.client, args.endpointBase, args.authToken, args.appVersion, args.att, args.home, args.projects
	base := strings.TrimRight(strings.TrimSpace(endpointBase), "/")
	if base == "" {
		return FeedbackUploadedAttachment{}, errors.New("feedback endpoint not configured")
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
				return FeedbackUploadedAttachment{}, err
			}
			redacted := []byte(redact.Secrets(RedactDiagnosticPaths(string(raw), home, projects)))
			bodyReader = bytes.NewReader(redacted)
			contentLength = int64(len(redacted))
		} else {
			f, err := os.Open(att.Path)
			if err != nil {
				return FeedbackUploadedAttachment{}, err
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

	ctx, heard, stop := silence.Watch(ctx, feedbackUploadSilence)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/attachments", silence.Reader(bodyReader, heard))
	if err != nil {
		return FeedbackUploadedAttachment{}, err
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
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return FeedbackUploadedAttachment{}, err
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var out FeedbackAttachmentUploadResponse
	_ = json.Unmarshal(bodyBytes, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !out.OK || strings.TrimSpace(out.URL) == "" {
		reason := strings.TrimSpace(out.Reason)
		if reason == "" {
			reason = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return FeedbackUploadedAttachment{}, fmt.Errorf("%s: %s", att.Name, reason)
	}
	return FeedbackUploadedAttachment{
		Name:      ipsFirstNonEmpty(out.Name, att.Name),
		MimeType:  ipsFirstNonEmpty(out.MimeType, mimeType),
		SizeBytes: out.SizeBytes,
		IsImage:   out.IsImage,
		URL:       out.URL,
		RawURL:    out.RawURL,
	}, nil
}

func (ctl *Controller) formatFeedbackClipboardText() string {
	p := ctl.buildFeedbackPayload()
	var b strings.Builder
	fmt.Fprintf(&b, "Kong Report (%s / %s)\n", p.Kind, p.Platform)
	fmt.Fprintf(&b, "Version: %s (core=%s, arch=%s, os=%s, locale=%s)\n",
		p.AppVersion, p.CoreBuildID, p.Arch, p.OSVersion, p.Locale)
	if p.Contact != "" {
		fmt.Fprintf(&b, "Contact: %s\n", p.Contact)
	}
	if len(ctl.Feedback.Attachments) > 0 {
		var names []string
		for _, att := range ctl.Feedback.Attachments {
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

func sendFeedbackPayload(ctx context.Context, client *http.Client, endpointBase, authToken string, payload FeedbackReportPayload) (FeedbackSubmitResponse, error) {
	base := strings.TrimRight(strings.TrimSpace(endpointBase), "/")
	if base == "" {
		return FeedbackSubmitResponse{}, errors.New("feedback endpoint not configured")
	}
	path := "/v1/feedback"
	if payload.Kind == "crash" {
		path = "/v1/crash"
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return FeedbackSubmitResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(raw))
	if err != nil {
		return FeedbackSubmitResponse{}, err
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
		return FeedbackSubmitResponse{}, err
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var out FeedbackSubmitResponse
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

func (ctl *Controller) submitFeedbackReportAsync() {
	f := &ctl.Feedback
	if f.Sending {
		return
	}
	hasCrash := f.IncludeCrashTrace && f.Capture.PendingCrash != nil && strings.TrimSpace(f.Capture.PendingCrash.Trace) != ""
	if strings.TrimSpace(f.Message) == "" && len(f.Attachments) == 0 && !(f.Kind == FeedbackKindCrash && hasCrash) {
		f.ErrKind = "message_required"
		f.ErrDetail = ""
		ctl.host.InvalidateAllWindows()
		return
	}
	endpoint := ctl.feedbackEndpointURL()
	if endpoint == "" {
		f.ErrKind = "not_configured"
		f.ErrDetail = ""
		ctl.host.InvalidateAllWindows()
		return
	}

	payload := ctl.buildFeedbackPayload()
	attachmentsSnap := slices.Clone(f.Attachments)
	crashCtx := ctl.crashEnvContext()
	token := ctl.feedbackAuthToken()
	client := f.HTTPClient
	var crashKey string
	if hasCrash && f.Capture.PendingCrash != nil {
		crashKey = f.Capture.PendingCrash.Key
	}

	f.Sending = true
	f.UploadIndex = 0
	f.UploadTotal = len(attachmentsSnap)
	f.ErrKind = ""
	f.ErrDetail = ""
	ctl.host.InvalidateAllWindows()

	finish := func(res FeedbackSubmitResponse, err error) {
		ctl.Feedback.Sending = false
		ctl.Feedback.UploadIndex = 0
		ctl.Feedback.UploadTotal = 0
		if err != nil {
			ctl.Feedback.ErrKind = "send_failed"
			ctl.Feedback.ErrDetail = err.Error()
			ctl.host.InvalidateAllWindows()
			return
		}
		ctl.Feedback.LastReportID = res.ID
		ctl.Feedback.Message = ""
		ctl.Feedback.Attachments = nil
		ctl.Feedback.Open = false
		ctl.Feedback.ErrKind = ""
		ctl.Feedback.ErrDetail = ""
		if crashKey != "" {
			ctl.host.Prefs().Developer.LastReportedCrashKey = crashKey
			ctl.host.PreferencesChanged()
			if ctl.Feedback.Capture.PendingCrash != nil && ctl.Feedback.Capture.PendingCrash.Key == crashKey {
				ctl.Feedback.Capture.PendingCrash = nil
				ctl.Feedback.Capture.CrashBannerVisible = false
			}
		}
		idLabel := res.ID
		if idLabel == "" {
			idLabel = "ok"
		}
		ctl.pushFeedbackToast(ctl.host.Messages(nil).FeedbackSentToastFmt(idLabel))
		ctl.host.InvalidateAllWindows()
	}

	runSubmit := func() (FeedbackSubmitResponse, error) {
		if len(attachmentsSnap) > 0 {
			uploaded := make([]FeedbackUploadedAttachment, 0, len(attachmentsSnap))
			for i, att := range attachmentsSnap {
				idx := i + 1
				ctl.host.RunHubUIUpdate(func() {
					ctl.Feedback.UploadIndex = idx
					ctl.host.InvalidateAllWindows()
				})
				meta, upErr := uploadFeedbackAttachment(context.Background(), feedbackUploadArgs{
					client: client, endpointBase: endpoint, authToken: token,
					appVersion: payload.AppVersion, att: att, home: crashCtx.Home, projects: crashCtx.Projects,
				})
				if upErr != nil {
					return FeedbackSubmitResponse{}, upErr
				}
				uploaded = append(uploaded, meta)
			}
			payload.UploadedAttachments = uploaded
		}
		ctx, cancel := context.WithTimeout(context.Background(), feedbackHTTPTimeout)
		defer cancel()
		return sendFeedbackPayload(ctx, client, endpoint, token, payload)
	}

	if !ctl.host.RuntimeReady() {
		res, err := runSubmit()
		finish(res, err)
		return
	}

	go func() {
		res, err := runSubmit()
		mygo.RunOnMain(func() { finish(res, err) })
	}()
}

func (ctl *Controller) pushFeedbackToast(title string) {
	ctl.QueueToast("success", title, "")
}
