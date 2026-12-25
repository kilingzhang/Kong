//go:build !ios && !android

package explorer

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

type mobileVideoPreviewState struct{}

func (*filePreviewPane) hasPlatformVideoPlayer() bool               { return false }
func (*filePreviewPane) ensurePlatformVideoPlayer(*Controller) bool { return false }
func (*filePreviewPane) closePlatformVideoPlayer()                  {}
func (*filePreviewPane) pausePlatformVideoPlayer()                  {}
func (*filePreviewPane) platformVideoState() (pos time.Duration, playing, ready, failed bool) {
	return 0, false, false, false
}
func (*filePreviewPane) seekPlatformVideo(time.Duration) {}
func (*filePreviewPane) playPlatformVideo()              {}
func (*filePreviewPane) platformVideoFooterMetrics() (int, int, time.Duration) {
	return 0, 0, 0
}
func (*filePreviewPane) renderPlatformVideoView(*Controller, *ui.Context, *ui.Theme, kit.Palette, locales.Messages, string) bool {
	return false
}
