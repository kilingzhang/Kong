package room

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// MemberLineArgs place the room line at the top of a member's own session.
type MemberLineArgs struct {
	Palette   kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	BlockID   string
	SessionID string
}

// memberLine is what the line says.
type memberLine struct {
	room, head, what, open string
	look                   agentproto.BotAvatar
}

func (ctrl *Controller) memberLineOf(args MemberLineArgs) (l memberLine) {
	e, m, ok := ctrl.host.Rooms().ForSession(args.SessionID)
	if !ok {
		return l
	}
	tx, home, ended := args.Tx, e.Home == args.SessionID, e.State == agentproto.RoomStateEnded
	l = memberLine{room: e.Key, look: lookOf(e, m.ID), open: tx.RoomOpenRoom()}
	if home && !ended {
		l.open = tx.RoomBackToGroup()
	}
	if home && ended {
		// The chat the hive grew in is the hive: once it ended, the line says so
		// instead of naming the chat inside itself.
		l.head, l.what = tx.RoomEndedLine(), firstLine(e.Conclusion)
		return l
	}
	l.head = tx.RoomMemberOfFmt(kit.FirstNonEmptyString(ctrl.title(e), tx.RoomOpenTitle()))
	l.what = ctrl.memberStatus(e, m, tx)
	if !e.Live() && !m.Left {
		// The chat that opened the room hears how it came out (hive.md 7.3).
		if first := firstLine(e.Conclusion); first != "" {
			l.what += ": " + first
		}
	}
	return l
}

// RenderMemberLine names the room a session is a member of and what it does
// there, with a way into the room (docs/specs/hive.md 7.3). A session in no
// room draws nothing.
func (ctrl *Controller) RenderMemberLine(args MemberLineArgs) {
	live.From(func() memberLine { return ctrl.memberLineOf(args) }, func(l memberLine) {
		if l.room == "" {
			return
		}
		ui.Column().Key("room-member-line-"+args.BlockID).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Background(args.Tones.CardBg.Alpha(.55))).Children(func() {
			ctrl.memberLineRow(args, l)
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(args.Tones.CardBorder))
		})
	})
}

func (ctrl *Controller) memberStatus(e *agentchat.RoomEntry, mem agentproto.RoomMember, tx locales.Messages) string {
	switch {
	case mem.Left:
		return tx.RoomMemberLeft()
	case e.State == agentproto.RoomStateEnded:
		return tx.RoomStateEnded()
	case !e.Live():
		return tx.RoomStateFinished()
	}
	return ctrl.glimpse(e, tx).activityOf(mem).text
}

// glimpse is a room as it is now, for a word about it.
func (ctrl *Controller) glimpse(e *agentchat.RoomEntry, tx locales.Messages) *view {
	now := live.Just(e)
	return &view{ctrl: ctrl, tx: tx, e: now, now: ctrl.now, names: names{e: now, tx: tx}}
}

func (ctrl *Controller) memberLineRow(args MemberLineArgs, l memberLine) {
	p := args.Palette
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(6, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
		// The member's chat wears its character, as its words in the hive do.
		kit.RenderHiveFace(kit.BotFace{BotAvatar: l.look, ID: "line" + args.BlockID, Still: true}, 18)
		ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center)).Children(func() {
			ui.Text(l.head).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.NoShrink(true), s.MaxWidth(240))
			if l.what != "" {
				ui.Text("· "+l.what).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(2), s.MinWidth(0))
			}
		})
		ui.ButtonBase().Key("room-member-open-"+args.BlockID).Style(s.Padding(3, 9), s.Radius(7), s.NoShrink(true), s.Background(p.Accent.Alpha(.1)), kit.Hovered(s.Background(p.Accent.Alpha(.14))), s.Pressed(s.Background(p.Accent.Alpha(.2)))).Label(l.open).Children(func() {
			ui.Text(l.open).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
		}).OnClick(func() { ctrl.host.OpenRoom(l.room) })
	})
}
