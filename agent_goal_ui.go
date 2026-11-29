package main

import (
	"kong/internal/agentproto"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"kong/locales"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

type agentGoalPresentation struct {
	status          string
	title           string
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

func (a *app) agentGoalPresentation(tx locales.Messages, goal *agentproto.GoalState, working bool) agentGoalPresentation {
	return a.agentGoalPresentationAt(tx, goal, working, time.Now())
}

func (a *app) agentGoalPresentationAt(tx locales.Messages, goal *agentproto.GoalState, working bool, now time.Time) agentGoalPresentation {
	_ = now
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
		usage = append(usage, formatAgentWorkDuration(goal.TimeUsedSeconds*1000))
	}
	pausedForBudget := status == "budget_limited" || status == "usage_limited"
	isComplete := status == "complete" || status == "completed"
	return agentGoalPresentation{
		status:          status,
		title:           title,
		objective:       strings.TrimSpace(goal.Objective),
		usage:           strings.Join(usage, " · "),
		canPause:        status == "active",
		canResume:       !isComplete && (status != "active" || !working),
		pausedForBudget: pausedForBudget,
	}
}

func (a *app) effectiveSessionGoal(sv *agentSessionView, sess agentproto.Session) *agentproto.GoalState {
	if sv != nil && sv.goal != nil {
		return sv.goal
	}
	return sess.Schedulers.Goal
}

type agentGoalCardVisuals struct {
	tone       ui.Color
	cardBg     ui.Color
	tintedRim  ui.Color
	icon       kit.IconRef
	isActive   bool
	isComplete bool
}

func agentGoalCardStyle(dark bool, p kit.Palette, tones agentTones, surf kit.AgentSurfaceSpec, pres agentGoalPresentation) agentGoalCardVisuals {
	isComplete := pres.status == "complete" || pres.status == "completed"
	isBlocked := pres.status == "blocked"
	isActive := pres.status == "active"

	// Match the opaque floating composer surface so the sticky-bottom Goal card
	// stays crisp over scrolled transcript lines in both Glass and Classic modes.
	cardBg := surf.PopoverBg
	cardBg.A = 255

	switch {
	case isComplete:
		return agentGoalCardVisuals{
			tone:       p.Success,
			cardBg:     cardBg,
			icon:       kit.StatusDoneIcon,
			isComplete: true,
		}
	case pres.pausedForBudget:
		tintBg := cardBg.Mix(p.Warning, kit.MapBoolFloat(dark, 0.10, 0.055))
		tintBg.A = 255
		return agentGoalCardVisuals{
			tone:      p.Warning,
			cardBg:    tintBg,
			tintedRim: p.Warning.Alpha(kit.MapBoolFloat(dark, 0.36, 0.30)),
			icon:      agentGoalIcon,
		}
	case isBlocked:
		tintBg := cardBg.Mix(p.Danger, kit.MapBoolFloat(dark, 0.10, 0.055))
		tintBg.A = 255
		return agentGoalCardVisuals{
			tone:      p.Danger,
			cardBg:    tintBg,
			tintedRim: p.Danger.Alpha(kit.MapBoolFloat(dark, 0.34, 0.28)),
			icon:      kit.StatusErrorIcon,
		}
	case pres.status == "paused":
		return agentGoalCardVisuals{
			tone:   tones.Secondary,
			cardBg: cardBg,
			icon:   agentGoalIcon,
		}
	default:
		return agentGoalCardVisuals{
			tone:     p.Accent,
			cardBg:   cardBg,
			icon:     agentGoalIcon,
			isActive: isActive,
		}
	}
}

// agentMergedGoalCompletedEvent finds the latest goal_completed milestone when the
// session's current Goal is completed so its Summary/Evidence renders merged inside
// the bottom Goal card instead of duplicating a second "Goal completed" card in the trace.
func agentMergedGoalCompletedEvent(sv *agentSessionView, goal *agentproto.GoalState) (*agentRenderItem, *agentproto.SchedulerEventMeta) {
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
	for i := len(sv.items) - 1; i >= 0; i-- {
		it := sv.items[i]
		if it != nil && it.Kind == "scheduler_event" && it.SchedulerEvent != nil &&
			strings.EqualFold(strings.TrimSpace(it.SchedulerEvent.EventKind), "goal_completed") &&
			matchesGoalWindow(it.SchedulerEvent) {
			return it, it.SchedulerEvent
		}
	}
	for i := len(sv.schedUI.schedulerEvents) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(sv.schedUI.schedulerEvents[i].EventKind), "goal_completed") &&
			matchesGoalWindow(&sv.schedUI.schedulerEvents[i]) {
			ev := sv.schedUI.schedulerEvents[i]
			return nil, &ev
		}
	}
	return nil, nil
}

func (a *app) renderAgentSessionGoalLine(c *ui.Context, args agentComposerDeckArgs) {
	t, p, tones, tx, blockID, sv, sess :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.sv, args.sess
	goal := a.effectiveSessionGoal(sv, sess)
	if goal == nil || strings.TrimSpace(goal.Objective) == "" {
		return
	}
	working := sess.HasActiveWork() || (sv != nil && (sv.status == "running" || sv.activeTurnID != ""))
	presentation := a.agentGoalPresentationAt(tx, goal, working, c.Now())
	if presentation.objective == "" {
		return
	}

	surf := a.agentSurfaces(t, p)
	vis := agentGoalCardStyle(t.Dark, p, tones, surf, presentation)
	disableMotion := a.agentMotionDisabled(c)
	compactKB := a.viewport.DockedComposer && a.viewport.KeyboardOpen
	shortKB := compactKB && a.viewport.IsShort()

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
	compExpanded := !shortKB && sv != nil && sv.disclosures.expandedTools != nil && sv.disclosures.expandedTools[compExpandKey]

	btnHeight := float32(22)
	if kit.UsesTouchControls(c) {
		btnHeight = 28
	}
	goalActionBtn := func(key, label string, variant string, onClick func()) {
		a.renderAgentGoalActionButton(c, agentGoalActionBtnOpts{
			t: t, p: p, tones: tones, height: btnHeight, key: key, label: label, variant: variant, onClick: onClick,
		})
	}

	card := ui.Column(c.Key("session-goal-now-" + sess.ID)).FillWidth().MinWidth(0).Shrink(0).
		Gap(0).Radius(13).Clip().Background(vis.cardBg)
	if vis.tintedRim.A > 0 {
		card.Border(0.75, vis.tintedRim)
	} else {
		kit.ApplyHD2DCrystalRim(card, t.Dark, c.Preferences().HighContrast, p, 13, 0)
	}
	if t.Dark {
		card.Shadow(0, 4, 16, -2, ui.RGBA(0, 0, 0, 0.28))
	} else {
		card.Shadow(0, 3, 14, -2, ui.RGBA(15, 18, 30, 0.065))
	}

	padTop, padX, padBot, bodyGap := float32(10), float32(14), float32(11), float32(5)
	if compactKB {
		padTop, padX, padBot, bodyGap = 8, 12, 8, 3
	}

	card.Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Padding(padTop, padX, padBot, padX).Gap(bodyGap).Children(func() {
			// Eyebrow row: crisp unboxed semantic icon + status + tabular metrics | quiet ghost actions.
			ui.Row(c.Key("session-goal-hdr-" + sess.ID)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Row(c.Key("session-goal-meta-" + sess.ID)).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
					if vis.isActive && working {
						kit.RenderPixelOrbitSpinner(c, 11, t.Dark, sidebarStatusSpritePalette(vis.tone), disableMotion)
					} else {
						vis.icon.StandardView(c, vis.tone).Shrink(0)
					}
					ui.Text(c, presentation.title).FontSize(11.5).FontWeight(600).
						TextColor(vis.tone).SingleLine().Shrink(0)
					if presentation.usage != "" {
						ui.Text(c, "·").FontSize(11.5).TextColor(tones.Tertiary.Alpha(0.65)).SingleLine().Shrink(0)
						ui.Text(c, presentation.usage).FontSize(11.5).FontFeatures("tnum").
							TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
					}
				})

				ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					if presentation.canPause {
						goalActionBtn("goal-pause-"+sess.ID, tx.AgentGoalPauseAction(), "secondary", func() {
							a.triggerAgentGoalPause(sess.ID, sv)
						})
					}
					if presentation.canResume && (!working || presentation.status == "paused" || presentation.pausedForBudget) {
						goalActionBtn("goal-resume-"+sess.ID, tx.AgentGoalResumeAction(), "primary", func() {
							a.triggerAgentGoalResume(blockID, sess.ID, sv)
						})
					}
					goalActionBtn("goal-clear-now-"+sess.ID, tx.AgentGoalClearAction(), "ghost", func() {
						a.triggerAgentGoalClear(blockID, sess.ID, sv)
					})
				})
			})

			// Hero objective line with clean left alignment and strong hierarchy.
			// Keep long or multi-line objectives collapsed to one line by default so a
			// pasted spec never crowds the viewport while sticky at the bottom.
			longObjective := strings.ContainsAny(presentation.objective, "\r\n") || utf8.RuneCountInString(presentation.objective) > 96
			objExpandKey := "session-goal-objective-" + sess.ID
			objExpanded := !shortKB && longObjective && sv != nil && sv.disclosures.expandedTools != nil && sv.disclosures.expandedTools[objExpandKey]
			objFontSize := max(13.5, a.contentFontSize())
			if !longObjective {
				ui.Text(c, presentation.objective).
					FontSize(objFontSize).FontWeight(600).
					TextColor(p.Text).FillWidth().MinWidth(0)
			} else {
				previewLine := firstSingleLine(presentation.objective)
				objToggle := ui.ButtonBase(c.Key("session-goal-obj-toggle-"+sess.ID)).
					FillWidth().MinWidth(0).Radius(6).Padding(2, 0).Label(previewLine)
				if objToggle.Hovered() || objToggle.Pressed() {
					objToggle.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.04, 0.028)))
				}
				objToggle.Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, previewLine).
							FontSize(objFontSize).FontWeight(600).
							TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if objExpanded {
							kit.ProfileDisclosureOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
						} else {
							kit.ProfileDisclosureClosedIcon.StandardView(c, tones.Tertiary).Shrink(0)
						}
					})
				}).OnClick(func() {
					if sv == nil {
						return
					}
					if sv.disclosures.expandedTools == nil {
						sv.disclosures.expandedTools = make(map[string]bool)
					}
					sv.disclosures.expandedTools[objExpandKey] = !objExpanded
					a.invalidateAllWindows()
				})
				if objExpanded {
					ui.Scroll(c.Key("session-goal-obj-scroll-"+sess.ID)).FillWidth().MaxHeight(120).
						ScrollbarAxes(false, true).MinWidth(0).Children(func() {
						ui.Text(c, presentation.objective).
							FontSize(max(12.5, a.contentFontSize()-0.5)).
							TextColor(tones.Secondary).FillWidth().MinWidth(0).Padding(2, 0, 2, 0)
					})
				}
			}

			// Calm secondary notice when paused by provider limit.
			if presentation.pausedForBudget {
				ui.Text(c, tx.AgentGoalPausedForBudget()).FontSize(11.5).
					TextColor(p.Warning).FillWidth().MinWidth(0)
			}
		})

		// Subtle recessed footer tray for merged goal_complete Summary + Evidence.
		if hasCompletionDetail && !shortKB {
			a.renderAgentSessionGoalCompletionFooter(c, args, agentGoalCompletionInfo{
				summary: compSummary, evidence: compEvidence, rawDetail: compRawDetail,
				expandKey: compExpandKey, expanded: compExpanded, padX: padX,
			})
		}
	})
}

type agentGoalActionBtnOpts struct {
	t       *ui.Theme
	p       kit.Palette
	tones   agentTones
	height  float32
	key     string
	label   string
	variant string
	onClick func()
}

type agentGoalCompletionInfo struct {
	summary   string
	evidence  string
	rawDetail string
	expandKey string
	expanded  bool
	padX      float32
}

func (a *app) renderAgentGoalActionButton(c *ui.Context, o agentGoalActionBtnOpts) {
	btn := ui.ButtonBase(c.Key(o.key)).Height(o.height).Padding(0, 8).Radius(6).Center().Shrink(0).Label(o.label)
	var fg ui.Color
	weight := 500
	switch o.variant {
	case "primary":
		btn.Padding(0, 9)
		weight = 600
		fg = o.p.Accent
		bg := o.p.Accent.Alpha(kit.MapBoolFloat(o.t.Dark, 0.16, 0.11))
		if btn.Pressed() {
			bg = o.p.Accent.Alpha(kit.MapBoolFloat(o.t.Dark, 0.28, 0.22))
		} else if btn.Hovered() {
			bg = o.p.Accent.Alpha(kit.MapBoolFloat(o.t.Dark, 0.22, 0.16))
		}
		btn.Background(bg).Border(0.5, o.p.Accent.Alpha(kit.MapBoolFloat(o.t.Dark, 0.34, 0.26)))
	case "secondary":
		fg = o.tones.Secondary
		if btn.Pressed() {
			btn.Background(o.p.Pressed)
			fg = o.p.Text
		} else if btn.Hovered() {
			btn.Background(o.p.Hover)
			fg = o.p.Text
		}
	default:
		fg = o.tones.Tertiary
		if btn.Pressed() {
			btn.Background(o.p.Pressed)
			fg = o.p.Text
		} else if btn.Hovered() {
			btn.Background(o.p.Hover)
			fg = o.p.Text
		}
	}
	btn.Children(func() {
		ui.Text(c, o.label).FontSize(11.5).FontWeight(weight).TextColor(fg).SingleLine()
	}).OnClick(o.onClick)
}

func (a *app) renderAgentSessionGoalCompletionFooter(
	c *ui.Context, args agentComposerDeckArgs, comp agentGoalCompletionInfo,
) {
	t, p, tones, tx, sv, sess := args.t, args.p, args.tones, args.tx, args.sv, args.sess
	dividerCol := tones.CardBorder.Alpha(kit.MapBoolFloat(t.Dark, 0.75, 0.65))
	footerBg := p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.032, 0.022))
	ui.Box(c).Height(0.5).FillWidth().Background(dividerCol)
	ui.Column(c).FillWidth().MinWidth(0).Background(footerBg).Children(func() {
		previewText := comp.summary
		if previewText == "" {
			previewText = comp.rawDetail
		}
		toggleLabel := tx.SchedGoalEventSummaryLabel()
		toggleRow := ui.ButtonBase(c.Key("session-goal-comp-toggle-"+sess.ID)).
			FillWidth().MinWidth(0).Padding(8, comp.padX).
			Label(toggleLabel)
		if toggleRow.Pressed() {
			toggleRow.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.06, 0.04)))
		} else if toggleRow.Hovered() {
			toggleRow.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.035, 0.022)))
		}
		toggleRow.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, toggleLabel).FontSize(11).FontWeight(600).
					TextColor(tones.Tertiary).SingleLine().Shrink(0)
				if !comp.expanded && previewText != "" {
					ui.Text(c, previewText).FontSize(12).TextColor(tones.Secondary).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).MinWidth(0)
				}
				if comp.expanded {
					kit.ProfileDisclosureOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
				} else {
					kit.ProfileDisclosureClosedIcon.StandardView(c, tones.Tertiary).Shrink(0)
				}
			})
		})
		toggleRow.OnClick(func() {
			if sv == nil {
				return
			}
			if sv.disclosures.expandedTools == nil {
				sv.disclosures.expandedTools = make(map[string]bool)
			}
			sv.disclosures.expandedTools[comp.expandKey] = !comp.expanded
			a.invalidateAllWindows()
		})
		if comp.expanded {
			ui.Scroll(c.Key("session-goal-comp-scroll-"+sess.ID)).FillWidth().MaxHeight(168).
				ScrollbarAxes(false, true).MinWidth(0).Children(func() {
				ui.Column(c.Key("session-goal-comp-body-"+sess.ID)).FillWidth().MinWidth(0).
					Padding(0, comp.padX, 11, comp.padX).Gap(9).Children(func() {
					if comp.summary != "" {
						ui.Text(c, comp.summary).FontSize(12.5).TextColor(p.Text).FillWidth().MinWidth(0)
					} else if comp.rawDetail != "" {
						ui.Text(c, comp.rawDetail).FontSize(12.5).TextColor(p.Text).FillWidth().MinWidth(0)
					}
					if comp.evidence != "" {
						ui.Column(c).FillWidth().MinWidth(0).Gap(4).Children(func() {
							ui.Text(c, tx.SchedGoalEventEvidenceLabel()).FontSize(11).FontWeight(600).
								TextColor(tones.Tertiary).SingleLine()
							ui.Text(c, comp.evidence).FontSize(12).TextColor(tones.Secondary).FillWidth().MinWidth(0)
						})
					}
				})
			})
		}
	})
}

func (a *app) triggerAgentGoalPause(sessionID string, sv *agentSessionView) {
	var prev *agentproto.GoalState
	if sv != nil && sv.goal != nil {
		prev = sv.goal.Clone()
		cp := sv.goal.Clone()
		cp.Status = "paused"
		sv.goal = cp
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentGoalPause(sessionID, "user_paused", func(_ AgentGoalActionResult, err error) {
			if err != nil {
				if sv != nil {
					sv.goal = prev
					sv.contentSeq++
					a.invalidateAllWindows()
				}
				a.shell().QueueToast("error", err.Error(), "")
			}
		})
	}
}

func (a *app) triggerAgentGoalResume(blockID, sessionID string, sv *agentSessionView) {
	var prev *agentproto.GoalState
	if sv != nil && sv.goal != nil {
		prev = sv.goal.Clone()
		cp := sv.goal.Clone()
		cp.Status = "active"
		sv.goal = cp
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentGoalResume(sessionID, 0, 0, 0, true, func(_ AgentGoalActionResult, err error) {
			if err != nil {
				if sv != nil {
					sv.goal = prev
					sv.contentSeq++
					a.invalidateAllWindows()
				}
				a.shell().QueueToast("error", err.Error(), "")
			}
		})
		return
	}
	if blockID != "" {
		a.agentSubmitGoalCommand(blockID, "/goal resume")
	}
}

func (a *app) triggerAgentGoalClear(blockID, sessionID string, sv *agentSessionView) {
	var prev *agentproto.GoalState
	if sv != nil {
		prev = sv.goal.Clone()
		sv.goal = nil
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentGoalClear(sessionID, func(_ AgentGoalActionResult, err error) {
			if err != nil {
				if sv != nil {
					sv.goal = prev
					sv.contentSeq++
					a.invalidateAllWindows()
				}
				a.shell().QueueToast("error", err.Error(), "")
			}
		})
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
	return a.hasControlBackendFor(sid)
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

	command := agentproto.ParseGoalCommand(prompt, false)
	if command != nil {
		tx := a.msg()
		switch command.Type {
		case agentproto.GoalCommandShow:
			if sv.goal == nil {
				a.shell().QueueToast("info", tx.AgentGoalNone(), "")
			} else {
				presentation := a.agentGoalPresentation(tx, sv.goal, false)
				summary := presentation.title
				if presentation.objective != "" {
					summary += ": " + presentation.objective
				}
				a.shell().QueueToast("info", summary, "")
			}
		case agentproto.GoalCommandClear:
			if sv.goal == nil {
				a.shell().QueueToast("info", tx.AgentGoalNone(), "")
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
	a.shell().QueueToast("info", notice, "")
	a.invalidateAllWindows()
}

func (a *app) finishAgentGoalCommandNoGoal(sessionID string, sv *agentSessionView) {
	a.finishAgentGoalCommandNotice(sessionID, a.msg().AgentGoalNone(), sv)
}
