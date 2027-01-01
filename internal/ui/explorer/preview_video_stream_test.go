package explorer

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kong/internal/client/filestore"
	"kong/internal/kongproto"
	"kong/locales"
)

var testLook = kongproto.VideoLook{
	DurationMs: 167_400, Width: 1920, Height: 1080,
	Light: []kongproto.VideoSize{{Name: "720p", Width: 1280, Height: 720, Bps: 1_065_720}},
}

func TestWhichVersionOfAVideoPlays(t *testing.T) {
	const size = 134_800_000 // 6.4 Mbit/s over its length
	const minute = time.Minute
	for _, tc := range []struct {
		name string
		s    videoStream
		pos  time.Duration
		line VideoProgress
		want bool
	}{
		{"line unknown", videoStream{look: testLook}, 0, VideoProgress{}, false},
		{"line carries it", videoStream{look: testLook}, 0, VideoProgress{Bps: 8_000_000}, false},
		{"line too slow", videoStream{look: testLook}, 0, VideoProgress{Bps: 1_600_000}, true},
		{"slow, but nearly all is there", videoStream{look: testLook}, minute, VideoProgress{Bps: 1_600_000, Here: []filestore.Part{{From: 0, To: size - 1_000_000}}}, false},
		{"slow, but it was here before", videoStream{look: testLook}, 0, VideoProgress{Bps: 1_600_000, Here: []filestore.Part{{To: size}}}, false},
		{"no lighter version", videoStream{}, 0, VideoProgress{Bps: 1_600_000}, false},
		{"original chosen", videoStream{look: testLook, quality: videoOriginal}, 0, VideoProgress{Bps: 1_600_000}, false},
		{"light chosen", videoStream{look: testLook, quality: videoLight}, 0, VideoProgress{Bps: 80_000_000}, true},
		{"no way back by itself", videoStream{look: testLook, light: true}, minute, VideoProgress{Bps: 80_000_000}, true},
		{"back when chosen again", videoStream{look: testLook, light: true, recheck: true}, minute, VideoProgress{Bps: 80_000_000}, false},
		{"still slow when chosen again", videoStream{look: testLook, light: true, recheck: true}, minute, VideoProgress{Bps: 1_600_000}, true},
	} {
		if got := tc.s.wantsLight(size, tc.pos, tc.line); got != tc.want {
			t.Errorf("%s: light is %v", tc.name, got)
		}
	}
}

// videoStage is a file view with a video of another computer that never sends
// anything.
func videoStage(t *testing.T) (*fakeHost, *filePreviewPane, *window, locales.Messages) {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	ex, h := newTestController()
	h.runtimeReady, h.usesGateway = true, true
	h.videoURL, h.lightURL = srv.URL+"/film.mp4", srv.URL+"/light/index.m3u8"
	h.videoLook = testLook
	fp := newFilePreviewPane()
	fp.path, fp.serverID = "/films/film.mp4", "far"
	fp.show(ex, &fileCopy{kind: fileKindVideo, serverID: "far", size: 134_800_000, streamed: true})
	fp.mediaView.stream.asked = true
	fp.mediaView.stream.look = testLook
	t.Cleanup(func() { fp.closeVideoPlayer(ex) })
	tx := locales.In("en")
	tt := h.part(t, fp, 720, 520, func(d *preview) {
		d.video()
		d.footer()
	})
	if fp.mediaView.movie == nil {
		t.Skipf("no system video player here: %s", fp.mediaView.videoErr)
	}
	return h, fp, tt, tx
}

func TestASlowLineBringsTheLighterVersion(t *testing.T) {
	h, fp, tt, tx := videoStage(t)
	if fp.mediaView.videoPath != h.videoURL {
		t.Fatalf("starts with %q", fp.mediaView.videoPath)
	}
	first := fp.mediaView.movie
	first.Play()
	h.videoLine = VideoProgress{Bps: 1_600_000, Here: []filestore.Part{{To: 6_740_000}, {From: 60_000_000, To: 66_740_000}}}
	tt.Advance(time.Second)
	tt.again()
	s := &fp.mediaView.stream
	if fp.mediaView.videoPath != h.lightURL || !s.light || fp.mediaView.movie == first {
		t.Fatalf("a slow line still plays %q", fp.mediaView.videoPath)
	}
	if !s.resumePlays {
		t.Fatal("the video that played will not go on")
	}
	tt.Advance(time.Second)
	tt.again()
	if want := tx.FilePreviewVideoLoading() + " 195.3 KB/s"; !tt.HasText(want) {
		t.Errorf("no %q in %v", want, tt.Texts())
	}

	tt.click(tx.FilePreviewVideoQuality() + ": " + tx.FilePreviewVideoLight())
	want := []string{tx.FilePreviewVideoAuto(), tx.FilePreviewVideoLight(), tx.FilePreviewVideoOriginal()}
	if got := tt.Menu(); len(got) != 3 || !strings.Contains(got[0], want[0]) || !strings.Contains(got[1], want[1]) || !strings.Contains(got[2], want[2]) {
		t.Fatalf("the menu offers %q", got)
	}
	if err := tt.ChooseMenuItem(tx.FilePreviewVideoOriginal()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tt.again()
	if fp.mediaView.videoPath != h.videoURL || s.light {
		t.Fatalf("the original was chosen and %q plays", fp.mediaView.videoPath)
	}
	if want := tx.FilePreviewVideoLoading() + " " + tx.FilePreviewVideoSpeedLoaded("195.3 KB/s", 10); !tt.HasText(want) {
		t.Errorf("no %q in %v", want, tt.Texts())
	}
}

func TestAVideoWithoutALighterVersionOffersNoChoice(t *testing.T) {
	h, fp, tt, tx := videoStage(t)
	fp.mediaView.stream.look = kongproto.VideoLook{}
	h.videoLine = VideoProgress{Bps: 1_600_000}
	tt.Advance(time.Second)
	tt.again()
	if fp.mediaView.videoPath != h.videoURL {
		t.Fatalf("%q plays", fp.mediaView.videoPath)
	}
	if tt.HasText(tx.FilePreviewVideoOriginal()) {
		t.Error("offers a choice of one")
	}
}
