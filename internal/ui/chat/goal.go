package chat

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

type agentGoalPresentation struct {
	Status          string
	Title           string
	objective       string
	usage           string
	canPause        bool
	canResume       bool
	pausedForBudget bool
}

func agentGoalStatusTitle(tx locales.Messages, status string) string {
	switch agentproto.NormalizeThreadGoalStatus(status) {
	case "active":
		return tx.AgentGoalStatusPursuing()
	case "paused":
		return tx.AgentGoalStatusPaused()
	case "blocked":
		return tx.AgentGoalStatusBlocked()
	case "usage_limited":
		return tx.AgentGoalStatusUsageLimited()
	case "budget_limited":
		return tx.AgentGoalStatusBudgetLimited()
	case "complete", "completed":
		return tx.AgentGoalStatusComplete()
	default:
		return tx.AgentGoalStatusSet()
	}
}

func agentGoalPresentationOf(tx locales.Messages, goal *agentproto.GoalState, working bool) agentGoalPresentation {
	if goal == nil {
		return agentGoalPresentation{}
	}
	status := agentproto.NormalizeThreadGoalStatus(goal.Status)
	title := agentGoalStatusTitle(tx, status)
	if status == "active" && !working {
		title = tx.AgentGoalStatusSet()
	}
	usage := make([]string, 0, 2)
	if goal.UsedTurns > 0 {
		usage = append(usage, tx.AgentGoalTurnsUsedFmt(goal.UsedTurns))
	}
	if goal.TimeUsedSeconds > 0 {
		usage = append(usage, FormatAgentWorkDuration(goal.TimeUsedSeconds*1000))
	}
	pausedForBudget := status == "budget_limited" || status == "usage_limited"
	isComplete := status == "complete" || status == "completed"
	return agentGoalPresentation{
		Status:          status,
		Title:           title,
		objective:       citation.PromptDisplayText(goal.Objective),
		usage:           strings.Join(usage, " · "),
		canPause:        status == "active",
		canResume:       !isComplete && (status != "active" || !working),
		pausedForBudget: pausedForBudget,
	}
}

func (a *Controller) EffectiveSessionGoal(sv *SessionView, sess agentproto.Session) *agentproto.GoalState {
	if sv != nil && sv.Goal != nil {
		return sv.Goal
	}
	return sess.Schedulers.Goal
}

// AgentMergedGoalCompletedEvent finds the latest goal_completed milestone when the
// session's current Goal is completed so its Summary/Evidence renders merged inside
// the bottom Goal card instead of duplicating a second "Goal completed" card in the trace.
func AgentMergedGoalCompletedEvent(sv *SessionView, goal *agentproto.GoalState) (*AgentRenderItem, *agentproto.SchedulerEventMeta) {
	if sv == nil || goal == nil || strings.TrimSpace(goal.Objective) == "" {
		return nil, nil
	}
	status := agentproto.NormalizeThreadGoalStatus(goal.Status)
	if status != "complete" && status != "completed" {
		return nil, nil
	}
	matchesGoalWindow := func(ev *agentproto.SchedulerEventMeta) bool {
		if ev == nil || goal.CreatedAt <= 0 || ev.CreatedAtMs <= 0 {
			return true
		}
		// Allow a small clock/ordering skew while rejecting completion events from older Goals.
		return ev.CreatedAtMs >= goal.CreatedAt*1000-5000
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it != nil && it.Kind == "scheduler_event" && it.SchedulerEvent != nil &&
			strings.EqualFold(strings.TrimSpace(it.SchedulerEvent.EventKind), "goal_completed") &&
			matchesGoalWindow(it.SchedulerEvent) {
			return it, it.SchedulerEvent
		}
	}
	for i := len(sv.Sched.SchedulerEvents) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(sv.Sched.SchedulerEvents[i].EventKind), "goal_completed") &&
			matchesGoalWindow(&sv.Sched.SchedulerEvents[i]) {
			ev := sv.Sched.SchedulerEvents[i]
			return nil, &ev
		}
	}
	return nil, nil
}

// hiveSaidGoal reports whether a hive's last word already says how its goal
// came out, unless the goal waits for the person to take it up again.
func (a *Controller) hiveSaidGoal(goal *agentproto.GoalState, sessionID string) bool {
	if goal == nil {
		return false
	}
	switch agentproto.NormalizeThreadGoalStatus(goal.Status) {
	case "complete", "completed":
		return true
	case "active":
		e, _, inRoom := a.Host.Rooms().ForSession(sessionID)
		return inRoom && e.State == agentproto.RoomStateFinished
	}
	return false
}

// RunRoomGoalCommand runs a /goal typed in a hive's composer on the chat the
// hive lives in, and reports whether text was one.
func (a *Controller) RunRoomGoalCommand(blockID, sessionID, text string) bool {
	if goal, keepGoing, ok := ParseHiveCommand(text); ok && keepGoing {
		text = "/goal " + goal
	}
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || sessionID == "" || blk.SessionID != sessionID || agentproto.ParseGoalCommand(text, false) == nil {
		return false
	}
	a.agentSubmitGoalCommand(blockID, text)
	return true
}

// agentGoalWorking reports whether a session's goal is being worked on: by its
// own turn, or by the others of its hive while the lead waits for them.
func (a *Controller) agentGoalWorking(sv *SessionView, sess agentproto.Session) bool {
	if e, _, inRoom := a.Host.Rooms().ForSession(sess.ID); inRoom &&
		(e.State == agentproto.RoomStateWorking || e.State == agentproto.RoomStateReviewing) {
		return true
	}
	return sess.HasActiveWork() || (sv != nil && (sv.Status == "running" || sv.ActiveTurnID != ""))
}

// goalObjectiveFolds reports whether a goal's words fold to one line. In a hive
// they are the chat's first message too, so there they fold as soon as they
// would wrap.
func (a *Controller) goalObjectiveFolds(objective, sessionID string) bool {
	most := 96
	if _, _, inRoom := a.Host.Rooms().ForSession(sessionID); inRoom {
		most = 32
	}
	return strings.ContainsAny(objective, "\r\n") || utf8.RuneCountInString(objective) > most
}

// leaveGoalToHive takes the goal's own Pause away while its chat is a hive:
// the hive's Pause holds everyone, the goal with them, which then shows as
// paused, and Go on takes the goal up again.
func (a *Controller) leaveGoalToHive(tx locales.Messages, g *agentGoalPresentation, sessionID string) {
	e, _, inRoom := a.Host.Rooms().ForSession(sessionID)
	if !inRoom || !e.Live() {
		return
	}
	g.canPause = false
	if e.State == agentproto.RoomStatePaused && g.Status == "active" {
		g.Status, g.Title, g.canResume = "paused", tx.AgentGoalStatusPaused(), false
	}
}

// joinWideLines puts the lines of s in one, for a preview: no space goes
// between two Chinese, Japanese or Korean characters, or after their full
// stops and commas. A paragraph break stays.
func joinWideLines(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	wide := func(r rune) bool { return r >= 0x2E80 && r < utf8.RuneError }
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			before, after := strings.TrimRight(lines[i-1], " \t"), strings.TrimLeft(line, " \t")
			last, _ := utf8.DecodeLastRuneInString(before)
			next, _ := utf8.DecodeRuneInString(after)
			if before == "" || after == "" || !wide(last) || !wide(next) && !unicode.IsPunct(last) {
				b.WriteByte('\n')
			} else {
				line = after
			}
		}
		b.WriteString(strings.TrimRight(line, " \t"))
	}
	return b.String()
}

func (a *Controller) TriggerAgentGoalPause(sessionID string, sv *SessionView) {
	if !a.HasAttachedServerForSession(sessionID) {
		a.Host.QueueToast("error", a.Host.Tx().ServerDisconnected(), "")
		return
	}
	var prev *agentproto.GoalState
	if sv != nil && sv.Goal != nil {
		prev = sv.Goal.Clone()
		cp := sv.Goal.Clone()
		cp.Status = "paused"
		sv.Goal = cp
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	a.agentGoalPause(sessionID, "user_paused", func(_ AgentGoalActionResult, err error) {
		if err != nil {
			if sv != nil {
				sv.Goal = prev
				sv.ContentSeq++
				a.Host.InvalidateAllWindows()
			}
			a.Host.QueueToast("error", err.Error(), "")
		}
	})
}

func (a *Controller) TriggerAgentGoalResume(blockID, sessionID string, sv *SessionView) {
	var prev *agentproto.GoalState
	if sv != nil && sv.Goal != nil {
		prev = sv.Goal.Clone()
		cp := sv.Goal.Clone()
		cp.Status = "active"
		sv.Goal = cp
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentGoalResume(sessionID, 0, 0, 0, true, func(_ AgentGoalActionResult, err error) {
			if err != nil {
				if sv != nil {
					sv.Goal = prev
					sv.ContentSeq++
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueToast("error", err.Error(), "")
			}
		})
		return
	}
	if blockID != "" {
		a.agentSubmitGoalCommand(blockID, "/goal resume")
	}
}

func (a *Controller) TriggerAgentGoalClear(blockID, sessionID string, sv *SessionView) {
	var prev *agentproto.GoalState
	if sv != nil {
		prev = sv.Goal.Clone()
		sv.Goal = nil
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
	}
	if a.HasAttachedServerForSession(sessionID) {
		a.agentGoalClear(sessionID, func(_ AgentGoalActionResult, err error) {
			if err != nil {
				if sv != nil {
					sv.Goal = prev
					sv.ContentSeq++
					a.Host.InvalidateAllWindows()
				}
				a.Host.QueueToast("error", err.Error(), "")
			}
		})
		return
	}
	if blockID != "" {
		a.agentSubmitGoalCommand(blockID, "/goal clear")
	}
}

func (a *Controller) HasAttachedServerForSession(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	if sid == "" {
		sid = gateway.LocalServerID
	}
	return a.gwMgr.HasControlBackendFor(sid)
}

func (a *Controller) finishAgentGoalCommand(sessionID, prompt string, sv *SessionView) {
	if sv == nil {
		return
	}
	sv.ActiveTurnID = ""
	sv.Status = "idle"
	sv.Interrupted = false
	a.SetAgentSessionStatus(sessionID, "idle", "")
	sv.ContentSeq++

	command := agentproto.ParseGoalCommand(prompt, false)
	if command != nil {
		tx := a.Host.Tx()
		switch command.Type {
		case agentproto.GoalCommandShow:
			if sv.Goal == nil {
				a.Host.QueueToast("info", tx.AgentGoalNone(), "")
			} else {
				presentation := agentGoalPresentationOf(tx, sv.Goal, false)
				summary := presentation.Title
				if presentation.objective != "" {
					summary += ": " + presentation.objective
				}
				a.Host.QueueToast("info", cleanAgentLabel(summary), "")
			}
		case agentproto.GoalCommandClear:
			if sv.Goal == nil {
				a.Host.QueueToast("info", tx.AgentGoalNone(), "")
			}
		}
	}
	a.Host.InvalidateAllWindows()
}

func agentGoalCommandErrorIsNoGoal(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no goal is set")
}

func agentGoalCommandErrorIsTooLong(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "goal objective must be at most")
}

func (a *Controller) finishAgentGoalCommandNotice(sessionID, notice string, sv *SessionView) {
	if sv == nil {
		return
	}
	sv.ActiveTurnID = ""
	sv.Status = "idle"
	sv.Interrupted = false
	a.SetAgentSessionStatus(sessionID, "idle", "")
	sv.ContentSeq++
	a.Host.QueueToast("info", notice, "")
	a.Host.InvalidateAllWindows()
}

func (a *Controller) finishAgentGoalCommandNoGoal(sessionID string, sv *SessionView) {
	a.finishAgentGoalCommandNotice(sessionID, a.Host.Tx().AgentGoalNone(), sv)
}
