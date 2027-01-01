package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/live"
)

// What is said about content that is on screen, as a video, a page or a list,
// lies over it: laid out beside it, a notice would shrink or push it aside,
// and a page would lay itself out again. Both notices below keep one dark
// backing in light and dark, so that they read on whatever they cover. Call
// them after the content, in the same parent.
var (
	overContentBacking = s.RGBA(12, 14, 20, 0.8)
	overContentEdge    = s.RGBA(255, 255, 255, 0.24)
	overContentText    = s.RGBA(255, 255, 255, 0.92)
)

// RenderWaitingOver says over the middle of its parent why the content there
// stands still for the moment.
func RenderWaitingOver(key string, label func() string) {
	over := ui.Column().Key(key).Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 12), s.Align(s.Center), s.Justify(s.Center)).IgnoreInput(true)
	ShowLoadingLate(over).Children(func() {
		ui.Row().Style(s.Height(32), s.MaxWidth(s.Percent(100)), s.Padding(0, 13, 0, 10), s.Radius(16), s.Gap(7), s.Align(s.Center), s.Background(overContentBacking), s.BorderWidth(1), s.BorderColor(overContentEdge)).Children(func() {
			RenderPixelOrbitSpinner(16, true, Colors(true), MotionContextDisabled())
			ui.Text(label).Style(s.FontSize(FontLabel), s.TextColor(overContentText), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
		})
	})
}

// ProblemOver says at the bottom of its parent what went wrong with content
// that still shows. It stays until it is dismissed or the caller drops it.
type ProblemOver struct {
	Key     string
	Message string
	// Detail is the technical cause, in the tooltip.
	Detail string
	// Action is what to do about it, "" for nothing.
	Action   string
	OnAction func()
	// Dismiss names the button that takes the notice away.
	Dismiss   string
	OnDismiss func()
	// Inset lifts the notice further off the bottom.
	Inset float32
}

// Render draws the notice.
func (o ProblemOver) Render() {
	p := Colors(true)
	tip := o.Message
	if o.Detail != "" {
		tip += "\n" + o.Detail
	}
	ui.Row().Key(o.Key).Style(s.Position(s.Absolute), s.Left(12), s.Right(12), s.Bottom(12+o.Inset), s.Justify(s.Center)).PassThrough(true).Children(func() {
		ui.Row().Key("problem").Style(s.MinWidth(0), s.MaxWidth(560), s.MinHeight(36), s.Padding(6, 7, 6, 12), s.Radius(18), s.Gap(8), s.Align(s.Center), s.Background(overContentBacking), s.BorderWidth(1), s.BorderColor(overContentEdge), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 8, Spread: 0, Color: s.RGBA(0, 0, 0, 0.3)})).Children(func() {
			StatusErrorIcon.StandardView(p.Danger).Style(s.NoShrink(true))
			ui.Text(o.Message).Style(s.FontSize(FontLabel), s.TextColor(overContentText), s.MaxLines(3), s.MinWidth(0), s.Shrink(1)).
				Selectable().Tooltip(tip)
			if o.Action != "" {
				NoticeActionButton(NoticeActionButtonOpts{
					Palette: p, CardBorder: overContentEdge, Key: "problem-action", Label: o.Action,
					OnClick: o.OnAction,
				})
			}
			NoticeCloseButton(p, o.Dismiss, overContentText, o.OnDismiss)
		})
	})
}

// UndoOver says at the bottom of its parent what was just done, with one step
// back.
type UndoOver struct {
	Key      string
	Message  string
	Action   string
	OnAction func()
	// Inset lifts the notice further off the bottom.
	Inset float32
}

// Render draws the notice.
func (o UndoOver) Render() {
	ui.Row().Key(o.Key).Style(s.Position(s.Absolute), s.Left(12), s.Right(12), s.Bottom(12+o.Inset), s.Justify(s.Center)).PassThrough(true).Children(func() {
		ui.Row().Key("undo").Style(s.MinWidth(0), s.MaxWidth(560), s.MinHeight(36), s.Padding(6, 7, 6, 14), s.Radius(18), s.Gap(10), s.Align(s.Center), s.Background(overContentBacking), s.BorderWidth(1), s.BorderColor(overContentEdge), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 8, Spread: 0, Color: s.RGBA(0, 0, 0, 0.3)})).Children(func() {
			ui.Text(o.Message).Style(s.FontSize(FontLabel), s.TextColor(overContentText), s.MaxLines(3), s.MinWidth(0), s.Shrink(1))
			NoticeActionButton(NoticeActionButtonOpts{
				Palette: Colors(true), CardBorder: overContentEdge, Key: "undo-action", Label: o.Action,
				OnClick: o.OnAction,
			})
		})
	})
}

// SpinnerOverLabel shows while busy that a button works, without making it wider:
// the spinner turns where label, the button's text, stands.
func SpinnerOverLabel(label ui.Element, size float32, p Palette, busy func() bool) {
	busy = live.Of(busy)
	label.Style(s.When(busy, s.Opacity(0)))
	ui.Show(busy, func() {
		ui.Box().Key("busy").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).IgnoreInput(true).Children(func() {
			RenderPixelOrbitSpinner(size, IsDark(), p, MotionContextDisabled())
		})
	})
}
