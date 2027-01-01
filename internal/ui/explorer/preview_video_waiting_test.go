package explorer

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/video"

	"kong/locales"
)

// TestVideoWaitingLiesOverThePicture checks that a video still loading keeps
// the whole stage: the notice lies over its middle and takes no room of it.
func TestVideoWaitingLiesOverThePicture(t *testing.T) {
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

	_, h := newTestController()
	fp := newFilePreviewPane()
	fp.kind = fileKindVideo
	fp.path = "/tmp/clip.mp4"
	fp.mediaView.movie = player
	tx := locales.In("en")
	tt := h.part(t, fp, 592, 1000, (*preview).video)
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
