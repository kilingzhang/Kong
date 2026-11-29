package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
	"strconv"
	"strings"
)

func (a *app) prepareAgentImageViewCard(c *ui.Context, args agentToolCardPrepArgs) agentToolCardPrep {
	p, tones, ct, tx, blockID, projectRoot, item, view :=
		args.p, args.tones, args.ct, args.tx, args.blockID, args.projectRoot, args.item, args.image
	if view == nil || view.target.Path == "" {
		return agentToolCardPrep{}
	}
	rel := kit.FirstNonEmptyString(kit.RelPath(projectRoot, item.Query), item.Query)
	target := view.target
	services := c.Services()
	openSplit := func() {
		a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, target)
		services.Invalidate()
	}
	itemKey := agentItemKey(item)
	thumb := &view.lastGood
	hasThumb := view.hasThumbnail()

	renderBody := func(fullView bool) {
		rPad := float32(8)
		if fullView {
			rPad = 12
		}
		if !hasThumb {
			ui.Box(c).Padding(6, rPad, 6, 8).FillWidth().MinWidth(0).Children(func() {
				btn := ui.ButtonBase(c.Key("img-open-"+itemKey)).Height(22).Padding(0, 6).Radius(5).
					Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
					Label(rel).Tooltip(tx.FilePreviewOpenSplit())
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if btn.Hovered() {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					agentVisionIcon.StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, rel).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					kit.ExternalOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
				})
				btn.OnClick(openSplit)
			})
			return
		}
		ui.Column(c).Padding(8, rPad, 8, 8).Gap(5).FillWidth().MinWidth(0).Children(func() {
			w, h := ui.ImageSize(thumb.src)
			scale := min(1, 288/max(1, w), 160/max(1, h))
			label := tx.AgentPreviewFileTooltip(rel)
			picBtn := ui.ButtonBase(c.Key("img-thumb-"+itemKey)).Size(max(24, w*scale), max(24, h*scale)).
				MaxWidthPercent(100).MinWidth(0).AlignSelf(ui.Start).Radius(6).Clip().Center().
				Label(label).Tooltip(label)
			if picBtn.Hovered() || picBtn.FocusVisible() {
				picBtn.Border(1, p.Accent)
			} else {
				picBtn.Border(0.5, ct.Sep)
			}
			picBtn.Children(func() {
				ui.Image(c, thumb.src).Fill().Fit(ui.Contain)
			})
			picBtn.OnClick(func() {
				a.openImagePreviewFromThumb(rel, thumb, nil)
			})
			if thumb.w > 0 && thumb.h > 0 {
				meta := strconv.Itoa(thumb.w) + "×" + strconv.Itoa(thumb.h)
				if thumb.size > 0 {
					meta += " · " + kit.FormatByteSize(thumb.size)
				}
				ui.Text(c, meta).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10)).TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine()
			}
		})
	}
	return agentToolCardPrep{
		actions: []agentToolCardAction{{
			kind:    "open",
			key:     "img-" + itemKey,
			label:   rel,
			tooltip: tx.FilePreviewOpenSplit(),
			onOpen:  openSplit,
		}},
		renderBody: renderBody,
	}
}

// ---- Plan Card ----

type agentPlanStep struct {
	state string // "done", "doing", "todo"
	label string
}

func stripPlanStepListPrefix(s string) string {
	if len(s) >= 2 && (s[0] == '-' || s[0] == '*' || s[0] == '+') && (s[1] == ' ' || s[1] == '\t') {
		return strings.TrimSpace(s[2:])
	}
	digits := 0
	for digits < len(s) && s[digits] >= '0' && s[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits+1 < len(s) && (s[digits] == '.' || s[digits] == ')') && (s[digits+1] == ' ' || s[digits+1] == '\t') {
		return strings.TrimSpace(s[digits+2:])
	}
	return s
}

func parseAgentPlanBody(body string) (notes string, steps []agentPlanStep) {
	var noteLines []string
	markers := []struct {
		prefix string
		state  string
	}{
		{"[x] ", "done"},
		{"[X] ", "done"},
		{"[-] ", "doing"},
		{"[›] ", "doing"},
		{"[>] ", "doing"},
		{"[~] ", "doing"},
		{"[ ] ", "todo"},
	}
	for _, raw := range kit.SplitLines(body) {
		cleaned := stripPlanStepListPrefix(strings.TrimSpace(raw))
		matched := false
		for _, m := range markers {
			if rest, ok := strings.CutPrefix(cleaned, m.prefix); ok {
				steps = append(steps, agentPlanStep{state: m.state, label: strings.TrimSpace(rest)})
				matched = true
				break
			}
		}
		if !matched {
			noteLines = append(noteLines, raw)
		}
	}
	return strings.TrimSpace(strings.Join(noteLines, "\n")), steps
}

func agentChecklistSummary(body string) (done, total int, current string) {
	if strings.TrimSpace(body) == "" {
		return 0, 0, ""
	}
	_, steps := parseAgentPlanBody(body)
	total = len(steps)
	firstTodo := ""
	for _, st := range steps {
		switch st.state {
		case "done":
			done++
		case "doing":
			if current == "" {
				current = firstSingleLine(st.label)
			}
		case "todo":
			if firstTodo == "" {
				firstTodo = firstSingleLine(st.label)
			}
		}
	}
	if current == "" {
		current = firstTodo
	}
	return done, total, current
}

func matchMarkdownFenceLine(line string) (marker, info string, ok bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return "", "", false
	}
	ch := line[i]
	start := i
	for i < len(line) && line[i] == ch {
		i++
	}
	if i-start < 3 {
		return "", "", false
	}
	return line[start:i], line[i:], true
}

func parseMarkdownHeadingLine(line string) (text string, empty bool, ok bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	hashes := 0
	for i+hashes < len(line) && hashes < 7 && line[i+hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 {
		return "", false, false
	}
	pos := i + hashes
	if pos == len(line) {
		return "", true, true
	}
	if line[pos] != ' ' && line[pos] != '\t' {
		return "", false, false
	}
	rest := strings.TrimSpace(line[pos:])
	return rest, rest == "", true
}

func proposedPlanTitle(planMarkdown string) string {
	fence := ""
	for _, raw := range kit.SplitLines(planMarkdown) {
		marker, info, isFence := matchMarkdownFenceLine(raw)
		if fence != "" {
			if isFence && marker[0] == fence[0] && len(marker) >= len(fence) && strings.TrimSpace(info) == "" {
				fence = ""
			}
			continue
		}
		if isFence && (marker[0] != '`' || !strings.ContainsRune(info, '`')) {
			fence = marker
			continue
		}
		if heading, empty, ok := parseMarkdownHeadingLine(raw); ok && !empty {
			return heading
		}
	}
	return ""
}

func stripDisplayedPlanMarkdown(planMarkdown string) string {
	trimmed := strings.TrimRight(planMarkdown, " \t\r\n")
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	start := 0
	for start < len(lines) {
		if strings.TrimSpace(lines[start]) == "" {
			start++
			continue
		}
		if _, empty, ok := parseMarkdownHeadingLine(lines[start]); ok && empty {
			start++
			continue
		}
		break
	}
	if start < len(lines) {
		if _, empty, ok := parseMarkdownHeadingLine(lines[start]); ok && !empty {
			start++
		}
	}
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start < len(lines) {
		if heading, empty, ok := parseMarkdownHeadingLine(lines[start]); ok && !empty && strings.EqualFold(heading, "summary") {
			start++
			for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
				start++
			}
		}
	}
	return strings.TrimSpace(strings.Join(lines[start:], "\n"))
}

func agentPlanStepLabel(tx locales.Messages, item *agentRenderItem) string {
	if item == nil {
		return tx.AgentToolPlan()
	}
	if item.Source == "proposed" {
		if title := proposedPlanTitle(item.Text); title != "" {
			return title
		}
		if !item.Completed || item.Status == "running" {
			return tx.AgentToolRunningProposedPlan()
		}
		return tx.AgentToolProposedPlan()
	}
	done, total, current := agentChecklistSummary(item.Text)
	if total > 0 && current != "" {
		return tx.AgentToolTasksCurrent(strconv.Itoa(done), strconv.Itoa(total), current)
	}
	if total > 0 {
		return tx.AgentToolTasksDone(strconv.Itoa(done), strconv.Itoa(total))
	}
	return tx.AgentToolPlan()
}

func (a *app) prepareAgentPlanCard(
	c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages,
	cardMdOpts *markdown.Options, item *agentRenderItem,
) agentToolCardPrep {
	itemKey := agentItemKey(item)
	body := strings.TrimSpace(item.Text)
	if body == "" {
		return agentToolCardPrep{}
	}
	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("plan-"+itemKey, tx.AgentCopyOutput(), body); ok {
		actions = append(actions, copyAct)
	}
	notes, steps := parseAgentPlanBody(body)
	if item.Source == "proposed" || len(steps) == 0 {
		displayed := body
		if item.Source == "proposed" && proposedPlanTitle(body) != "" {
			if stripped := stripDisplayedPlanMarkdown(body); stripped != "" {
				displayed = stripped
			}
		}
		rawLines := kit.SplitLines(displayed)
		hasMore := len(rawLines) > 10
		hidden := 0
		if hasMore {
			hidden = len(rawLines) - 7
		}
		renderBody := func(fullView bool) {
			shown := displayed
			if hasMore && !fullView {
				shown = strings.Join(rawLines[:7], "\n") + "\n\n…"
			}
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			ui.Box(c.Key("trace-plan-md-"+itemKey)).Padding(7, rPad, 7, 9).MinWidth(0).FillWidth().Children(func() {
				workbench.RenderMarkdown(c, shown, cardMdOpts, false)
			})
		}
		return agentToolCardPrep{
			hasMore:     hasMore,
			hiddenLines: hidden,
			actions:     actions,
			renderBody:  renderBody,
		}
	}

	win := computeAgentLineWindow(len(steps), 6, 0, 1)
	hasMore := win.hiddenCount > 0

	renderBody := func(fullView bool) {
		w := win
		if fullView {
			w = computeAgentLineWindow(len(steps), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c).Padding(7, rPad, 7, 9).Gap(4).FillWidth().MinWidth(0).Children(func() {
			if notes != "" {
				ui.Box(c.Key("trace-plan-notes-" + itemKey)).MinWidth(0).FillWidth().Children(func() {
					workbench.RenderMarkdown(c, notes, cardMdOpts, false)
				})
			}
			for i := 0; i < w.headEnd; i++ {
				st := steps[i]
				ui.Row(c).Gap(7).AlignItems(ui.Start).FillWidth().MinWidth(0).Children(func() {
					ui.Box(c).Size(15, 17).Center().Shrink(0).Children(func() {
						switch st.state {
						case "done":
							agentSettleCheckIcon.StandardView(c, p.Success.Mix(tones.Secondary, 0.15))
						case "doing":
							ui.Box(c).Size(10, 10).Radius(5).Border(1.3, p.Accent).Center().Children(func() {
								ui.Box(c).Size(4, 4).Radius(2).Background(p.Accent)
							})
						default:
							ui.Box(c).Size(10, 10).Radius(5).Border(1.1, tones.Tertiary.Alpha(0.85))
						}
					})
					textCol := p.Text
					if st.state == "done" {
						textCol = tones.Secondary
					}
					ui.Text(c, st.label).FontSize(11.5).TextColor(textCol).MinWidth(0).Grow(1)
				})
			}
			if w.hiddenCount > 0 {
				ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
			}
		})
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Collab / Subagent Card ----

func (a *app) prepareAgentCollabCard(
	c *ui.Context, p kit.Palette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	cardMdOpts *markdown.Options, item *agentRenderItem,
) agentToolCardPrep {
	itemKey := agentItemKey(item)
	promptLines := kit.SplitLines(item.Text)
	outLines := kit.SplitLines(item.Output)
	subagents := item.Subagents
	pWin := computeAgentLineWindow(len(promptLines), 4, 0, 1)
	oWin := computeAgentLineWindow(len(outLines), 4, 0, 1)
	sWin := computeAgentLineWindow(len(subagents), 5, 0, 1)
	hidden := pWin.hiddenCount + oWin.hiddenCount + sWin.hiddenCount
	hasMore := hidden > 0

	copyPayload := kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), strings.TrimRight(item.Text, "\r\n"))
	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("collab-"+itemKey, tx.AgentCopyOutput(), copyPayload); ok {
		actions = append(actions, copyAct)
	}

	if len(promptLines) == 0 && len(outLines) == 0 && len(subagents) == 0 {
		return agentToolCardPrep{actions: actions}
	}

	promptMarkdown := agentLooksLikeMarkdown(item.Text)
	outMarkdown := agentLooksLikeMarkdown(item.Output)

	renderBody := func(fullView bool) {
		pw := pWin
		ow := oWin
		sw := sWin
		if fullView {
			pw = computeAgentLineWindow(len(promptLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			ow = computeAgentLineWindow(len(outLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			sw = computeAgentLineWindow(len(subagents), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		renderSec := func(keySuffix, title string, lines []string, w agentLineWindow, col ui.Color, asMarkdown bool) {
			ui.Column(c.Key("collab-"+keySuffix+"-"+itemKey)).Padding(7, rPad, 7, 9).Gap(3).FillWidth().MinWidth(0).Children(func() {
				renderToolCardSectionTitle(c, tones, title)
				if asMarkdown {
					workbench.RenderMarkdown(c, agentMarkdownPreviewSlice(lines, w.headEnd), cardMdOpts, false)
				} else {
					for i := 0; i < w.headEnd; i++ {
						txt := ui.Text(c, lines[i]).FontSize(11.5).TextColor(col).FillWidth().MinWidth(0)
						if !fullView {
							txt.SingleLine().Ellipsis("…")
						}
					}
				}
				if w.hiddenCount > 0 {
					ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
			})
		}
		ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
			if len(subagents) > 0 {
				ui.Column(c.Key("collab-subagents-"+itemKey)).Padding(7, rPad, 7, 9).Gap(4).FillWidth().MinWidth(0).Children(func() {
					renderToolCardSectionTitle(c, tones, tx.AgentToolSectionSubagents())
					for i := 0; i < sw.headEnd; i++ {
						sa := subagents[i]
						name := kit.FirstNonEmptyString(sa.Role, sa.AgentPath, sa.ThreadID, "agent")
						status := strings.TrimSpace(sa.Status)
						if status == "" {
							status = "running"
						}
						badgeBg := ct.BadgeBg
						badgeBorder := ct.BadgeBorder
						badgeFg := tones.Secondary
						switch status {
						case "completed":
							badgeBg = p.SuccessContainer
							badgeBorder = p.Success.Alpha(0.28)
							badgeFg = p.SuccessOnContainer
						case "errored", "failed", "notFound":
							badgeBg = p.DangerContainer
							badgeBorder = p.Danger.Alpha(0.28)
							badgeFg = p.DangerOnContainer
						case "running", "pendingInit":
							badgeBg = p.AccentContainer
							badgeBorder = p.Accent.Alpha(0.28)
							badgeFg = p.AccentOnContainer
						}
						ui.Column(c.Key("collab-sa-" + itemKey + "-" + strconv.Itoa(i))).Gap(2).FillWidth().MinWidth(0).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(func() {
								ui.Text(c, name).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
								if sa.Model != "" {
									meta := sa.Model
									if sa.ReasoningEffort != "" {
										meta += " · " + sa.ReasoningEffort
									}
									ui.Text(c, meta).Font(a.monoFontFamily()).FontSize(10).TextColor(tones.Tertiary).SingleLine().Shrink(0)
								}
								ui.Box(c).Grow(1).MinWidth(2)
								kit.RenderToolCardBadge(c, badgeBg, badgeBorder, badgeFg, status, false)
							})
							if msg := strings.TrimSpace(sa.Message); msg != "" && len(outLines) == 0 {
								txt := ui.Text(c, msg).FontSize(11).TextColor(tones.Secondary).FillWidth().MinWidth(0)
								if !fullView {
									txt.MaxLines(2).Ellipsis("…")
								}
							}
						})
					}
					if sw.hiddenCount > 0 {
						ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
					}
				})
				if len(promptLines) > 0 || len(outLines) > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
			}
			if len(promptLines) > 0 {
				renderSec("prompt", tx.AgentToolSectionPrompt(), promptLines, pw, tones.Secondary, promptMarkdown)
			}
			if len(promptLines) > 0 && len(outLines) > 0 {
				ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
			}
			if len(outLines) > 0 {
				renderSec("out", tx.AgentToolSectionResult(), outLines, ow, p.Text, outMarkdown)
			}
		})
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: hidden,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Fallback Generic Card ----

func (a *app) prepareAgentGenericCard(
	c *ui.Context, tones agentTones, cardMdOpts *markdown.Options, item *agentRenderItem,
) agentToolCardPrep {
	itemKey := agentItemKey(item)
	body := kit.FirstNonEmptyString(item.Output, item.Text)
	lines := kit.SplitLines(body)
	if len(lines) == 0 {
		return agentToolCardPrep{}
	}
	win := computeAgentLineWindow(len(lines), 6, 0, 1)
	hasMore := win.hiddenCount > 0
	isMarkdown := agentLooksLikeMarkdown(body)

	renderBody := func(fullView bool) {
		w := win
		if fullView {
			w = computeAgentLineWindow(len(lines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c.Key("generic-md-"+itemKey)).Padding(7, rPad, 7, 9).Gap(2).FillWidth().MinWidth(0).Children(func() {
			if isMarkdown {
				workbench.RenderMarkdown(c, agentMarkdownPreviewSlice(lines, w.headEnd), cardMdOpts, false)
			} else {
				for i := 0; i < w.headEnd; i++ {
					txt := ui.Text(c, lines[i]).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
				}
			}
			if w.hiddenCount > 0 {
				ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
			}
		})
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		renderBody:  renderBody,
	}
}

func schedulerEventKindLabel(tx locales.Messages, kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "phase_handoff":
		return tx.SchedEventPhaseHandoff()
	case "soft_gate":
		return tx.SchedEventSoftGate()
	case "two_failure_escalation", "scoped_edit_promote", "hot_promote":
		return tx.SchedEventHotPromote()
	case "failover":
		return tx.SchedEventFailover()
	case "goal_set":
		return tx.SchedGoalEventSetTitle()
	case "goal_resumed":
		return tx.SchedGoalEventResumedTitle()
	case "goal_paused":
		return tx.SchedGoalEventPausedTitle()
	case "goal_cleared":
		return tx.SchedGoalEventClearedTitle()
	case "goal_completed":
		return tx.SchedGoalEventCompletedTitle()
	case "budget":
		return tx.SchedEventBudget()
	default:
		return tx.SchedEventGeneric()
	}
}

func isSuppressedGoalTimelineEvent(it *agentRenderItem) bool {
	if it == nil || it.Kind != "scheduler_event" || it.SchedulerEvent == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(it.SchedulerEvent.EventKind), "goal_set")
}

func providerSwitchEngineDisplayLabel(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	switch agentproto.NormalizeEngine(trimmed) {
	case agentproto.EngineAntigravity:
		return tx.ComposerEngineAntigravity()
	case agentproto.EngineClaude:
		return tx.ComposerEngineClaude()
	case agentproto.EngineOpenCode:
		return tx.ComposerEngineOpenCode()
	case agentproto.EngineGrok:
		return tx.ComposerEngineGrok()
	case agentproto.EnginePi:
		return tx.ComposerEnginePi()
	case agentproto.EngineKimi:
		return tx.ComposerEngineKimi()
	case agentproto.EngineCursor:
		return tx.ComposerEngineCursor()
	default:
		return tx.ComposerEngineCodex()
	}
}

// renderAgentSchedulerEventCard renders a chronological 26pt collapsible card
// for phase handoffs, soft-gate escalations, scoped_edit hot promotions,
// failover switches, and goal lifecycle milestones. Zero animation timers are
// armed when Animation Style is Off.
type schedCardRenderState struct {
	itemKey               string
	title                 string
	detail                string
	transition            string
	kindLower             string
	switchToEngine        string
	preview               string
	compSummary           string
	compEvidence          string
	targetSeq             int64
	accentColor           ui.Color
	cardBg                ui.Color
	cardBorder            ui.Color
	titleColor            ui.Color
	goalIcon              kit.IconRef
	isProviderSwitch      bool
	isGoalEvent           bool
	hasStructuredComplete bool
	expanded              bool
	hasDetails            bool
}

func (a *app) renderAgentSchedulerEventCard(c *ui.Context, args agentSchedulerEventCardArgs) {
	t, p, tones, tx, sv, blockID, item := args.t, args.p, args.tones, args.tx, args.sv, args.blockID, args.item
	if item == nil || isSuppressedGoalTimelineEvent(item) {
		return
	}
	// When the latest goal_completed event is already merged into the bottom Goal
	// status card, skip rendering a second redundant "Goal completed" card in the trace.
	if item.SchedulerEvent != nil && strings.EqualFold(strings.TrimSpace(item.SchedulerEvent.EventKind), "goal_completed") {
		var sess agentproto.Session
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
			sess, _ = a.agentFindSession(blk.SessionID)
		}
		if mergedItem, _ := agentMergedGoalCompletedEvent(sv, a.effectiveSessionGoal(sv, sess)); mergedItem != nil &&
			(mergedItem == item || (mergedItem.ID != "" && mergedItem.ID == item.ID)) {
			return
		}
	}
	itemKey := agentItemKey(item)
	meta := item.SchedulerEvent
	eventKind := ""
	title := strings.TrimSpace(item.Text)
	detail := strings.TrimSpace(item.Output)
	transition := ""
	var targetSeq int64
	formatSchedToken := func(tok string) string {
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "plan":
			return tx.SchedOrcPhasePlan()
		case "execute":
			return tx.SchedOrcPhaseExecute()
		case "plan_review":
			return tx.SchedOrcPhaseReview()
		case agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor, agentproto.ProfileSlotVerifier, agentproto.ProfileSlotResearcher, agentproto.ProfileSlotInherit:
			return kit.ExecutionProfileSlotTitle(tx, tok)
		default:
			return tok
		}
	}
	if meta != nil {
		eventKind = meta.EventKind
		if strings.TrimSpace(meta.Title) != "" {
			title = strings.TrimSpace(meta.Title)
		}
		if strings.TrimSpace(meta.Detail) != "" {
			detail = strings.TrimSpace(meta.Detail)
		}
		targetSeq = meta.TargetSeq
		if strings.EqualFold(eventKind, agentproto.EventKindProviderSwitch) {
			if strings.TrimSpace(meta.ToSlot) != "" {
				transition = strings.TrimSpace(meta.ToSlot)
			}
		} else if !strings.EqualFold(eventKind, "soft_gate") {
			if meta.FromPhase != "" && meta.ToPhase != "" {
				transition = formatSchedToken(meta.FromPhase) + " → " + formatSchedToken(meta.ToPhase)
			} else if meta.FromSlot != "" && meta.ToSlot != "" {
				transition = formatSchedToken(meta.FromSlot) + " → " + formatSchedToken(meta.ToSlot)
			} else if meta.ToPhase != "" {
				transition = formatSchedToken(meta.ToPhase)
			} else if meta.ToSlot != "" {
				transition = formatSchedToken(meta.ToSlot)
			}
		}
	}
	title, detail = resolveSchedulerEventCopy(tx, meta, title, detail)
	if title == "" {
		title = schedulerEventKindLabel(tx, eventKind)
	}

	kindLower := strings.ToLower(strings.TrimSpace(eventKind))
	isProviderSwitch := kindLower == agentproto.EventKindProviderSwitch
	switchToEngine := ""
	if isProviderSwitch && meta != nil && strings.TrimSpace(meta.ToPhase) != "" {
		switchToEngine = agentproto.NormalizeEngine(meta.ToPhase)
	}
	isGoalEvent := false
	goalIcon := agentGoalIcon
	accentColor := p.Accent
	cardBg := p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.04, 0.03))
	cardBorder := tones.CardBorder
	titleColor := p.Text

	switch kindLower {
	case agentproto.EventKindProviderSwitch:
		accentColor = tones.Secondary
		titleColor = tones.Secondary
		cardBg = p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.035, 0.025))
		cardBorder = tones.CardBorder
	case "goal_set", "goal_resumed":
		isGoalEvent = true
		accentColor = p.Accent
		cardBg = p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.075, 0.045))
		cardBorder = p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.25, 0.18))
	case "goal_completed":
		isGoalEvent = true
		goalIcon = kit.StatusDoneIcon
		accentColor = p.Success
		cardBg = p.Success.Alpha(kit.MapBoolFloat(t.Dark, 0.085, 0.055))
		cardBorder = p.Success.Alpha(kit.MapBoolFloat(t.Dark, 0.28, 0.22))
	case "goal_paused":
		isGoalEvent = true
		accentColor = p.Warning
		cardBg = p.Warning.Alpha(kit.MapBoolFloat(t.Dark, 0.085, 0.055))
		cardBorder = p.Warning.Alpha(kit.MapBoolFloat(t.Dark, 0.30, 0.22))
	case "goal_cleared":
		isGoalEvent = true
		accentColor = tones.Tertiary
		titleColor = tones.Secondary
	case "soft_gate", "two_failure_escalation", "scoped_edit_promote", "hot_promote":
		accentColor = p.Warning
	case "failover":
		accentColor = p.Danger
	}

	compSummary, compEvidence, hasStructuredComplete := "", "", false
	if kindLower == "goal_completed" {
		compSummary, compEvidence, hasStructuredComplete = parseGoalCompletedDetail(detail)
	}

	preview := ""
	if isProviderSwitch && detail != "" {
		preview = detail
	} else if isGoalEvent {
		if hasStructuredComplete && compSummary != "" {
			preview = compSummary
		} else if detail != "" {
			if first, _, _ := strings.Cut(detail, "\n"); strings.TrimSpace(first) != "" {
				preview = strings.TrimSpace(first)
			}
		}
	}

	expanded := sv != nil && sv.isToolExpanded(item)
	// goal_set / goal_resumed and provider_switch carry only compact single-line summaries inline,
	// so they don't need an expandable drawer.
	hasDetails := detail != "" || targetSeq > 0
	if isProviderSwitch && targetSeq == 0 {
		hasDetails = false
	}
	if (kindLower == "goal_set" || kindLower == "goal_resumed") && targetSeq == 0 && !strings.Contains(detail, "\n") {
		hasDetails = false
	}

	a.renderAgentSchedulerEventCardBody(c, args, schedCardRenderState{
		itemKey: itemKey, title: title, detail: detail, transition: transition,
		kindLower: kindLower, switchToEngine: switchToEngine, preview: preview,
		compSummary: compSummary, compEvidence: compEvidence, targetSeq: targetSeq,
		accentColor: accentColor, cardBg: cardBg, cardBorder: cardBorder, titleColor: titleColor,
		goalIcon: goalIcon, isProviderSwitch: isProviderSwitch, isGoalEvent: isGoalEvent,
		hasStructuredComplete: hasStructuredComplete, expanded: expanded, hasDetails: hasDetails,
	})
}

func (a *app) renderAgentSchedulerEventCardBody(c *ui.Context, args agentSchedulerEventCardArgs, st schedCardRenderState) {
	t, p, tones, tx, sv, blockID, item := args.t, args.p, args.tones, args.tx, args.sv, args.blockID, args.item
	itemKey, title, detail, transition := st.itemKey, st.title, st.detail, st.transition
	switchToEngine, preview, compSummary, compEvidence := st.switchToEngine, st.preview, st.compSummary, st.compEvidence
	targetSeq, accentColor, cardBg, cardBorder, titleColor := st.targetSeq, st.accentColor, st.cardBg, st.cardBorder, st.titleColor
	goalIcon, isProviderSwitch, isGoalEvent := st.goalIcon, st.isProviderSwitch, st.isGoalEvent
	hasStructuredComplete, expanded, hasDetails := st.hasStructuredComplete, st.expanded, st.hasDetails
	ui.Box(c.Key("sched-event-wrap-"+itemKey)).FillWidth().MinWidth(0).Shrink(0).Padding(2, 0).Children(func() {
		card := ui.Column(c.Key("sched-event-card-"+itemKey)).FillWidth().MinWidth(0).Shrink(0).Gap(0).
			Radius(8).Clip().Background(cardBg).Border(0.5, cardBorder)
		card.Children(func() {
			// Exact 26pt collapsible header row matching Kong's restrained timeline rhythm.
			hdr := ui.ButtonBase(c.Key("sched-event-hdr-"+itemKey)).
				FillWidth().MinWidth(0).Height(26).Padding(0, 10).
				Label(title)
			if hasDetails {
				if hdr.Pressed() {
					hdr.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.08, 0.06)))
				} else if hdr.Hovered() {
					hdr.Background(p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.045, 0.032)))
				}
			}
			hdr.Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
					if isProviderSwitch && switchToEngine != "" {
						kit.EngineBrandIcon(switchToEngine).DrawView(c, 12, tones.Secondary, 0, false).Shrink(0)
					} else if isGoalEvent {
						goalIcon.StandardView(c, accentColor).Shrink(0)
					} else {
						ui.Box(c).Size(6, 6).Radius(3).Background(accentColor).Shrink(0)
					}
					if preview != "" && !expanded {
						ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(titleColor).
							SingleLine().Shrink(0)
						ui.Text(c, "·").FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						ui.Text(c, preview).FontSize(11.5).TextColor(tones.Secondary).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					} else {
						ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(titleColor).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					}
					if transition != "" {
						ui.Box(c).Padding(1.5, 6.5).Radius(4).Background(accentColor.Alpha(0.14)).Shrink(0).Children(func() {
							ui.Text(c, transition).FontSize(10.5).FontWeight(500).TextColor(accentColor).SingleLine()
						})
					}
					if hasDetails {
						if expanded {
							kit.ProfileDisclosureOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
						} else {
							kit.ProfileDisclosureClosedIcon.StandardView(c, tones.Tertiary).Shrink(0)
						}
					}
				})
			})
			if hasDetails {
				hdr.OnClick(func() {
					if sv != nil {
						sv.setToolExpanded(item, !expanded)
						a.invalidateAllWindows()
					}
				})
			}

			if expanded && hasDetails {
				ui.Box(c).Height(0.5).FillWidth().Background(cardBorder)
				if hasStructuredComplete {
					ui.Column(c.Key("sched-event-body-"+itemKey)).FillWidth().MinWidth(0).
						Padding(8, 12, 9, 12).Gap(7).Children(func() {
						if compSummary != "" {
							ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.SchedGoalEventSummaryLabel()).FontSize(10.5).FontWeight(600).
									TextColor(tones.Tertiary).SingleLine()
								ui.Text(c, compSummary).FontSize(12).TextColor(p.Text).FillWidth().MinWidth(0)
							})
						}
						if compEvidence != "" {
							ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.SchedGoalEventEvidenceLabel()).FontSize(10.5).FontWeight(600).
									TextColor(tones.Tertiary).SingleLine()
								ui.Text(c, compEvidence).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
							})
						}
					})
				} else {
					ui.Row(c.Key("sched-event-body-"+itemKey)).FillWidth().MinWidth(0).
						Padding(7, 10, 8, 11).Gap(8).Children(func() {
						// 1.5pt accent detail rail.
						ui.Box(c).Width(1.5).FillHeight().Radius(0.75).Background(accentColor.Alpha(0.45)).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
							if detail != "" {
								ui.Text(c, detail).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
							}
							if targetSeq > 0 {
								jumpLabel := fmt.Sprintf("#%d", targetSeq)
								jumpBtn := ui.ButtonBase(c.Key("sched-event-jump-"+itemKey)).
									Height(20).Padding(0, 6).Radius(4).Background(p.Accent.Alpha(0.12)).
									Center().Label(jumpLabel)
								jumpBtn.Children(func() {
									ui.Text(c, jumpLabel).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
								})
								seq := targetSeq
								jumpBtn.OnClick(func() {
									if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
										a.ensureSwarmBoardSplitOpen(blockID, blk.SessionID)
										a.swarmBoardJumpToSeq(blk.SessionID, seq)
									}
								})
							}
						})
					})
				}
			}
		})
	})
}
