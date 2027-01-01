package kit

import (
	"strings"

	"github.com/egoist/mygo/ui"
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
func RenderWhoPicture(c *ui.Context, look WhoLook, side float32) ui.Element {
	if look.Face != nil {
		return RenderHiveFace(c, *look.Face, side)
	}
	dark := c.Theme().Dark
	p := Colors(dark)
	tile := ui.Box(c).Size(side, side).Radius(BotPictureRadius(side)).Center().Shrink(0)
	if look.Agent == "" {
		tile.Background(p.Text.Alpha(.055)).Children(func() { MobileBotsIcon.DrawView(c, side*.5, p.Muted, 0, false) })
		return tile
	}
	ink, tint := EngineBrandColor(look.Agent, dark, p.Muted, true, false), float32(.13)
	if dark {
		tint = .18
	}
	tile.Background(ink.Alpha(tint)).Children(func() { EngineBrandIcon(look.Agent).DrawView(c, side*.52, ink, 0, false) })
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
	Busy  bool
	Run   func()
}

// Render draws the line.
func (w WhoLine) Render(c *ui.Context) ui.Element {
	p := w.Palette
	whole := ui.Row(c.Key(w.Key)).AlignSelf(ui.Stretch).MinWidth(0).Margin(0, -w.Bleed).Radius(9).AlignItems(ui.Center)
	open := ui.Local(whole, "card", func() bool { return false })
	if w.Field {
		whole.Border(1, p.BorderStrong).Background(p.SurfaceRaised)
	}
	if *open || (w.Card != nil || w.Press != nil) && TouchHover(c, whole) {
		whole.Background(p.Hover)
	}
	ApplyHoverColorTransition(c, whole)
	if w.Faded {
		whole.Opacity(.55)
	}
	whole.Children(func() {
		who := w.button(c, *open)
		switch {
		case w.Card != nil:
			BindTouchClick(c, who, func() { *open = !*open })
			AnchoredCard{Key: "who-card-" + w.Card.Key, Open: open, Width: WhoCardWidth, Surface: w.Card.Surface, End: w.Field}.
				Show(c, who, func() { w.Card.Build(func() { *open = false }) })
		case w.Press != nil:
			who.OnClick(w.Press)
		}
		if w.Out != nil {
			out := RenderWhoOut(c, p, "out", w.Out.Label).Margin(0, max(w.Bleed, 5), 0, 0).Disabled(w.Out.Busy)
			BindTouchClickEnabled(c, out, !w.Out.Busy, w.Out.Run)
		}
	})
	return whole
}

// button is who it is, as one thing to press.
func (w WhoLine) button(c *ui.Context, open bool) ui.Element {
	p := w.Palette
	base := ui.ButtonBase
	if w.Card == nil && w.Press == nil {
		base = ui.Row // it only says who it is
	}
	who := base(c.Key("who")).Grow(1).Shrink(1).MinWidth(0).MinHeight(WorkspaceControlSize(c, WhoSide+12)).Padding(5, max(w.Bleed, whoPad)).Radius(9).Gap(9).
		AlignItems(ui.Center).Justify(ui.Start).Label(w.Name).Description(w.Runs)
	if w.Card != nil {
		who.Role(ui.RolePopUpButton).Expanded(open)
	}
	if who.Pressed() {
		who.Background(p.Pressed)
	}
	who.Children(func() {
		RenderWhoPicture(c, w.Look, WhoSide)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, w.Name).FontSize(FontBody).LineHeight(1.3).FontWeight(WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if w.Tag != "" {
					RenderWhoTag(c, p, w.Tag)
				}
			})
			if w.Runs != "" {
				tone := p.Muted
				if w.Troubled {
					tone = p.Warning
				}
				ui.Text(c, w.Runs).FontSize(FontLabel).LineHeight(1.3).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
			}
		})
		if w.Field {
			ChevronUpDown.StandardView(c, p.Muted).Shrink(0)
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
func (a WhoAdd) Render(c *ui.Context) ui.Element {
	p := a.Palette
	row := ui.ButtonBase(c.Key(a.Key)).AlignSelf(ui.Stretch).MinHeight(WorkspaceControlSize(c, WhoSide+12)).Margin(0, -a.Bleed).Padding(5, max(a.Bleed, whoPad)).Radius(9).Gap(9).
		AlignItems(ui.Center).Justify(ui.Start).Label(a.Label)
	open := ui.Local(row, "card", func() bool { return false })
	if a.Card != nil {
		row.Role(ui.RolePopUpButton).Expanded(*open)
		BindTouchClick(c, row, func() { *open = !*open })
		AnchoredCard{Key: "who-add-" + a.Card.Key, Open: open, Width: whoAddWidth, Surface: a.Card.Surface}.
			Show(c, row, func() { a.Card.Build(func() { *open = false }) })
	}
	tone := p.Muted
	switch {
	case row.Pressed():
		row.Background(p.Pressed)
		tone = p.Text
	case *open || TouchHover(c, row):
		row.Background(p.Hover)
		tone = p.Text
	}
	ApplyHoverColorTransition(c, row)
	row.Children(func() {
		ui.Box(c).Size(WhoSide, WhoSide).Radius(BotPictureRadius(WhoSide)).Center().Shrink(0).Background(p.Text.Alpha(.055)).Children(func() { NewTabIcon.View(c, 12, tone) })
		ui.Text(c, a.Label).FontSize(FontBody).FontWeight(WeightMedium).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
	})
	return row
}

// RenderWhoTag marks the one of a team that leads.
func RenderWhoTag(c *ui.Context, p Palette, words string) ui.Element {
	tag := ui.Box(c.Key("lead")).Padding(0, 5).Radius(5).Background(p.Text.Alpha(.07)).Shrink(0)
	tag.Children(func() {
		ui.Text(c, words).FontSize(FontCaption).FontWeight(WeightStrong).TextColor(p.Muted).SingleLine()
	})
	return tag
}

// RenderWhoOut is the cross that takes an agent out of a team.
func RenderWhoOut(c *ui.Context, p Palette, key, label string) ui.Element {
	w, h := float32(20), float32(20)
	if UsesTouchControls(c) || IsPhoneWorkspace(c) {
		w, h = 30, 40
	}
	b := ui.ButtonBase(c.Key(key)).Size(w, h).Radius(6).Center().Shrink(0).Label(label).Tooltip(label)
	tone := p.Tertiary
	switch {
	case b.Pressed():
		b.Background(p.Pressed)
		tone = p.Text
	case TouchHover(c, b):
		b.Background(p.Text.Alpha(.08))
		tone = p.Text
	}
	b.Children(func() { CloseIcon.View(c, 11, tone) })
	return b
}
