package room

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// OverviewArgs place a room's card body in the session overview.
type OverviewArgs struct {
	Theme         *ui.Theme
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	RoomKey       string
	Width, Height float32
}

// RenderOverview is the body of a room's card in the session overview: what
// waits on the person, what each member does now, and how far the tasks got
// (docs/specs/hive.md 7.5). The card itself opens the room, so nothing here
// takes a click.
func (ctrl *Controller) RenderOverview(c *ui.Context, args OverviewArgs) {
	e, ok := ctrl.host.Rooms().Room(args.RoomKey)
	if !ok {
		return
	}
	p, tx := args.Palette, args.Tx
	v := &view{ctrl: ctrl, p: p, tx: tx, tones: args.Tones, e: e, now: ctrl.now(), names: names{e: e, tx: tx},
		args: Args{Theme: args.Theme, Palette: p, Tx: tx, BlockID: "overview-" + e.Key, RoomKey: e.Key, PaneW: args.Width}}
	ui.Column(c.Key("room-overview-"+e.Key)).Width(args.Width).Height(args.Height).Padding(10, 12).Gap(3).Clip().Children(func() {
		v.glance(c, 12, 0)
	})
}

// glance is how a room goes at a glance: what waits on the person, what each
// member does now, and how far the tasks got. maxMembers > 0 keeps the
// member lines to that many.
func (v *view) glance(c *ui.Context, size float32, maxMembers int) {
	p, tx, e := v.p, v.tx, v.e
	for _, line := range v.overviewWaiting() {
		ui.Row(c).FillWidth().MinHeight(size + 10).Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(p.Accent)
			ui.Text(c, line).FontSize(size).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		})
	}
	for i, m := range v.activeMembers() {
		if maxMembers > 0 && i == maxMembers {
			break
		}
		a := v.activityOf(m)
		if !e.Live() {
			a.text, a.since, a.quiet, a.warn = tx.RoomActivityDoneFmt(m.Done), 0, 0, false
			switch {
			case m.ID == e.Reviewer:
				a.text = tx.RoomActivityReviewed()
			case m.Done == 0:
				a.text = tx.RoomActivityNoTasks()
			}
		}
		ui.Row(c.Key("room-glance-member-" + v.args.BlockID + "-" + m.ID)).FillWidth().Height(size + 14).Gap(7).AlignItems(ui.Center).Children(func() {
			v.avatar(c, m, size+6, false)
			ui.Text(c, m.Name).FontSize(size).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
			v.activityText(c, a, true)
		})
	}
	if total := len(e.Tasks); total > 0 {
		done := e.DoneCount()
		ui.Row(c).FillWidth().Height(24).Gap(8).AlignItems(ui.Center).Margin(4, 0, 0, 0).Children(func() {
			track := ui.Box(c).Grow(1).Height(4).Radius(2).Background(p.Border).Clip()
			track.Children(func() {
				ui.Box(c).WidthPercent(float32(done) * 100 / float32(total)).FillHeight().Radius(2).Background(p.Success)
			})
			ui.Text(c, tx.RoomTasksProgressFmt(strconv.Itoa(done), strconv.Itoa(total))).FontSize(size - 1).TextColor(p.Muted).SingleLine().Shrink(0)
		})
	}
}

// WaitingLines are one-line forms of what in a room waits on the person,
// the same things Waiting on you shows above the room's composer.
func (ctrl *Controller) WaitingLines(e *agentchat.RoomEntry, tx locales.Messages) []string {
	v := &view{ctrl: ctrl, tx: tx, e: e, names: names{e: e, tx: tx}}
	return v.overviewWaiting()
}

func (v *view) overviewWaiting() []string {
	e, tx := v.e, v.tx
	var out []string
	if e.State == agentproto.RoomStatePaused {
		if e.PausedBy == agentproto.RoomAuthorPerson {
			out = append(out, tx.RoomPausedByYou())
		} else {
			out = append(out, tx.RoomPausedByFmt(v.names.of(e.PausedBy)))
		}
	}
	if !e.Live() {
		return out
	}
	for _, t := range e.Tasks {
		if t.State != agentproto.RoomTaskAsking || strings.TrimSpace(t.Question) == "" {
			continue
		}
		if m, ok := e.Member(t.Holder); ok {
			out = append(out, tx.RoomMemberAsksFmt(m.Name, t.Title))
		} else {
			out = append(out, tx.RoomAsksYouFmt(t.Title))
		}
	}
	for _, m := range v.activeMembers() {
		sess, ok := v.ctrl.host.FindSession(m.SessionID)
		switch {
		case m.Trouble != "":
			out = append(out, tx.RoomMemberStoppedFmt(m.Name, m.Trouble))
		case ok && sess.PendingApprovalCount > 0:
			out = append(out, tx.RoomMemberApprovalFmt(m.Name))
		}
	}
	for _, t := range e.Tasks {
		if t.Waiting && t.State == agentproto.RoomTaskOpen {
			out = append(out, tx.RoomWaitsFmt(t.Title))
		}
	}
	return out
}
