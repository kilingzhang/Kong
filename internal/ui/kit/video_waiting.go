package kit

import (
	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// RenderVideoWaiting says over a video's stage that the video loads, or that
// it waits for more data (buffering). Call it after the video, in the same
// parent. detail says more about the wait, "" for nothing.
func RenderVideoWaiting(c *ui.Context, tx locales.Messages, buffering bool, detail string) {
	label := tx.FilePreviewVideoLoading()
	if buffering {
		label = tx.FilePreviewVideoBuffering()
	}
	if detail != "" {
		label += " " + detail
	}
	RenderWaitingOver(c, "video-waiting", label)
}
