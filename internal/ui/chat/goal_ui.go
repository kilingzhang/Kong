package chat

import (
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/gateway"
	toolcards "kong/internal/ui/chat/toolcards"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"kong/locales"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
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

func (a *Controller) agentGoalPresentation(tx locales.Messages, goal *agentproto.GoalState, working bool) agentGoalPresentation {
	return a.agentGoalPresentationAt(tx, goal, working, time.Now())
}

func (a *Controller) agentGoalPresentationAt(tx locales.Messages, goal *agentproto.GoalState, working bool, now time.Time) agentGoalPresentation {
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

type agentGoalCardVisuals struct {
	tone       ui.Color
	cardBg     ui.Color
	tintedRim  ui.Color
	Icon       kit.IconRef
	isActive   bool
	isComplete bool
}

func agentGoalCardStyle(dark bool, p kit.Palette, tones kit.AgentTones, surf kit.AgentSurfaceSpec, pres agentGoalPresentation) agentGoalCardVisuals {
	isComplete := pres.Status == "complete" || pres.Status == "completed"
	isBlocked := pres.Status == "blocked"
	isActive := pres.Status == "active"

	// Match the opaque floating composer surface so the sticky-bottom Goal card
	// stays crisp over scrolled transcript lines in both Glass and Classic modes.
	cardBg := surf.PopoverBg
	cardBg.A = 255

	switch {
	case isComplete:
		return agentGoalCardVisuals{
			tone:       p.Success,
			cardBg:     cardBg,
			Icon:       kit.StatusDoneIcon,
			isComplete: true,
		}
	case pres.pausedForBudget:
		tintBg := cardBg.Mix(p.Warning, kit.MapBoolFloat(dark, 0.10, 0.055))
		tintBg.A = 255
		return agentGoalCardVisuals{
			tone:      p.Warning,
			cardBg:    tintBg,
			tintedRim: p.Warning.Alpha(kit.MapBoolFloat(dark, 0.36, 0.30)),
			Icon:      agentGoalIcon,
		}
	case isBlocked:
		tintBg := cardBg.Mix(p.Danger, kit.MapBoolFloat(dark, 0.10, 0.055))
		tintBg.A = 255
		return agentGoalCardVisuals{
			tone:      p.Danger,
			cardBg:    tintBg,
			tintedRim: p.Danger.Alpha(kit.MapBoolFloat(dark, 0.34, 0.28)),
			Icon:      kit.StatusErrorIcon,
		}
	case pres.Status == "paused":
		return agentGoalCardVisuals{
			tone:   tones.Secondary,
			cardBg: cardBg,
			Icon:   agentGoalIcon,
		}
	default:
		return agentGoalCardVisuals{
			tone:     p.Accent,
			cardBg:   cardBg,
			Icon:     agentGoalIcon,
			isActive: isActive,
		}
	}
}

// agentMergedGoalCompletedEvent finds the latest goal_completed milestone when the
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

// RenderRoomGoal draws the goal card of the chat a hive lives in, above the
// hive's composer (docs/specs/hive.md 7.2).
func (a *Controller) RenderRoomGoal(c *ui.Context, blockID, sessionID string) {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || sessionID == "" || blk.SessionID != sessionID {
		return
	}
	sess, ok := a.AgentFindSession(sessionID)
	if !ok || a.hiveSaidGoal(a.EffectiveSessionGoal(a.State.Sessions[sessionID], sess), sessionID) {
		return
	}
	t := c.Theme()
	p := a.Host.ThemePalette(t.Dark, kit.Colors(t.Dark))
	a.renderAgentSessionGoalLine(c, AgentComposerDeckArgs{
		T: t, P: p, Tones: a.Host.AgentChatTones(t, p), Tx: a.Host.Tx(c), BlockID: blockID,
		Pv: a.State.EnsurePaneView(blockID), Sv: a.State.Sessions[sessionID], Sess: sess,
	})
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

// renderGoalMark shows the goal's state in one place for every state, so the
// words after it stay put. A glyph is smaller than its box, which starts a
// little early to put the glyph in line with the goal below.
func renderGoalMark(c *ui.Context, vis agentGoalCardVisuals, working, dark, still bool) {
	ui.Box(c).Size(kit.UIIconSize, kit.UIIconSize).Margin(0, 0, 0, -2).Center().Shrink(0).Children(func() {
		if vis.isActive && working {
			kit.RenderPixelOrbitSpinner(c, 11, dark, kit.SidebarStatusSpritePalette(vis.tone), still)
		} else {
			vis.Icon.StandardView(c, vis.tone).Shrink(0)
		}
	})
}

func (a *Controller) renderAgentSessionGoalLine(c *ui.Context, args AgentComposerDeckArgs) {
	t, p, tones, tx, blockID, sv, sess :=
		args.T, args.P, args.Tones, args.Tx, args.BlockID, args.Sv, args.Sess
	goal := a.EffectiveSessionGoal(sv, sess)
	if goal == nil || strings.TrimSpace(goal.Objective) == "" {
		return
	}
	working := a.agentGoalWorking(sv, sess)
	presentation := a.agentGoalPresentationAt(tx, goal, working, c.Now())
	if presentation.objective == "" {
		return
	}
	a.leaveGoalToHive(tx, &presentation, sess.ID)

	surf := a.Host.AgentSurfaces(t, p)
	vis := agentGoalCardStyle(t.Dark, p, tones, surf, presentation)
	disableMotion := a.Host.AgentMotionDisabled(c)
	compactKB := a.Host.Viewport().DockedComposer && a.Host.Viewport().KeyboardOpen
	shortKB := compactKB && a.Host.Viewport().IsShort()

	var compSummary, compEvidence, compRawDetail string
	var hasCompletionDetail bool
	if vis.isComplete {
		if _, meta := AgentMergedGoalCompletedEvent(sv, goal); meta != nil {
			_, resolvedDetail := toolcards.ResolveSchedulerEventCopy(tx, meta, meta.Title, meta.Detail)
			if s, e, ok := ParseGoalCompletedDetail(resolvedDetail); ok {
				compSummary, compEvidence, hasCompletionDetail = s, e, true
			} else if strings.TrimSpace(resolvedDetail) != "" {
				compRawDetail = strings.TrimSpace(resolvedDetail)
				hasCompletionDetail = true
			}
		}
	}
	compExpandKey := "session-goal-completion-" + sess.ID
	compExpanded := !shortKB && sv != nil && sv.Disclosures.ExpandedTools != nil && sv.Disclosures.ExpandedTools[compExpandKey]

	btnHeight := float32(22)
	if kit.UsesTouchControls(c) {
		btnHeight = 28
	}
	goalActionBtn := func(key, label string, variant string, onClick func()) {
		a.renderAgentGoalActionButton(c, agentGoalActionBtnOpts{
			T: t, P: p, Tones: tones, height: btnHeight, Key: key, Label: label, variant: variant, onClick: onClick,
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
					renderGoalMark(c, vis, working, t.Dark, disableMotion)
					ui.Text(c, presentation.Title).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).
						TextColor(vis.tone).SingleLine().Shrink(0)
					if presentation.usage != "" {
						ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(tones.Tertiary.Alpha(0.65)).SingleLine().Shrink(0)
						ui.Text(c, presentation.usage).FontSize(kit.FontLabel).FontFeatures("tnum").
							TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
					}
				})

				ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					if presentation.canPause {
						goalActionBtn("goal-pause-"+sess.ID, tx.AgentGoalPauseAction(), "secondary", func() {
							a.TriggerAgentGoalPause(sess.ID, sv)
						})
					}
					if presentation.canResume && (!working || presentation.Status == "paused" || presentation.pausedForBudget) {
						goalActionBtn("goal-resume-"+sess.ID, tx.AgentGoalResumeAction(), "primary", func() {
							a.TriggerAgentGoalResume(blockID, sess.ID, sv)
						})
					}
					goalActionBtn("goal-clear-now-"+sess.ID, tx.AgentGoalClearAction(), "ghost", func() {
						a.TriggerAgentGoalClear(blockID, sess.ID, sv)
					})
				})
			})

			// Hero objective line with clean left alignment and strong hierarchy.
			// Keep long or multi-line objectives collapsed to one line by default so a
			// pasted spec never crowds the viewport while sticky at the bottom.
			longObjective := a.goalObjectiveFolds(presentation.objective, sess.ID)
			objExpandKey := "session-goal-objective-" + sess.ID
			objExpanded := !shortKB && longObjective && sv != nil && sv.Disclosures.ExpandedTools != nil && sv.Disclosures.ExpandedTools[objExpandKey]
			objFontSize := a.Host.ContentFontSize()
			goalMdOpts := a.AgentMarkdownOptions(c, t, args.Pv, blockID, args.ProjectRoot, tx, AgentMarkdownChatStyle)
			if cloned := toolcards.CloneMarkdownOptions(goalMdOpts); cloned != nil {
				if cloned.Theme != nil {
					theme := *cloned.Theme
					theme.FontSize = objFontSize
					theme.LineHeight = max(1.35, a.Host.ProseLineHeight()-0.10)
					cloned.Theme = &theme
				}
				goalMdOpts = cloned
			}
			renderObjective := func(source string, tone ui.Color, maxLines int) ui.Element {
				return a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
					T: t, Pv: args.Pv, BlockID: blockID, ProjectRoot: args.ProjectRoot, Tx: tx,
					Source: source, Style: AgentMarkdownChatStyle, MarkdownOpts: goalMdOpts,
					Tone: tone, ToneOverride: true, MaxLines: maxLines,
				})
			}
			if !longObjective {
				renderObjective(presentation.objective, p.Text, 0).FillWidth().MinWidth(0)
			} else {
				previewLine := FirstSingleLine(presentation.objective)
				objToggle := ui.ButtonBase(c.Key("session-goal-obj-toggle-"+sess.ID)).
					FillWidth().MinWidth(0).Radius(6).Padding(2, 0).Label(cleanAgentLabel(previewLine))
				if objToggle.Hovered() || objToggle.Pressed() {
					objToggle.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.04, 0.028)))
				}
				objToggle.Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
						renderObjective(joinWideLines(presentation.objective), p.Text, 1).Grow(1).MinWidth(0)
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
					if sv.Disclosures.ExpandedTools == nil {
						sv.Disclosures.ExpandedTools = make(map[string]bool)
					}
					sv.Disclosures.ExpandedTools[objExpandKey] = !objExpanded
					a.Host.InvalidateAllWindows()
				})
				if objExpanded {
					ui.Scroll(c.Key("session-goal-obj-scroll-"+sess.ID)).FillWidth().MaxHeight(120).
						ScrollbarAxes(false, true).MinWidth(0).Children(func() {
						ui.Box(c).FillWidth().MinWidth(0).Padding(2, 0, 2, 0).Children(func() {
							renderObjective(presentation.objective, tones.Secondary, 0).FillWidth().MinWidth(0)
						})
					})
				}
			}

			// Calm secondary notice when paused by provider limit.
			if presentation.pausedForBudget {
				ui.Text(c, tx.AgentGoalPausedForBudget()).FontSize(kit.FontLabel).
					TextColor(p.Warning).FillWidth().MinWidth(0)
			}
		})

		// Subtle recessed footer tray for merged goal_complete Summary + Evidence.
		if hasCompletionDetail && !shortKB {
			a.renderAgentSessionGoalCompletionFooter(c, args, agentGoalCompletionInfo{
				Summary: compSummary, evidence: compEvidence, rawDetail: compRawDetail,
				expandKey: compExpandKey, Expanded: compExpanded, PadX: padX,
			})
		}
	})
}

type agentGoalActionBtnOpts struct {
	T       *ui.Theme
	P       kit.Palette
	Tones   kit.AgentTones
	height  float32
	Key     string
	Label   string
	variant string
	onClick func()
}

type agentGoalCompletionInfo struct {
	Summary   string
	evidence  string
	rawDetail string
	expandKey string
	Expanded  bool
	PadX      float32
}

func (a *Controller) renderAgentGoalActionButton(c *ui.Context, o agentGoalActionBtnOpts) {
	btn := ui.ButtonBase(c.Key(o.Key)).Height(o.height).Padding(0, 8).Radius(6).Center().Shrink(0).Label(o.Label)
	var fg ui.Color
	weight := kit.WeightMedium
	switch o.variant {
	case "primary":
		btn.Padding(0, 9)
		weight = kit.WeightStrong
		fg = o.P.Accent
		bg := o.P.Accent.Alpha(kit.MapBoolFloat(o.T.Dark, 0.16, 0.11))
		if btn.Pressed() {
			bg = o.P.Accent.Alpha(kit.MapBoolFloat(o.T.Dark, 0.28, 0.22))
		} else if btn.Hovered() {
			bg = o.P.Accent.Alpha(kit.MapBoolFloat(o.T.Dark, 0.22, 0.16))
		}
		btn.Background(bg).Border(0.5, o.P.Accent.Alpha(kit.MapBoolFloat(o.T.Dark, 0.34, 0.26)))
	case "secondary":
		fg = o.Tones.Secondary
		if btn.Pressed() {
			btn.Background(o.P.Pressed)
			fg = o.P.Text
		} else if btn.Hovered() {
			btn.Background(o.P.Hover)
			fg = o.P.Text
		}
	default:
		fg = o.Tones.Tertiary
		if btn.Pressed() {
			btn.Background(o.P.Pressed)
			fg = o.P.Text
		} else if btn.Hovered() {
			btn.Background(o.P.Hover)
			fg = o.P.Text
		}
	}
	btn.Children(func() {
		ui.Text(c, o.Label).FontSize(kit.FontLabel).FontWeight(weight).TextColor(fg).SingleLine()
	}).OnClick(o.onClick)
}

func (a *Controller) renderAgentSessionGoalCompletionFooter(
	c *ui.Context, args AgentComposerDeckArgs, comp agentGoalCompletionInfo,
) {
	t, p, tones, tx, sv, sess := args.T, args.P, args.Tones, args.Tx, args.Sv, args.Sess
	dividerCol := tones.CardBorder.Alpha(kit.MapBoolFloat(t.Dark, 0.75, 0.65))
	footerBg := p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.032, 0.022))
	ui.Box(c).Height(0.5).FillWidth().Background(dividerCol)
	ui.Column(c).FillWidth().MinWidth(0).Background(footerBg).Children(func() {
		previewText := comp.Summary
		if previewText == "" {
			previewText = comp.rawDetail
		}
		toggleLabel := tx.SchedGoalEventSummaryLabel()
		toggleRow := ui.ButtonBase(c.Key("session-goal-comp-toggle-"+sess.ID)).
			FillWidth().MinWidth(0).Padding(8, comp.PadX).
			Label(toggleLabel)
		if toggleRow.Pressed() {
			toggleRow.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.06, 0.04)))
		} else if toggleRow.Hovered() {
			toggleRow.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.035, 0.022)))
		}
		toggleRow.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, toggleLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
					TextColor(tones.Tertiary).SingleLine().Shrink(0)
				if !comp.Expanded && previewText != "" {
					a.renderAgentSummaryPreviewMarkdown(c, t, args.BlockID, args.ProjectRoot, tx, previewText, tones.Secondary)
				} else {
					ui.Box(c).Grow(1).MinWidth(0)
				}
				if comp.Expanded {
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
			if sv.Disclosures.ExpandedTools == nil {
				sv.Disclosures.ExpandedTools = make(map[string]bool)
			}
			sv.Disclosures.ExpandedTools[comp.expandKey] = !comp.Expanded
			a.Host.InvalidateAllWindows()
		})
		if comp.Expanded {
			ui.Scroll(c.Key("session-goal-comp-scroll-"+sess.ID)).FillWidth().MaxHeight(168).
				ScrollbarAxes(false, true).MinWidth(0).Children(func() {
				ui.Column(c.Key("session-goal-comp-body-"+sess.ID)).FillWidth().MinWidth(0).
					Padding(0, comp.PadX, 11, comp.PadX).Gap(9).Children(func() {
					if comp.Summary != "" {
						a.renderAgentSummaryMarkdown(c, t, args.Pv, args.BlockID, args.ProjectRoot, tx, comp.Summary)
					} else if comp.rawDetail != "" {
						a.renderAgentSummaryMarkdown(c, t, args.Pv, args.BlockID, args.ProjectRoot, tx, comp.rawDetail)
					}
					if comp.evidence != "" {
						ui.Column(c).FillWidth().MinWidth(0).Gap(4).Children(func() {
							ui.Text(c, tx.SchedGoalEventEvidenceLabel()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
								TextColor(tones.Tertiary).SingleLine()
							a.renderAgentSummaryMarkdown(c, t, args.Pv, args.BlockID, args.ProjectRoot, tx, comp.evidence)
						})
					}
				})
			})
		}
	})
}

func (a *Controller) TriggerAgentGoalPause(sessionID string, sv *SessionView) {
	if !a.HasAttachedServerForSession(sessionID) {
		a.Host.QueueToast("error", a.Host.Msg().ServerDisconnected(), "")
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

// parseGoalCompletedDetail extracts structured Summary and Evidence sections
// emitted by HandleGoalComplete ("Summary: ...\nEvidence: ...").
func ParseGoalCompletedDetail(raw string) (summary, evidence string, ok bool) {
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
		tx := a.Host.Msg()
		switch command.Type {
		case agentproto.GoalCommandShow:
			if sv.Goal == nil {
				a.Host.QueueToast("info", tx.AgentGoalNone(), "")
			} else {
				presentation := a.agentGoalPresentation(tx, sv.Goal, false)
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
	a.finishAgentGoalCommandNotice(sessionID, a.Host.Msg().AgentGoalNone(), sv)
}
