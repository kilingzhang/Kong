package genui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"kong/internal/childproc"
)

const (
	// DefaultPreviewWidth is the desktop chat card width used when previewing.
	DefaultPreviewWidth = 760
	// MinPreviewWidth and MaxPreviewWidth bound requested preview widths.
	MinPreviewWidth = 240
	MaxPreviewWidth = 1440
	// MaxPreviewCaptureHeight caps the snapshot height so giant cards stay bounded.
	MaxPreviewCaptureHeight = 2400
	previewExecTimeout      = 15 * time.Second
)

// PreviewRequest configures an off-screen HTML fragment render check.
type PreviewRequest struct {
	HTML  string `json:"html"`
	Title string `json:"title,omitempty"`
	Width int    `json:"width,omitempty"`
	Dark  bool   `json:"dark,omitempty"`
}

// PreviewConsoleMessage records one console or runtime error emitted by a fragment.
type PreviewConsoleMessage struct {
	Level string `json:"level"`
	Text  string `json:"text"`
}

// PreviewResult summarizes a rendered preview of an HTML fragment.
type PreviewResult struct {
	Available       bool                    `json:"available"`
	Note            string                  `json:"note,omitempty"`
	Width           int                     `json:"width"`
	ContentHeight   int                     `json:"contentHeight"`
	CapturedHeight  int                     `json:"capturedHeight,omitempty"`
	OverflowX       bool                    `json:"overflowX"`
	ConsoleMessages []PreviewConsoleMessage `json:"consoleMessages"`
	MissingImages   []string                `json:"missingImages,omitempty"`
	// LayoutWarnings name text touching the card's edge, text under 11px,
	// text cut off, an outer block that pads itself, and pictures the card's
	// policy blocks.
	LayoutWarnings []string `json:"layoutWarnings,omitempty"`
	ScreenshotPNG  []byte   `json:"-"`
	ScreenshotB64  string   `json:"screenshotBase64,omitempty"`
}

// blockedPictures warns of those among the missing pictures that the card's
// policy keeps out, as from any website: they never load, however right
// their addresses are.
func blockedPictures(missing []string) []string {
	var out []string
	for _, src := range missing {
		u, err := url.Parse(strings.TrimSpace(src))
		if err != nil || u.Host == "" || slices.Contains(strings.Fields(cdnHosts), "https://"+strings.ToLower(u.Host)) {
			continue
		}
		out = append(out, "The card blocks "+src+": it loads pictures only from its CDNs and data: URLs. Show it with the Image component of a kong-ui block instead.")
	}
	return out
}

// NormalizePreviewRequest validates the fragment and clamps preview dimensions.
func NormalizePreviewRequest(req PreviewRequest) (PreviewRequest, error) {
	if err := ValidateFragment(req.HTML); err != nil {
		return PreviewRequest{}, err
	}
	if req.Width <= 0 {
		req.Width = DefaultPreviewWidth
	}
	if req.Width < MinPreviewWidth {
		req.Width = MinPreviewWidth
	}
	if req.Width > MaxPreviewWidth {
		req.Width = MaxPreviewWidth
	}
	req.Title = clampRunes(strings.TrimSpace(req.Title), maxTitleRunes)
	return req, nil
}

// RunPreviewSubprocess launches `kongExe __internal preview-html` in an isolated
// subprocess so WebKit runs on its own main thread without touching kongd.
func RunPreviewSubprocess(ctx context.Context, kongExe string, req PreviewRequest) (PreviewResult, error) {
	norm, err := NormalizePreviewRequest(req)
	if err != nil {
		return PreviewResult{}, err
	}
	if strings.TrimSpace(kongExe) == "" {
		return PreviewResult{
			Available:       false,
			Note:            "Live WebKit preview helper is unavailable; fragment passed static validation.",
			Width:           norm.Width,
			ConsoleMessages: []PreviewConsoleMessage{},
		}, nil
	}
	payload, err := json.Marshal(norm)
	if err != nil {
		return PreviewResult{}, err
	}
	runCtx, cancel := context.WithTimeout(ctx, previewExecTimeout)
	defer cancel()
	cmd := childproc.Command(runCtx, kongExe, "__internal", "preview-html")
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Fall back cleanly if the host has no GUI WindowServer (e.g. headless Linux/SSH).
		return PreviewResult{
			Available:       false,
			Note:            firstNonEmptyLine(stderr.String(), err.Error()),
			Width:           norm.Width,
			ConsoleMessages: []PreviewConsoleMessage{},
		}, nil
	}
	var res PreviewResult
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return PreviewResult{}, errors.New("genui: invalid preview helper response: " + err.Error())
	}
	if res.ConsoleMessages == nil {
		res.ConsoleMessages = []PreviewConsoleMessage{}
	}
	return res, nil
}

func firstNonEmptyLine(a, b string) string {
	for _, s := range []string{a, b} {
		for _, line := range strings.Split(s, "\n") {
			if t := strings.TrimSpace(line); t != "" {
				return t
			}
		}
	}
	return ""
}
