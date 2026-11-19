package main

import (
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/locales"

	"github.com/egoist/mygo/ui"
)

type agentGoalPresentation struct {
	status          string
	title           string
	objective       string
	usage           string
	progress        float32
	hasBudget       bool
	canPause        bool
	canResume       bool
	pausedForBudget bool
}

func agentGoalStatusTitle(tx locales.Messages, status string) string {
	switch agentsvc.NormalizeThreadGoalStatus(status) {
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

func agentGoalBudgetProgress(goal *agentsvc.GoalState, now time.Time) (float32, bool) {
	if goal == nil {
		return 0, false
	}
	var frac float32
	hasBudget := false
	if goal.MaxTurns > 0 {
		hasBudget = true
		if f := float32(goal.UsedTurns) / float32(goal.MaxTurns); f > frac {
			frac = f
		}
	}
	if goal.MaxTokens > 0 {
		hasBudget = true
		if f := float32(goal.UsedTokens) / float32(goal.MaxTokens); f > frac {
			frac = f
		}
	}
	if goal.DeadlineUnix > 0 && goal.CreatedAt > 0 && goal.DeadlineUnix > goal.CreatedAt {
		hasBudget = true
		total := float64(goal.DeadlineUnix - goal.CreatedAt)
		elapsed := float64(now.Unix() - goal.CreatedAt)
		if elapsed < 0 {
			elapsed = 0
		}
		if f := float32(elapsed / total); f > frac {
			frac = f
		}
	}
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	return frac, hasBudget
}

func (a *app) agentGoalPresentation(tx locales.Messages, goal *agentsvc.GoalState, working bool) agentGoalPresentation {
	return a.agentGoalPresentationAt(tx, goal, working, time.Now())
}

func (a *app) agentGoalPresentationAt(tx locales.Messages, goal *agentsvc.GoalState, working bool, now time.Time) agentGoalPresentation {
	if goal == nil {
		return agentGoalPresentation{}
	}
	status := agentsvc.NormalizeThreadGoalStatus(goal.Status)
	title := agentGoalStatusTitle(tx, status)
	if status == "active" && !working {
		title = tx.AgentGoalStatusSet()
	}
	usage := make([]string, 0, 3)
	if goal.MaxTurns > 0 {
		usage = append(usage, tx.AgentGoalTurnsBudgetFmt(goal.UsedTurns, goal.MaxTurns))
	} else if goal.UsedTurns > 0 {
		usage = append(usage, tx.AgentGoalTurnsUsedFmt(goal.UsedTurns))
	}
	if goal.UsedTokens > 0 || goal.MaxTokens > 0 {
		if goal.MaxTokens > 0 {
			usage = append(usage, tx.AgentGoalUsageBudgetFmt(
				formatAgentTokenCount(goal.UsedTokens),
				formatAgentTokenCount(goal.MaxTokens),
			))
		} else {
			usage = append(usage, tx.AgentGoalUsageTokensFmt(formatAgentTokenCount(goal.UsedTokens)))
		}
	}
	if goal.TimeUsedSeconds >= 60 {
		usage = append(usage, formatAgentWorkDuration(goal.TimeUsedSeconds*1000))
	}
	progress, hasBudget := agentGoalBudgetProgress(goal, now)
	pausedForBudget := status == "budget_limited" || status == "usage_limited" ||
		(status == "paused" && hasBudget && progress >= 1.0)
	isComplete := status == "complete" || status == "completed"
	return agentGoalPresentation{
		status:          status,
		title:           title,
		objective:       strings.TrimSpace(goal.Objective),
		usage:           strings.Join(usage, " · "),
		progress:        progress,
		hasBudget:       hasBudget,
		canPause:        status == "active",
		canResume:       status != "active" && !isComplete,
		pausedForBudget: pausedForBudget,
	}
}

func (a *app) effectiveSessionGoal(sv *agentSessionView, sess agentsvc.Session) *agentsvc.GoalState {
	if sv != nil && sv.goal != nil {
		return sv.goal
	}
	return sess.Schedulers.Goal
}

func (a *app) renderAgentSessionGoalLine(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blockID string, sv *agentSessionView, sess agentsvc.Session,
) {
	goal := a.effectiveSessionGoal(sv, sess)
	if goal == nil || strings.TrimSpace(goal.Objective) == "" {
		return
	}
	working := sess.Status == "running" || (sv != nil && (sv.status == "running" || sv.activeTurnID != ""))
	presentation := a.agentGoalPresentationAt(tx, goal, working, c.Now())
	if presentation.objective == "" {
		return
	}

	bannerBg := p.SurfaceSubtle.Mix(p.Accent, 0.06)
	bannerBorder := p.Border
	if presentation.pausedForBudget {
		bannerBg = p.Warning.Alpha(0.10)
		bannerBorder = p.Warning.Alpha(0.35)
	}

	card := ui.Column(c.Key("session-goal-now-"+sess.ID)).FillWidth().MinWidth(0).
		Padding(8, 10).Gap(6).Radius(8).
		Background(bannerBg).Border(1, bannerBorder)
	card.Children(func() {
		ui.Row(c.Key("session-goal-hdr-"+sess.ID)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(uiIconSize, uiIconSize).Center().Shrink(0).Children(func() {
				agentGoalIcon.standardView(c, tones.Secondary)
			})
			title := presentation.title
			if presentation.usage != "" {
				title += " · " + presentation.usage
			}
			ui.Text(c, title).FontSize(max(11.5, a.contentFontSize()-1.5)).FontWeight(600).
				TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			ui.Text(c, presentation.objective).FontSize(max(11.5, a.contentFontSize()-1.5)).
				TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

			if presentation.canPause {
				pauseBtn := agentGoalInlineAction(c, p, "goal-pause-"+sess.ID, tx.AgentGoalPauseAction(), p.Text)
				pauseBtn.OnClick(func() {
					a.triggerAgentGoalPause(sess.ID, sv)
				})
				ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).Shrink(0)
			}
			if presentation.canResume && (!working || presentation.status == "paused" || presentation.pausedForBudget) {
				resumeBtn := agentGoalInlineAction(c, p, "goal-resume-"+sess.ID, tx.AgentGoalResumeAction(), p.Accent)
				resumeBtn.OnClick(func() {
					a.triggerAgentGoalResume(blockID, sess.ID, sv)
				})
				ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).Shrink(0)
			}
			clr := agentGoalInlineAction(c, p, "goal-clear-now-"+sess.ID, tx.AgentGoalClearAction(), tones.Secondary)
			clr.OnClick(func() {
				a.triggerAgentGoalClear(blockID, sess.ID, sv)
			})
		})

		if presentation.hasBudget {
			fillColor := p.Accent
			if presentation.pausedForBudget || presentation.progress >= 0.9 {
				fillColor = p.Warning
			}
			track := ui.Box(c.Key("session-goal-bar-"+sess.ID)).FillWidth().Height(4).Radius(2).
				Background(p.Text.Alpha(0.08))
			track.Draw(func(pt *ui.Painter, r ui.Rect) {
				if r.W <= 0 || r.H <= 0 {
					return
				}
				fillW := r.W * presentation.progress
				if fillW > 0 {
					pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, fillColor, 2)
				}
			})
		}

		if presentation.pausedForBudget {
			ui.Text(c, tx.AgentGoalPausedForBudget()).FontSize(11.5).
				TextColor(p.Warning).SingleLine().Ellipsis("…")
		}
	})
}

func (a *app) triggerAgentGoalPause(sessionID string, sv *agentSessionView) {
	if sv != nil && sv.goal != nil {
		cp := sv.goal.Clone()
		cp.Status = "paused"
		sv.goal = cp
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentGoalPause(sessionID, "user_paused", nil)
	}
}

func (a *app) triggerAgentGoalResume(blockID, sessionID string, sv *agentSessionView) {
	if sv != nil && sv.goal != nil {
		cp := sv.goal.Clone()
		cp.Status = "active"
		sv.goal = cp
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentGoalResume(sessionID, 0, 0, 0, true, nil)
		return
	}
	if blockID != "" {
		a.agentSubmitGoalCommand(blockID, "/goal resume")
	}
}

func (a *app) triggerAgentGoalClear(blockID, sessionID string, sv *agentSessionView) {
	if sv != nil {
		sv.goal = nil
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentGoalClear(sessionID, nil)
		return
	}
	if blockID != "" {
		a.agentSubmitGoalCommand(blockID, "/goal clear")
	}
}

func (a *app) hasAttachedServerForSession(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	sid, _ := splitServerEntityID(sessionID)
	if sid == "" {
		sid = localServerID
	}
	_, client, _ := a.routeAgentRPC(sid, nil)
	return client != nil
}

func agentGoalInlineAction(c *ui.Context, p uiPalette, key, label string, color ui.Color) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Height(20).Padding(0, 4).Radius(4).
		Center().Shrink(0).Label(label).Tooltip(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
	})
	return btn
}

func (a *app) finishAgentGoalCommand(sessionID, prompt string, sv *agentSessionView) {
	if sv == nil {
		return
	}
	sv.activeTurnID = ""
	sv.status = "idle"
	sv.interrupted = false
	a.setAgentSessionStatus(sessionID, "idle", "")
	sv.contentSeq++

	command := agentsvc.ParseGoalCommand(prompt, false)
	if command != nil {
		tx := a.msg()
		switch command.Type {
		case agentsvc.GoalCommandShow:
			if sv.goal == nil {
				a.queueToast("info", tx.AgentGoalNone(), "")
			} else {
				presentation := a.agentGoalPresentation(tx, sv.goal, false)
				summary := presentation.title
				if presentation.objective != "" {
					summary += ": " + presentation.objective
				}
				a.queueToast("info", summary, "")
			}
		case agentsvc.GoalCommandClear:
			if sv.goal == nil {
				a.queueToast("info", tx.AgentGoalNone(), "")
			}
		}
	}
	a.invalidateAllWindows()
}

func agentGoalCommandErrorIsNoGoal(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no goal is set")
}

func agentGoalCommandErrorIsTooLong(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "goal objective must be at most")
}

func (a *app) finishAgentGoalCommandNotice(sessionID, notice string, sv *agentSessionView) {
	if sv == nil {
		return
	}
	sv.activeTurnID = ""
	sv.status = "idle"
	sv.interrupted = false
	a.setAgentSessionStatus(sessionID, "idle", "")
	sv.contentSeq++
	a.queueToast("info", notice, "")
	a.invalidateAllWindows()
}

func (a *app) finishAgentGoalCommandNoGoal(sessionID string, sv *agentSessionView) {
	a.finishAgentGoalCommandNotice(sessionID, a.msg().AgentGoalNone(), sv)
}
