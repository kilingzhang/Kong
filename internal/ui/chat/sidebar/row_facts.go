package sidebar

import (
	"cmp"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// density is how much of a chat its row says.
type density uint8

const (
	// fullRow has two lines, shortRow has one, and settledRow is the quiet line
	// of a chat that is over.
	fullRow density = iota
	shortRow
	settledRow
)

// rowRole is what a row stands for in the list.
type rowRole uint8

const (
	rowAlone rowRole = iota
	rowFolder
	rowInFolder
	// rowFound is one that a search found: nothing can be put into it.
	rowFound
)

// news is what is new in a chat that rests.
type news uint8

const (
	newsNone news = iota
	newsResult
	newsPlan
	newsFailure
)

// rowFacts is what a row says of its chat, apart from its title, how long ago it
// was, and what the pointer does.
type rowFacts struct {
	news   news
	failed bool
	rowAsks
	rowWork
	rowPlace
	project, projectShown string
	branchOnly            bool
	checkout              kit.SessionCheckoutDisplay
	devices               kit.SessionDevices
	engine, engineLabel   string
	fromBot               bool
	bot                   BotSourceInfo
	// help says how far the work is that others do for the chat, and helpShort
	// does so in a row of one line. owner is what a helper that search found
	// works for.
	help, helpShort, owner string
	// words are those of the chat that a search found, and semantic says that it
	// found them by their meaning.
	words    string
	semantic bool
}

// rowAsks is what waits for the user: pending counts it, approval says that
// something of it is an approval, and risky that it is one to look at closely.
type rowAsks struct {
	pending         int
	approval, risky bool
}

// rowWork is how the chat is at work: it is, it waits for something in the
// background that has gone quiet, or its turn makes no progress. since is when
// the first two began, and goal says that it works towards one.
type rowWork struct {
	running, waiting, stuck, goal bool
	since                         int64
}

// rowPlace is where the chat belongs in the list.
type rowPlace struct{ settled, pinned, fork bool }

func placeOf(sess *agentproto.Session) rowPlace {
	return rowPlace{settled: sess.SettledAt != nil, pinned: sess.PinnedAt != nil, fork: sess.Lineage.ForkedFromID != ""}
}

// busy says that the chat can't be put away now.
func (f rowFacts) busy() bool { return f.running || f.waiting || f.stuck }

// urgent says that something new is in the chat.
func (f rowFacts) urgent() bool { return f.news != newsNone }

// rowDensity is how much the rows of a list say.
func (d *pen) rowDensity(settled bool) density {
	switch {
	case settled:
		return settledRow
	case d.ctl.isCompactRows():
		return shortRow
	}
	return fullRow
}

// SessionCardHeight is how high the row of a chat is.
func SessionCardHeight() float32 { return 42 }

func (d *pen) rowHigh(of density) float32 {
	switch {
	case of == settledRow && d.phone:
		return max(48, kit.WorkspaceControlSize(24))
	case of == settledRow:
		return kit.WorkspaceControlSize(24)
	case d.phone:
		return 58
	case of == shortRow:
		return kit.WorkspaceControlSize(28)
	}
	return SessionCardHeight()
}

// sessionTitle is the title of a chat as rows show it.
func (ctl *Controller) sessionTitle(tx locales.Messages, sess *agentproto.Session) string {
	return cmp.Or(ctl.h.SessionTitleText(sess.Title), tx.AgentUntitledSession())
}

func (ctl *Controller) effectiveSessionEngine(sess agentproto.Session) string {
	return cmp.Or(strings.TrimSpace(ctl.h.EffectiveSessionEngine(sess)), sess.EffectiveEngine())
}

// projectBranch is the branch of the project a chat works in, for one that has no
// branch of its own. fresh asks for it anew.
func (ctl *Controller) projectBranch(sess *agentproto.Session, proj agentproto.Project, fresh bool) string {
	if strings.TrimSpace(sess.WorktreePath) != "" || strings.TrimSpace(sess.Branch) != "" || strings.TrimSpace(proj.RootPath) == "" {
		return ""
	}
	look := ctl.h.CachedGitBranchForProject
	if fresh {
		look = ctl.h.ActiveGitBranchForProject
	}
	branch, _ := look(proj)
	return branch
}

// rowFacts are those of the row of a chat.
func (d *pen) rowFacts(sess *agentproto.Session, sp rowSpec) rowFacts {
	ctl, tx := d.ctl, d.tx
	pending, approvals := ctl.SessionPendingCounts(*sess)
	helpers := ctl.helpers(sess.ID)
	f := rowFacts{
		failed: sess.Status == "error", rowAsks: rowAsks{pending: pending, approval: ctl.rowAsksApproval(*sess, pending, approvals)},
		rowWork:    rowWork{waiting: sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0, stuck: kit.SessionHasActiveTurnStall(*sess)},
		rowPlace:   placeOf(sess),
		branchOnly: sp.inProject, devices: ctl.h.SessionDevices(tx, *sess),
		help: ctl.RowHelp(tx, *sess), helpShort: ctl.rowHelpShort(*sess),
	}
	switch ctl.rowPriority(*sess) {
	case sidebarUnreadFailure:
		f.news = newsFailure
	case sidebarUnreadResult:
		f.news = newsResult
		if sess.Triage != nil && sess.Triage.PlanReady {
			f.news = newsPlan
		}
	}
	if f.approval {
		asker := sess
		if helper, ok := ctl.h.FindSession(ctl.AsksInRow(*sess)); ok {
			asker = &helper
		}
		f.risky = asker.TopPending != nil && asker.TopPending.RiskLevel == agentproto.ApprovalRiskHigh
	}
	f.running = !f.waiting && !f.stuck && ctl.RowWorks(*sess)
	switch {
	case f.running && helpers.SinceMs > 0 && !sess.HasActiveWork():
		f.since = helpers.SinceMs // only those that work for it do
	case f.running:
		f.since = turnStart(sess)
	case f.waiting:
		f.since = sess.BackgroundTaskStalledSinceMs
	}
	if f.running {
		goal := sess.Schedulers.Goal
		if info := ctl.h.SessionViewInfo(sess.ID); info.Goal != nil {
			goal = info.Goal
		}
		f.goal = goal != nil && agentproto.NormalizeThreadGoalStatus(goal.Status) == "active"
	}
	proj, known := ctl.h.FindProject(sess.ProjectID)
	f.project = tx.AgentProjectFolder()
	f.projectShown = f.project
	if known {
		f.project = cmp.Or(strings.TrimSpace(proj.Name), f.project)
		f.projectShown = kit.ProjectDisplayName(tx, proj)
	}
	f.checkout = kit.ResolveSessionCheckoutDisplay(*sess, ctl.projectBranch(sess, proj, !f.settled && (d.phone || f.running || f.waiting || sess.HasUnread || pending > 0)))
	f.engine = ctl.effectiveSessionEngine(*sess)
	f.engineLabel = ctl.h.EngineDisplayLabel(tx, f.engine)
	if sess.IsBotWork() {
		f.bot, f.fromBot = ctl.h.BotSourceForSession(*sess)
	}
	if sp.found != nil {
		f.owner, f.words, f.semantic = sp.found(sess)
	}
	return f
}

// turnStart is when the turn of a chat at work began.
func turnStart(sess *agentproto.Session) int64 {
	if at := sess.TurnStartedAt; at != nil && *at > 0 {
		return *at
	}
	return max(sess.UpdatedAt, sess.CreatedAt)
}
