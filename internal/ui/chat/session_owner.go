package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SessionOwnerLink is what a chat works for, to name it and to go there
// (docs/specs/session-list.md 3).
type SessionOwnerLink struct {
	// Kind is one of the owners in agentproto, never the user.
	Kind string
	// Name is empty when the app cannot see it.
	Name string
	// Away is the computer it is on when that one cannot be reached.
	Away string
	// Face is the picture of a Bot.
	Face *kit.BotFace
	// Open goes there, nil when there is nothing to open.
	Open func()
}

// maxOwnerSteps is how many owners up a chat is followed.
const maxOwnerSteps = 32

// AgentSessionOwner finds what a chat works for: the topmost one, when helpers
// have helpers. It is false for a chat of the user's own.
func (a *Controller) AgentSessionOwner(tx locales.Messages, sess agentproto.Session) (SessionOwnerLink, bool) {
	owner := agentproto.OwnerOf(&sess)
	if owner.Kind == agentproto.OwnerUser {
		return SessionOwnerLink{}, false
	}
	at := sess
	for range maxOwnerSteps {
		if owner.Kind != agentproto.OwnerSession {
			break
		}
		next, ok := a.AgentFindSessionAny(owner.ID)
		if !ok {
			return a.ownerNotSeen(owner), true
		}
		at = next
		if owner = agentproto.OwnerOf(&at); agentproto.InUserList(&at) || at.IsBotChat() {
			return a.ownerChat(tx, at), true
		}
	}
	server := kit.AgentSessionServerID(at)
	link := SessionOwnerLink{Kind: owner.Kind}
	switch owner.Kind {
	case agentproto.OwnerSchedule:
		if task, ok := a.Host.ScheduledTasks().TaskByID(at.ID, owner.ID); ok {
			link.Name = strings.TrimSpace(AgentSessionTitleText(task.Title))
			link.Open = func() { a.Host.ScheduledTasks().Open(task.ServerID, task.ID) }
		}
	case agentproto.OwnerFlow:
		if run, ok := a.Host.Flows().Get(owner.ID); ok {
			link.Name = kit.FlowWord(tx, run.Name)
			link.Open = func() { a.Host.ShowWorkflowsPage("run\n" + owner.ID) }
		}
	case agentproto.OwnerBot:
		if e, ok := a.Host.Bots().Find(server, owner.ID); ok {
			link.Name = strings.TrimSpace(e.Name)
			link.Face = &kit.BotFace{BotAvatar: e.Avatar, Picture: a.Host.Bots().Picture(e), ID: e.ID, Still: true}
			if chat := e.ChatSessionID; chat != "" {
				link.Open = func() { a.BindActivePaneToSession(chat) }
			}
		}
	}
	return link, true
}

// ownerChat names a chat that others work for.
func (a *Controller) ownerChat(tx locales.Messages, sess agentproto.Session) SessionOwnerLink {
	name := strings.TrimSpace(AgentSessionTitleText(sess.Title))
	if name == "" {
		name = tx.AgentUntitledSession()
	}
	return SessionOwnerLink{Kind: agentproto.OwnerSession, Name: name, Open: func() { a.agentForkSourceOpen(sess.ID) }}
}

// ownerNotSeen is the link to a chat that this app does not have: one on a
// computer that cannot be reached, or one that is gone.
func (a *Controller) ownerNotSeen(owner agentproto.SessionOwner) SessionOwnerLink {
	link := SessionOwnerLink{Kind: owner.Kind}
	if server, _ := kit.SplitServerEntityID(owner.ID); server != kit.LocalServerID && !a.gwMgr.HasControlBackendFor(server) {
		link.Away = a.gwMgr.ServerLabel(server)
	}
	return link
}

// AgentSessionOwnerName names what a chat works for as search shows it beside
// the title. It is empty for a chat of the user's own.
func (a *Controller) AgentSessionOwnerName(tx locales.Messages, sess agentproto.Session) string {
	if agentproto.InUserList(&sess) {
		return ""
	}
	link, _ := a.AgentSessionOwner(tx, sess)
	return link.Name
}

// renderOwnerBar stands above a helper's chat. It says what the chat is part
// of, leads there, and takes the chat into the user's list.
func (a *Controller) renderOwnerBar(c *ui.Context, rc *chatPaneRenderCtx) {
	p, tones, tx, sess := rc.P, rc.Tones, rc.Tx, rc.Sess
	owner, ok := a.AgentSessionOwner(tx, sess)
	if !ok {
		return
	}
	says := owner.Says(tx)
	lead := func() {
		btn := ui.ButtonBase(c.Key("owner")).Row().MinWidth(0).Shrink(1).Height(26).Padding(0, 6).Radius(6).Gap(7).
			AlignItems(ui.Center).Label(says).Disabled(owner.Open == nil)
		if owner.Open != nil {
			btn.Tooltip(tx.HelperGoToOwnerHint())
			if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			kit.ApplyHoverColorTransition(c, btn)
			kit.BindTouchClick(c, btn, func() {
				a.Host.TouchHapticSelection(c)
				owner.Open()
			})
		}
		btn.Children(func() {
			if owner.Face != nil {
				kit.RenderBotPicture(c, *owner.Face, 18)
			} else {
				owner.Icon().StandardView(c, tones.Tertiary).Shrink(0)
			}
			ui.Text(c, says).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0)
			if owner.Open != nil {
				kit.ChevronRightIcon.DrawView(c, 11, tones.Tertiary, 0, true).Shrink(0)
			}
		})
	}
	take := func() {
		if !a.AgentMayShowInList(sess) {
			if sess.IsBotWork() && sess.ArchivedAt == nil {
				ui.Text(c, tx.BotWorkBannerInBotWorkspace()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
			return
		}
		btn := ui.ButtonBase(c.Key("take")).Height(24).Padding(0, 9).Radius(6).
			Background(p.Accent.Alpha(.14)).Label(tx.HelperShowInList()).Shrink(0)
		if btn.Pressed() {
			btn.Background(p.Accent.Alpha(.24))
		} else if kit.TouchHover(c, btn) {
			btn.Background(p.Accent.Alpha(.20))
		}
		kit.ApplyHoverColorTransition(c, btn)
		btn.Children(func() {
			ui.Text(c, tx.HelperShowInList()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
		})
		kit.BindTouchClick(c, btn, func() {
			a.Host.TouchHapticSelection(c)
			a.AgentSetSessionShowInSessions(sess.ID, true)
		})
	}
	ui.Row(c.Key("owner-bar-"+rc.Blk.ID)).FillWidth().MinWidth(0).Padding(5, 10, 5, 6).Gap(10).Radius(10).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Background(p.Text.Alpha(.035)).Border(1, tones.CardBorder).Children(func() {
		lead()
		take()
	})
}

// Says is the sentence that names an owner.
func (l SessionOwnerLink) Says(tx locales.Messages) string {
	switch {
	case l.Away != "":
		return tx.HelperPartOfAway(l.Away)
	case l.Name == "" && l.Kind == agentproto.OwnerBot:
		return tx.BotWorkBannerFromFallback()
	case l.Name == "":
		return tx.HelperPartOfGone()
	case l.Kind == agentproto.OwnerBot:
		return tx.BotWorkBannerFrom(l.Name)
	}
	return tx.HelperPartOf(l.Name)
}

// Icon is the picture of a kind of owner.
func (l SessionOwnerLink) Icon() kit.IconRef {
	switch l.Kind {
	case agentproto.OwnerFlow:
		return kit.WorkflowIcon
	case agentproto.OwnerSchedule:
		return kit.ClockIcon
	case agentproto.OwnerBot:
		return kit.BotIcon
	}
	return kit.MobileSessionsIcon
}
