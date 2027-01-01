package answerview

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/netimage"

	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const (
	// previewPad is the room around the block in a preview's screenshot.
	previewPad = 16
	// previewMaxHeight bounds a preview's screenshot, as preview_html's.
	previewMaxHeight = 2400
	// previewPictureWait is how long a preview waits for the block's
	// pictures: within the time the server gives the whole preview.
	previewPictureWait = 10 * time.Second
)

// RunPreviewCommand is Kong's app started with answerui.PreviewArg: it
// reads a request on in, draws the block headless and writes the result to
// out. It opens no window.
func RunPreviewCommand(in io.Reader, out io.Writer) int {
	raw, err := io.ReadAll(io.LimitReader(in, answerui.MaxSourceBytes+64<<10))
	if err != nil {
		fmt.Fprintf(os.Stderr, "preview-ui: read stdin: %v\n", err)
		return 1
	}
	var req answerui.PreviewRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fmt.Fprintf(os.Stderr, "preview-ui: invalid request: %v\n", err)
		return 1
	}
	res, err := Preview(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "preview-ui: %v\n", err)
		return 1
	}
	if err := json.NewEncoder(out).Encode(res); err != nil {
		fmt.Fprintf(os.Stderr, "preview-ui: encode response: %v\n", err)
		return 1
	}
	return 0
}

// Preview draws a block as an answer of req.Width shows it, in req's
// appearance, and returns a screenshot with what to fix: the warnings of
// answerui.Check, the pictures that do not load and the text the block cuts
// short at that width.
func Preview(req answerui.PreviewRequest) (answerui.PreviewResult, error) {
	norm, err := answerui.NormalizePreviewRequest(req)
	if err != nil {
		return answerui.PreviewResult{}, err
	}
	warnings, console := answerui.Check(norm.Source)
	pg := newPreviewPage(norm)
	defer pg.close()
	pg.settle()

	warnings = append(warnings, slices.Sorted(maps.Keys(pg.cut))...)
	for _, src := range slices.Sorted(maps.Keys(pg.pictures)) {
		why := strings.ReplaceAll(strings.TrimPrefix(pg.pictures[src].Error(), "netimage: "), src+": ", "")
		warnings = append(warnings, fmt.Sprintf("The picture %s did not load: %s.", src, why))
	}
	if warnings == nil {
		warnings = []string{}
	}
	height := pg.answer.LayoutBounds().H
	res := answerui.PreviewResult{
		Available: true, Width: norm.Width, ContentHeight: int(height + 0.5),
		Warnings: warnings, Console: console,
	}
	if room := previewMaxHeight - 2*previewPad; int(height) > room {
		res.Note = fmt.Sprintf("The block is %d tall; the screenshot shows its first %d.", int(height), room)
	}
	shot, err := screenshot(pg.window.Image(), int(height)+2*previewPad)
	if err != nil {
		return answerui.PreviewResult{}, err
	}
	res.ScreenshotB64 = base64.StdEncoding.EncodeToString(shot)
	return res, nil
}

// previewPage is a window nobody sees, showing a block.
type previewPage struct {
	req    answerui.PreviewRequest
	sess   *answerui.Session
	window *ui.Tester
	answer ui.Element
	// cut are what the block says of its text cut short.
	cut map[string]bool
	// pictures are those from the web that did not come.
	pictures map[string]error
}

func newPreviewPage(req answerui.PreviewRequest) *previewPage {
	pg := &previewPage{req: req, cut: map[string]bool{}, pictures: map[string]error{}}
	pg.sess = answerui.NewSession(previewHost{}, answerui.DefaultBudgets)
	pg.sess.Update(req.Source, false)
	pg.window = ui.NewTesterWith(func() {
		kit.InLook(func() { kit.SetMotionContext(kit.MotionOff) }, pg.draw)
	}, float32(req.Width+2*previewPad), previewMaxHeight, ui.TesterOptions{Dark: req.Dark})
	return pg
}

func (pg *previewPage) close() {
	pg.window.Close()
	pg.sess.Close()
}

// settle waits for the block's pictures, and for its look to come to rest.
func (pg *previewPage) settle() {
	pg.window.Frame()
	for start := time.Now(); pg.coming() && time.Since(start) < previewPictureWait; {
		time.Sleep(20 * time.Millisecond)
		pg.window.Frame()
	}
	pg.window.Advance(time.Second)
}

func (pg *previewPage) coming() bool {
	for _, err := range pg.pictures {
		if errors.Is(err, errPictureComing) {
			return true
		}
	}
	return false
}

func (pg *previewPage) draw() {
	th, p := appTheme()
	ui.Themed(th).Style(s.Width(s.Fill), s.Background(p.Pane), s.Padding(previewPad)).Children(func() {
		pg.answer = ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(14)).Children(func() {
			Draw(View{
				Host: previewHost{}, T: th, P: p, Tones: kit.AgentChatTones(1, th, p), Tx: locales.In("en"),
				MdOpts: &markdown.Options{Theme: markdown.DefaultTheme(th)}, Width: live.Just(float32(pg.req.Width)),
				Surface: p.Pane, Scale: 1, KeyPfx: "pv",
				OnFullscreen: func(string) {},
				Dispatch:     func(id int, arg any) { pg.sess.Dispatch(id, arg) },
				Warn:         pg.warn,
				Pictures:     pg.picture,
			}, func() []answerui.Node {
				if r := pg.sess.Snapshot().Render; r != nil {
					return r.Nodes
				}
				return nil
			})
		})
	})
}

// appTheme is the app's theme, which takes Kong's palette, as main.go sets it.
func appTheme() (*ui.Theme, kit.Palette) {
	th := *kit.Theme()
	p := kit.Colors(th.Dark)
	th.Accent, th.AccentHover, th.AccentPressed, th.AccentText, th.Focus = p.Accent, p.Accent, p.Accent, p.AccentOnSolid, p.Accent
	th.Text, th.Surface, th.Background = p.Text, p.Pane, p.Canvas
	return &th, p
}

func (pg *previewPage) warn(what string, on bool) {
	if on {
		pg.cut[what] = true
	} else {
		delete(pg.cut, what)
	}
}

func (pg *previewPage) picture(src string, now *netimage.Picture) {
	switch {
	case now == nil || now.Source != nil || !kit.IsWebAddress(src): // answerui.Check warns of the others
		delete(pg.pictures, src)
	case now.Err != nil:
		pg.pictures[src] = now.Err
	default:
		pg.pictures[src] = errPictureComing
	}
}

// errPictureComing is how a picture still on its way went, once the preview
// stops waiting for it.
var errPictureComing = fmt.Errorf("it took longer than %v", previewPictureWait)

// screenshot is the PNG of img's first h rows, the block and its margin.
func screenshot(img *image.RGBA, h int) ([]byte, error) {
	b := img.Bounds()
	h = max(1, min(h, b.Dy()))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+h))); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// previewHost draws as the chat does, with nothing to send a follow-up to:
// a preview is not in a conversation.
type previewHost struct{}

func (previewHost) Invalidate()     {}
func (previewHost) FollowUp(string) {}
func (previewHost) CardHeader(key, title, subtitle string, onFullscreen func()) {
	th := kit.Theme()
	p := kit.Colors(th.Dark)
	DrawCardHeader(CardHeader{
		P: p, Tones: kit.AgentChatTones(1, th, p), Tx: locales.In("en"),
		Key: key, Title: title, Subtitle: subtitle, OnFullscreen: onFullscreen,
	})
}

// The session's host: a preview's timers never fire and its kong calls do
// nothing.
func (previewHost) Act(answerui.Action)               {}
func (previewHost) Schedule(int, time.Duration, bool) {}
func (previewHost) Cancel(int)                        {}
func (previewHost) Log(string, string)                {}
