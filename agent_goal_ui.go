package main

import (
	"fmt"
	"math"
	"strconv"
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

type agentGoalCardVisuals struct {
	tone            ui.Color
	cardBg          ui.Color
	cardBorder      ui.Color
	medallionBg     ui.Color
	medallionBorder ui.Color
	chipBg          ui.Color
	barTone         ui.Color
	icon            iconRef
	isActive        bool
	isComplete      bool
}

func agentGoalCardStyle(dark bool, p uiPalette, tones agentTones, pres agentGoalPresentation) agentGoalCardVisuals {
	isComplete := pres.status == "complete" || pres.status == "completed"
	isBlocked := pres.status == "blocked"
	isActive := pres.status == "active"

	switch {
	case isComplete:
		tone := p.Success
		cardBg := tone.Alpha(0.06)
		if dark {
			cardBg = tones.CardBg.Mix(tone, 0.08)
		}
		return agentGoalCardVisuals{
			tone:            tone,
			cardBg:          cardBg,
			cardBorder:      tone.Alpha(mapBoolFloat(dark, 0.30, 0.24)),
			medallionBg:     tone.Alpha(mapBoolFloat(dark, 0.16, 0.12)),
			medallionBorder: tone.Alpha(mapBoolFloat(dark, 0.28, 0.22)),
			chipBg:          tone.Alpha(mapBoolFloat(dark, 0.16, 0.12)),
			barTone:         tone,
			icon:            statusDoneIcon,
			isComplete:      true,
		}
	case pres.pausedForBudget:
		tone := p.Warning
		return agentGoalCardVisuals{
			tone:            tone,
			cardBg:          p.WarningContainer.Alpha(mapBoolFloat(dark, 0.42, 0.58)),
			cardBorder:      tone.Alpha(mapBoolFloat(dark, 0.38, 0.30)),
			medallionBg:     tone.Alpha(mapBoolFloat(dark, 0.18, 0.13)),
			medallionBorder: tone.Alpha(mapBoolFloat(dark, 0.32, 0.24)),
			chipBg:          tone.Alpha(mapBoolFloat(dark, 0.18, 0.13)),
			barTone:         tone,
			icon:            agentGoalIcon,
		}
	case isBlocked:
		tone := p.Danger
		return agentGoalCardVisuals{
			tone:            tone,
			cardBg:          p.DangerContainer.Alpha(mapBoolFloat(dark, 0.36, 0.50)),
			cardBorder:      tone.Alpha(mapBoolFloat(dark, 0.34, 0.26)),
			medallionBg:     tone.Alpha(mapBoolFloat(dark, 0.16, 0.12)),
			medallionBorder: tone.Alpha(mapBoolFloat(dark, 0.30, 0.22)),
			chipBg:          tone.Alpha(mapBoolFloat(dark, 0.16, 0.12)),
			barTone:         tone,
			icon:            statusErrorIcon,
		}
	case pres.status == "paused":
		tone := tones.Secondary
		return agentGoalCardVisuals{
			tone:            tone,
			cardBg:          tones.CardBg,
			cardBorder:      tones.CardBorder,
			medallionBg:     p.Text.Alpha(mapBoolFloat(dark, 0.08, 0.055)),
			medallionBorder: tones.CardBorder,
			chipBg:          p.Text.Alpha(mapBoolFloat(dark, 0.08, 0.055)),
			barTone:         tone,
			icon:            agentGoalIcon,
		}
	default:
		tone := p.Accent
		var barTone ui.Color
		if pres.progress >= 0.9 {
			barTone = p.Warning
		}
		cardBg := tone.Alpha(0.045)
		if dark {
			cardBg = tones.CardBg.Mix(tone, 0.065)
		}
		return agentGoalCardVisuals{
			tone:            tone,
			cardBg:          cardBg,
			cardBorder:      tone.Alpha(mapBoolFloat(dark, 0.28, 0.21)),
			medallionBg:     tone.Alpha(mapBoolFloat(dark, 0.16, 0.11)),
			medallionBorder: tone.Alpha(mapBoolFloat(dark, 0.28, 0.20)),
			chipBg:          tone.Alpha(mapBoolFloat(dark, 0.16, 0.11)),
			barTone:         barTone,
			icon:            agentGoalIcon,
			isActive:        isActive,
		}
	}
}

// agentMergedGoalCompletedEvent finds the latest goal_completed milestone when the
// session's current Goal is completed so its Summary/Evidence renders merged inside
// the bottom Goal card instead of duplicating a second "Goal completed" card in the trace.
func agentMergedGoalCompletedEvent(sv *agentSessionView, goal *agentsvc.GoalState) (*agentRenderItem, *agentsvc.SchedulerEventMeta) {
	if sv == nil || goal == nil || strings.TrimSpace(goal.Objective) == "" {
		return nil, nil
	}
	status := agentsvc.NormalizeThreadGoalStatus(goal.Status)
	if status != "complete" && status != "completed" {
		return nil, nil
	}
	for i := len(sv.items) - 1; i >= 0; i-- {
		it := sv.items[i]
		if it != nil && it.Kind == "scheduler_event" && it.SchedulerEvent != nil &&
			strings.EqualFold(strings.TrimSpace(it.SchedulerEvent.EventKind), "goal_completed") {
			return it, it.SchedulerEvent
		}
	}
	for i := len(sv.schedulerEvents) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(sv.schedulerEvents[i].EventKind), "goal_completed") {
			ev := sv.schedulerEvents[i]
			return nil, &ev
		}
	}
	return nil, nil
}

func (a *app) renderAgentSessionGoalLine(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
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

	vis := agentGoalCardStyle(t.Dark, p, tones, presentation)
	disableMotion := a.agentMotionDisabled(c)

	var compSummary, compEvidence, compRawDetail string
	var hasCompletionDetail bool
	if vis.isComplete {
		if _, meta := agentMergedGoalCompletedEvent(sv, goal); meta != nil {
			_, resolvedDetail := resolveSchedulerEventCopy(tx, meta, meta.Title, meta.Detail)
			if s, e, ok := parseGoalCompletedDetail(resolvedDetail); ok {
				compSummary, compEvidence, hasCompletionDetail = s, e, true
			} else if strings.TrimSpace(resolvedDetail) != "" {
				compRawDetail = strings.TrimSpace(resolvedDetail)
				hasCompletionDetail = true
			}
		}
	}
	compExpandKey := "session-goal-completion-" + sess.ID
	compExpanded := sv != nil && sv.expandedTools != nil && sv.expandedTools[compExpandKey]

	goalPillBtn := func(key, label string, primary bool, onClick func()) {
		btn := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 10).Radius(7).Center().Shrink(0).Label(label)
		if primary {
			bg := p.Accent.Alpha(0.15)
			if btn.Pressed() {
				bg = p.Accent.Alpha(0.28)
			} else if btn.Hovered() {
				bg = p.Accent.Alpha(0.22)
			}
			btn.Background(bg).Border(0.5, p.Accent.Alpha(0.36))
		} else {
			bg := p.SurfaceSubtle.Alpha(0.72)
			if t.Dark {
				bg = p.Text.Alpha(0.065)
			}
			if btn.Pressed() {
				bg = p.Text.Alpha(mapBoolFloat(t.Dark, 0.15, 0.12))
			} else if btn.Hovered() {
				bg = p.Text.Alpha(mapBoolFloat(t.Dark, 0.11, 0.08))
			}
			btn.Background(bg).Border(0.5, tones.CardBorder)
		}
		fg := tones.Secondary
		if primary {
			fg = p.Accent
		} else if btn.Hovered() || btn.Pressed() {
			fg = p.Text
		}
		btn.Children(func() {
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
		}).OnClick(onClick)
	}

	card := ui.Column(c.Key("session-goal-now-"+sess.ID)).FillWidth().MinWidth(0).
		Gap(0).Radius(13).Clip().
		Background(vis.cardBg).Border(0.5, vis.cardBorder)
	card.Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Padding(11, 14).Gap(9).Children(func() {
			// Main row: status medallion | objective + status pill & metrics | crisp 24pt actions.
			ui.Row(c.Key("session-goal-hdr-"+sess.ID)).FillWidth().MinWidth(0).Gap(11).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(32, 32).Radius(8).Center().Shrink(0).
					Background(vis.medallionBg).Border(0.5, vis.medallionBorder).Children(func() {
					vis.icon.standardView(c, vis.tone)
				})

				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, presentation.objective).
						FontSize(max(13, a.contentFontSize()-0.5)).FontWeight(600).
						TextColor(p.Text).FillWidth().MinWidth(0)

					ui.Row(c.Key("session-goal-meta-"+sess.ID)).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Row(c.Key("session-goal-chip-"+sess.ID)).Padding(2, 7).Radius(5).Gap(5).
							AlignItems(ui.Center).Shrink(0).Background(vis.chipBg).Children(func() {
							if vis.isActive && working {
								renderPixelOrbitSpinner(c, 9, t.Dark, sidebarStatusSpritePalette(vis.tone), disableMotion)
							} else {
								ui.Box(c).Size(5, 5).Radius(2.5).Background(vis.tone).Shrink(0)
							}
							ui.Text(c, presentation.title).FontSize(11).FontWeight(500).
								TextColor(vis.tone).SingleLine()
						})

						if presentation.usage != "" {
							ui.Text(c, presentation.usage).FontSize(11.5).FontFeatures("tnum").
								TextColor(tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0)
						}
					})
				})

				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					if presentation.canPause {
						goalPillBtn("goal-pause-"+sess.ID, tx.AgentGoalPauseAction(), false, func() {
							a.triggerAgentGoalPause(sess.ID, sv)
						})
					}
					if presentation.canResume && (!working || presentation.status == "paused" || presentation.pausedForBudget) {
						goalPillBtn("goal-resume-"+sess.ID, tx.AgentGoalResumeAction(), true, func() {
							a.triggerAgentGoalResume(blockID, sess.ID, sv)
						})
					}
					goalPillBtn("goal-clear-now-"+sess.ID, tx.AgentGoalClearAction(), false, func() {
						a.triggerAgentGoalClear(blockID, sess.ID, sv)
					})
				})
			})

			// Budget progress row with Kong HD-2D dither bar + tabular percentage.
			if presentation.hasBudget {
				pct := int(math.Round(float64(presentation.progress * 100)))
				pctColor := tones.Tertiary
				if presentation.pausedForBudget || presentation.progress >= 0.9 {
					pctColor = p.Warning
				}
				ui.Row(c.Key("session-goal-bar-row-"+sess.ID)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Grow(1).MinWidth(0).Children(func() {
						renderHD2DDitherProgressBar(c, "session-goal-bar-"+sess.ID, 6, presentation.progress, t.Dark, p, vis.barTone, disableMotion)
					})
					ui.Text(c, fmt.Sprintf("%d%%", pct)).FontSize(10.5).FontWeight(500).FontFeatures("tnum").
						TextColor(pctColor).SingleLine().Shrink(0)
				})
			}

			// Calm secondary notice when paused by budget exhaustion.
			if presentation.pausedForBudget {
				ui.Text(c, tx.AgentGoalPausedForBudget()).FontSize(11.5).
					TextColor(p.Warning).FillWidth().MinWidth(0)
			}
		})

		// Merged completion report section (Summary + Evidence from goal_complete).
		if hasCompletionDetail {
			ui.Box(c).Height(0.5).FillWidth().Background(vis.cardBorder)
			previewText := compSummary
			if previewText == "" {
				previewText = compRawDetail
			}
			toggleLabel := tx.SchedGoalEventSummaryLabel()
			toggleRow := ui.ButtonBase(c.Key("session-goal-comp-toggle-"+sess.ID)).
				FillWidth().MinWidth(0).Padding(7, 14).
				Label(toggleLabel)
			if toggleRow.Pressed() {
				toggleRow.Background(p.Text.Alpha(mapBoolFloat(t.Dark, 0.08, 0.055)))
			} else if toggleRow.Hovered() {
				toggleRow.Background(p.Text.Alpha(mapBoolFloat(t.Dark, 0.045, 0.03)))
			}
			toggleRow.Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, toggleLabel).FontSize(11).FontWeight(600).
						TextColor(tones.Tertiary).SingleLine().Shrink(0)
					if !compExpanded && previewText != "" {
						ui.Text(c, previewText).FontSize(11.5).TextColor(tones.Secondary).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					} else {
						ui.Box(c).Grow(1).MinWidth(0)
					}
					if compExpanded {
						profileDisclosureOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
					} else {
						profileDisclosureClosedIcon.standardView(c, tones.Tertiary).Shrink(0)
					}
				})
			})
			toggleRow.OnClick(func() {
				if sv == nil {
					return
				}
				if sv.expandedTools == nil {
					sv.expandedTools = make(map[string]bool)
				}
				sv.expandedTools[compExpandKey] = !compExpanded
				a.invalidateAllWindows()
			})

			if compExpanded {
				ui.Column(c.Key("session-goal-comp-body-"+sess.ID)).FillWidth().MinWidth(0).
					Padding(2, 14, 11, 14).Gap(8).Children(func() {
					if compSummary != "" {
						ui.Text(c, compSummary).FontSize(12).TextColor(p.Text).FillWidth().MinWidth(0)
					} else if compRawDetail != "" {
						ui.Text(c, compRawDetail).FontSize(12).TextColor(p.Text).FillWidth().MinWidth(0)
					}
					if compEvidence != "" {
						ui.Column(c).FillWidth().MinWidth(0).Gap(3).Children(func() {
							ui.Text(c, tx.SchedGoalEventEvidenceLabel()).FontSize(10.5).FontWeight(600).
								TextColor(tones.Tertiary).SingleLine()
							ui.Text(c, compEvidence).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
						})
					}
				})
			}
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

// localizeGoalStatusEventDetail extracts only optional budget constraints from
// backend FormatStatus strings ("Goal (Status: active | Turns: 0/12 ...): <objective>")
// so goal_set / goal_resumed timeline strips don't redundantly repeat the objective
// already shown in the user's /goal message and the Goal status card.
func localizeGoalStatusEventDetail(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "Goal (") {
		return trimmed
	}
	closeIdx := strings.Index(trimmed, "): ")
	if closeIdx < 0 {
		return ""
	}
	metaPart := trimmed[len("Goal ("):closeIdx]
	var budgetParts []string
	for _, seg := range strings.Split(metaPart, "|") {
		part := strings.TrimSpace(seg)
		switch {
		case strings.HasPrefix(part, "Turns: "):
			val := strings.TrimSpace(strings.TrimPrefix(part, "Turns: "))
			if usedStr, maxStr, ok := strings.Cut(val, "/"); ok {
				used, errU := strconv.Atoi(strings.TrimSpace(usedStr))
				maxV, errM := strconv.Atoi(strings.TrimSpace(maxStr))
				if errU == nil && errM == nil && maxV > 0 {
					budgetParts = append(budgetParts, tx.AgentGoalTurnsBudgetFmt(used, maxV))
				}
			}
		case strings.HasPrefix(part, "Tokens: "):
			val := strings.TrimSpace(strings.TrimPrefix(part, "Tokens: "))
			if usedStr, maxStr, ok := strings.Cut(val, "/"); ok {
				used, errU := strconv.ParseInt(strings.TrimSpace(usedStr), 10, 64)
				maxV, errM := strconv.ParseInt(strings.TrimSpace(maxStr), 10, 64)
				if errU == nil && errM == nil && maxV > 0 {
					budgetParts = append(budgetParts, tx.AgentGoalUsageBudgetFmt(
						formatAgentTokenCount(used),
						formatAgentTokenCount(maxV),
					))
				}
			}
		case strings.HasPrefix(part, "Remaining: "):
			if rem := strings.TrimSpace(strings.TrimPrefix(part, "Remaining: ")); rem != "" {
				budgetParts = append(budgetParts, rem)
			}
		}
	}
	return strings.Join(budgetParts, " · ")
}

// localizeGoalPausedEventDetail maps raw backend pause reasons into concise
// localized text and drops empty boilerplate like "paused by user".
func localizeGoalPausedEventDetail(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	low := strings.ToLower(trimmed)
	switch {
	case trimmed == "", low == "paused by user", low == "user_paused":
		return ""
	case strings.HasPrefix(trimmed, "Goal ("):
		return localizeGoalStatusEventDetail(tx, trimmed)
	case strings.HasPrefix(low, "turn budget reached ("):
		inner := strings.TrimSuffix(strings.TrimPrefix(low, "turn budget reached ("), ")")
		inner = strings.TrimSpace(strings.TrimSuffix(inner, "turns"))
		if usedStr, maxStr, ok := strings.Cut(inner, "/"); ok {
			used, errU := strconv.Atoi(strings.TrimSpace(usedStr))
			maxV, errM := strconv.Atoi(strings.TrimSpace(maxStr))
			if errU == nil && errM == nil {
				return tx.SchedGoalEventTurnsBudgetReachedFmt(used, maxV)
			}
		}
	case strings.HasPrefix(low, "token budget reached ("):
		inner := strings.TrimSuffix(strings.TrimPrefix(low, "token budget reached ("), ")")
		inner = strings.TrimSpace(strings.TrimSuffix(inner, "tokens"))
		if usedStr, maxStr, ok := strings.Cut(inner, "/"); ok {
			used, errU := strconv.ParseInt(strings.TrimSpace(usedStr), 10, 64)
			maxV, errM := strconv.ParseInt(strings.TrimSpace(maxStr), 10, 64)
			if errU == nil && errM == nil {
				return tx.SchedGoalEventTokensBudgetReachedFmt(
					formatAgentTokenCount(used),
					formatAgentTokenCount(maxV),
				)
			}
		}
	case strings.HasPrefix(low, "time budget deadline reached"):
		return tx.SchedGoalEventTimeBudgetReached()
	}
	return trimmed
}

// parseGoalCompletedDetail extracts structured Summary and Evidence sections
// emitted by HandleGoalComplete ("Summary: ...\nEvidence: ...").
func parseGoalCompletedDetail(raw string) (summary, evidence string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "Summary:") {
		return "", "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "Summary:"))
	if idx := strings.Index(rest, "\nEvidence:"); idx >= 0 {
		summary = strings.TrimSpace(rest[:idx])
		evidence = strings.TrimSpace(rest[idx+len("\nEvidence:"):])
		return summary, evidence, summary != "" || evidence != ""
	}
	return rest, "", rest != ""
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
