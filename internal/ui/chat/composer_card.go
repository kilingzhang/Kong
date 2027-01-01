package chat

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

// The card of the message box: its surface, its edge, what it shows as
// something is dragged over it, and how it folds to one line on a phone.

const (
	composerRadius     = float32(18)
	composerPillRadius = float32(23)
	composerPillButton = float32(34)
	composerPillPad    = float32(5)
)

// composerPillSize is the side of the pill's buttons.
func composerPillSize() float32 { return kit.WorkspaceControlSize(composerPillButton) }

// busy reports whether the box of a phone is in use, and so has to stand open.
func (b composer) busy() bool {
	pv, id := b.Pv, b.Blk.ID
	focus, picks, deck := &pv.CompFocus, &pv.PickerUI, &pv.ReqDeck
	if focus.ComposerFocused || focus.ComposerExpanded || b.now.View.KeyboardOpen || b.takesOver() || b.now.Asked || b.waiting() {
		return true
	}
	if picks.Models.Open || deck.ContextPopoverOpen || deck.ReviewPopoverOpen || deck.HooksPopoverOpen || pv.SkillCard.Open {
		return true
	}
	if strings.TrimSpace(pv.Draft) != "" || len(pv.Media)+len(pv.Attachments)+len(pv.SelectedSkills)+len(pv.Mentions) > 0 {
		return true
	}
	if b.Host.Voice().VoiceIsRecording(id) || pv.TriggerUI.ComposerTriggerKind != "" {
		return true
	}
	for _, sheet := range []string{"attach-picker-sheet-", "hooks-sheet-", "composer-plus-sheet-", "composer-skill-sheet-", "model-effort-sheet-", "context-ring-sheet-", "sandbox-sheet-", "project-sheet-"} {
		if kit.SheetOpen(sheet+id).Get() || kit.SheetShown(sheet+id) {
			return true
		}
	}
	return false
}

// opens reports whether the box of a phone is open, or on its way there.
func (b composer) opens() bool { return b.at.opens == nil || b.at.opens.Get() }

// folds has the box of a phone fold to one line while nobody uses it, and
// returns how far it is open. It stays as it is while the messages scroll, and
// while a finger that came down in group is there: a button under the box takes
// the focus from the text before it is pressed.
func (b composer) folds(group ui.Element) *ui.Animated {
	busy, held := live.Of(b.busy), ui.NewSignal(false)
	opens := ui.NewSignal(ui.Untrack(busy))
	b.at.opens = opens
	group.ObserveInput(func(ev ui.InputEvent) {
		switch ev.Kind {
		case ui.InputPointerDown:
			if opens.Peek() {
				ui.Current().Post(func() { held.Set(true) })
			}
		case ui.InputPointerUp:
			ui.Current().Post(func() { held.Set(false) })
		}
	})
	type use struct{ busy, scrolls, held bool }
	ui.Watch(func() use { return use{busy(), b.Pv.Scroll.Active(), held.Get()} }, func(now, _ use) {
		if now.busy || !now.scrolls && !now.held {
			opens.Set(now.busy)
		}
	})
	anim := ui.Animation{Duration: 220 * time.Millisecond, Ease: kit.MotionEaseOut}
	switch kit.MotionContextMode() {
	case kit.MotionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: .06, Precision: .001}}
	case kit.MotionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: .14, Precision: .001}}
	}
	return kit.Moving(func() float32 { return kit.BoolToFloat(opens.Get()) }, anim, kit.MotionContextDisabled())
}

// radius is the corner of the card.
func (b composer) radius() float32 {
	if b.Bot {
		return composerPillRadius
	}
	return composerRadius + 8*(1-b.unfolded())
}

// dragged reports whether something that the box takes is over it.
func (b composer) dragged() bool { return b.at.files || b.at.chats }

// focus is how much the card stands out.
func (b composer) focus() float32 {
	switch {
	case b.dragged():
		return 1
	case b.at.text.Focused():
		return .68
	}
	return 0
}

// shadow is the one the card casts.
func (b composer) shadow() s.BoxShadow {
	dark := b.T.Dark
	switch {
	case b.docks && kit.MobileGlassContextActive():
		return kit.ControlGlassShadow()
	case b.docks:
		return s.BoxShadow{Y: 2, Blur: 10, Color: s.RGBA(0, 0, 0, kit.MapBoolFloat(dark, .22, .06))}
	case dark:
		return s.BoxShadow{Y: 6, Blur: 24, Color: s.RGBA(0, 0, 0, .24)}
	}
	return s.BoxShadow{Y: 6, Blur: 24, Color: s.RGBA(15, 18, 30, .065)}
}

// card is the box itself.
func (b composer) card() ui.Element {
	look := workbench.ComposerStyle{
		Radius: composerRadius, Background: b.surf().PopoverBg, BorderWidth: 1, BorderColor: b.Tones.CardBorder, Shadow: b.shadow(),
	}
	card := workbench.ComposerCard(look, b.takesDrops).Key("composer-card-" + b.Blk.ID)
	b.at.card, b.Pv.CompFocus.card = card, card
	ui.OnCleanup(func() {
		if b.Pv.CompFocus.card == card {
			b.Pv.CompFocus.card = ui.Element{}
		}
	})
	if b.docks && !kit.ApplyMobileControlGlass(card, b.P, composerRadius, ui.Element{}) {
		card.Style(s.Background(s.RGB(look.Background.R, look.Background.G, look.Background.B)))
	}
	card.Style(s.Radius(b.radius))
	card.Children(func() {
		if !b.Bot { // a Bot asks in the chat
			b.Host.Approvals().RenderPendingRequestDeck(b.asks())
		}
		if b.Sv != nil {
			b.systemEventsDeck()
			b.queueDeck()
		}
		b.hiveTeam()
		b.body()
	})
	kit.ApplyHoverColorTransition(card)
	if !kit.MotionContextDisabled() {
		card.Style(s.When(live.Of(func() bool { return b.now.Hive.on }), ui.Animate(kit.HiveBoxSource(b.Blk.ID))))
	}
	card.Style(live.Style(b.rim))
	b.glows(card)
	b.bursts(card)
	return card
}

// rim is the edge of the card. Its width takes room, and is the same whether the
// user writes or not, or a side chat that has the focus would grow.
func (b composer) rim() s.Attr {
	focus, accent := b.focus(), b.P.Accent
	switch {
	case b.now.Ultra && focus > .05:
		return s.Of(s.BorderWidth(1), s.BorderColor(accent.Alpha(.88)))
	case b.now.Ultra:
		return s.Of(s.BorderWidth(1), s.BorderColor(accent.Alpha(.68)))
	case b.now.Hive.on:
		return s.Of(s.BorderWidth(1), s.BorderColor(accent.Alpha(.4+.25*focus)))
	}
	return s.Of(kit.CrystalRim(b.T.Dark, kit.HighContrast(), b.P, focus, b.shadow()), s.BorderWidth(1))
}

// glows lights two corners of the card while the user writes in it, thinks as
// hard as it can, or drags something over it.
func (b composer) glows(card ui.Element) {
	if kit.HighContrast() {
		return
	}
	type glow struct {
		strength float32
		marked   bool
		radius   float32
	}
	now := live.Of(func() glow {
		g := glow{strength: b.focus(), marked: b.now.Ultra || b.dragged(), radius: b.radius()}
		if b.now.Ultra {
			g.strength = max(g.strength, .42)
		}
		return g
	})
	primary, _, tertiary := kit.PixelAccents(b.T.Dark, b.P)
	card.Draw(func(pt *ui.Painter, r ui.Rect) {
		g := ui.Untrack(now)
		if g.strength == 0 {
			return
		}
		one, other := primary, tertiary
		if b.now.Ultra {
			one, other = b.P.Accent, b.P.Accent
		}
		alpha := kit.MapBoolFloat(b.T.Dark, .08, .045) * g.strength
		pt.Clip(r, g.radius, func() {
			kit.DrawHD2DGlow(pt, r.X+22, r.Y+16, 42, one, alpha)
			kit.DrawHD2DGlow(pt, r.X+r.W-24, r.Y+r.H-16, 42, other, alpha)
			if g.marked {
				inset := ui.Rect{X: r.X + 4, Y: r.Y + 4, W: max(0, r.W-8), H: max(0, r.H-8)}
				kit.DrawPixelCornerBrackets(pt, inset, 6, 1, other.Alpha(.24*g.strength))
			}
		})
	})
	ui.Watch(now, func(_, _ glow) { card.Repaint() })
}

// composerSpark is a spark that flies up from Send, to dx and dy.
type composerSpark struct {
	dx, dy, size float32
	color        s.Color
}

// bursts has the card jolt and throw sparks as a message goes, where the user
// asked for that much motion.
func (b composer) bursts(card ui.Element) {
	if kit.MotionContextDisabled() || kit.MotionContextMode() != kit.MotionOverdrive {
		return
	}
	const length = 220 * time.Millisecond
	at, dark := b.justSent(length, nil), b.T.Dark
	shake := func() (dx, dy float32) {
		if u := at.Get(); u < 1 {
			sent := time.Unix(1, 0)
			dx, dy, _ = kit.HD2DMicroShakeOffset(sent.Add(time.Duration(float32(length)*u)), sent, 1.15, false)
		}
		return dx, dy
	}
	card.Style(s.X(func() float32 { dx, _ := shake(); return dx }), s.Y(func() float32 { _, dy := shake(); return dy }))
	primary, secondary, tertiary := kit.PixelAccents(dark, b.P)
	sparks := [6]composerSpark{
		{-10, -32, 2.5, primary}, {-3, -42, 3, tertiary}, {4, -38, 2.5, secondary},
		{-16, -26, 2, tertiary}, {11, -30, 2, primary}, {0, -48, 2, tertiary.Mix(s.Hex("#ffffff"), .35)},
	}
	energy := max(.88, kit.HD2DEnergyScale(kit.MotionOverdrive, false)*.86)
	card.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		raw := at.Peek()
		if raw >= 1 {
			return
		}
		ox, oy := r.X+r.W-29, r.Y+r.H-22
		kit.DrawHD2DShockwaveBurst(pt, ox, oy, raw, energy, dark, b.P)
		far := 1 - (1-raw)*(1-raw)*(1-raw)
		for _, sp := range sparks {
			x := float32(math.Round(float64(ox+sp.dx*far))) - sp.size*.5
			y := float32(math.Round(float64(oy+sp.dy*far))) - sp.size*.5
			pt.Fill(ui.Rect{X: x, Y: y, W: sp.size, H: sp.size}, sp.color.Alpha(.92*(1-raw)), 0)
		}
	})
	ui.Watch(at.Get, func(_, _ float32) { card.Repaint() })
}

// justSent goes from 0 to 1 as a message is sent, and rests at 1.
func (b composer) justSent(length time.Duration, ease func(float32) float32) *ui.Animated {
	anim := ui.Animation{Duration: length, Ease: ease}
	at := ui.NewAnimated(1, anim)
	ui.Watch(live.Of(func() int64 { return b.Pv.LastSendAt.UnixNano() }), func(now, before int64) {
		if now != before {
			at.Jump(0)
			at.Animate(1, anim)
		}
	})
	return at
}

// ---- What is dropped on the box ----

// takesDrops has the card take files, pictures and addresses from other apps.
func (b composer) takesDrops(card ui.Element) {
	id := b.Blk.ID
	card.OnFileDrop(func(files []string) { b.AgentAttachFiles(id, files...) })
	card.OnFileDragOver(func(over bool) { b.at.files = over })
	card.OnDataDrop(transfer.DropOptions{
		Formats: []transfer.Format{transfer.URIList, transfer.FileList}, Operations: transfer.Copy,
	}, func(drop transfer.Drop) { b.AgentAttachTransferData(id, drop.Data) })
	card.OnDataDragOver(func(_ transfer.Offer, over bool) { b.at.files = over })
}

// dropHint says what letting go does. It lies over the box, which keeps its
// height.
func (b composer) dropHint() {
	p := b.P
	live.Show(b.dragged, func() {
		ui.Box().Style(s.Position(s.Absolute), s.Insets(0), s.Radius(15), s.Background(p.Accent.Alpha(.05))).IgnoreInput(true)
		ui.Row().Style(s.Position(s.Absolute), s.Right(12), s.Top(10), s.ZIndex(4), s.Padding(3, 9), s.Radius(99), s.Gap(5),
			s.Background(b.surf().PopoverBg), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.55))).IgnoreInput(true).Children(func() {
			live.From(func() bool { return b.at.chats }, func(chats bool) {
				hint := b.Tx.AgentDropFilesHint()
				if chats {
					hint = b.Tx.AgentDropSessionHint()
					ui.Image(kit.CitationQuoteSVG).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(p.Accent))
				} else {
					kit.AgentPaperclipIcon.StandardView(p.Accent).Style(s.NoShrink(true))
				}
				ui.Text(hint).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
			})
		})
	})
}

// ---- What is in the card ----

// bodyPads is the room around the text and the buttons of the box, and between
// them.
type bodyPads struct{ top, right, bottom, left, gap float32 }

func (b composer) bodyPads() bodyPads {
	n := b.now
	switch {
	case b.Bot:
		return bodyPads{composerPillPad, composerPillPad, composerPillPad, composerPillPad, 6}
	case n.Short:
		return bodyPads{6, 10, 4, 10, 2}
	case n.Compact:
		return bodyPads{8, 12, 6, 12, 3}
	case b.docks:
		m := b.unfolded()
		return bodyPads{4 + 6*m, 4 + 8*m, 4 + 4*m, 4 + 8*m, 4 * m}
	case kit.UsesTouchControls():
		return bodyPads{10, 12, 8, 12, 4}
	case n.Asked:
		return bodyPads{12, 14, 10, 14, 6}
	case b.waiting():
		return bodyPads{14, 14, 14, 14, 8}
	}
	return bodyPads{26, 14, 22, 14, 10}
}

// body is the text with what was added to the message over it, and the buttons
// under it.
func (b composer) body() {
	pads := live.Of(b.bodyPads)
	// The row of people takes the room above the text.
	people := kit.Moving(func() float32 { return kit.BoolToFloat(b.now.Hive.on) },
		kit.Sharing(kit.MotionDisclosureAnimForMode(kit.MotionContextMode())), kit.MotionContextDisabled())
	body := ui.Column().Key("composer-body-"+b.Blk.ID).Role(ui.RoleNone).KeepFocus().Style(s.Width(s.Fill), s.MinWidth(0),
		s.PaddingTop(func() float32 { top := pads().top; return top + (min(top, 11)-top)*people.Get() }),
		s.PaddingRight(func() float32 { return pads().right }), s.PaddingBottom(func() float32 { return pads().bottom }),
		s.PaddingLeft(func() float32 { return pads().left }), s.Gap(func() float32 { return pads().gap }))
	b.at.body = body
	if !kit.UsesTouchControls() {
		body.OnClick(func() { b.at.text.Focus() })
	}
	body.OnDragOver(func(_ AgentSessionReference, over bool) { b.at.chats = over })
	body.OnDrop(func(ref AgentSessionReference, _ ui.Point) {
		_, caret := b.at.text.TextSelection()
		insertAgentSessionReference(b.at.text, b.Pv.Draft, caret, ref)
		b.at.text.Focus()
	})
	body.Children(func() {
		b.dropHint()
		b.attached()
		b.boxNotices()
		b.hiveNote()
		b.flowNote()
		b.inputRow()
		if !b.Bot {
			live.Show(func() bool { return !b.folded() }, b.toolbar)
		}
	})
}
