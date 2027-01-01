package markdown

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	md "github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// viewHost is a Host with files on this device, and pictures by their name.
type viewHost struct {
	Host
	afar     bool
	pictures map[string]ImageThumb
	enlarged *ui.VideoPlayer
	// done is what the views asked for, in order.
	done []string

	playing  bool
	position time.Duration
}

func (h *viewHost) did(what ...string) { h.done = append(h.done, strings.Join(what, " ")) }

func (h *viewHost) Tx() locales.Messages { return locales.In("en") }
func (h *viewHost) Language() string     { return "en" }
func (h *viewHost) Viewport() kit.ViewportProfile {
	return kit.ViewportProfile{WindowW: 760, WindowH: 900, UsableW: 760, UsableH: 900, WidthClass: kit.ViewportWidthExpanded}
}
func (h *viewHost) RuntimeReady() bool                             { return true }
func (h *viewHost) ThemePalette(_ bool, p kit.Palette) kit.Palette { return p }
func (h *viewHost) ChatTones(*ui.Theme, kit.Palette) Tones         { return Tones{} }
func (h *viewHost) MonoFontFamily() string                         { return "" }
func (h *viewHost) ScaledCardMonoFont(base float32) float32        { return base }
func (h *viewHost) QueueToast(_, title, _ string)                  { h.did("toast", title) }
func (h *viewHost) NormalizeServerID(id string) string             { return id }
func (h *viewHost) CanOpenInLocalHostShell(string) bool            { return !h.afar }
func (h *viewHost) LoadMarkdownImage(_, _, dest string) ImageThumb { return h.pictures[dest] }
func (h *viewHost) RetryMarkdownImage(_, _, dest string)           { h.did("retry", dest) }
func (h *viewHost) IsVideoPlayerInLightbox(p *ui.VideoPlayer) bool { return p == h.enlarged }
func (h *viewHost) DetachInlineVideoIfBorrowed(*ui.VideoPlayer)    {}
func (h *viewHost) PauseExplorerVideoPreviews()                    {}
func (h *viewHost) StopAudioPlayback()                             {}
func (h *viewHost) ResolvedAudioSource(_, source string) string    { return source }
func (h *viewHost) RemoteAudioLoading(string, string) bool         { return false }
func (h *viewHost) AudioDurationMeta(string) time.Duration         { return 42 * time.Second }
func (h *viewHost) ToggleAudioPlaybackForServer(_, _ string)       { h.playing = !h.playing }
func (h *viewHost) SeekAudioPlayback(part float64) {
	h.position = time.Duration(part * float64(42*time.Second))
}
func (h *viewHost) StageCommandInWorkspaceTerminal(_, c string) string {
	h.did("run", c)
	return ""
}
func (h *viewHost) AudioPlaybackState(string) (active, playing bool, pos, dur time.Duration) {
	return h.playing, h.playing, h.position, 0
}
func (h *viewHost) OpenFilePreviewFromBlock(_, _, path, _ string) { h.did("open", filepath.Base(path)) }
func (h *viewHost) OpenVideoPreview(req VideoPreviewRequest) {
	h.did("enlarge", req.Title)
	h.enlarged = req.Borrowed
}
func (h *viewHost) OpenImagePreview(images []PreviewImage, index int) {
	names := make([]string, len(images))
	for i, img := range images {
		names[i] = img.Label
	}
	h.did("preview", images[index].Label, "of", strings.Join(names, ","))
}

// page shows src as a chat does.
func page(t *testing.T, ctl *Controller, root string, src func() string) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		kit.InLook(nil, func() {
			opts := &md.Options{OnLink: func(url string) bool {
				ctl.host.(*viewHost).did("link", url)
				return true
			}}
			ctl.ConfigureRichTokens(opts)
			ctl.ConfigureCodeBlock(opts, "b1")
			ctl.ConfigureMediaBlock(opts, MediaBlockArgs{BlockID: "b1", BaseDir: root, RemoteFS: live.Just(true)})
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() { md.View(src, opts) })
		})
	}, 760, 900)
	tt.Frame()
	return tt
}

func press(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	btn, ok := tt.AccessByRole(ui.RoleButton, name)
	if !ok {
		t.Fatalf("no button %q among %+v", name, tt.AccessAll())
	}
	tt.ClickAt(btn.Bounds.Center())
	tt.Frame()
}

func (h *viewHost) wants(t *testing.T, want ...string) {
	t.Helper()
	if strings.Join(h.done, "|") != strings.Join(want, "|") {
		t.Errorf("done %q, want %q", h.done, want)
	}
	h.done = nil
}

func TestMarksCopyAndSayMore(t *testing.T) {
	h := &viewHost{}
	tt := page(t, New(h), "", live.Just("#ff8800\n\n`0 9 * * 1`\n\n[Docs](https://docs.test/a)\n"))
	var links []ui.Point
	for _, el := range tt.AccessAll() {
		if el.Role == ui.RoleLink {
			links = append(links, el.Bounds.Center())
		}
	}
	if len(links) != 3 {
		t.Fatalf("%d links among %+v", len(links), tt.AccessAll())
	}
	color, schedule, docs := links[0], links[1], links[2]

	tt.MoveTo(color)
	tt.Advance(2 * time.Second)
	if !tt.HasExactText("rgb(255, 136, 0)") || !tt.HasText("2.24:1") {
		t.Errorf("the card about a color says %q", tt.Texts())
	}
	tt.ClickAt(color)
	if got := tt.Clipboard(); got != "#ff8800" {
		t.Errorf("a press on a color copied %q", got)
	}
	h.wants(t, "toast "+h.Tx().MdTokenCopied("#ff8800"))

	tt.MoveTo(schedule)
	tt.Advance(2 * time.Second)
	if !tt.HasExactText(h.Tx().MdTokenCronNextRuns()) {
		t.Errorf("the card about a schedule says %q", tt.Texts())
	}
	tt.ClickAt(docs)
	h.wants(t, "link https://docs.test/a")
}

func TestRunWaitsForTheWholeCommand(t *testing.T) {
	h := &viewHost{}
	src := ui.NewSignal("```bash\n$ echo hi\n")
	tt := page(t, New(h), "", src.Get)
	run := h.Tx().CodeBlockRunInTerminal()
	press(t, tt, run)
	h.wants(t)
	src.Set("```bash\n$ echo hi\n```\n")
	tt.Frame()
	press(t, tt, run)
	h.wants(t, "run echo hi")

	src.Set("```bash\n# only a comment\n```\n\n```go\nfunc main() {}\n```\n")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, run); ok {
		t.Error("code that is no command can be run")
	}
}

func TestPicturesOpenAndLoadAgain(t *testing.T) {
	src := ui.ImageSource(ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 900, 600))))
	h := &viewHost{pictures: map[string]ImageThumb{
		"a.png": {Loading: true}, "b.png": {OK: true, Src: src}, "gone.png": {Failure: kit.ImageFailureMissing},
	}}
	tt := page(t, New(h), "", live.Just("![A](a.png)\n\n![B](b.png)\n\n![Gone](gone.png)\n"))

	if a, _ := tt.AccessByRole(ui.RoleImage, "A"); a.Bounds.W > 100 {
		t.Errorf("a picture still loading is %v", a.Bounds)
	}
	h.pictures["a.png"] = ImageThumb{OK: true, Src: src}
	live.Changed()
	tt.Frame()
	a, _ := tt.AccessByRole(ui.RoleImage, "A")
	if a.Bounds.W != 480 || a.Bounds.H != 320 {
		t.Errorf("the picture shows at %v, want 480 by 320", a.Bounds)
	}
	tt.Resize(300, 900)
	tt.Frame()
	if a, _ = tt.AccessByRole(ui.RoleImage, "A"); a.Bounds.W != 252 || a.Bounds.H != 168 {
		t.Errorf("in a narrow chat the picture shows at %v, want 252 by 168", a.Bounds)
	}
	tt.ClickAt(a.Bounds.Center())
	h.wants(t, "preview A of A,B,Gone")
	press(t, tt, h.Tx().AgentRetryAction()+": Gone. "+kit.ImageFailureMissing.Text(h.Tx()))
	h.wants(t, "retry gone.png")
}

// stillFilm is a video of one picture that lasts a minute.
type stillFilm struct{ sent bool }

func (f *stillFilm) Next() (ui.VideoFrame, error) {
	if f.sent {
		return ui.VideoFrame{}, os.ErrClosed
	}
	f.sent = true
	return ui.VideoFrame{Image: image.NewRGBA(image.Rect(0, 0, 640, 360)), Duration: time.Minute}, nil
}
func (f *stillFilm) Rewind() error           { f.sent = false; return nil }
func (f *stillFilm) Duration() time.Duration { return time.Minute }

func TestVideoPlaysInItsCard(t *testing.T) {
	root := t.TempDir()
	clip := filepath.Join(root, "clip.mp4")
	if err := os.WriteFile(clip, make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &viewHost{}
	ctl, tx := New(h), locales.In("en")
	tt := page(t, ctl, root, live.Just("![The bake sale](clip.mp4)\n\n![](nope.mp4)\n"))
	if !tt.HasText("clip.mp4 · 2.0 KB") || !tt.HasText(tx.FilePreviewNotFoundTitle()+" · nope.mp4") {
		t.Fatalf("the cards say %q", tt.Texts())
	}
	press(t, tt, tx.MdVideoPreviewOpen())
	press(t, tt, tx.FilePreviewOpenSplit())
	h.wants(t, "enlarge The bake sale", "open clip.mp4")

	player, err := ui.NewVideoPlayer(&stillFilm{})
	if err != nil {
		t.Fatal(err)
	}
	at, _ := os.Stat(clip)
	ctl.InlineVideo = InlineVideoState{Key: "b1|1|0|" + clip, Path: clip, ModTime: at.ModTime(), Player: player}
	live.Changed()
	tt.Frame()
	press(t, tt, tx.FilePreviewVideoPause())
	if player.Playing() {
		t.Error("the button did not pause the video")
	}
	press(t, tt, tx.FilePreviewVideoPlay())
	if !player.Playing() {
		t.Error("the button did not play the video")
	}
	press(t, tt, tx.FilePreviewVideoMute())
	press(t, tt, tx.FilePreviewVideoUnmute())
	press(t, tt, tx.FilePreviewVideoLoop())
	if player.Muted() || !player.Loop() || !ctl.InlineVideo.Loop {
		t.Errorf("muted %v, loops %v", player.Muted(), player.Loop())
	}
	bar, _ := tt.AccessByRole(ui.RoleButton, tx.FilePreviewVideoSeek())
	tt.ClickAt(bar.Bounds.Center())
	if at := player.Position(); at < 29*time.Second || at > 31*time.Second {
		t.Errorf("the middle of the bar is at %v", at)
	}

	stage, _ := tt.AccessByRole(ui.RoleButton, "The bake sale")
	tt.ClickAt(stage.Bounds.Center())
	if player.Playing() {
		t.Error("a click on the picture did not pause the video")
	}
	tt.ClickCount(stage.Bounds.Center(), 2)
	tt.Frame()
	h.wants(t, "enlarge The bake sale")
	if h.enlarged != player || !tt.HasText(tx.MdVideoPreviewTitle()) {
		t.Errorf("the card does not say that its video is in the preview: %q", tt.Texts())
	}

	// A file written anew is another video.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(clip, later, later); err != nil {
		t.Fatal(err)
	}
	clear(ctl.inlineStats)
	live.Changed()
	tt.Frame()
	if ctl.InlineVideo.Player != nil {
		t.Error("the player of the old file is still there")
	}
}

func TestSoundCard(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "memo.wav"), []byte("sound"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &viewHost{}
	tx := h.Tx()
	tt := page(t, New(h), root, live.Just("![Memo](memo.wav)\n"))
	if !tt.HasExactText("00:42") {
		t.Fatalf("the card says %q", tt.Texts())
	}
	press(t, tt, tx.AgentAudioPlay())
	h.position = 21 * time.Second
	tt.Advance(time.Second)
	if !tt.HasExactText("00:21 / 00:42") {
		t.Errorf("while it plays the card says %q", tt.Texts())
	}
	bar, _ := tt.AccessByRole(ui.RoleButton, tx.FilePreviewVideoSeek())
	tt.ClickAt(ui.Point{X: bar.Bounds.X + bar.Bounds.W/4, Y: bar.Bounds.Y + 5})
	if h.position < 10*time.Second || h.position > 11*time.Second {
		t.Errorf("a quarter of the bar is at %v", h.position)
	}
	press(t, tt, tx.AgentAudioStop())
	tt.Advance(time.Second)
	if tt.FrameRequested() {
		t.Error("a card at rest still asks for frames")
	}
}
