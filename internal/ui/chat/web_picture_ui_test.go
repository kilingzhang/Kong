package chat

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	markdownui "kong/internal/ui/chat/markdown"
	"kong/internal/ui/kit"
	"kong/locales"
)

// webPictureMDHost notes which web pictures a text asks for.
type webPictureMDHost struct {
	userBubbleMDHost
	asked []string
}

func (h *webPictureMDHost) RuntimeReady() bool              { return false }
func (h *webPictureMDHost) MotionDisabled(*ui.Context) bool { return true }
func (h *webPictureMDHost) Viewport() kit.ViewportProfile {
	return kit.ViewportProfile{WindowW: 760, WindowH: 600, UsableW: 760, UsableH: 600}
}
func (h *webPictureMDHost) MonoFontFamily() string               { return "" }
func (h *webPictureMDHost) ScaledCardMonoFont(b float32) float32 { return b }
func (h *webPictureMDHost) LoadMarkdownImage(string, string, string) *markdownui.ImageThumb {
	return &markdownui.ImageThumb{Failure: kit.ImageFailureMissing}
}
func (h *webPictureMDHost) LoadWebPicture(address string) *markdownui.ImageThumb {
	h.asked = append(h.asked, address)
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for i := range img.Pix {
		img.Pix[i] = []uint8{220, 20, 20, 255}[i%4]
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		panic(err)
	}
	src, err := ui.DecodeImage(encoded.Bytes())
	if err != nil {
		panic(err)
	}
	return &markdownui.ImageThumb{OK: true, Src: src}
}

// An agent's answer shows the pictures it names on the web. A text the user
// was sent or wrote does not: this device would call on any address in it.
func TestOnlyAnAgentsAnswerShowsWebPictures(t *testing.T) {
	const address = "https://pictures.test/shoes.png"
	for _, tc := range []struct {
		name  string
		style AgentMarkdownStyle
		shows bool
	}{
		{"answer", AgentMarkdownChatStyle, true},
		{"user message", agentMarkdownUserStyle, false},
		{"excerpt", agentMarkdownExcerptStyle, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeChatHost()
			ctrl, _ := newTestChatController(fake)
			host := newNativeCardTestHost(fake, true, 760, 600)
			web := &webPictureMDHost{}
			host.md = markdownui.New(web)
			ctrl.Host = host
			blk := &kit.UIBlock{ID: "blk-web-picture", SessionID: "sess-web-picture"}
			pv := ctrl.State.EnsurePaneView(blk.ID)
			root := t.TempDir()
			tt := ui.NewTester(func(c *ui.Context) {
				th := c.Theme()
				opts := ctrl.AgentMarkdownOptions(c, th, pv, blk.ID, root, locales.In("en"), tc.style)
				ui.Column(c.Key("page")).Fill().Background(ui.Hex("#ffffff")).Children(func() {
					markdown.View(c.Key("text"), "The shoes:\n\n![Red shoes]("+address+")\n", opts)
				})
			}, 760, 600)
			tt.Frame()
			red := false
			img := tt.Image()
			for y := range img.Bounds().Dy() {
				px := img.RGBAAt(380, y)
				red = red || px == (color.RGBA{220, 20, 20, 255})
			}
			if red != tc.shows || len(web.asked) > 0 != tc.shows {
				t.Fatalf("picture shown = %v after asking for %v; texts %v", red, web.asked, tt.Texts())
			}
		})
	}
}

// A web video loads only when it is played, and opens in the browser: the
// file preview takes files.
func TestAnswerShowsAWebVideo(t *testing.T) {
	const address = "https://pictures.test/clip.mp4?token=x"
	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	host := newNativeCardTestHost(fake, true, 760, 600)
	web := &webPictureMDHost{}
	host.md = markdownui.New(web)
	ctrl.Host = host
	pv := ctrl.State.EnsurePaneView("blk-web-video")
	root := t.TempDir()
	tx := locales.In("en")
	var opened []string
	tt := ui.NewTester(func(c *ui.Context) {
		opts := *ctrl.AgentMarkdownOptions(c, c.Theme(), pv, "blk-web-video", root, tx, AgentMarkdownChatStyle)
		opts.OnLink = func(dest string) { opened = append(opened, dest) }
		ctrl.Host.Markdown().ConfigureMediaBlock(&opts, markdownui.MediaBlockArgs{BlockID: "blk-web-video", BaseDir: root, Web: true})
		markdown.View(c.Key("text"), "![The bake sale]("+address+")\n", &opts)
	}, 760, 600)
	tt.Frame()
	if !tt.HasText("The bake sale") || len(web.asked) > 0 {
		t.Fatalf("want a card that loaded nothing, got %v after asking for %v", tt.Texts(), web.asked)
	}
	if err := tt.Click(web.Msg().AgentOpenURL()); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != address {
		t.Fatalf("opened %v", opened)
	}
}
