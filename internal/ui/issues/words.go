package issues

import (
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

func activityLabel(tx locales.Messages, act string) string {
	switch act {
	case agentproto.IssueWaiting:
		return tx.IssueWaiting()
	case agentproto.IssueWorking:
		return tx.IssueWorking()
	case agentproto.IssueBlocked:
		return tx.IssueBlocked()
	case agentproto.IssueInReview:
		return tx.IssueInReview()
	case agentproto.IssueStopped:
		return tx.IssueStopped()
	}
	return tx.IssueNotStarted()
}

func endingLabel(tx locales.Messages, as string) string {
	switch as {
	case agentproto.IssueNotPlanned:
		return tx.IssueNotPlanned()
	case agentproto.IssueDuplicate:
		return tx.IssueDuplicate()
	case actGone:
		return tx.IssuesRecentlyDeleted()
	}
	return tx.IssueCompleted()
}

// stageLabel names a stage. The usual ones are translated; a project's own have
// the name the user gave them.
func stageLabel(tx locales.Messages, stage string) string {
	switch stage {
	case "":
		return tx.IssueNoStage()
	case agentproto.IssueStagePlan:
		return tx.IssueStagePlan()
	case agentproto.IssueStageBuild:
		return tx.IssueStageBuild()
	case agentproto.IssueStageTest:
		return tx.IssueStageTest()
	case agentproto.IssueStageDeploy:
		return tx.IssueStageDeploy()
	}
	return stage
}

func priorityLabel(tx locales.Messages, p string) string {
	switch p {
	case agentproto.IssuePriorityUrgent:
		return tx.IssuePriorityUrgent()
	case agentproto.IssuePriorityHigh:
		return tx.IssuePriorityHigh()
	case agentproto.IssuePriorityMedium:
		return tx.IssuePriorityMedium()
	case agentproto.IssuePriorityLow:
		return tx.IssuePriorityLow()
	}
	return tx.IssueNoPriority()
}

func relationLabel(tx locales.Messages, r string) string {
	switch r {
	case agentproto.RelationWorksOn:
		return tx.IssueRelWorksOn()
	case agentproto.RelationProduced:
		return tx.IssueRelProduced()
	case agentproto.RelationMentions:
		return tx.IssueRelMentions()
	case agentproto.RelationBlocks:
		return tx.IssueRelBlocks()
	case agentproto.RelationBlockedBy:
		return tx.IssueRelBlockedBy()
	case agentproto.RelationDuplicateOf:
		return tx.IssueRelDuplicateOf()
	case agentproto.RelationSplitFrom:
		return tx.IssueRelSplitFrom()
	}
	return tx.IssueRelRelated()
}

// requestStateLabel says how a pull or merge request, or an issue on a code
// host, stands; "" when nobody has looked yet.
func requestStateLabel(tx locales.Messages, state string) string {
	switch state {
	case agentproto.SeenOpen:
		return tx.IssueRequestOpen()
	case agentproto.SeenDraft:
		return tx.IssueRequestDraft()
	case agentproto.SeenMerged:
		return tx.IssueRequestMerged()
	case agentproto.SeenClosed:
		return tx.IssueRequestClosed()
	}
	return ""
}

// gitLab reports whether a web address is one of a GitLab host, which has a
// dash between the project and what of it is meant.
func gitLab(address string) bool { return strings.Contains(address, "/-/") }

// hostName is how the texts of the app tell the code hosts apart.
func hostName(address string) string {
	if gitLab(address) {
		return "gitlab"
	}
	return "github"
}

// requestNumber is what people call a request: #412 on GitHub, !87 on GitLab.
func requestNumber(l agentproto.ResourceLink) string {
	mark := "#"
	if gitLab(l.ID) && l.Kind == agentproto.ResourceRequest {
		mark = "!"
	}
	return mark + itoa(l.Number)
}

// name is what a person reads for a task: T-128 · dev-remote.
func (ctl *Controller) name(e *agentchat.IssueEntry) string {
	return ctl.nameOf(e.Number, e.Home)
}

func (ctl *Controller) nameOf(number int64, home string) string {
	return agentproto.TaskName(number, ctl.host.DeviceLabel(home))
}

// linkedName names a task that another one links, as it is now or as it was
// last seen.
func (ctl *Controller) linkedName(l agentproto.ResourceLink) string {
	if e, ok := ctl.issues().Get(l.ID); ok {
		return ctl.name(e)
	}
	return ctl.nameOf(l.Number, l.Device)
}

// chatTitle is a linked chat's or hive's name in a sentence.
func chatTitle(tx locales.Messages, l *agentproto.ResourceLink) string {
	if l.Title == "" {
		return tx.IssuesUntitledChat()
	}
	return l.Title
}

// workTitle is what a sentence calls the chat, the hive or the run of a
// Workflow that works on a task. A run carries the name of its Workflow, which
// shows in the app's language.
func (ctl *Controller) workTitle(tx locales.Messages, l *agentproto.ResourceLink) string {
	if l.Kind != agentproto.ResourceFlow {
		return chatTitle(tx, l)
	}
	if l.Title == "" {
		return tx.IssueKindFlow()
	}
	return ctl.host.FlowWord(tx, l.Title)
}

// workNote is what the thing that works on a task says about itself. A run of
// a Workflow says it in words of its Workflow, shown in the app's language.
func (ctl *Controller) workNote(tx locales.Messages, l *agentproto.ResourceLink) string {
	if l.Kind == agentproto.ResourceFlow {
		return ctl.host.FlowWord(tx, l.Note)
	}
	return l.Note
}

// standing is one line on where an open task stands, worked out from what
// decided its activity. A task nobody has started on has none.
func (ctl *Controller) standing(tx locales.Messages, t *task) string {
	l := t.now.Link
	switch t.act {
	case agentproto.IssueWaiting:
		if l.Note != "" {
			return tx.IssueStandsAsking(ctl.workNote(tx, l))
		}
		return tx.IssueStandsWaiting(ctl.workTitle(tx, l))
	case agentproto.IssueWorking:
		if l.Note != "" {
			return ctl.workNote(tx, l)
		}
		return tx.IssueStandsWorking(ctl.workTitle(tx, l))
	case agentproto.IssueBlocked:
		if t.now.Blocker != nil {
			return tx.IssueStandsBlocked(ctl.nameOf(t.now.Blocker.Number, t.now.Blocker.Home))
		}
		if l.Kind == agentproto.ResourceIssue {
			return tx.IssueStandsBlocked(ctl.linkedName(*l))
		}
		return tx.IssueStandsBlocked(l.Title)
	case agentproto.IssueInReview:
		return requestStanding(tx, l)
	case agentproto.IssueStopped:
		if m := t.Merged(ctl.issues().Live); m != nil {
			return tx.IssueStandsMerged(hostName(m.ID), requestNumber(*m))
		}
		if l != nil && l.State == agentproto.SeenFailed {
			return tx.IssueStandsFailed(ctl.workTitle(tx, l))
		}
		if days := int(ctl.now().Sub(time.UnixMilli(t.movedMs)) / (24 * time.Hour)); days > 0 {
			return tx.IssueStandsStill(days)
		}
		if l != nil && l.Note != "" {
			return ctl.workNote(tx, l)
		}
	}
	return ""
}

func requestStanding(tx locales.Messages, l *agentproto.ResourceLink) string {
	host := hostName(l.ID)
	switch {
	case l.Checks == agentproto.SeenBroken:
		return tx.IssueRequestChecksFailed(host)
	case l.Review == agentproto.SeenChanges:
		return tx.IssueRequestChangesAsked(host)
	case l.State == agentproto.SeenDraft:
		return tx.IssueRequestIsDraft(host)
	case l.Review == agentproto.SeenApproved:
		return tx.IssueRequestApproved(host)
	case l.Checks == agentproto.SeenPending:
		return tx.IssueRequestChecking(host)
	}
	return tx.IssueRequestUnread(host)
}

// overNote is the quiet line of a task that is over.
func (ctl *Controller) overNote(tx locales.Messages, t *task) string {
	if t.act == actGone {
		when := kit.ChatListTime(tx, t.DeletedAtMs, ctl.now())
		return closeUp(tx.IssuesDeletedOn(when), when)
	}
	if t.act == agentproto.IssueDuplicate {
		for _, l := range t.Links {
			if l.Relation == agentproto.RelationDuplicateOf {
				return tx.IssuesSameAs(ctl.linkedName(l))
			}
		}
	}
	return ""
}

// ago is when something happened, in words: minutes and hours for today, then
// the day with the time.
func (ctl *Controller) ago(tx locales.Messages, ms int64) string {
	at, now := time.UnixMilli(ms), ctl.now()
	switch d := now.Sub(at); {
	case d < time.Minute:
		return tx.MdTokenRelativeNow()
	case d < time.Hour:
		return tx.MdTokenRelativeMinutesAgo(itoa(int64(d / time.Minute)))
	case d < 12*time.Hour:
		return tx.MdTokenRelativeHoursAgo(itoa(int64(d / time.Hour)))
	}
	return kit.ChatTime(tx, at, now)
}
