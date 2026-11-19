package main

import (
	"strings"

	"kong/internal/agentsvc"
	"kong/locales"

	"github.com/egoist/mygo/ui"
)

type agentGoalPresentation struct {
	title     string
	objective string
	usage     string
	canResume bool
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
	case "complete":
		return tx.AgentGoalStatusComplete()
	default:
		return tx.AgentGoalStatusSet()
	}
}

func (a *app) agentGoalPresentation(tx locales.Messages, goal *agentsvc.ThreadGoalSnapshot, working bool) agentGoalPresentation {
	if goal == nil {
		return agentGoalPresentation{}
	}
	status := agentsvc.NormalizeThreadGoalStatus(goal.Status)
	title := agentGoalStatusTitle(tx, status)
	if status == "active" && !working {
		title = tx.AgentGoalStatusSet()
	}
	usage := make([]string, 0, 2)
	if goal.TokensUsed > 0 {
		if goal.TokenBudget != nil && *goal.TokenBudget > 0 {
			usage = append(usage, tx.AgentGoalUsageBudgetFmt(
				formatAgentTokenCount(goal.TokensUsed),
				formatAgentTokenCount(*goal.TokenBudget),
			))
		} else {
			usage = append(usage, tx.AgentGoalUsageTokensFmt(formatAgentTokenCount(goal.TokensUsed)))
		}
	}
	if goal.TimeUsedSeconds >= 60 {
		usage = append(usage, formatAgentWorkDuration(goal.TimeUsedSeconds*1000))
	}
	return agentGoalPresentation{
		title:     title,
		objective: strings.TrimSpace(goal.Objective),
		usage:     strings.Join(usage, " · "),
		canResume: status != "active" && status != "complete",
	}
}

func (a *app) renderAgentSessionGoalLine(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blockID string, sv *agentSessionView, sess agentsvc.Session,
) {
	if sv == nil || sv.goal == nil || strings.TrimSpace(sv.goal.Objective) == "" {
		return
	}
	working := sess.Status == "running" || sv.status == "running" || sv.activeTurnID != ""
	presentation := a.agentGoalPresentation(tx, sv.goal, working)
	if presentation.objective == "" {
		return
	}

	row := ui.Row(c.Key("session-goal-now-"+sess.ID)).FillWidth().MinWidth(0).
		Padding(0, 1, 8, 1).Gap(6).AlignItems(ui.Center)
	row.Children(func() {
		ui.Box(c).Size(uiIconSize, uiIconSize).Center().Shrink(0).Children(func() {
			agentGoalIcon.standardView(c, tones.Secondary)
		})
		title := presentation.title
		if presentation.usage != "" {
			title += " · " + presentation.usage
		}
		ui.Text(c, title).FontSize(max(11.5, a.contentFontSize()-1.5)).
			TextColor(tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0)
		ui.Text(c, presentation.objective).FontSize(max(11.5, a.contentFontSize()-1.5)).
			TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

		if presentation.canResume && !working {
			btn := agentGoalInlineAction(c, p, "goal-resume-"+sess.ID, tx.AgentGoalResumeAction(), p.Text)
			btn.OnClick(func() {
				a.agentSubmitGoalCommand(blockID, "/goal resume")
			})
			ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).Shrink(0)
		}
		clr := agentGoalInlineAction(c, p, "goal-clear-now-"+sess.ID, tx.AgentGoalClearAction(), tones.Secondary)
		clr.OnClick(func() {
			a.agentSubmitGoalCommand(blockID, "/goal clear")
		})
	})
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
