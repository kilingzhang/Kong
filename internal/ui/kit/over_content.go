package kit

import (
	"github.com/egoist/mygo/ui"
)

// What is said about content that is on screen, as a video, a page or a list,
// lies over it: laid out beside it, a notice would shrink or push it aside,
// and a page would lay itself out again. Both notices below keep one dark
// backing in light and dark, so that they read on whatever they cover. Call
// them after the content, in the same parent.
var (
	overContentBacking = ui.RGBA(12, 14, 20, 0.8)
	overContentEdge    = ui.RGBA(255, 255, 255, 0.24)
	overContentText    = ui.RGBA(255, 255, 255, 0.92)
)

// RenderWaitingOver says over the middle of its parent why the content there
// stands still for the moment.
func RenderWaitingOver(c *ui.Context, key, label string) {
	over := ui.Column(c.Key(key)).Absolute().Fill().Padding(0, 12).Center().IgnoreInput(true)
	ShowLoadingLate(c, over).Children(func() {
		ui.Row(c).Height(32).MaxWidthPercent(100).Padding(0, 13, 0, 10).Radius(16).Gap(7).AlignItems(ui.Center).
			Background(overContentBacking).Border(1, overContentEdge).Children(func() {
			RenderPixelOrbitSpinner(c, 16, true, Colors(true), MotionContextDisabled(c))
			ui.Text(c, label).FontSize(FontLabel).TextColor(overContentText).SingleLine().Ellipsis("…").MinWidth(0)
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
func (o ProblemOver) Render(c *ui.Context) {
	p := Colors(true)
	tip := o.Message
	if o.Detail != "" {
		tip += "\n" + o.Detail
	}
	ui.Row(c.Key(o.Key)).Absolute().Left(12).Right(12).Bottom(12 + o.Inset).Justify(ui.Center).PassThrough().Children(func() {
		ui.Row(c.Key("problem")).MinWidth(0).MaxWidth(560).MinHeight(36).Padding(6, 7, 6, 12).Radius(18).Gap(8).
			AlignItems(ui.Center).Background(overContentBacking).Border(1, overContentEdge).
			Shadow(0, 1, 8, 0, ui.RGBA(0, 0, 0, 0.3)).Children(func() {
			StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, o.Message).FontSize(FontLabel).TextColor(overContentText).MaxLines(3).MinWidth(0).Shrink(1).
				Selectable().Tooltip(tip)
			if o.Action != "" {
				NoticeActionButton(c, NoticeActionButtonOpts{
					Palette: p, CardBorder: overContentEdge, Key: "problem-action", Label: o.Action,
					DisableMotion: MotionContextDisabled(c), OnClick: o.OnAction,
				})
			}
			NoticeCloseButton(c, p, o.Dismiss, overContentText, o.OnDismiss)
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
func (o UndoOver) Render(c *ui.Context) {
	ui.Row(c.Key(o.Key)).Absolute().Left(12).Right(12).Bottom(12 + o.Inset).Justify(ui.Center).PassThrough().Children(func() {
		ui.Row(c.Key("undo")).MinWidth(0).MaxWidth(560).MinHeight(36).Padding(6, 7, 6, 14).Radius(18).Gap(10).
			AlignItems(ui.Center).Background(overContentBacking).Border(1, overContentEdge).
			Shadow(0, 1, 8, 0, ui.RGBA(0, 0, 0, 0.3)).Children(func() {
			ui.Text(c, o.Message).FontSize(FontLabel).TextColor(overContentText).MaxLines(3).MinWidth(0).Shrink(1)
			NoticeActionButton(c, NoticeActionButtonOpts{
				Palette: Colors(true), CardBorder: overContentEdge, Key: "undo-action", Label: o.Action,
				DisableMotion: MotionContextDisabled(c), OnClick: o.OnAction,
			})
		})
	})
}

// SpinnerOverLabel shows that a button is busy without making it wider: the
// spinner turns where label, the button's text, stands.
func SpinnerOverLabel(c *ui.Context, label ui.Element, size float32, p Palette, disableMotion bool) {
	label.Opacity(0)
	ui.Box(c.Key("busy")).Absolute().Fill().Center().IgnoreInput(true).Children(func() {
		RenderPixelOrbitSpinner(c, size, c.Theme().Dark, p, disableMotion)
	})
}
