package kit

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// Kong says which agent does something the same way everywhere: a picture, a
// name, and one quiet line of what it runs on. A press opens the card about it,
// where the user changes the rest (DESIGN.md 5.1).
const (
	// WhoSide is the picture in a line, WhoCardSide the one at the top of a
	// card, and WhoCardWidth how wide that card is.
	WhoSide      = float32(28)
	WhoCardSide  = float32(40)
	WhoCardWidth = float32(318)
	// whoAddWidth is the card that has who can come in.
	whoAddWidth = float32(264)
	// whoPad is the room between the edge of a line and what is in it.
	whoPad = float32(8)
)

// WhoLook is the picture of an agent: its character where it has a name of its
// own or is one of several, and the mark of its maker where it works alone.
type WhoLook struct {
	Face *BotFace
	// Agent is the engine, empty while it is not known.
	Agent string
}

// JoinWords puts the words about an agent into one line, those there are.
func JoinWords(words ...string) string {
	var said []string
	for _, w := range words {
		if w != "" {
			said = append(said, w)
		}
	}
	return strings.Join(said, " · ")
}

// RenderWhoPicture draws look on a tile of its color.
func RenderWhoPicture(look WhoLook, side float32) ui.Element {
	if look.Face != nil {
		return RenderHiveFace(*look.Face, side)
	}
	dark := IsDark()
	p := Colors(dark)
	tile := ui.Box().Style(s.Width(side), s.Height(side), s.Radius(BotPictureRadius(side)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	if look.Agent == "" {
		tile.Style(s.Background(p.Text.Alpha(.055))).Children(func() { MobileBotsIcon.DrawView(side*.5, p.Muted, 0, false) })
		return tile
	}
	ink, tint := EngineBrandColor(look.Agent, dark, p.Muted, true, false), float32(.13)
	if dark {
		tint = .18
	}
	tile.Style(s.Background(ink.Alpha(tint))).Children(func() { EngineBrandIcon(look.Agent).DrawView(side*.52, ink, 0, false) })
	return tile
}

// WhoLine is one agent as a line of a list, or as a field of a form.
type WhoLine struct {
	Key     string
	Palette Palette
	Look    WhoLook
	Name    string
	// Tag marks the one that leads.
	Tag string
	// Runs is what it runs on: the computer first, where that is another one.
	Runs string
	// Troubled draws Runs as a problem, and Faded a member that left.
	Troubled, Faded bool
	// Bleed is how far the line reaches out beside the words around it.
	Bleed float32
	// Field draws the line as a field that opens its card.
	Field bool
	// Press opens the agent's own page. Card opens over the line instead.
	Press func()
	Card  *WhoCard
	// Out takes the agent away.
	Out *WhoOut
}

// WhoCard is what a line opens. Build draws it and can close it.
type WhoCard struct {
	Key     string
	Surface AgentSurfaceSpec
	Build   func(shut func())
}

// WhoOut is the cross at the end of a line.
type WhoOut struct {
	Label string
	// Busy, when given, tells while it cannot be pressed.
	Busy func() bool
	Run  func()
}

// KeptOpen is whether what is named key is open, also after the part it belongs
// to was made anew.
func KeptOpen(key string) *ui.Signal[bool] {
	open := live.Keep[bool](key)
	return live.Field(func() *bool { return open })
}

// Render draws the line.
func (w WhoLine) Render() ui.Element {
	p := w.Palette
	open := ui.NewSignal(false)
	if w.Card != nil {
		open = KeptOpen("who-card-" + w.Card.Key)
	}
	whole := ui.Row().Key(w.Key).Style(s.AlignSelf(s.Stretch), s.MinWidth(0), s.Margin(0, -w.Bleed), s.Radius(9), s.Align(s.Center))
	if w.Field {
		whole.Style(s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Background(p.SurfaceRaised))
	}
	if w.Card != nil || w.Press != nil {
		whole.Style(Hovered(s.Background(p.Hover)), s.When(open.Get, s.Background(p.Hover)))
	}
	ApplyHoverColorTransition(whole)
	if w.Faded {
		whole.Style(s.Opacity(.55))
	}
	whole.Children(func() {
		who := w.button(open.Get)
		switch {
		case w.Card != nil:
			BindTouchClick(who, func() { open.Set(!open.Peek()) })
			AnchoredCard{Key: "who-card-" + w.Card.Key, Open: open, Width: WhoCardWidth, Surface: w.Card.Surface, End: w.Field}.
				Show(who, func() { w.Card.Build(func() { open.Set(false) }) })
		case w.Press != nil:
			who.OnClick(w.Press)
		}
		if w.Out != nil {
			out := RenderWhoOut(p, "out", w.Out.Label).Style(s.Margin(0, max(w.Bleed, 5), 0, 0))
			if w.Out.Busy != nil {
				out.Disabled(live.Of(w.Out.Busy))
			}
			BindTouchClick(out, w.Out.Run)
		}
	})
	return whole
}

// button is who it is, as one thing to press.
func (w WhoLine) button(open func() bool) ui.Element {
	p := w.Palette
	base := ui.ButtonBase
	if w.Card == nil && w.Press == nil {
		base = ui.Row // it only says who it is
	}
	who := base().Key("who").Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.MinHeight(WorkspaceControlSize(WhoSide+12)), s.Padding(5, max(w.Bleed, whoPad)), s.Radius(9), s.Gap(9), s.Align(s.Center), s.Justify(s.Start)).Label(w.Name).Description(w.Runs)
	if w.Card != nil {
		who.Role(ui.RolePopUpButton).Expanded(open)
	}
	who.Style(s.Pressed(s.Background(p.Pressed)))
	who.Children(func() {
		RenderWhoPicture(w.Look, WhoSide)
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Row().Style(s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(w.Name).Style(s.FontSize(FontBody), s.LineHeight(1.3), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
				if w.Tag != "" {
					RenderWhoTag(p, w.Tag)
				}
			})
			if w.Runs != "" {
				tone := p.Muted
				if w.Troubled {
					tone = p.Warning
				}
				ui.Text(w.Runs).Style(s.FontSize(FontLabel), s.LineHeight(1.3), s.TextColor(tone), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
			}
		})
		if w.Field {
			ChevronUpDown.StandardView(p.Muted).Style(s.NoShrink(true))
		}
	})
	return who
}

// WhoAdd is the line under a team that brings one more in.
type WhoAdd struct {
	Key, Label string
	Palette    Palette
	Bleed      float32
	// Card is what the line opens. Without one the caller says what a press
	// does.
	Card *WhoCard
}

// Render draws the line.
func (a WhoAdd) Render() ui.Element {
	p := a.Palette
	row := ui.ButtonBase().Key(a.Key).Style(s.AlignSelf(s.Stretch), s.MinHeight(WorkspaceControlSize(WhoSide+12)), s.Margin(0, -a.Bleed), s.Padding(5, max(a.Bleed, whoPad)), s.Radius(9), s.Gap(9), s.Align(s.Center), s.Justify(s.Start)).Label(a.Label)
	row.Style(s.TextColor(p.Muted), Hovered(s.Background(p.Hover), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text)))
	if a.Card != nil {
		open := KeptOpen("who-add-" + a.Card.Key)
		row.Role(ui.RolePopUpButton).Expanded(open).Style(s.When(open.Get, s.Background(p.Hover), s.TextColor(p.Text)))
		BindTouchClick(row, func() { open.Set(!open.Peek()) })
		AnchoredCard{Key: "who-add-" + a.Card.Key, Open: open, Width: whoAddWidth, Surface: a.Card.Surface}.
			Show(row, func() { a.Card.Build(func() { open.Set(false) }) })
	}
	ApplyHoverColorTransition(row)
	row.Children(func() {
		ui.Box().Style(s.Width(WhoSide), s.Height(WhoSide), s.Radius(BotPictureRadius(WhoSide)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Text.Alpha(.055))).Children(func() { NewTabIcon.View(12, s.Color{}) })
		ui.Text(a.Label).Style(s.FontSize(FontBody), s.FontWeight(s.Weight(WeightMedium)), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
	})
	return row
}

// RenderWhoTag marks the one of a team that leads.
func RenderWhoTag(p Palette, words string) ui.Element {
	tag := ui.Box().Key("lead").Style(s.Padding(0, 5), s.Radius(5), s.Background(p.Text.Alpha(.07)), s.NoShrink(true))
	tag.Children(func() {
		ui.Text(words).Style(s.FontSize(FontCaption), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(p.Muted), s.SingleLine(true))
	})
	return tag
}

// RenderWhoOut is the cross that takes an agent out of a team.
func RenderWhoOut(p Palette, key, label string) ui.Element {
	w, h := float32(20), float32(20)
	if UsesTouchControls() || IsPhoneWorkspace() {
		w, h = 30, 40
	}
	b := ui.ButtonBase().Key(key).Style(s.Width(w), s.Height(h), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(label).Tooltip(label)
	b.Style(s.TextColor(p.Tertiary), Hovered(s.Background(p.Text.Alpha(.08)), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text)))
	b.Children(func() { CloseIcon.View(11, s.Color{}) })
	return b
}
