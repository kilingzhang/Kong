package chat

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	markdownui "kong/internal/ui/chat/markdown"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// webPictureMDHost notes which web pictures a text asks for.
type webPictureMDHost struct {
	userBubbleMDHost
	asked []string
	red   ui.ImageSource
}

func (h *webPictureMDHost) LoadMarkdownImage(string, string, string) markdownui.ImageThumb {
	return markdownui.ImageThumb{Failure: kit.ImageFailureMissing}
}
func (h *webPictureMDHost) LoadWebPicture(address string) markdownui.ImageThumb {
	h.asked = append(h.asked, address)
	if h.red != nil {
		return markdownui.ImageThumb{OK: true, Src: h.red}
	}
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
	h.red = src
	return markdownui.ImageThumb{OK: true, Src: src}
}

// An agent's answer shows the pictures it names on the web. A text the user
// was sent or wrote does not: this device would call on any address in it.
func TestOnlyAnAgentsAnswerShowsWebPictures(t *testing.T) {
	const address = "https://pictures.test/shoes.png"
	for _, tc := range []struct {
		name  string
		opts  func(look, textPlace) *markdown.Options
		shows bool
	}{
		{"answer", look.answerMarkdown, true},
		{"user message", func(l look, at textPlace) *markdown.Options { return l.userMarkdown(at, live.Just(sentWords{})) }, false},
		{"excerpt", look.excerptMarkdown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeChatHost()
			ctrl, _ := newTestChatController(fake)
			host := newNativeCardTestHost(fake, true, 760, 600)
			web := &webPictureMDHost{}
			host.md = markdownui.New(web)
			ctrl.Host = host
			blk := &kit.UIBlock{ID: "blk-web-picture", SessionID: "sess-web-picture"}
			tt := ui.NewTester(func() {
				cp := testPane(ctrl, blk, 760)
				opts := tc.opts(cp.look, cp.place())
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#ffffff"))).Children(func() {
					markdown.View("The shoes:\n\n![Red shoes]("+address+")\n", opts)
				})
			}, 760, 600)
			t.Cleanup(tt.Close)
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
	var opened []string
	tt := ui.NewTester(func() {
		cp := testPane(ctrl, &kit.UIBlock{ID: "blk-web-video", SessionID: "sess-web-video"}, 760)
		opts := cp.answerMarkdown(cp.place())
		opts.OnLink = func(dest string) bool { opened = append(opened, dest); return true }
		ctrl.Host.Markdown().ConfigureMediaBlock(opts, markdownui.MediaBlockArgs{BlockID: "blk-web-video", RemoteFS: live.Just(false), Web: true})
		markdown.View("![The bake sale]("+address+")\n", opts)
	}, 760, 600)
	t.Cleanup(tt.Close)
	tt.Frame()
	if !tt.HasText("The bake sale") || len(web.asked) > 0 {
		t.Fatalf("want a card that loaded nothing, got %v after asking for %v", tt.Texts(), web.asked)
	}
	if err := tt.Click(web.Tx().AgentOpenURL()); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != address {
		t.Fatalf("opened %v", opened)
	}
}
