package explorer

import (
	"bytes"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/filestore"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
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
func videoStage(t *testing.T) (*fakeHost, *filePreviewPane, *testpreview.Tester, locales.Messages) {
	t.Helper()
	t.Setenv("CI", "true")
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
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Fill().Background(p.Canvas).Children(func() {
			ex.renderFilePreviewVideoView(c, filePreviewViewArgs{t: c.Theme(), p: p, tx: tx, blockID: "fp-1", fp: fp})
			ex.renderFilePreviewVideoFooter(c, p, tx, "fp-1", fp)
		})
	}, 720, 520)
	tt.Frame()
	if fp.mediaView.videoPlayer == nil {
		t.Skipf("no system video player here: %s", fp.mediaView.videoErr)
	}
	return h, fp, tt, tx
}

func TestASlowLineBringsTheLighterVersion(t *testing.T) {
	h, fp, tt, tx := videoStage(t)
	if fp.mediaView.videoPath != h.videoURL {
		t.Fatalf("starts with %q", fp.mediaView.videoPath)
	}
	first := fp.mediaView.videoPlayer
	first.Play()
	h.videoLine = VideoProgress{Bps: 1_600_000, Here: []filestore.Part{{To: 6_740_000}, {From: 60_000_000, To: 66_740_000}}}
	tt.Advance(time.Second)
	tt.Frame()
	s := &fp.mediaView.stream
	if fp.mediaView.videoPath != h.lightURL || !s.light || fp.mediaView.videoPlayer == first {
		t.Fatalf("a slow line still plays %q", fp.mediaView.videoPath)
	}
	if !s.resumePlays {
		t.Fatal("the video that played will not go on")
	}
	tt.Advance(time.Second)
	tt.Frame()
	if want := tx.FilePreviewVideoLoading() + " 195.3 KB/s"; !tt.HasText(want) {
		t.Errorf("no %q in %v", want, tt.Texts())
	}
	savePicture(t, tt, "light")

	testClick(t, tt, tx.FilePreviewVideoQuality()+": "+tx.FilePreviewVideoLight())
	want := []string{tx.FilePreviewVideoAuto(), tx.FilePreviewVideoLight(), tx.FilePreviewVideoOriginal()}
	if got := tt.Menu(); len(got) != 3 || !strings.Contains(got[0], want[0]) || !strings.Contains(got[1], want[1]) || !strings.Contains(got[2], want[2]) {
		t.Fatalf("the menu offers %q", got)
	}
	if err := tt.ChooseMenuItem(tx.FilePreviewVideoOriginal()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tt.Frame()
	if fp.mediaView.videoPath != h.videoURL || s.light {
		t.Fatalf("the original was chosen and %q plays", fp.mediaView.videoPath)
	}
	if want := tx.FilePreviewVideoLoading() + " " + tx.FilePreviewVideoSpeedLoaded("195.3 KB/s", 10); !tt.HasText(want) {
		t.Errorf("no %q in %v", want, tt.Texts())
	}
	savePicture(t, tt, "original")
}

func TestAVideoWithoutALighterVersionOffersNoChoice(t *testing.T) {
	h, fp, tt, tx := videoStage(t)
	fp.mediaView.stream.look = kongproto.VideoLook{}
	h.videoLine = VideoProgress{Bps: 1_600_000}
	tt.Advance(time.Second)
	tt.Frame()
	if fp.mediaView.videoPath != h.videoURL {
		t.Fatalf("%q plays", fp.mediaView.videoPath)
	}
	if tt.HasText(tx.FilePreviewVideoOriginal()) {
		t.Error("offers a choice of one")
	}
}

// savePicture keeps what shows, in the folder KONG_RENDER_DIR names.
func savePicture(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	var b bytes.Buffer
	if err := png.Encode(&b, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "video-"+name+".png"), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
