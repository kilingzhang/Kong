package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// said is the message of a turn that waits, for a row that has little room.
func (d queueDeck) said(it agentproto.QueuedTurn) userMessage {
	return userMessage{look: d.look, Pv: d.Pv, At: d.AgentMessageLocation(d.Blk.ID, d.Root), Low: true, Item: &AgentRenderItem{
		Text: it.Prompt, Attachments: it.Attachments, Media: it.Media, Skills: it.Skills, Mentions: it.Mentions,
	}}
}

// glimpse is the beginning of the first message, on the line of the folded
// deck. What it refers to stays a chip: how that is written in the message is
// nothing for the user to read.
func (d queueDeck) glimpse() {
	live.From(d.first, func(it agentproto.QueuedTurn) {
		line := agentQueuedTurnPreviewLine(it)
		refs := CollectAgentPromptReferences(line)
		switch {
		case line == "":
			ui.Text(live.Of(func() string { return d.agentQueuedTurnLabel(d.Tx, it) })).Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Secondary), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		case len(refs) > 0:
			high := max(d.Host.ContentFontSize()*d.Host.ProseLineHeight()+2, kit.AgentSidebarPreviewControlHeight)
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.MaxHeight(high), s.Overflow(s.Clip)).Children(func() {
				d.said(agentproto.QueuedTurn{Prompt: line}).citedWords(userSaid{}, &messagePictures{words: line}, refs)
			})
		default:
			d.RenderAgentMarkdown(AgentMarkdownRenderOpts{
				Pv: d.Pv, BlockID: d.Blk.ID, ProjectRoot: d.Root, Source: live.Just(line), Style: agentMarkdownUserStyle,
				Tone: d.Tones.Secondary, Streaming: live.Just(true), MaxLines: 1, Look: s.Of(s.Grow(1), s.MinWidth(0)),
			})
		}
	})
}

// card is a message in the list of a phone.
func (d queueDeck) card(id string, turn func() agentproto.QueuedTurn) {
	ground := d.surf().PopoverBg
	if d.T.Dark {
		ground = ground.Mix(d.P.Text, .045)
	}
	number := func() {
		live.Show(d.many, func() {
			ui.Row().Style(s.Height(18), s.Padding(0, 5), s.Radius(5), s.NoShrink(true), s.Background(d.surf().SegmentTrackBg)).Children(func() { d.number(id, kit.WeightStrong) })
		})
	}
	box := s.Of(s.Width(s.Fill), s.MinWidth(0), s.Radius(10), s.Background(ground), s.BorderWidth(.75), s.BorderColor(d.Tones.CardBorder), s.NoShrink(true))
	if d.form.Tight {
		ui.Row().Style(box, s.MinHeight(42), s.Padding(4, 6, 4, 9), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
				number()
				live.From(turn, func(it agentproto.QueuedTurn) { d.excerpt(it, 1, ground) })
			})
			ui.Row().Style(s.NoShrink(true), s.Gap(4)).Children(func() { d.acts(id, turn, 34, 36, 11) })
		})
		return
	}
	ui.Column().Style(box, s.Padding(6, 9, 5, 9), s.Gap(5)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Start)).Children(func() {
			number()
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				live.From(turn, func(it agentproto.QueuedTurn) {
					d.badges(it)
					d.excerpt(it, 2, ground)
				})
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Justify(s.End)).Children(func() { d.acts(id, turn, 38, 40, 14) })
	})
}

// excerpt is the beginning of a message, as many lines as there is room for. The
// last one fades where more follows, so it never stops in the middle of a word
// without a sign of that.
func (d queueDeck) excerpt(it agentproto.QueuedTurn, lines float32, ground s.Color) {
	text, line := strings.TrimSpace(it.Prompt), d.Host.ContentFontSize()*d.Host.ProseLineHeight()
	if text == "" {
		text = d.agentQueuedTurnLabel(d.Tx, it)
	}
	refs, high := CollectAgentPromptReferences(text), lines*line+2
	if len(refs) > 0 {
		high = max(high, kit.AgentSidebarPreviewControlHeight+4)
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(high), s.Overflow(s.Clip)).Children(func() {
		words := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true))
		words.Children(func() {
			if len(refs) > 0 {
				d.said(it).citedWords(userSaid{}, &messagePictures{words: text}, refs)
			} else {
				d.said(it).prose(text, true)
			}
		})
		ui.Show(func() bool { return words.Size().Get().Height > high+.5*line }, func() {
			ui.Box().Style(s.Position(s.Absolute), s.Right(0), s.Bottom(0), s.Width(64), s.Height(line), ui.GradientFill(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
				{Color: ground.Alpha(0), At: 0}, {Color: ground, At: .75},
			}})).IgnoreInput(true)
		})
	})
}

func (d queueDeck) edit(id string) {
	kit.PlayTouchHapticLight()
	d.AgentEditQueuedTurn(d.Blk.ID, d.Blk.SessionID, id)
}

func (d queueDeck) remove(id string) {
	kit.PlayTouchHapticWarning()
	d.agentRemoveQueuedTurn(d.Blk.SessionID, id)
}

// acts are the buttons of a message on a phone.
func (d queueDeck) acts(id string, turn func() agentproto.QueuedTurn, high, wide, pad float32) {
	d.act(turn, queueActLook{High: high, Pad: pad, Tinted: true, KeepFocus: true})
	room := s.Of(s.Width(wide), s.Height(high), s.Radius(8), s.Background(d.surf().SegmentTrackBg.Alpha(.7)))
	d.tool(d.Tx.AgentQueueEditTooltip(), kit.AgentSquarePenIcon, false, live.Just(true), func() { d.edit(id) }).KeepFocus().Style(room)
	d.tool(d.Tx.AgentQueueRemoveTooltip(), kit.CloseIcon, true, live.Just(false), func() { d.remove(id) }).KeepFocus().Style(room)
}

// queueActLook is the form of the button that has a message go now.
type queueActLook struct {
	High, Pad float32
	Tinted    bool
	// KeepFocus leaves the focus in the message box.
	KeepFocus bool
}

// act is the button that has a message go now: into the turn of the agent at
// work, or as the next turn. A message for a new start joins no turn.
func (d queueDeck) act(turn func() agentproto.QueuedTurn, look queueActLook) {
	type does struct {
		label, about string
		off          bool
	}
	now := live.Of(func() does {
		it, tx := turn(), d.Tx
		act := does{label: tx.AgentSteerButton(), about: tx.AgentSteerTooltip()}
		switch {
		case !d.now.Running:
			act = does{label: tx.AgentQueueSendNowButton(), about: tx.AgentQueueSendNowTooltip()}
		case it.FreshContext:
			return does{act.label, tx.SchedTaskFreshSteerDisabledTooltip(), true}
		}
		if it.ID == d.first().ID && !kit.UsesTouchControls() {
			act.about += kit.PlatformCmdKeyText(" (⌘↩)", " (Ctrl+Enter)")
		}
		return act
	})
	label, off := func() string { return now().label }, func() bool { return now().off }
	btn := ui.ButtonBase().Style(s.Height(look.High), s.Padding(0, look.Pad), s.Radius(look.High/2), s.NoShrink(true)).
		Label(label).Tooltip(func() string { return now().about }).Disabled(off)
	if look.KeepFocus {
		btn.KeepFocus()
	}
	dark, weight := d.T.Dark, kit.WeightMedium
	rest, tone, quiet, pale := d.P.Text.Alpha(kit.MapBoolFloat(dark, .08, .06)), d.P.Text.Alpha(kit.MapBoolFloat(dark, .82, .78)), d.P.Text.Alpha(kit.MapBoolFloat(dark, .05, .04)), d.Tones.Tertiary
	lit := kit.Hovered(s.Background(d.P.Accent))
	if look.Tinted {
		weight, rest, tone, lit = kit.WeightStrong, d.P.Accent.Alpha(kit.MapBoolFloat(dark, .18, .12)), d.P.Accent, s.Of()
		quiet, pale = rest, tone
		btn.Style(s.BorderWidth(.75), s.BorderColor(d.P.Accent.Alpha(.42)))
	}
	btn.Style(s.Background(rest), lit, s.Pressed(s.Background(d.P.Accent)), s.Disabled(s.Background(quiet)))
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyInteractivePressScale(btn, .96, .95, kit.MotionContextDisabled())
	over, down := kit.Over(btn), kit.Down(btn)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(weight), s.SingleLine(true), s.TextColor(func() s.Color {
			switch {
			case off():
				return pale
			case down() || over() && !look.Tinted:
				return d.P.AccentOnSolid
			}
			return tone
		}))
	})
	btn.OnClick(func() {
		kit.PlayTouchHapticMedium()
		d.agentSteerQueuedTurn(d.Blk.ID, d.Blk.SessionID, turn().ID)
	})
}

// tool is a button with a sign beside a message, which stands out more while the
// pointer is near. danger is for what cannot be taken back.
func (d queueDeck) tool(label string, icon kit.IconRef, danger bool, near func() bool, run func()) ui.Element {
	hover, press, over, down := d.surf().RowHover, d.P.Pressed, d.P.Text, d.P.Text
	if danger {
		hover, press, over, down = d.P.DangerContainer.Alpha(.55), d.P.DangerContainer, d.P.Danger, d.P.DangerOnContainer
	}
	btn := ui.ButtonBase().Style(s.Width(24), s.Height(24), s.Radius(6), s.NoShrink(true), kit.Hovered(s.Background(hover)), s.Pressed(s.Background(press))).
		Label(label).Tooltip(label).OnClick(run)
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyInteractivePressScale(btn, .95, .93, kit.MotionContextDisabled())
	isOver, isDown := kit.Over(btn), kit.Down(btn)
	btn.Children(func() {
		icon.StandardView(func() s.Color {
			switch {
			case isDown():
				return down
			case isOver():
				return over
			case near():
				return d.Tones.Secondary
			}
			return d.Tones.Tertiary
		})
	})
	return btn
}
