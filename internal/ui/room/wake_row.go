package room

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// WakeRowArgs place the row of one room wake in a member's own chat.
type WakeRowArgs struct {
	Palette kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	Dark    bool
	// SessionID is the member's own session, which names its room.
	SessionID string
	Key       string
	// Detail is the wake's system event detail (agentproto.RoomWakeNote).
	Detail string
	Time   string
	// AtMs is when the wake came, which finds what it came from.
	AtMs int64
	// Plain drops the row's card, for a list that has its own surface.
	Plain bool
}

// RenderWakeRow shows who woke a member and what they said, or for Kong
// why, as one row with the sender's logo and name (docs/specs/hive.md 7.4).
// The row opens to the whole line when it does not fit.
func (ctrl *Controller) RenderWakeRow(c *ui.Context, a WakeRowArgs) {
	p, tones := a.Palette, a.Tones
	from, who, text := kit.RoomWakeWords(a.Tx, a.Detail)
	if from != agentproto.RoomWakeFromKong {
		// The chat is the member's own: "@its name" at the start says nothing.
		if e, _, ok := ctrl.host.Rooms().ForSession(a.SessionID); ok {
			for _, m := range e.Members {
				if m.SessionID == a.SessionID {
					text = strings.TrimSpace(leadingMention(text, m.Name))
				}
			}
		}
	}
	if ctrl.wakeOpen == nil {
		ctrl.wakeOpen = map[string]bool{}
	}
	open := ctrl.wakeOpen[a.Key]
	box := ui.Column(c.Key("room-wake-box-" + a.Key)).FillWidth().MinWidth(0)
	if !a.Plain {
		box.Radius(10).Background(tones.CardBg.Alpha(.45)).Border(.5, tones.CardBorder)
	}
	box.Children(func() {
		row := ui.ButtonBase(c.Key("room-wake-" + a.Key)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Start).Justify(ui.Start).
			Label(a.Tx.RoomWakeLabelFmt(who, text)).Expanded(open)
		if a.Plain {
			row.Padding(3, 0)
		} else {
			row.Padding(6, 10).Radius(10)
			if kit.TouchHover(c, row) {
				row.Background(p.Hover)
			}
		}
		row.Children(func() {
			ui.Box(c).Shrink(0).MarginTop(1).Children(func() { ctrl.senderAvatar(c, a, from, who, 18) })
			ui.Text(c, who).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0).MaxWidth(160)
			body := ui.Text(c, text).FontSize(kit.FontBody).TextColor(p.Text).Grow(1).Shrink(1).MinWidth(0)
			if !open {
				body.SingleLine().Ellipsis("…")
			}
			if a.Time != "" {
				ui.Text(c, a.Time).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
		})
		key := a.Key
		row.OnClick(func() { ctrl.wakeOpen[key] = !ctrl.wakeOpen[key] })
		if open {
			ctrl.wakeRoomLink(c, a)
		}
	})
}

// wakeRoomLink goes from an opened wake row to what it came from in the room.
func (ctrl *Controller) wakeRoomLink(c *ui.Context, a WakeRowArgs) {
	e, _, ok := ctrl.host.Rooms().ForSession(a.SessionID)
	if !ok {
		return
	}
	indent := float32(36)
	if a.Plain {
		indent = 26
	}
	label := a.Tx.RoomViewInRoom()
	link := ui.ButtonBase(c.Key("room-wake-show-"+a.Key)).AlignSelf(ui.Start).Margin(0, 0, 4, indent).Padding(2, 0).Label(label)
	tone := a.Palette.Accent
	if kit.TouchHover(c, link) {
		tone = a.Palette.Accent.Alpha(.8)
	}
	link.Children(func() { ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tone) })
	link.OnClick(func() {
		// A detail Kong cannot read still finds the moment, by its time.
		note, _ := agentproto.ParseRoomWakeDetail(a.Detail)
		roomKey, atMs := e.Key, a.AtMs
		ctrl.ShowRecord(roomKey, func(room *agentchat.RoomEntry) int64 { return wakeRecord(room, note, atMs) })
		ctrl.host.OpenRoom(roomKey)
	})
}

// senderAvatar is a member's agent logo, the person's initial, or Kong's
// sign for Kong's own wakes.
func (ctrl *Controller) senderAvatar(c *ui.Context, a WakeRowArgs, from, who string, size float32) {
	p := a.Palette
	switch from {
	case agentproto.RoomWakeFromKong:
		ui.Box(c).Size(size, size).Radius(size/2).Center().Background(p.SurfaceSubtle).Border(.5, p.Border).Children(func() {
			kit.AgentCollabIcon.View(c, size*.56, p.Muted)
		})
		return
	case agentproto.RoomAuthorPerson:
		ui.Box(c).Size(size, size).Radius(size / 2).Center().Background(p.Muted.Alpha(.22)).Children(func() {
			ui.Text(c, firstRune(who)).FontSize(size * .5).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		})
		return
	}
	if e, _, ok := ctrl.host.Rooms().ForSession(a.SessionID); ok {
		for _, m := range e.Members {
			if m.Name == from {
				tint := kit.EngineBrandColor(m.Agent, a.Dark, p.Accent, true, false)
				ui.Box(c).Size(size, size).Radius(size / 2).Center().Background(p.Canvas.Mix(tint, .16)).Children(func() {
					kit.EngineBrandIcon(m.Agent).View(c, kit.EngineBrandOpticalSize(m.Agent, size*.52), tint)
				})
				return
			}
		}
	}
	ui.Box(c).Size(size, size).Radius(size / 2).Center().Background(p.SurfaceSubtle).Children(func() {
		ui.Text(c, firstRune(who)).FontSize(size * .5).FontWeight(kit.WeightStrong).TextColor(p.Muted).SingleLine()
	})
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return ""
}
