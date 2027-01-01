package kit

import (
	"kong/internal/ui/live"
	"kong/locales"
)

// RenderVideoWaiting says over a video's stage that the video loads, or that
// it waits for more data (buffering). Call it after the video, in the same
// parent. detail, unless nil, says more about the wait, "" for nothing.
func RenderVideoWaiting(tx locales.Messages, buffering func() bool, detail func() string) {
	RenderWaitingOver("video-waiting", live.Of(func() string {
		label := tx.FilePreviewVideoLoading()
		if buffering() {
			label = tx.FilePreviewVideoBuffering()
		}
		if detail != nil {
			if more := detail(); more != "" {
				label += " " + more
			}
		}
		return label
	}))
}
