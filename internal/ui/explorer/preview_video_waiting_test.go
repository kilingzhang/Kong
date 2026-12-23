package explorer

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"

	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

// TestVideoWaitingLiesOverThePicture checks that a video still loading keeps
// the whole stage: the notice lies over its middle and takes no room of it.
func TestVideoWaitingLiesOverThePicture(t *testing.T) {
	t.Setenv("CI", "true")
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	player, err := video.OpenURL(srv.URL + "/clip.mp4")
	if err != nil {
		t.Skipf("no system video player here: %v", err)
	}
	defer player.Close()

	ex, _ := newTestController()
	fp := newFilePreviewPane()
	fp.kind = fileKindVideo
	fp.path = "/tmp/clip.mp4"
	fp.mediaView.videoPlayer = player
	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.renderFilePreviewVideoView(c, filePreviewViewArgs{
			t: c.Theme(), p: kit.Colors(c.Theme().Dark), tx: tx, blockID: "fp-1", fp: fp,
		})
	}, 592, 1000)
	tt.Frame()
	tt.Advance(time.Second)
	if player.Ready() || player.Err() != nil {
		t.Fatalf("the video must still be loading: ready=%v err=%v", player.Ready(), player.Err())
	}

	notice, ok := tt.Find(tx.FilePreviewVideoLoading())
	if !ok {
		t.Fatalf("a loading video says nothing: %v", tt.Texts())
	}
	control, ok := tt.Find(tx.FilePreviewVideoPause())
	if !ok {
		t.Fatalf("no pause control: %v", tt.Texts())
	}
	const stageTop, stageGap = 14, 10
	middle := (stageTop + control.Y - stageGap) / 2
	if got := notice.Y + notice.H/2; got < middle-20 || got > middle+20 {
		t.Fatalf("notice is centered at %.0f, want the middle of the stage at %.0f", got, middle)
	}
}
