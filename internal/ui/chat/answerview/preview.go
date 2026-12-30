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

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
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
	sess := answerui.NewSession(previewHost{}, answerui.DefaultBudgets)
	defer sess.Close()
	sess.Update(norm.Source, false)

	state := &State{}
	var cut []string
	var height float32
	pictures := map[string]error{}
	view := func(c *ui.Context) {
		clear(pictures)
		// The app's theme takes Kong's palette, as main.go sets it.
		th := *c.Theme()
		p := kit.Colors(th.Dark)
		th.Accent, th.AccentHover, th.AccentPressed, th.AccentText, th.Focus = p.Accent, p.Accent, p.Accent, p.AccentOnSolid, p.Accent
		th.Text, th.Surface, th.Background = p.Text, p.Pane, p.Canvas
		c.SetTheme(&th)
		tones := kit.AgentChatTones(1, &th, p)
		snap := sess.Snapshot()
		ui.Column(c.Key("page")).FillWidth().Background(p.Pane).Padding(previewPad).Children(func() {
			col := ui.Column(c.Key("answer")).FillWidth().MinWidth(0).Gap(14)
			if b := col.Bounds(); b.H > 0 {
				height = b.H
			}
			col.Children(func() {
				if snap.Render == nil {
					return
				}
				Draw(c, View{
					Host: previewHost{}, State: state, T: &th, P: p, Tones: tones, Tx: locales.In("en"),
					MdOpts: &markdown.Options{Theme: markdown.DefaultTheme(&th)}, Width: float32(norm.Width),
					Surface: p.Pane, Scale: 1, KeyPfx: "pv",
					OnFullscreen: func(string) {},
					Dispatch:     func(id int, arg any) { sess.Dispatch(id, arg) },
					Warn: func(w string) {
						if !slices.Contains(cut, w) {
							cut = append(cut, w)
						}
					},
					Pictures: func(src string, came bool, err error) {
						switch {
						case came || !kit.IsWebAddress(src): // answerui.Check warns of the others
						case err != nil:
							pictures[src] = err
						default:
							pictures[src] = errPictureComing
						}
					},
				}, snap.Render.Nodes)
			})
		})
	}
	tt := ui.NewTesterWith(view, norm.Width+2*previewPad, previewMaxHeight, ui.TesterOptions{Dark: norm.Dark})
	// Layout settles over a few frames (sizes measured in one are used in
	// the next), and animations end once the clock moves on.
	for range 4 {
		tt.Frame()
	}
	for start := time.Now(); picturesComing(pictures) && time.Since(start) < previewPictureWait; {
		time.Sleep(20 * time.Millisecond)
		tt.Frame()
	}
	tt.Advance(time.Second)
	cut = nil
	tt.Frame()
	tt.Frame()

	slices.Sort(cut)
	warnings = append(warnings, cut...)
	for _, src := range slices.Sorted(maps.Keys(pictures)) {
		why := strings.ReplaceAll(strings.TrimPrefix(pictures[src].Error(), "netimage: "), src+": ", "")
		warnings = append(warnings, fmt.Sprintf("The picture %s did not load: %s.", src, why))
	}
	if warnings == nil {
		warnings = []string{}
	}
	res := answerui.PreviewResult{
		Available: true, Width: norm.Width, ContentHeight: int(height + 0.5),
		Warnings: warnings, Console: console,
	}
	if int(height) > previewMaxHeight-2*previewPad {
		res.Note = fmt.Sprintf("The block is %d tall; the screenshot shows its first %d.", int(height), previewMaxHeight-2*previewPad)
	}
	shot, err := screenshot(tt.Image(), int(height)+2*previewPad)
	if err != nil {
		return answerui.PreviewResult{}, err
	}
	res.ScreenshotB64 = base64.StdEncoding.EncodeToString(shot)
	return res, nil
}

// errPictureComing is how a picture still on its way went, once the preview
// stops waiting for it.
var errPictureComing = fmt.Errorf("it took longer than %v", previewPictureWait)

func picturesComing(pictures map[string]error) bool {
	for _, err := range pictures {
		if errors.Is(err, errPictureComing) {
			return true
		}
	}
	return false
}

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

func (previewHost) Invalidate()                                  {}
func (previewHost) HapticSelection(*ui.Context)                  {}
func (previewHost) HapticSuccess(*ui.Context)                    {}
func (previewHost) ControlSize(_ *ui.Context, b float32) float32 { return b }
func (previewHost) GlideAnim() ui.Animation                      { return ui.Animation{} }
func (previewHost) MotionDisabled(*ui.Context) bool              { return true }
func (previewHost) FollowUp(string)                              {}
func (previewHost) CardHeader(c *ui.Context, key, title, subtitle string, onFullscreen func()) {
	p := kit.Colors(c.Theme().Dark)
	DrawCardHeader(c, CardHeader{
		P: p, Tones: kit.AgentChatTones(1, c.Theme(), p), Tx: locales.In("en"),
		Key: key, Title: title, Subtitle: subtitle, OnFullscreen: onFullscreen,
	})
}

// The session's host: a preview's timers never fire and its kong calls do
// nothing.
func (previewHost) Act(answerui.Action)               {}
func (previewHost) Schedule(int, time.Duration, bool) {}
func (previewHost) Cancel(int)                        {}
func (previewHost) Log(string, string)                {}
