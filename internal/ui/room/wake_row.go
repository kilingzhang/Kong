package room

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// WakeRowArgs place the row of one room wake in a member's own chat.
type WakeRowArgs struct {
	Palette kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	// SessionID is the member's own session, which names its room.
	SessionID string
	Key       string
	// Detail is the wake's system event detail (agentproto.RoomWakeNote).
	Detail string
	Time   func() string
	// AtMs is when the wake came, which finds what it came from.
	AtMs func() int64
	// Plain drops the row's card, for a list that has its own surface.
	Plain bool
}

// woken is who woke a member and what they said.
type woken struct {
	from, who, text string
	// look is the character of the member it was, if any.
	look *agentproto.BotAvatar
	// room is where it came from, "" when it is not known here.
	room string
}

func (ctrl *Controller) wokenBy(a WakeRowArgs) woken {
	from, who, text := kit.RoomWakeWords(a.Tx, a.Detail)
	w := woken{from: from, who: who, text: text}
	e, _, ok := ctrl.host.Rooms().ForSession(a.SessionID)
	if !ok {
		return w
	}
	w.room = e.Key
	for _, m := range e.Members {
		if m.SessionID == a.SessionID && from != agentproto.RoomWakeFromKong {
			// The chat is the member's own: "@its name" at the start says nothing.
			w.text = strings.TrimSpace(leadingMention(w.text, m.Name))
		}
		if m.Name == from && w.look == nil {
			look := lookOf(e, m.ID)
			w.look = &look
		}
	}
	return w
}

// RenderWakeRow shows who woke a member and what they said, or for Kong
// why, as one row with the sender's character and name (docs/specs/hive.md 7.4).
// The row opens to the whole line when it does not fit.
func (ctrl *Controller) RenderWakeRow(a WakeRowArgs) {
	p, tones := a.Palette, a.Tones
	open := live.Of(func() bool { return ctrl.wakeOpen[a.Key] })
	box := ui.Column().Key("room-wake-box-"+a.Key).Style(style.Width(style.Fill), style.MinWidth(0))
	pad := style.Padding(3, 0)
	if !a.Plain {
		box.Style(style.Radius(10), style.Background(tones.CardBg.Alpha(.45)), style.BorderWidth(.5), style.BorderColor(tones.CardBorder))
		pad = style.Of(style.Padding(6, 10), style.Radius(10), kit.Hovered(style.Background(p.Hover)))
	}
	box.Children(func() {
		live.From(func() woken { return ctrl.wokenBy(a) }, func(w woken) {
			row := ui.ButtonBase().Key("room-wake-"+a.Key).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8), style.Align(style.Start), style.Justify(style.Start), pad).
				Label(a.Tx.RoomWakeLabelFmt(w.who, w.text)).Expanded(open)
			row.Children(func() {
				ui.Box().Style(style.NoShrink(true), style.Margin(1, 0, 0, 0)).Children(func() { ctrl.senderAvatar(p, w, 18) })
				ui.Text(w.who).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.NoShrink(true), style.MaxWidth(160))
				ui.Text(w.text).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.Grow(1), style.Shrink(1), style.MinWidth(0),
					style.When(func() bool { return !open() }, style.SingleLine(true), style.Ellipsis("…")))
				live.Show(func() bool { return a.Time() != "" }, func() {
					ui.Text(live.Of(a.Time)).Style(style.FontSize(kit.FontCaption), style.FontFeatures("tnum"), style.TextColor(tones.Tertiary), style.SingleLine(true), style.NoShrink(true))
				})
			})
			row.OnClick(func() { ctrl.wakeOpen[a.Key] = !ctrl.wakeOpen[a.Key] })
			if w.room != "" {
				live.Show(open, func() { ctrl.wakeRoomLink(a, w.room) })
			}
		})
	})
}

// wakeRoomLink goes from an opened wake row to what it came from in the room.
func (ctrl *Controller) wakeRoomLink(a WakeRowArgs, room string) {
	indent := float32(36)
	if a.Plain {
		indent = 26
	}
	label, tone := a.Tx.RoomViewInRoom(), a.Palette.Accent
	ui.ButtonBase().Key("room-wake-show-"+a.Key).Style(style.AlignSelf(style.Start), style.Margin(0, 0, 4, indent), style.Padding(2, 0), style.TextColor(tone), kit.Hovered(style.TextColor(tone.Alpha(.8)))).Label(label).Children(func() {
		ui.Text(label).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium))
	}).OnClick(func() {
		// A detail Kong cannot read still finds the moment, by its time.
		note, _ := agentproto.ParseRoomWakeDetail(a.Detail)
		atMs := a.AtMs()
		ctrl.ShowRecord(room, func(e *agentchat.RoomEntry) int64 { return wakeRecord(e, note, atMs) })
		ctrl.host.OpenRoom(room)
	})
}

// senderAvatar is a member's character, the person's picture, or Kong's
// sign for Kong's own wakes.
func (ctrl *Controller) senderAvatar(p kit.Palette, w woken, size float32) {
	disc := func(attrs ...style.Attr) ui.Element {
		return ui.Box().Style(style.Width(size), style.Height(size), style.Radius(size/2), style.Align(style.Center), style.Justify(style.Center), style.Background(p.SurfaceSubtle)).Style(attrs...)
	}
	switch {
	case w.from == agentproto.RoomWakeFromKong:
		disc(style.BorderWidth(.5), style.BorderColor(p.Border)).Children(func() { kit.AgentCollabIcon.View(size*.56, p.Muted) })
	case w.from == agentproto.RoomAuthorPerson:
		live.From(ctrl.host.UserPicture, func(u kit.UserPicture) { kit.RenderUserPicture(u, size) })
	case w.look != nil:
		kit.RenderHiveFace(kit.BotFace{BotAvatar: *w.look, Still: true}, size)
	default:
		disc().Children(func() {
			ui.Text(firstRune(w.who)).Style(style.FontSize(size*.5), style.FontWeight(kit.WeightStrong), style.TextColor(p.Muted), style.SingleLine(true))
		})
	}
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return ""
}
