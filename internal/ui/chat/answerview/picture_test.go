package answerview

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"

	"kong/internal/genui/answerui"
)

// fakeWeb answers for the web: a red picture at every address, or status
// when it is set.
type fakeWeb struct {
	mu     sync.Mutex
	status int
	asked  int
}

func (f *fakeWeb) set(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = status
}

func (f *fakeWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	res := &http.Response{
		Status: "200 OK", StatusCode: http.StatusOK, Request: r, Body: http.NoBody,
		// Nothing of a test stays on the disk. The type is one servers do
		// send, though no standard has it.
		Header: http.Header{"Cache-Control": {"no-store"}, "Content-Type": {"image/jpg"}},
	}
	if f.status != 0 {
		res.StatusCode, res.Status = f.status, http.StatusText(f.status)
		return res, nil
	}
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for i := range img.Pix {
		img.Pix[i] = []uint8{220, 20, 20, 255}[i%4]
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	res.Body = io.NopCloser(&buf)
	return res, nil
}

func useFakeWeb(t *testing.T) *fakeWeb {
	t.Helper()
	// Its own caches folder, so no test reads or leaves pictures in the
	// person's.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	web := &fakeWeb{}
	netimage.SetClient(&http.Client{Transport: web})
	t.Cleanup(func() { netimage.SetClient(nil) })
	return web
}

// webAddress is an address no run of the tests has asked for: pictures stay
// in memory between them.
func webAddress(name string) string {
	return fmt.Sprintf("https://pictures.test/%d/%s.jpg", time.Now().UnixNano(), name)
}

func isRed(c color.RGBA) bool { return c.R > 180 && c.G < 60 && c.B < 60 }

// blockTester draws src as the chat does.
func blockTester(t *testing.T, src string) *ui.Tester {
	t.Helper()
	sess := answerui.NewSession(nopHost{}, answerui.Budgets{First: 2 * time.Second, Event: time.Second})
	t.Cleanup(sess.Close)
	sess.Update(src, false)
	if snap := sess.Snapshot(); snap.Err != nil {
		t.Fatal(snap.Err)
	}
	return galleryTester(t, sess, 760, false, 14)
}

// frameUntil draws until ok, as the app does when a picture arrives.
func frameUntil(t *testing.T, tt *ui.Tester, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen; texts=%v", what, tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
		tt.Frame()
	}
}

// An answer's Image names an https address, as the guide tells agents to,
// and its place showed only its name: no https address ever loaded.
func TestWebPictureShows(t *testing.T) {
	useFakeWeb(t)
	tt := blockTester(t, `<Image src="`+webAddress("shows")+`" alt="A red picture" ratio={2} />`)
	frameUntil(t, tt, "the picture", func() bool {
		b := tt.Image().Bounds()
		return isRed(tt.Image().RGBAAt(b.Min.X+b.Dx()/2, b.Min.Y+120))
	})
	if tt.HasText("Can't show this image") {
		t.Fatal("a picture that came must not say it failed")
	}
}

func TestFailedPictureSaysSoAndRetries(t *testing.T) {
	web := useFakeWeb(t)
	web.set(http.StatusNotFound)
	tt := blockTester(t, `<Image src="`+webAddress("retries")+`" alt="A red picture" ratio={2} />`)
	frameUntil(t, tt, "the failure", func() bool { return tt.HasText("Can't show this image") })
	if !tt.HasText("A red picture") || !tt.HasText("Retry") {
		t.Fatalf("a failed picture names itself and offers another try: %v", tt.Texts())
	}
	web.set(0)
	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	frameUntil(t, tt, "the picture after another try", func() bool {
		b := tt.Image().Bounds()
		return isRed(tt.Image().RGBAAt(b.Min.X+b.Dx()/2, b.Min.Y+120))
	})
}

func TestPreviewShowsPicturesAndWarnsOfTheOthers(t *testing.T) {
	web := useFakeWeb(t)
	block := func(address string) string {
		return `<Image src="` + address + `" alt="A red picture" ratio={2} />`
	}
	res, err := Preview(answerui.PreviewRequest{Source: block(webAddress("preview")), Width: 393})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) > 0 {
		t.Fatalf("warnings %q", res.Warnings)
	}
	raw, err := base64.StdEncoding.DecodeString(res.ScreenshotB64)
	if err != nil {
		t.Fatal(err)
	}
	shot, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	b := shot.Bounds()
	if got := color.RGBAModel.Convert(shot.At(b.Dx()/2, b.Dy()/2)).(color.RGBA); !isRed(got) {
		t.Fatalf("the screenshot shows %v where the picture is", got)
	}

	web.set(http.StatusNotFound)
	missing := webAddress("missing")
	res, err = Preview(answerui.PreviewRequest{Source: block(missing), Width: 393})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(res.Warnings, "\n"); !strings.Contains(got, missing+" did not load: Not Found") {
		t.Fatalf("warnings %q", got)
	}
}

// A small picture has no room for words: it keeps to its size, and a press
// still asks for it again.
func TestSmallFailedPictureStaysSmall(t *testing.T) {
	web := useFakeWeb(t)
	web.set(http.StatusNotFound)
	tt := blockTester(t, `<Row><Image src="`+webAddress("small")+`" alt="Thumb" width={64} ratio={1} /></Row>`)
	frameUntil(t, tt, "the failure", func() bool {
		_, ok := tt.Find("Thumb. Can't show this image. Retry")
		return ok
	})
	if b, _ := tt.Find("Thumb. Can't show this image. Retry"); b.W > 64.5 || b.H > 64.5 {
		t.Fatalf("a 64 wide picture takes %v by %v", b.W, b.H)
	}
}
