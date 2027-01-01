package toolcards

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func TestColdImageCanReopenFromCache(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 640, 512))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{R: 240, A: 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(10, 15, 450, 200), image.NewUniform(color.RGBA{G: 220, A: 255}), image.Point{}, draw.Src)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	entry := DecodeThumbBytes(".png", data, int64(len(data)), sha256.Sum256(data))
	if !entry.OK || entry.W != 640 || entry.H != 512 {
		t.Fatalf("invalid bitmap fixture: %+v", entry)
	}

	ctrl := NewController(nil)
	const key = "/offline/attachment.png"
	ctrl.SeedThumb([]string{key}, &entry)
	entry.LastUsedAt = time.Now().Add(-3 * time.Second)
	cached := &entry
	size := float32(160)
	var window *ui.Context
	tt := ui.NewTester(func() {
		window = ui.Current()
		live.Show(func() bool { return cached != nil }, func() {
			ui.Image(func() ui.ImageSource { return cached.Src }).Fit(ui.Contain).Style(s.Width(live.Of(func() float32 { return size })), s.Height(s.Auto), s.AspectRatio(1.25))
		})
	}, 720, 560)
	t.Cleanup(tt.Close)
	frame := func(width float32) []byte {
		window.Do(func() {
			size = width
			live.Changed()
		})
		tt.Frame()
		return bytes.Clone(tt.Image().Pix)
	}
	preview := frame(160)
	fullSize := frame(640)
	source := cached.Src
	window.Do(func() {
		cached = nil
		live.Changed()
	})
	tt.Frame()
	if bytes.Equal(fullSize, tt.Image().Pix) {
		t.Fatal("the fixture did not render")
	}
	ctrl.ReleaseColdImagePixels()

	cached = ctrl.ThumbCache()[key]
	if cached != &entry || cached.Src != source || cached.W != 640 || cached.H != 512 {
		t.Fatal("releasing cold pixels removed the original cached image")
	}
	if !bytes.Equal(preview, frame(160)) || !bytes.Equal(fullSize, frame(640)) {
		t.Fatal("reopened image differs from the original preview or full-resolution view")
	}
}

type imageCacheTestHost struct {
	Host
	kept         []byte // the picture as it came before
	runtimeReady bool
	read         func(context.Context) ([]byte, error)
}

func (h *imageCacheTestHost) UsesGatewayFS(string) bool        { return true }
func (h *imageCacheTestHost) HasControlBackendFor(string) bool { return h.read != nil }
func (h *imageCacheTestHost) RuntimeReady() bool               { return h.runtimeReady }

func (h *imageCacheTestHost) KeptNodeImage(string, kongrpc.ImageAsk) ([]byte, kongrpc.ImagePreviewMeta, bool) {
	return h.kept, kongrpc.ImagePreviewMeta{}, h.kept != nil
}

// ReadNodeImage is that of an older Kong, which makes no small pictures.
func (h *imageCacheTestHost) ReadNodeImage(context.Context, string, kongrpc.ImageAsk, io.Writer) (kongrpc.ImagePreviewMeta, bool, error) {
	return kongrpc.ImagePreviewMeta{}, true, errors.New("unsupported")
}

func (h *imageCacheTestHost) ReadNodeFileBytes(ctx context.Context, _, _ string, _ int64) ([]byte, int64, bool, error) {
	data, err := h.read(ctx)
	return data, int64(len(data)), false, err
}

func TestRemoteImageThumbBoundsOriginalAndReopensOffline(t *testing.T) {
	const sid = "device"
	path := filepath.Join(t.TempDir(), "image.png")
	width, height := 2*kit.SmallPictureMaxSide, kit.SmallPictureMaxSide
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	host := &imageCacheTestHost{
		read: func(context.Context) ([]byte, error) { return encoded.Bytes(), nil },
	}
	ctrl := NewController(host)
	checkDimensions := func(entry *ThumbEntry) {
		t.Helper()
		if entry == nil || !entry.OK || !entry.IsPreview || entry.W != width/2 || entry.H != height/2 || entry.OrigW != width || entry.OrigH != height {
			t.Fatalf("expected a display-sized source with original dimensions, got %+v", entry)
		}
		if w, h := ui.ImageSize(entry.Src); int(w) != entry.W || int(h) != entry.H {
			t.Fatalf("thumbnail still owns a %.0fx%.0f source", w, h)
		}
	}
	checkDimensions(ctrl.LoadImageThumbForServer(sid, path))
	host.kept = encoded.Bytes()

	// Simulate reopening after cache eviction with no gateway connection.
	host.read = nil
	host.runtimeReady = true
	ctrl = NewController(host)
	rd := ctrl.readThumbCandidates(sid, true, true, false, nil, []string{path})
	if !rd.found || rd.remotePath != path {
		t.Fatal("offline attachment could not recover its cached bytes")
	}
	offline := decodeThumbBytes(rd.ext, rd.data, rd.totalSize, rd.hash, kit.SmallPictureMaxSide)
	checkDimensions(&offline)

	// An unsent composer attachment can have its own local file at the same path.
	local := []byte("local attachment")
	if err := os.WriteFile(path, local, 0o600); err != nil {
		t.Fatal(err)
	}
	rd = ctrl.readThumbCandidates(sid, true, true, false, nil, []string{path})
	if !rd.found || rd.remotePath != "" || !bytes.Equal(rd.data, local) {
		t.Fatal("offline cache masked an unsent local attachment")
	}
}

func TestImagePreviewRemoteReadCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reads := 0
	host := &imageCacheTestHost{read: func(readCtx context.Context) ([]byte, error) {
		reads++
		cancel()
		return nil, readCtx.Err()
	}}
	ctrl := NewController(host)
	for range 2 {
		if _, err := ctrl.ReadNodeImage(ctx, "device", "/image.png", ""); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation to reach the image read, got %v", err)
		}
	}
	if reads != 1 {
		t.Fatalf("cancelled request started another read, got %d calls", reads)
	}
}

func TestSeedThumbSharesCacheLimit(t *testing.T) {
	ctrl := NewController(nil)
	for i := range maxThumbCacheEntries {
		ctrl.SeedThumb([]string{strconv.Itoa(i)}, &ThumbEntry{LastUsedAt: time.Unix(int64(i+1), 0)})
	}
	entry := &ThumbEntry{}
	ctrl.SeedThumb([]string{"new", "alias"}, entry)
	if len(ctrl.thumbs) > maxThumbCacheEntries || ctrl.thumbs["0"] != nil {
		t.Fatal("seeding new keys did not evict cold entries from the shared cache")
	}
	if ctrl.thumbs["new"] != entry || ctrl.thumbs["alias"] != entry || entry.LastUsedAt.IsZero() {
		t.Fatal("seeding did not preserve the image aliases and recency")
	}
}

func (h *imageCacheTestHost) CanOpenInLocalHostShell(string) bool { return false }
func (h *imageCacheTestHost) ResolveMediaCandidates(raw, _ string, _ bool, _ func(string) bool) []string {
	return []string{raw}
}

// A failed picture says why, is not asked for again on every frame, and loads
// when the user retries.
func TestFailedRemoteImageWaitsAndRetries(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	reads := 0
	answer := error(kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "refused"))
	host := &imageCacheTestHost{read: func(context.Context) ([]byte, error) {
		reads++
		if answer != nil {
			return nil, answer
		}
		return picture.Bytes(), nil
	}}
	ctrl := NewController(host)
	load := func() *ThumbEntry { return ctrl.LoadMarkdownImage("device", "", "/remote/shot.png") }

	entry := load()
	if entry.OK || entry.Failure != kit.ImageFailureRefused || entry.Failures != 1 || reads != 1 {
		t.Fatalf("a refused picture = %+v after %d reads", entry, reads)
	}
	// Later frames leave it alone.
	host.runtimeReady = true
	entry.CheckedAt = time.Now().Add(-time.Minute)
	if load(); reads != 1 || entry.Revalidating {
		t.Fatalf("a refused picture was asked for again within a minute (%d reads)", reads)
	}
	host.runtimeReady = false

	answer = nil
	ctrl.RetryMarkdownImage("device", "", "/remote/shot.png")
	host.runtimeReady = true // a fresh result is not read again
	if entry = load(); !entry.OK || entry.Failure != kit.ImageFailureNone || entry.Failures != 0 || reads != 2 {
		t.Fatalf("after a retry = %+v after %d reads", entry, reads)
	}
}

func TestFailedRemoteImageSpacesOutRetries(t *testing.T) {
	ttl := func(failures int) time.Duration {
		entry := &ThumbEntry{Loaded: true, Failure: kit.ImageFailureUnreachable, Failures: failures}
		reads := 0
		ctrl := NewController(&imageCacheTestHost{runtimeReady: true, read: func(context.Context) ([]byte, error) {
			reads++
			return nil, context.DeadlineExceeded
		}})
		// The shortest age, in seconds, at which a load is due.
		for age := 5; age <= 600; age += 5 {
			entry.CheckedAt, entry.Revalidating = time.Now().Add(-time.Duration(age)*time.Second-time.Second), false
			ctrl.revalidateImageCandidates("device", false, []string{"/remote/slow.png"}, entry)
			if entry.Revalidating {
				return time.Duration(age) * time.Second
			}
		}
		return 0
	}
	for failures, want := range map[int]time.Duration{1: 10 * time.Second, 2: 20 * time.Second, 3: 40 * time.Second, 9: 5 * time.Minute} {
		if got := ttl(failures); got != want {
			t.Fatalf("after %d failures the next load waits %s, want %s", failures, got, want)
		}
	}
}

// A computer that answers about a path it cannot read was reached.
func TestUnreadablePathIsNotAnUnreachableComputer(t *testing.T) {
	ctrl := NewController(&imageCacheTestHost{read: func(context.Context) ([]byte, error) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path must be absolute or start with ~")
	}})
	if entry := ctrl.LoadMarkdownImage("device", "", "/remote/shot.png"); entry.Failure != kit.ImageFailureMissing {
		t.Fatalf("failure = %v, want missing", entry.Failure)
	}
}

// taggedImageHost answers like a Kong of today: it names the version of a
// picture, and does not send the one the app has.
type taggedImageHost struct {
	imageCacheTestHost
	picture []byte
	tag     string
	asked   []kongrpc.ImageAsk
	sent    int
}

func (h *taggedImageHost) HasControlBackendFor(string) bool { return true }
func (h *taggedImageHost) ReadNodeImage(_ context.Context, _ string, ask kongrpc.ImageAsk, dst io.Writer) (kongrpc.ImagePreviewMeta, bool, error) {
	h.asked = append(h.asked, ask)
	if ask.Known == h.tag {
		return kongrpc.ImagePreviewMeta{Tag: h.tag, Unchanged: true}, false, nil
	}
	h.sent++
	n, err := dst.Write(h.picture)
	return kongrpc.ImagePreviewMeta{Tag: h.tag, OriginalSize: int64(n)}, false, err
}

// A picture that is on screen is checked now and then, and sent again only when
// it is another one.
func TestCheckedPictureIsSentOnlyWhenItChanged(t *testing.T) {
	picture := func(side int) []byte {
		var out bytes.Buffer
		if err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, side, side))); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	host := &taggedImageHost{imageCacheTestHost: imageCacheTestHost{}, picture: picture(8), tag: "v1"}
	ctrl := NewController(host)
	load := func() *ThumbEntry { return ctrl.LoadMarkdownImage("device", "", "/remote/shot.png") }

	entry := load()
	if !entry.OK || entry.W != 8 || host.sent != 1 {
		t.Fatalf("the picture = %+v after %d were sent", entry, host.sent)
	}
	shown := entry.Src
	entry.CheckedAt = time.Time{}
	if load(); entry.Src != shown || !entry.OK || host.sent != 1 || host.asked[len(host.asked)-1].Known != "v1" {
		t.Fatalf("the same picture was sent %d times, asked for as %+v", host.sent, host.asked)
	}
	if entry.CheckedAt.IsZero() || entry.Failures != 0 {
		t.Fatalf("the check left %+v", entry)
	}

	host.picture, host.tag = picture(16), "v2"
	if load(); entry.W != 16 || host.sent != 2 {
		t.Fatalf("the new picture is %d wide after %d were sent", entry.W, host.sent)
	}
	if load(); host.asked[len(host.asked)-1].Known != "v2" {
		t.Fatal("the next check asks with an old version")
	}
}

// While its computer is away, a picture without a copy here is looked for now
// and then, not on every frame, and loads as soon as the computer is back.
func TestMissingRemoteImageIsNotLookedForOnEveryFrame(t *testing.T) {
	host := &imageCacheTestHost{runtimeReady: true}
	ctrl := NewController(host)
	path := filepath.Join(t.TempDir(), "image.png")
	if ctrl.LoadImageThumbForServer("device", path) != nil {
		t.Fatal("a picture that is nowhere has an entry")
	}
	key := kit.QualifyServerEntityID("device", path)
	looked := ctrl.noCopyAt[key]
	if looked.IsZero() {
		t.Fatal("the look was not remembered")
	}
	ctrl.LoadImageThumbForServer("device", path)
	if ctrl.noCopyAt[key] != looked {
		t.Fatal("the next frame looked again")
	}
	ctrl.noCopyAt[key] = looked.Add(-imageNoCopyRecheck)
	ctrl.LoadImageThumbForServer("device", path)
	if !ctrl.noCopyAt[key].After(looked.Add(-imageNoCopyRecheck)) {
		t.Fatal("it was never looked for again")
	}
	host.runtimeReady = false
	host.read = func(context.Context) ([]byte, error) { return nil, errors.New("no such file") }
	if ctrl.LoadImageThumbForServer("device", path) == nil {
		t.Fatal("the picture is not asked for once its computer is back")
	}
}
