package room

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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

// RenderMemberLine names the room a session is a member of and what it does
// there, with a way into the room (docs/specs/hive.md 7.3). A session in no
// room draws nothing.
func (ctrl *Controller) RenderMemberLine(c *ui.Context, args MemberLineArgs) {
	e, mem, ok := ctrl.host.Rooms().ForSession(args.SessionID)
	if !ok {
		return
	}
	tx := args.Tx
	what := ctrl.memberStatus(e, mem, tx)
	// The chat that opened the room hears how it came out (hive.md 7.3).
	if !e.Live() && !mem.Left {
		if first := firstLine(e.Conclusion); first != "" {
			what += ": " + first
		}
	}
	head := tx.RoomMemberOfFmt(kit.FirstNonEmptyString(ctrl.title(e), tx.RoomOpenTitle()))
	// The chat the hive grew in is the hive: once it ended, the line says so
	// instead of naming the chat inside itself.
	if e.Home == args.SessionID && e.State == agentproto.RoomStateEnded {
		head, what = tx.RoomEndedLine(), firstLine(e.Conclusion)
	}
	line := ui.Column(c.Key("room-member-line-" + args.BlockID)).FillWidth().MinWidth(0).Shrink(0).Background(args.Tones.CardBg.Alpha(.55))
	line.Children(func() {
		open := tx.RoomOpenRoom()
		if e.Home == args.SessionID && e.State != agentproto.RoomStateEnded {
			open = tx.RoomBackToGroup()
		}
		ctrl.memberLineRow(c, args, e, mem, head, what, open)
		ui.Box(c).FillWidth().Height(1).Background(args.Tones.CardBorder)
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
	v := &view{ctrl: ctrl, tx: tx, e: e, now: ctrl.now(), names: names{e: e, tx: tx}}
	return v.activityOf(mem).text
}

func (ctrl *Controller) memberLineRow(c *ui.Context, args MemberLineArgs, e *agentchat.RoomEntry, mem agentproto.RoomMember, head, what, label string) {
	p := args.Palette
	ui.Row(c).FillWidth().MinWidth(0).Padding(6, 16).Gap(8).AlignItems(ui.Center).Children(func() {
		// The member's chat wears its character, as its words in the hive do.
		kit.RenderHiveFace(c, kit.BotFace{BotAvatar: lookOf(e, mem.ID), ID: "line" + args.BlockID, Still: true}, 18)
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, head).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(0).MaxWidth(240)
			if what != "" {
				ui.Text(c, "· "+what).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
			}
		})
		open := ui.ButtonBase(c.Key("room-member-open-"+args.BlockID)).Padding(3, 9).Radius(7).Shrink(0).Label(label)
		tone := p.Accent
		switch {
		case open.Pressed():
			open.Background(p.Accent.Alpha(.2))
		case kit.TouchHover(c, open):
			open.Background(p.Accent.Alpha(.14))
		default:
			open.Background(p.Accent.Alpha(.1))
		}
		open.Children(func() {
			ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine()
		})
		open.OnClick(func() { ctrl.host.OpenRoom(e.Key) })
	})
}
