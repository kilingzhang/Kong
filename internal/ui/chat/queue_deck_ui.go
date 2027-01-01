package chat

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

var queueGripIcon = kit.IconRef{
	Symbol: "line.3.horizontal",
	SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round">` +
			`<path d="M3 4.75h10M3 8h10M3 11.25h10"/>` +
			`</svg>`,
	)),
}

// agentQueueDrag is a waiting message that is dragged to another place.
type agentQueueDrag struct{ BlockID, SessionID, queueID string }

// queueDeck shows the messages that wait until the agent is done, over the text
// of the box. A press on its line folds it to the first of them.
type queueDeck struct {
	composer
	form   queueForm
	ground s.Color
}

// queueForm is what the deck is laid out for.
type queueForm struct {
	Phone bool
	// Folded is for a phone, where the folded deck is a bar of its own.
	Folded bool
	// Tight says that the keyboard is up or the window low, and Low both.
	Tight, Low bool
}

func (b composer) queueForm() queueForm {
	vp := b.now.View
	f := queueForm{Phone: vp.DockedComposer && vp.IsCompactOrShort(), Tight: vp.KeyboardOpen || vp.IsShort(), Low: vp.KeyboardOpen && vp.IsShort()}
	f.Folded = f.Phone && b.Pv.queue.folded
	return f
}

// listRoom is how high the window leaves for what waits over the box.
func (b composer) listRoom() float32 {
	return b.now.View.WindowH - b.now.View.SafeTop - b.now.View.SafeBottom
}

func (b composer) queueDeck() {
	live.Sync(func() {
		f := b.queueForm()
		b.Pv.queue.follow(b.Blk.SessionID, b.queued(), f.Phone && f.Tight, b.now.View.KeyboardOpen)
	})
	still, ground := kit.MotionContextDisabled(), b.surf().PopoverBg.Mix(b.P.Text, kit.MapBoolFloat(b.T.Dark, .035, .022))
	kit.Reveal("composer-queue-deck-"+b.Blk.ID, still, b.queued, func() {
		deck := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Background(ground))
		kit.FadeIn(deck, still)
		kit.FadesOut(deck, still)
		deck.Children(func() {
			live.From(b.queueForm, func(f queueForm) {
				d := queueDeck{composer: b, form: f, ground: ground}
				switch {
				case !f.Phone:
					d.wide()
				case f.Folded:
					d.bar()
				default:
					d.cards()
				}
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(.5), s.Background(b.Tones.CardBorder.Alpha(.75)))
		})
	})
}

func (b composer) queued() bool { return len(b.Sv.Sched.QueuedTurns) > 0 }

func (d queueDeck) turns() []agentproto.QueuedTurn { return d.Sv.Sched.QueuedTurns }

// first is the message that goes next.
func (d queueDeck) first() agentproto.QueuedTurn {
	if turns := d.turns(); len(turns) > 0 {
		return turns[0]
	}
	return agentproto.QueuedTurn{}
}

func (d queueDeck) title() string { return d.Tx.AgentQueueDeckTitle(len(d.turns())) }

func (d queueDeck) many() bool { return len(d.turns()) > 1 }

func (d queueDeck) fold(folded bool) {
	kit.PlayTouchHapticSelection()
	d.Pv.queue.folded, d.Pv.queue.picked = folded, true
}

// waitsDot is the mark of a list of what waits, lit while the agent works.
func (b composer) waitsDot() {
	live.From(func() bool { return b.now.Running }, func(running bool) {
		tone := b.Tones.Tertiary
		if running {
			tone, _, _ = kit.PixelAccents(b.T.Dark, b.P)
		}
		kit.RenderPixelStateDot(7, tone, tone.Mix(s.Hex("#ffffff"), .28), false, kit.MotionContextDisabled())
	})
}

// head is the line with the number of messages, which folds and unfolds them.
func (d queueDeck) head(open func() bool) ui.Element {
	title := live.Of(d.title)
	return ui.ButtonBase().Style(s.MinWidth(0), s.Gap(6), s.Justify(s.Start)).Label(title).KeepFocus().Tooltip(func() string {
		if open() {
			return d.Tx.AgentQueueDeckCollapseTooltip()
		}
		return d.Tx.AgentQueueDeckExpandTooltip()
	}).Expanded(open).OnClick(func() { d.fold(!d.Pv.queue.folded) })
}

func (d queueDeck) headWords(open func() bool, title, chevron func() s.Color) {
	d.waitsDot()
	ui.Text(live.Of(d.title)).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(title), s.SingleLine(true), s.NoShrink(true))
	kit.RenderFoldChevron(11, .85, open, chevron)
}

// hint says when the messages go.
func (d queueDeck) hint() {
	ui.Box().Style(s.Grow(1), s.MinWidth(4))
	live.Show(func() bool { return d.now.Running }, func() {
		ui.Text(d.Tx.AgentQueueDeckHintRunning()).Style(s.FontSize(kit.FontCaption), s.TextColor(d.Tones.Tertiary), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
	})
}

// wide is the deck beside a mouse: one list, which folds under its line.
func (d queueDeck) wide() {
	open, still := live.Of(func() bool { return !d.Pv.queue.folded }), kit.MotionContextDisabled()
	at := kit.Progress(open)
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.PaddingX(6), s.PaddingTop(func() float32 { return 5 + at.Get() }), s.PaddingBottom(func() float32 { return 5 + 3*at.Get() })).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
			head := d.head(open).Style(s.Grow(1), s.Height(26), s.Padding(0, 8), s.Radius(7), s.Hover(s.Background(d.surf().RowHover)), s.Pressed(s.Background(d.P.Pressed)))
			kit.ApplyHoverColorTransition(head)
			over := kit.Over(head)
			tone := func(rest, lit s.Color) func() s.Color {
				return func() s.Color {
					if over() {
						return lit
					}
					return rest
				}
			}
			head.Children(func() {
				d.headWords(open, tone(d.Tones.Secondary, d.P.Text), tone(d.Tones.Tertiary, d.Tones.Secondary))
				live.Show(open, d.hint, d.glimpse)
			})
			live.Show(func() bool { return !open() }, func() {
				ui.Box().Style(s.PaddingRight(8), s.NoShrink(true)).Children(func() {
					d.act(d.first, queueActLook{High: 24, Pad: 9, KeepFocus: true})
				})
			})
		})
		kit.Reveal("queue-body", still, open, func() {
			list := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.PaddingTop(2))
			kit.RiseIn(list, -4, 0, still)
			kit.FadesOut(list, still)
			list.Children(func() {
				d.list(func() float32 { return max(64, min(220, d.listRoom()*.28)) }, 0, d.row)
			})
		})
	})
}

// bar is the folded deck of a phone.
func (d queueDeck) bar() {
	high, act := float32(44), float32(34)
	if d.form.Low {
		high, act = 38, 30
	}
	shut := live.Just(false)
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(high), s.Padding(0, 10), s.Gap(6)).Children(func() {
		head := d.head(shut).Style(s.Grow(1), s.Height(high))
		kit.ApplyTouchPressScale(head, .98, kit.MotionContextDisabled())
		head.Children(func() {
			d.headWords(shut, live.Just(d.P.Text), live.Just(d.Tones.Tertiary))
			d.glimpse()
		})
		d.act(d.first, queueActLook{High: act, Pad: 12, KeepFocus: true})
	})
}

// cards is the open deck of a phone, with a card for each message.
func (d queueDeck) cards() {
	open := live.Just(true)
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(6, 10), s.Gap(5)).Children(func() {
		head := d.head(open).Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(0, 4), s.Radius(8), s.Pressed(s.Background(d.P.Pressed)))
		kit.ApplyTouchPressScale(head, .98, kit.MotionContextDisabled())
		head.Children(func() {
			d.headWords(open, live.Just(d.Tones.Secondary), live.Just(d.Tones.Tertiary))
			d.hint()
		})
		d.list(func() float32 {
			if d.now.View.KeyboardOpen {
				return max(56, min(104, max(0, d.listRoom()-90)*.30))
			}
			return max(76, min(176, d.listRoom()*.26))
		}, 5, d.card)
	})
}

// list draws the messages, at most as high as most. Where more of them follow,
// they fade out at its lower edge.
func (d queueDeck) list(most func() float32, gap float32, row func(id string, turn func() agentproto.QueuedTurn)) {
	scroll := live.Keep[ui.ScrollState]("queue-scroll-" + d.Blk.ID)
	ui.Box().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(live.Of(most)), s.Gap(gap)).TrackScroll(scroll).Children(func() {
			live.Each(d.turns, func(turn agentproto.QueuedTurn) string { return turn.ID }, row)
		})
		ui.Show(func() bool { return scroll.MaxY() > 1 && scroll.Y() < scroll.MaxY()-1 }, func() {
			ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(24), ui.GradientFill(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
				{Color: d.ground.Alpha(0), At: 0}, {Color: d.ground, At: 1},
			}})).IgnoreInput(true)
		})
	})
}

func (d queueDeck) at(id string) int {
	return slices.IndexFunc(d.turns(), func(turn agentproto.QueuedTurn) bool { return turn.ID == id })
}

// movable reports whether the message with id can change places: those that are
// on their way to the queue have none yet.
func (d queueDeck) movable(id string) bool {
	settled := 0
	for _, turn := range d.turns() {
		if !isOptimisticQueueID(turn.ID) {
			settled++
		}
	}
	return settled > 1 && !isOptimisticQueueID(id)
}

// step moves the message with id by one place, if there is one.
func (d queueDeck) step(id string, by int) bool {
	turns, to := d.turns(), d.at(id)+by
	if to < 0 || to >= len(turns) || isOptimisticQueueID(turns[to].ID) {
		return false
	}
	d.agentMoveQueuedTurn(d.Blk.SessionID, id, turns[to].ID, by < 0)
	return true
}

// landing tells where a message dragged over that with id goes: into its place,
// so before it from further down and after it from further up.
func (d queueDeck) landing(drag agentQueueDrag, id string) (before, ok bool) {
	from := d.at(drag.queueID)
	return from > d.at(id), from >= 0 && drag.queueID != id && drag.BlockID == d.Blk.ID && drag.SessionID == d.Blk.SessionID && d.movable(id)
}

// row is a message in the list beside a mouse.
func (d queueDeck) row(id string, turn func() agentproto.QueuedTurn) {
	live.Show(func() bool { return d.at(id) > 0 }, func() {
		ui.Box().Style(s.Height(.5), s.Margin(2, 8), s.Background(d.Tones.CardBorder.Alpha(.45)))
	})
	row := ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(34), s.Padding(7, 8), s.Gap(10), s.Radius(8), s.Align(s.Start), s.Hover(s.Background(d.surf().RowHover)))
	kit.ApplyHoverColorTransition(row)
	over := ui.NewSignal(agentQueueDrag{})
	row.OnDragOver(func(drag agentQueueDrag, on bool) {
		if !on {
			drag = agentQueueDrag{}
		}
		over.Set(drag)
	})
	row.OnDrop(func(drag agentQueueDrag, _ ui.Point) {
		if before, ok := d.landing(drag, id); ok {
			d.agentMoveQueuedTurn(d.Blk.SessionID, drag.queueID, id, before)
		}
	})
	row.Children(func() {
		live.From(func() bool { return d.movable(id) }, func(movable bool) { d.message(id, turn, movable) })
		near := kit.Over(row)
		ui.Row().Style(s.NoShrink(true), s.Gap(4)).Children(func() {
			d.act(turn, queueActLook{High: 24, Pad: 9})
			d.tool(d.Tx.AgentQueueEditTooltip(), kit.AgentSquarePenIcon, false, near, func() { d.edit(id) })
			d.tool(d.Tx.AgentQueueRemoveTooltip(), kit.CloseIcon, true, near, func() { d.remove(id) })
		})
		type mark struct{ before, ok bool }
		live.From(func() mark { before, ok := d.landing(over.Get(), id); return mark{before, ok} }, func(m mark) {
			if !m.ok {
				return
			}
			line := ui.Box().Style(s.Position(s.Absolute), s.Left(4), s.Right(4), s.Height(2), s.Radius(1), s.Background(d.P.Accent)).IgnoreInput(true)
			if m.before {
				line.Style(s.Top(0))
			} else {
				line.Style(s.Bottom(0))
			}
		})
	})
}

// message is what waits, which the user drags to another place.
func (d queueDeck) message(id string, turn func() agentproto.QueuedTurn, movable bool) {
	box := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(24), s.Align(s.Start), s.Gap(8), s.Radius(5))
	lit := func() bool { return false }
	if movable {
		away := ui.NewSignal(false)
		box.Drag(agentQueueDrag{d.Blk.ID, d.Blk.SessionID, id}).OnDragging(away.Set).
			Focusable().FocusRing(true).Label(live.Of(func() string { return d.agentQueuedTurnLabel(d.Tx, turn()) })).Tooltip(d.Tx.AgentQueueReorderTooltip()).
			Style(s.Cursor(s.CursorGrab), s.When(away.Get, s.Cursor(s.CursorGrabbing), s.Opacity(.38), s.Background(d.surf().SegmentTrackBg)))
		over, focus := kit.Over(box), box.FocusVisible
		lit = func() bool { return !away.Get() && (over() || focus()) }
		box.OnKey(func(ev ui.KeyEvent) bool {
			switch {
			case ev.Mods != 0:
			case ev.Key == ui.KeyUp:
				return d.step(id, -1)
			case ev.Key == ui.KeyDown:
				return d.step(id, 1)
			}
			return false
		})
	}
	box.Children(func() {
		live.Show(d.many, func() {
			ui.Row().Style(s.Height(22), s.Gap(4), s.NoShrink(true)).Children(func() {
				queueGripIcon.StandardView(func() s.Color {
					if lit() {
						return d.Tones.Secondary
					}
					return d.Tones.Tertiary
				})
				d.number(id, kit.WeightMedium)
			})
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			live.From(turn, func(it agentproto.QueuedTurn) {
				d.badges(it)
				userMessage{look: d.look, Pv: d.Pv, At: d.AgentMessageLocation(d.Blk.ID, d.Root), PicturesInText: true, Item: &AgentRenderItem{
					UIKey: "queued-message-" + d.Blk.ID + "-" + id, Text: it.Prompt, Attachments: it.Attachments, Media: it.Media, Skills: it.Skills, Mentions: it.Mentions,
				}}.render()
			})
		})
	})
}

// number is the place of a message in the queue.
func (d queueDeck) number(id string, weight s.Weight) {
	ui.Text(live.Of(func() string { return fmt.Sprintf("#%d", d.at(id)+1) })).Style(s.Font(d.Host.MonoFontFamily()), s.FontSize(kit.FontCaption), s.FontWeight(weight),
		s.TextColor(d.Tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
}

// badges tell of a message that a schedule sent, and of one for a new start.
func (d queueDeck) badges(it agentproto.QueuedTurn) {
	if it.ScheduledTaskID == "" && !it.FreshContext {
		return
	}
	pill := s.Of(s.Padding(1, 6), s.Radius(99), s.Gap(4), s.MaxWidth(s.Percent(100)))
	ui.Row().Style(s.Wrap(true), s.Gap(4)).Children(func() {
		if it.ScheduledTaskID != "" {
			ui.Row().Style(pill, s.Background(d.P.Accent.Alpha(.12))).Children(func() {
				if !d.form.Phone {
					kit.TdAutomateIcon.StandardView(d.P.Accent).Style(s.NoShrink(true))
				}
				d.label(textPlace{Block: d.Blk.ID, Root: d.Root}, live.Of(func() string {
					return kit.FirstNonEmptyString(d.Host.ScheduledTasks().TaskTitleByID(d.Blk.SessionID, it.ScheduledTaskID), d.Tx.SchedTaskPromptBadge())
				}), d.P.Accent, s.Shrink(1), s.MaxWidth(kit.MapBoolFloat(d.form.Phone, 160, 180)))
			})
		}
		if it.FreshContext {
			ui.Row().Style(pill, s.Background(d.P.Text.Alpha(.08))).Children(func() {
				ui.Text(d.Tx.SchedTaskFreshContextBadge()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(d.Tones.Secondary), s.SingleLine(true))
			})
		}
	})
}
