package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// eventsDeck shows the notices that wait until the agent is done, as of another
// chat that is through with its work, over the text of the box. They are no
// messages of the user: nobody changes them, but one can go at once, or never.
type eventsDeck struct {
	composer
	form eventsForm
	fold *eventsFold
}

// eventsForm is what the deck is laid out for.
type eventsForm struct {
	Phone bool
	// Folds says that there is little room, where the deck is one line until
	// the user opens it, and Folded that it is.
	Folds, Folded, Keyboard bool
}

// eventsFold is what the user opened in the deck of a pane.
type eventsFold struct {
	open bool
	// read are the notices whose text shows, by their ID.
	read     map[string]bool
	keyboard bool
}

func (b composer) events() []agentproto.PendingSystemEvent { return b.Sv.Sched.PendingSystemEvents }

func (b composer) systemEventsDeck() {
	live.Show(func() bool { return len(b.events()) > 0 }, func() {
		fold := live.Keep[eventsFold]("sys-events-" + b.Blk.ID)
		live.Sync(func() {
			if up := b.now.View.KeyboardOpen; up != fold.keyboard {
				fold.open, fold.keyboard = fold.open && !up, up
			}
		})
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Background(b.surf().SegmentTrackBg.Alpha(kit.MapBoolFloat(b.T.Dark, .45, .55)))).Children(func() {
			live.From(func() eventsForm {
				vp := b.now.View
				f := eventsForm{Phone: vp.DockedComposer && vp.IsCompactOrShort(), Keyboard: vp.KeyboardOpen}
				f.Folds = f.Phone && (vp.KeyboardOpen || vp.IsShort())
				f.Folded = f.Folds && !fold.open
				return f
			}, func(f eventsForm) {
				d := eventsDeck{composer: b, form: f, fold: fold}
				if f.Folded {
					d.bar()
				} else {
					d.list()
				}
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(.5), s.Background(b.Tones.CardBorder))
		})
	})
}

// title names what waits. Where a member of a hive only waits for the others, it
// says so, and needs no hint.
func (d eventsDeck) title() (title, hint string) {
	events := d.events()
	if title := d.roomWaitingTitle(events); title != "" {
		return title, ""
	}
	return d.Tx.SysNotifPendingDeckTitle(len(events)), d.Tx.SysNotifPendingDeckHint()
}

func (d eventsDeck) roomWaitingTitle(events []agentproto.PendingSystemEvent) string {
	for _, ev := range events {
		if ev.Kind != agentproto.TurnItemSourceRoomWake {
			return ""
		}
	}
	name := d.Host.RoomMemberName(d.Blk.SessionID)
	if name == "" {
		return ""
	}
	return d.Tx.RoomWakesWaitingFmt(name, len(events))
}

func (d eventsDeck) place() textPlace { return textPlace{Block: d.Blk.ID, Root: d.Root} }

func (d eventsDeck) opens(open bool) {
	kit.PlayTouchHapticSelection()
	d.fold.open = open
}

// eventWords is how a notice reads.
type eventWords struct{ Label, Badge, About, Status, Body string }

func (d eventsDeck) words(ev agentproto.PendingSystemEvent) eventWords {
	w := eventWords{Status: kit.FirstNonEmptyString(ev.Status, agentproto.SubagentStatusCompleted), Body: strings.TrimSpace(citation.PromptDisplayText(ev.Body))}
	w.Label, w.Badge, w.About = companionui.SystemEventNotificationLabel(d.Tx, &companionui.RenderItem{
		Source: ev.Kind, Status: w.Status, Text: ev.Title, Query: ev.SourceSessionID, Cwd: ev.Detail, Output: ev.Body,
	})
	return w
}

// bar is the folded deck of a phone.
func (d eventsDeck) bar() {
	title := live.Of(func() string { title, _ := d.title(); return title })
	btn := ui.ButtonBase().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(kit.MapBoolFloat(d.form.Keyboard, 36, 40)), s.Padding(0, 10), s.Gap(6), s.Justify(s.Start)).
		Label(title).KeepFocus().OnClick(func() { d.opens(true) })
	kit.ApplyTouchPressScale(btn, .98, kit.MotionContextDisabled())
	btn.Children(func() {
		d.waitsDot()
		ui.Text(title).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(d.P.Text), s.SingleLine(true), s.NoShrink(true))
		live.From(func() string {
			if events := d.events(); len(events) > 0 {
				return d.words(events[0]).Label
			}
			return ""
		}, func(label string) {
			if label == "" {
				ui.Box().Style(s.Grow(1))
				return
			}
			ui.Text("·").Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
			d.label(d.place(), live.Just(label), d.Tones.Secondary, s.Grow(1), s.Shrink(1), s.MinWidth(0))
		})
		kit.RenderDisclosureChevron(11, .85, 90, d.Tones.Secondary)
	})
}

// most is how high the list gets.
func (d eventsDeck) most() float32 {
	room := d.listRoom()
	switch {
	case !d.form.Phone:
		return max(56, min(140, room*.22))
	case d.form.Keyboard:
		return max(48, min(88, max(0, room-90)*.22))
	}
	return max(64, min(116, room*.20))
}

func (d eventsDeck) list() {
	pad := s.Padding(7, 12)
	if d.form.Phone {
		pad = s.Padding(5, 10)
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), pad, s.Gap(4)).Children(func() {
		title := live.Of(func() string { title, _ := d.title(); return title })
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
			d.waitsDot()
			ui.Text(title).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(d.Tones.Secondary), s.SingleLine(true), s.NoShrink(true))
			ui.Box().Style(s.Grow(1), s.MinWidth(4))
			ui.Text(live.Of(func() string { _, hint := d.title(); return hint })).Style(s.FontSize(kit.FontCaption), s.TextColor(d.Tones.Tertiary), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			if d.form.Folds {
				btn := ui.ButtonBase().Style(s.Width(34), s.Height(30), s.Radius(8), s.NoShrink(true), s.Background(d.surf().PopoverBg), s.BorderWidth(.5), s.BorderColor(d.Tones.CardBorder)).
					Label(title).KeepFocus().OnClick(func() { d.opens(false) })
				kit.ApplyTouchPressScale(btn, .93, kit.MotionContextDisabled())
				btn.Children(func() { kit.RenderDisclosureChevron(11, .85, -90, d.Tones.Secondary) })
			}
		})
		ui.ScrollView().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(live.Of(d.most)), s.Gap(4)).Children(func() {
			live.Each(d.events, func(ev agentproto.PendingSystemEvent) string { return ev.ID }, func(id string, ev func() agentproto.PendingSystemEvent) {
				live.From(ev, d.event)
			})
		})
	})
}

// event is a notice in the list.
func (d eventsDeck) event(ev agentproto.PendingSystemEvent) {
	if ev.Kind == agentproto.TurnItemSourceRoomWake {
		d.Host.RenderRoomWakeRow(RoomWakeRowOpts{
			Palette: d.P, Tones: d.Tones, Tx: d.Tx, SessionID: d.Blk.SessionID, Key: "pending-" + d.Blk.ID + "-" + ev.ID,
			Detail: ev.Detail, Time: live.Just(""), AtMs: live.Just(ev.CreatedAtMs), Plain: true,
		})
		return
	}
	w := d.words(ev)
	reads := live.Of(func() bool { return w.Body != "" && d.fold.read[ev.ID] })
	card := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Radius(8), s.Padding(5, 8), s.Gap(5), s.Background(d.Tones.CardBg.Alpha(.62)), s.BorderWidth(.5), s.BorderColor(d.Tones.CardBorder))
	if w.About != "" {
		card.Tooltip(agentproto.CleanSubagentResultPreview(w.About, 0))
	}
	card.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
			kit.RenderStatusDot(6, companionui.SubagentStatusTone(d.P, d.Tones, w.Status))
			d.label(d.place(), live.Just(w.Label), d.Tones.Secondary, s.Grow(1), s.Shrink(1), s.MinWidth(0))
			if w.Badge != "" {
				ui.Box().Style(s.Padding(1, 6), s.Radius(99), s.Background(d.P.Hover), s.NoShrink(true)).Children(func() {
					ui.Text(w.Badge).Style(s.FontSize(kit.FontCaption), s.TextColor(d.Tones.Tertiary), s.SingleLine(true))
				})
			}
			d.eventActs(ev, w, reads)
		})
		live.Show(reads, func() {
			ui.ScrollView().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(120)).Children(func() {
				ui.Box().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(6, 8), s.Radius(6), s.Background(d.P.Canvas.Alpha(.65)), s.BorderWidth(.5), s.BorderColor(d.Tones.CardBorder)).Children(func() {
					d.RenderAgentMarkdown(AgentMarkdownRenderOpts{BlockID: d.Blk.ID, ProjectRoot: d.Root, Source: live.Just(w.Body), Style: AgentMarkdownChatStyle, Tone: d.Tones.Secondary})
				})
			})
		})
	})
}

// eventActs are what can be done with a notice.
func (d eventsDeck) eventActs(ev agentproto.PendingSystemEvent, w eventWords, reads func() bool) {
	tx, p := d.Tx, d.P
	// One that is on its way to the agent, or out, takes no other press.
	busy := live.Of(func() bool { return d.Sv.Sched.QueueOpInFlight[ev.ID] })
	act := eventAct{Ground: p.Hover, Tone: d.Tones.Secondary, Weight: kit.WeightMedium, PadX: 7}
	if ev.CanRemove {
		rm := act
		rm.Lit, rm.LitTone = p.DangerContainer, p.DangerOnContainer
		d.eventAct(live.Just(tx.SysNotifDelete()), rm, func() {
			kit.PlayTouchHapticWarning()
			d.agentRemoveSystemEvent(d.Blk.SessionID, ev.ID)
		}).Tooltip(tx.SysNotifDeleteTooltip()).Disabled(busy)
	}
	if ev.CanSteer {
		steer := act
		steer.Lit, steer.LitTone = p.Accent, p.AccentOnSolid
		named := func(running, idle string) func() string {
			return live.Of(func() string {
				if d.now.Running {
					return running
				}
				return idle
			})
		}
		d.eventAct(named(tx.AgentSteerButton(), tx.AgentQueueSendNowButton()), steer, func() {
			kit.PlayTouchHapticMedium()
			d.agentSteerSystemEvent(d.Blk.ID, d.Blk.SessionID, ev.ID)
		}).Tooltip(named(tx.AgentSteerTooltip(), tx.AgentQueueSendNowTooltip())).Disabled(busy)
	}
	if chat := strings.TrimSpace(ev.SourceSessionID); chat != "" {
		open := act
		open.Ground, open.Tone = p.Accent.Alpha(.12), p.Accent
		d.eventAct(live.Just(tx.SysNotifOpenSession()), open, func() {
			owner, _ := kit.SplitServerEntityID(d.Blk.SessionID)
			d.OpenLinkedSession(owner, chat, d.Blk.ID)
		})
	}
	if w.Body != "" {
		read := act
		read.Weight, read.PadX = kit.WeightRegular, 6
		d.eventAct(func() string {
			if reads() {
				return tx.SysNotifHideDetails()
			}
			return tx.SysNotifShowDetails()
		}, read, func() {
			if d.fold.read == nil {
				d.fold.read = map[string]bool{}
			}
			d.fold.read[ev.ID] = !d.fold.read[ev.ID]
		})
	}
}

// eventAct is how a button of a notice looks, at rest and, with Lit, under the
// pointer.
type eventAct struct {
	Ground, Tone, Lit, LitTone s.Color
	Weight                     s.Weight
	PadX                       float32
}

func (d eventsDeck) eventAct(label func() string, look eventAct, run func()) ui.Element {
	btn := ui.ButtonBase().Style(s.Padding(2, look.PadX), s.Radius(6), s.NoShrink(true), s.Background(look.Ground)).Label(label).KeepFocus().OnClick(run)
	lit := func() bool { return false }
	if look.Lit != (s.Color{}) {
		btn.Style(kit.Hovered(s.Background(look.Lit)), s.Pressed(s.Background(look.Lit)), s.Disabled(s.Background(look.Ground)))
		kit.ApplyHoverColorTransition(btn)
		over, down := kit.Over(btn), kit.Down(btn)
		lit = func() bool { return over() || down() }
	}
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(look.Weight), s.SingleLine(true), s.TextColor(func() s.Color {
			if lit() {
				return look.LitTone
			}
			return look.Tone
		}))
	})
	return btn
}
