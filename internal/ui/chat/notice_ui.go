package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// notice is a line of news in a chat, with what can be done about it.
type notice struct {
	// Key tells the notices of a list apart.
	Key string
	// Status is what kind of news it is, as kit.ResolvePillTone knows it.
	Status string
	Text   string
	// About is what it tells of, its text if empty. Closed, a notice stays away
	// until it is about something else.
	About string
	// Hint is what the pointer learns from it.
	Hint string
	// Sign stands before the words instead of the one of its status.
	Sign    noticeSign
	Icon    *kit.IconRef
	Actions []noticeAction
	// Stacked has the actions under the words.
	Stacked bool
	// Inside is for one that stands in the message box and not over it.
	Inside bool
	// OneLine cuts the words short rather than take a second line.
	OneLine bool
	// Lasts is for what goes only when it is over.
	Lasts bool
	// Forget is what closing does, instead of hiding it.
	Forget func()
	// Jump goes to what the words tell of.
	Jump     func()
	JumpHint string
}

type noticeSign uint8

const (
	signStatus noticeSign = iota
	signDot               // a small light, for what needs a look
	signBusy              // something turns, as work does
	signIcon
)

// noticeAction is a button of a notice.
type noticeAction struct {
	Label   string
	Variant kit.NoticeActionVariant
	// Out shows that the button leads out of Kong.
	Out bool
	Off bool
	Run func()
	// More is a menu behind an arrow at the button's end.
	More     func(anchor ui.Element, open *ui.Signal[bool])
	MoreHint string
}

func (n notice) about() string { return kit.FirstNonEmptyString(n.About, n.Text) }

// noticesStack reports whether the actions of a notice go under its words,
// where there is little room or a finger.
func (l look) noticesStack() bool {
	return l.Host.Viewport().IsCompactOrShort() || kit.UsesTouchControls()
}

// notice shows what of tells as long as it tells something. name tells it from
// the other notices of the window.
func (l look) notice(name string, of func() notice) {
	now := live.Memo(of)
	closed := live.Keep[string]("notice-closed-" + name)
	live.Sync(func() {
		if now().about() != *closed {
			*closed = ""
		}
	})
	words := func(n notice) string { return pathfmt.ShortenHomeInText(n.Text) }
	// The words may count minutes, which must not close a menu that is open.
	live.From(func() notice {
		n := now()
		if n.Text == "" || n.about() == *closed {
			return notice{}
		}
		n.Key, n.Text = name, " "
		return n
	}, func(n notice) {
		if n.Text == "" {
			return
		}
		shut := n.Forget
		if shut == nil {
			shut = func() { *closed = now().about() }
		}
		l.drawNotice(n, func() string { return words(now()) }, shut)
	})
}

// notices shows the ones that of tells, one below the other.
func (l look) notices(name string, of func() []notice) {
	live.Each(of, func(n notice) string { return n.Key }, func(key string, n func() notice) { l.notice(name+"-"+key, n) })
}

// noticeBox is the surface a notice lies on.
func (l look) noticeBox(tone kit.NoticeTone, stacked bool) (ui.Element, kit.NoticeSurfaceStyle) {
	var box ui.Element
	round := float32(16)
	if stacked {
		box = ui.Column().Style(s.Width(s.Fill), s.Padding(5, 6, 6, 12), s.Gap(5), s.MinWidth(0))
	} else {
		high := kit.NoticeRowHeight()
		box, round = ui.Row().Style(s.Width(s.Fill), s.MinHeight(high), s.Padding(4, 5, 4, 12), s.Gap(7), s.MinWidth(0)), high/2
		if kit.UsesTouchControls() {
			box.Style(s.PaddingRight(4))
		}
	}
	return box, kit.ApplyNoticeSurface(box, kit.NoticeSurfaceOpts{Palette: l.P, CardBorder: l.Tones.CardBorder, BaseBg: l.surf().PopoverBg, Tone: tone, Radius: round})
}

// noticeActs is the row of actions under the words of a notice.
func (l look) noticeActs(acts func()) {
	ui.Row().Style(s.MinWidth(0), s.Gap(6), s.Justify(s.End), s.Wrap(true)).Children(acts)
}

func (l look) drawNotice(n notice, text func() string, shut func()) {
	tone := agentNoticeToneForStatus(n.Status)
	box, colors := l.noticeBox(tone, n.Stacked)
	if n.Inside {
		colors = kit.ApplyNoticeSurface(box, kit.NoticeSurfaceOpts{Palette: l.P, CardBorder: l.Tones.CardBorder, BaseBg: l.surf().PopoverBg, Tone: tone, Radius: 12, Flat: true})
	}
	if n.Lasts && !n.Stacked {
		box.Style(s.PaddingRight(kit.MapBoolFloat(len(n.Actions) > 0, 6, 12)))
	}
	if n.Hint != "" {
		box.Tooltip(pathfmt.ShortenHomeInText(n.Hint))
	}
	says := func() {
		l.noticeSign(n)
		l.noticeWords(n, text, colors.Text)
	}
	shutter := func() {
		if !n.Lasts {
			kit.NoticeCloseButton(l.P, l.Tx.AgentDismissNotice(), l.Tones.Secondary, shut)
		}
	}
	acts := func() {
		for _, act := range n.Actions {
			l.noticeButton(n.Key, act)
		}
	}
	box.Children(func() {
		if !n.Stacked {
			says()
			acts()
			shutter()
			return
		}
		ui.Row().Style(s.MinWidth(0), s.Gap(7)).Children(func() {
			says()
			shutter()
		})
		l.noticeActs(acts)
	})
}

func (l look) noticeSign(n notice) {
	still := kit.MotionContextDisabled()
	switch n.Sign {
	case signDot:
		kit.RenderPixelStateDot(6, l.P.Warning, l.P.Warning.Mix(s.Hex("#ffffff"), 0.30), false, still)
	case signBusy:
		kit.RenderPixelOrbitSpinner(11, l.T.Dark, l.P, still)
	case signIcon:
		color := l.Tones.Secondary
		if agentNoticeToneForStatus(n.Status) == kit.NoticeToneWarning {
			color = l.P.WarningOnContainer
		}
		n.Icon.StandardView(color).Style(s.NoShrink(true))
	default:
		kit.RenderPillStatusGlyph(live.Just(kit.ResolvePillTone(n.Status, l.P)), l.P)
	}
}

// noticeWords are the words of a notice. Those that jump somewhere are a button
// over the whole line, whose light and arrow keep to the words.
func (l look) noticeWords(n notice, text func() string, color s.Color) {
	size := kit.FontLabel
	if n.Lasts && len(n.Actions) == 0 {
		size = kit.FontBody
	}
	words := func() ui.Element {
		el := ui.Text(live.Of(text)).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"), s.TextColor(color), s.MinWidth(0))
		if n.OneLine {
			el.Style(s.SingleLine(true))
			if n.Hint == "" && n.Jump == nil {
				el.Tooltip(live.Of(text))
			}
		}
		return el
	}
	if n.Jump == nil {
		words().Style(s.Grow(1)).Selectable()
		return
	}
	high := kit.NoticeRowHeight() - 8
	if n.Stacked {
		high = kit.MapBoolFloat(kit.UsesTouchControls(), 28, 22)
	}
	btn := ui.ButtonBase().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(high), s.Justify(s.Start)).KeepFocus().Label(live.Of(text)).Tooltip(n.JumpHint)
	btn.Children(func() {
		lit := ui.Row().Style(s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.MinHeight(high), s.PaddingX(6), s.MarginLeft(-6), s.Radius(7), s.Gap(4),
			s.GroupHover(s.Background(l.P.Hover)), s.GroupPressed(s.Background(l.P.Pressed)))
		kit.ApplyTouchPressScaleTarget(btn, lit, 0.97, kit.MotionContextDisabled())
		lit.Children(func() {
			words().Style(s.Shrink(1))
			kit.RenderAgentTraceChevron(live.Just(false), l.Tones.Secondary)
		})
	}).OnClick(n.Jump)
}

func (l look) noticeButton(name string, act noticeAction) {
	o := kit.NoticeActionButtonOpts{
		Palette: l.P, CardBorder: l.Tones.CardBorder, Key: name + "-" + act.Label, Label: act.Label, Variant: act.Variant, Disabled: act.Off, OnClick: act.Run,
	}
	if act.Out {
		o.TrailingIcon = &kit.ExternalOpenIcon
	}
	if act.More == nil {
		kit.NoticeActionButton(o)
		return
	}
	shown := live.Keep[bool](name + "-more")
	open := live.Field(func() *bool { return shown })
	act.More(kit.NoticeSplitButton(o, act.MoreHint, open), open)
}

func agentNoticeToneForStatus(status string) kit.NoticeTone {
	switch status {
	case "warning", "blocked":
		return kit.NoticeToneWarning
	case "error", "danger":
		return kit.NoticeToneDanger
	case "success", "done":
		return kit.NoticeToneSuccess
	case "accent":
		return kit.NoticeToneAccent
	default:
		return kit.NoticeToneNeutral
	}
}

// RenderNotice shows text in the look of the notices above the message box.
func (a *Controller) RenderNotice(name, status, text string) {
	a.lookHere().notice(name, live.Just(notice{Status: status, Text: text}))
}
