package kit

import (
	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// RenderVideoWaiting says over a video's stage that the video loads, or that
// it waits for more data (buffering). Call it after the video, in the same
// parent.
func RenderVideoWaiting(c *ui.Context, tx locales.Messages, buffering bool) {
	label := tx.FilePreviewVideoLoading()
	if buffering {
		label = tx.FilePreviewVideoBuffering()
	}
	RenderWaitingOver(c, "video-waiting", label)
}
