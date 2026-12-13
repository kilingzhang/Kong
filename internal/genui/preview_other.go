//go:build !darwin || ios

package genui

import "context"

// PreviewHTML validates the fragment statically on platforms without a local
// WebKit off-screen preview renderer.
func PreviewHTML(_ context.Context, req PreviewRequest) (PreviewResult, error) {
	norm, err := NormalizePreviewRequest(req)
	if err != nil {
		return PreviewResult{}, err
	}
	return PreviewResult{
		Available:       false,
		Note:            "Off-screen WebKit preview is only available on macOS desktop hosts; fragment passed static validation.",
		Width:           norm.Width,
		ConsoleMessages: []PreviewConsoleMessage{},
	}, nil
}
