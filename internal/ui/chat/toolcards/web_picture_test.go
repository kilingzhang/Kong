package toolcards

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// webAnswers answers for the web with body, or with status when it is set.
type webAnswers struct {
	status int
	body   []byte
	length int64
	asked  []string
}

func (w *webAnswers) RoundTrip(r *http.Request) (*http.Response, error) {
	w.asked = append(w.asked, r.URL.String())
	res := &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK", Request: r, Header: http.Header{},
		ContentLength: w.length, Body: io.NopCloser(bytes.NewReader(w.body)),
	}
	if w.status != 0 {
		res.StatusCode, res.Status = w.status, http.StatusText(w.status)
	}
	return res, nil
}

func webPictureController(t *testing.T, w, h int) (*Controller, *webAnswers) {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	web := &webAnswers{body: encoded.Bytes(), length: -1}
	ctrl := NewController(&imageCacheTestHost{})
	ctrl.webClient = &http.Client{Transport: web}
	return ctrl, web
}

// A tool's result or a message's attachment at an https address showed only
// its name, whatever computer the chat runs on.
func TestWebPictureHasAThumbnail(t *testing.T) {
	const address = "https://pictures.test/shoes/red?width=640"
	ctrl, web := webPictureController(t, 40, 20)
	entry := ctrl.LoadImageThumbForServer("device", address)
	if entry == nil || !entry.OK || entry.Src == nil || entry.W != 40 || entry.H != 20 {
		t.Fatalf("the picture did not load: %+v", entry)
	}
	if entry.WebAddress != address || entry.WebName != "red.png" {
		t.Fatalf("a saved picture would be %q from %q", entry.WebName, entry.WebAddress)
	}
	ctrl.LoadImageThumbForServer("device", address)
	ctrl.LoadWebPicture(address)
	if len(web.asked) != 1 {
		t.Fatalf("a picture that came was asked for again: %v", web.asked)
	}
}

func TestLargeWebPictureIsKeptSmall(t *testing.T) {
	ctrl, _ := webPictureController(t, 2*webPictureMaxSide, webPictureMaxSide)
	entry := ctrl.LoadWebPicture("https://pictures.test/wide.png")
	if entry == nil || !entry.OK || !entry.IsPreview || entry.W != webPictureMaxSide || entry.OrigW != 2*webPictureMaxSide {
		t.Fatalf("a large picture must be kept small: %+v", entry)
	}
	if entry.WebName != "wide.png" {
		t.Fatalf("name = %q", entry.WebName)
	}
}

func TestFailedWebPictureWaitsAndRetries(t *testing.T) {
	const address = "https://pictures.test/a.png"
	ctrl, web := webPictureController(t, 4, 4)
	web.status = http.StatusNotFound
	for range 3 {
		if entry := ctrl.LoadWebPicture(address); entry == nil || entry.OK || entry.Failure != kit.ImageFailureUnreadable {
			t.Fatalf("want an unreadable picture, got %+v", entry)
		}
	}
	if len(web.asked) != 1 {
		t.Fatalf("every frame asked for a picture that failed: %d", len(web.asked))
	}
	web.status = 0
	ctrl.RetryWebPicture(address)
	if entry := ctrl.LoadWebPicture(address); !entry.OK || len(web.asked) != 2 {
		t.Fatalf("another try must ask at once: %+v after %d", entry, len(web.asked))
	}
}

func TestWebPictureTooLarge(t *testing.T) {
	ctrl, web := webPictureController(t, 4, 4)
	web.length = kit.FilePreviewMaxImageSize + 1
	if entry := ctrl.LoadWebPicture("https://pictures.test/says.png"); entry.Failure != kit.ImageFailureTooLarge {
		t.Fatalf("a server that says so: %+v", entry)
	}
	web.length, web.body = -1, make([]byte, kit.FilePreviewMaxImageSize+1)
	if _, err := ctrl.FetchWebPicture(t.Context(), "https://pictures.test/silent.png"); !errors.Is(err, errWebPictureTooLarge) {
		t.Fatalf("a server that does not: %v", err)
	}
}

func TestOnlyHTTPSPicturesLoad(t *testing.T) {
	ctrl, web := webPictureController(t, 4, 4)
	for _, address := range []string{"http://pictures.test/a.png", "file:///etc/hosts", "/tmp/a.png", "https://", ""} {
		if entry := ctrl.LoadWebPicture(address); entry != nil {
			t.Errorf("%q must not load: %+v", address, entry)
		}
	}
	// The pictures of a document, which anyone may have written.
	if entry := ctrl.LoadMarkdownImage("device", "/project", "https://pictures.test/a.png"); entry != nil {
		t.Errorf("a document's picture must not load: %+v", entry)
	}
	if len(web.asked) != 0 {
		t.Fatalf("asked for %v", web.asked)
	}
}

// mediaRowHost is a host with a tool's result of media in it.
type mediaRowHost struct{ imageCacheTestHost }

func (*mediaRowHost) FilesServerID(string) string        { return "device" }
func (*mediaRowHost) FileServerID(string, string) string { return "device" }
func (*mediaRowHost) MediaDisplayName(_ locales.Messages, m agentproto.MediaInput) string {
	return m.Name
}

// The tile of a video at a web address has nothing to show of it, so the
// video must not be downloaded for one.
func TestToolResultLoadsWebPicturesButNotVideos(t *testing.T) {
	ctrl, web := webPictureController(t, 40, 20)
	ctrl.host = &mediaRowHost{}
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ctrl.renderMcpMediaRow(c, mcpMediaRowOpts{
			p: p, tones: kit.AgentChatTones(0, c.Theme(), p), tx: locales.In("en"),
			blockID: "blk", projectRoot: "/project", itemKey: "item",
			mediaItems: []agentproto.MediaInput{
				{Kind: agentproto.MediaKindImage, URL: "https://pictures.test/shoes.png", Name: "Shoes"},
				{Kind: "video", URL: "https://pictures.test/clip.mp4", Name: "Clip"},
			},
		})
	}, 400, 200)
	tt.Frame()
	if len(web.asked) != 1 || web.asked[0] != "https://pictures.test/shoes.png" {
		t.Fatalf("asked for %v", web.asked)
	}
	if !tt.HasText("Clip") {
		t.Fatalf("the video lost its name: %v", tt.Texts())
	}
}

func TestWebPictureExt(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for want, data := range map[string]string{
		".png":  encoded.String(),
		".svg":  `<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`,
		".webp": "RIFF\x00\x00\x00\x00WEBPVP8 " + strings.Repeat("\x00", 16),
	} {
		if got := webPictureExt([]byte(data)); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}
