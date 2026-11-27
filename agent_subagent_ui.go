package main

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/locales"

	"github.com/egoist/mygo/ui"
)

func formatAgentSubagentDisplayTitle(meta agentsvc.SubagentStateMeta, sess *agentsvc.Session) string {
	agentPath := meta.AgentPath
	role := meta.Role
	title := meta.Title
	threadID := meta.ThreadID
	if sess != nil {
		if agentPath == "" && sess.ProviderSubagent != nil {
			agentPath = sess.ProviderSubagent.AgentPath
		}
		if role == "" && sess.ProviderSubagent != nil {
			role = sess.ProviderSubagent.Role
		}
		if title == "" {
			title = sess.Title
		}
		if threadID == "" {
			threadID = sess.ActiveNativeThreadID()
		}
	}
	return agentsvc.FormatSubagentDisplayTitle(agentPath, role, title, threadID)
}

func formatAgentSubagentSessionTitle(sess agentsvc.Session) string {
	var agentPath, role string
	if sess.ProviderSubagent != nil {
		agentPath = sess.ProviderSubagent.AgentPath
		role = sess.ProviderSubagent.Role
	}
	return agentsvc.FormatSubagentDisplayTitle(agentPath, role, sess.Title, sess.ActiveNativeThreadID())
}

func agentSubagentMiddleTruncate(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if s == "" || maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 5 {
		return string(runes[:maxRunes])
	}
	head := (maxRunes - 3) / 2
	tail := maxRunes - 3 - head
	return strings.TrimSpace(string(runes[:head])) + "..." + strings.TrimSpace(string(runes[len(runes)-tail:]))
}

func agentSubagentEffectiveStatus(it *agentRenderItem, meta agentsvc.SubagentStateMeta, sess *agentsvc.Session) string {
	if sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.Status != "" {
		st := sess.ProviderSubagent.Status
		if agentsvc.IsSubagentSettledStatus(st) || meta.Status == "" || agentsvc.IsSubagentActiveStatus(st) {
			return st
		}
	}
	if meta.Status != "" {
		return meta.Status
	}
	if it != nil && it.Status != "" {
		return it.Status
	}
	return agentsvc.SubagentStatusCompleted
}

func agentSubagentStatusLabel(tx locales.Messages, status string) string {
	switch status {
	case agentsvc.SubagentStatusSpawning:
		return tx.AgentSubagentStatusSpawning()
	case agentsvc.SubagentStatusRunning:
		return tx.AgentSubagentStatusRunning()
	case agentsvc.SubagentStatusWaiting:
		return tx.AgentSubagentStatusWaiting()
	case agentsvc.SubagentStatusFailed:
		return tx.AgentSubagentStatusFailed()
	case agentsvc.SubagentStatusInterrupted:
		return tx.AgentSubagentStatusInterrupted()
	default:
		return tx.AgentSubagentStatusCompleted()
	}
}

func agentSubagentStatusTone(p uiPalette, tones agentTones, status string) ui.Color {
	switch status {
	case agentsvc.SubagentStatusSpawning, agentsvc.SubagentStatusRunning:
		return p.Accent
	case agentsvc.SubagentStatusWaiting:
		return p.Warning
	case agentsvc.SubagentStatusCompleted:
		return p.Success
	case agentsvc.SubagentStatusFailed:
		return p.Danger
	case agentsvc.SubagentStatusInterrupted:
		return tones.Tertiary
	default:
		return tones.Secondary
	}
}

func agentSubagentCardDetail(tx locales.Messages, it *agentRenderItem, meta agentsvc.SubagentStateMeta, sess *agentsvc.Session, status string) string {
	promptSource := strings.TrimSpace(meta.Message)
	if promptSource == "" && sess != nil && sess.ProviderSubagent != nil {
		promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
	}
	if agentsvc.IsSubagentActiveStatus(status) {
		if progress := strings.TrimSpace(meta.Progress); progress != "" {
			return agentSubagentMiddleTruncate(progress, 68)
		}
		if status == agentsvc.SubagentStatusWaiting {
			return tx.AgentSubagentWaitingApproval()
		}
		if clean := agentsvc.CleanSubagentResultPreview(promptSource, 120); clean != "" {
			return agentSubagentMiddleTruncate(clean, 68)
		}
	}
	rawResult := meta.Result
	if rawResult == "" && sess != nil && sess.ProviderSubagent != nil {
		rawResult = sess.ProviderSubagent.Result
	}
	if rawResult == "" && it != nil {
		rawResult = it.Text
	}
	if rawResult == "" {
		rawResult = promptSource
	}
	if clean := agentsvc.CleanSubagentResultPreview(rawResult, 120); clean != "" {
		return agentSubagentMiddleTruncate(clean, 72)
	}
	return agentSubagentStatusLabel(tx, status)
}

func agentSubagentTiming(nowMs int64, it *agentRenderItem, meta agentsvc.SubagentStateMeta, sess *agentsvc.Session, status string) (startMs, endMs, elapsedMs int64, active bool) {
	startMs = meta.StartedAtMs
	if startMs <= 0 && it != nil {
		startMs = it.StartedAtMs
	}
	if startMs <= 0 && sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.StartedAt != nil {
		startMs = *sess.ProviderSubagent.StartedAt
	}
	if startMs <= 0 && sess != nil {
		startMs = sess.CreatedAt
	}

	endMs = meta.CompletedAtMs
	if endMs <= 0 && it != nil {
		endMs = it.CompletedAtMs
	}
	if endMs <= 0 && sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.CompletedAt != nil {
		endMs = *sess.ProviderSubagent.CompletedAt
	}

	active = agentsvc.IsSubagentActiveStatus(status)
	if active {
		if startMs > 0 && nowMs > startMs {
			elapsedMs = nowMs - startMs
		}
		return startMs, 0, elapsedMs, true
	}
	if it != nil && it.DurationMs > 0 {
		return startMs, endMs, it.DurationMs, false
	}
	if startMs > 0 && endMs > startMs {
		return startMs, endMs, endMs - startMs, false
	}
	return startMs, endMs, 0, false
}

func agentSubagentProviderIcon(model, engine string) iconRef {
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	lowerEngine := strings.ToLower(strings.TrimSpace(engine))
	switch {
	case strings.Contains(lowerEngine, "antigravity"):
		return antigravityBrandIcon
	case strings.Contains(lowerModel, "claude"):
		return claudeCodeBrandIcon
	case strings.Contains(lowerModel, "opencode"):
		return openCodeBrandIcon
	default:
		return codexBrandIcon
	}
}

func renderAgentSubagentAvatar(c *ui.Context, opts agentSubagentAvatarOpts) ui.Element {
	p, tones, model, engine, status, size, showDot :=
		opts.p, opts.tones, opts.model, opts.engine, opts.status, opts.size, opts.showDot
	avatar := ui.Box(c).Size(size, size).Radius(size/2).Center().Shrink(0).
		Background(tones.CardBg).Border(0.75, tones.CardBorder)
	icon := agentSubagentProviderIcon(model, engine)
	avatar.Children(func() {
		iconSize := max(float32(10), size*0.64)
		icon.drawView(c, iconSize, tones.Secondary, 0, false).AccessHidden(true)
		if showDot {
			dotSize := float32(6)
			if size >= 20 {
				dotSize = 7
			}
			dotColor := agentSubagentStatusTone(p, tones, status)
			ui.Box(c).Absolute().Right(-1).Bottom(-1).Size(dotSize, dotSize).Radius(dotSize/2).
				Background(dotColor).Border(1, tones.CardBg).AccessHidden(true)
		}
	})
	return avatar
}

func agentSubagentMetaForItem(a *app, it *agentRenderItem) (agentsvc.SubagentStateMeta, *agentsvc.Session) {
	var meta agentsvc.SubagentStateMeta
	if it != nil && len(it.Subagents) > 0 {
		meta = it.Subagents[0]
	}
	if a != nil {
		if sess, ok := a.agentResolveSubagentSession(meta.SessionID, meta.ThreadID); ok {
			return meta, &sess
		}
	}
	return meta, nil
}

type agentSubagentTooltipArgs struct {
	t             *ui.Theme
	p             uiPalette
	tones         agentTones
	tx            locales.Messages
	title         string
	model         string
	effort        string
	statusLabel   string
	elapsedLabel  string
	branch        string
	worktree      string
	envLabel      string
	promptPreview string
	preview       string
	status        string
}

func (a *app) renderAgentSubagentTooltip(c *ui.Context, row ui.Element, args agentSubagentTooltipArgs) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	title, model, effort, statusLabel, elapsedLabel := args.title, args.model, args.effort, args.statusLabel, args.elapsedLabel
	branch, worktree, envLabel, promptPreview, preview, status := args.branch, args.worktree, args.envLabel, args.promptPreview, args.preview, args.status
	ui.TooltipBase(c, row, func(tip ui.Element) {
		surf := (&app{}).agentSurfaces(t, p)
		if a != nil {
			surf = a.agentSurfaces(t, p)
		}
		tip.MaxWidth(320).Padding(10, 12).Radius(10).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22))
		tip.Column().Gap(6).MinWidth(0)
		tip.Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(agentSubagentStatusTone(p, tones, status)).Shrink(0)
				ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(p.Text).
					Grow(1).Shrink(1).MinWidth(0)
				if elapsedLabel != "" {
					ui.Text(c, elapsedLabel).FontSize(11).TextColor(tones.Tertiary).
						FontFeatures("tnum").SingleLine().Shrink(0)
				}
			})

			metaParts := []string{statusLabel}
			if modelLine := strings.TrimSpace(model); modelLine != "" {
				if effort != "" {
					modelLine += " · " + effort
				}
				metaParts = append(metaParts, modelLine)
			}
			if envLabel != "" {
				metaParts = append(metaParts, envLabel)
			}
			ui.Text(c, strings.Join(metaParts, " · ")).FontSize(11).TextColor(tones.Secondary)

			if branch != "" || worktree != "" {
				var loc []string
				if branch != "" {
					loc = append(loc, tx.AgentSubagentBranchLabel()+": "+branch)
				}
				if worktree != "" {
					loc = append(loc, tx.AgentSubagentWorktreeLabel()+": "+agentSubagentMiddleTruncate(worktree, 40))
				}
				ui.Text(c, strings.Join(loc, " · ")).FontSize(10.5).TextColor(tones.Tertiary)
			}
			if promptPreview != "" && promptPreview != preview {
				ui.Box(c).FillWidth().Padding(0, 0, 0, 7).
					BorderWidth(0, 0, 0, 2).BorderColor(p.Accent.Alpha(0.35)).Children(func() {
					ui.Text(c, promptPreview).FontSize(11).TextColor(tones.Tertiary)
				})
			}
			if preview != "" {
				ui.Text(c, preview).FontSize(11.5).TextColor(tones.Secondary)
			}
		})
	})
}

func agentSubagentEffectiveEngine(meta agentsvc.SubagentStateMeta, sess *agentsvc.Session) string {
	if sess != nil {
		if eng := strings.TrimSpace(sess.EffectiveEngine()); eng != "" {
			return eng
		}
	}
	lowerID := strings.ToLower(strings.TrimSpace(meta.SubagentID))
	if strings.HasPrefix(lowerID, "antigravity:") || strings.HasPrefix(lowerID, "agy:") {
		return agentsvc.EngineAntigravity
	}
	if strings.HasPrefix(lowerID, "claude:") || strings.HasPrefix(lowerID, "claudecode:") {
		return agentsvc.EngineClaude
	}
	return agentsvc.EngineCodex
}

func (a *app) renderAgentSubagentRow(c *ui.Context, args agentSubagentRowArgs) {
	t, p, tones, tx, blockID, it, indented :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.it, args.indented
	if it == nil {
		return
	}
	meta, sess := agentSubagentMetaForItem(a, it)
	status := agentSubagentEffectiveStatus(it, meta, sess)
	title := formatAgentSubagentDisplayTitle(meta, sess)
	model := meta.Model
	effort := meta.ReasoningEffort
	branch := meta.Branch
	worktree := meta.WorktreePath
	envLabel := meta.RemoteEnvironmentLabel
	if sess != nil {
		model = firstNonEmptyString(model, sess.UserSelection.Model)
		effort = firstNonEmptyString(effort, sess.UserSelection.Effort)
		if sess.ProviderSubagent != nil {
			branch = firstNonEmptyString(branch, sess.ProviderSubagent.Branch)
			worktree = firstNonEmptyString(worktree, sess.ProviderSubagent.WorktreePath)
			envLabel = firstNonEmptyString(envLabel, sess.ProviderSubagent.RemoteEnvironmentLabel)
		}
	}

	nowMs := c.Now().UnixMilli()
	_, _, elapsedMs, active := agentSubagentTiming(nowMs, it, meta, sess, status)
	if active && !c.WindowHidden() {
		c.After(time.Second)
	}
	elapsedLabel := formatAgentWorkDuration(elapsedMs)
	statusLabel := agentSubagentStatusLabel(tx, status)
	detail := agentSubagentCardDetail(tx, it, meta, sess, status)
	promptSource := strings.TrimSpace(meta.Message)
	if promptSource == "" && sess != nil && sess.ProviderSubagent != nil {
		promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
	}
	promptPreview := agentsvc.CleanSubagentResultPreview(promptSource, 220)
	previewSource := meta.Result
	if previewSource == "" && sess != nil && sess.ProviderSubagent != nil {
		previewSource = sess.ProviderSubagent.Result
	}
	if previewSource == "" {
		previewSource = firstNonEmptyString(it.Text, promptSource)
	}
	tooltipPreview := agentsvc.CleanSubagentResultPreview(previewSource, 280)

	targetID := ""
	if sess != nil && sess.ID != "" {
		targetID = sess.ID
	}
	canOpen := targetID != ""
	isWorkflow := isAgentWorkflowSubagent(meta, sess)
	wfSummary := agentWorkflowProgressSummary(tx, effectiveSubagentWorkflow(meta, sess))
	rowEngine := agentSubagentEffectiveEngine(meta, sess)
	if rowEngine != agentsvc.EngineClaude && a != nil {
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
			if parentSess, ok := a.agentFindSession(blk.SessionID); ok && parentSess.EffectiveEngine() == agentsvc.EngineClaude {
				rowEngine = agentsvc.EngineClaude
			}
		}
	}
	claudeTaskID := strings.TrimSpace(meta.SubagentID)
	if strings.HasPrefix(strings.ToLower(claudeTaskID), "claude:") {
		claudeTaskID = strings.TrimSpace(claudeTaskID[len("claude:"):])
	} else if strings.HasPrefix(strings.ToLower(claudeTaskID), "claudecode:") {
		claudeTaskID = strings.TrimSpace(claudeTaskID[len("claudecode:"):])
	}
	if claudeTaskID == "" {
		claudeTaskID = strings.TrimSpace(it.ID)
	}
	showClaudeStop := active && rowEngine == agentsvc.EngineClaude && claudeTaskID != ""
	stopHint := tx.AgentSubagentStopHint()
	if isWorkflow {
		stopHint = tx.AgentWorkflowStopHint()
	}

	rowKey := "subagent-row-" + firstNonEmptyString(it.ID, targetID, "item")
	minHeight := workspaceControlSize(c, 28)
	if indented {
		minHeight = workspaceControlSize(c, 26)
	}
	rowFont := a.scaledDocFont(13.5)
	dark := t.Dark
	showBottomRule := !indented && !active
	rowWrap := ui.Column(c.Key("subagent-row-wrap-" + firstNonEmptyString(it.ID, targetID, "item"))).FillWidth().MinWidth(0).Gap(0)
	rowWrap.Children(func() {
		renderRowBtn := func() {
			row, hovered, pressed := a.buildAgentSubagentRowElement(c, agentSubagentRowElemArgs{
				p: p, tx: tx, rowKey: rowKey, title: title, statusText: statusLabel,
				blockID: blockID, targetID: targetID, canOpen: canOpen, isWorkflow: isWorkflow,
				shrinkStop: showClaudeStop, minHeight: minHeight,
			})
			activeRow := hovered || pressed
			labelCol := agentTraceLabelColor(dark, p, activeRow)
			metaCol := agentTraceMetaColor(dark, p, activeRow)

			row.Children(func() {
				if active {
					renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), rowFont, dark, p, a.agentMotionDisabled(c))
				} else if status == agentsvc.SubagentStatusFailed || status == agentsvc.SubagentStatusWaiting {
					agentTraceStatusGutter(c).Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(agentSubagentStatusTone(p, tones, status))
					})
				}

				ui.Text(c, title).FontSize(rowFont).TextColor(labelCol).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)

				if envLabel != "" {
					badge := ui.Box(c).Padding(1, 5).Radius(99).
						Background(p.Accent.Alpha(0.10)).Border(0.5, p.Accent.Alpha(0.24)).Shrink(0)
					badge.Children(func() {
						ui.Text(c, envLabel).FontSize(10).FontWeight(500).TextColor(p.Accent).SingleLine()
					})
				}

				if wfSummary != "" {
					ui.Text(c, wfSummary).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
				}

				statusColor := metaCol
				if active || status == agentsvc.SubagentStatusFailed || status == agentsvc.SubagentStatusWaiting {
					statusColor = agentSubagentStatusTone(p, tones, status)
				}
				ui.Text(c, statusLabel).FontSize(rowFont).TextColor(statusColor).SingleLine().Shrink(0)
				if elapsedLabel != "" && active {
					ui.Text(c, elapsedLabel).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if canOpen {
					renderAgentTraceChevron(c, 0, metaCol)
				}
			})

			a.renderAgentSubagentTooltip(c, row, agentSubagentTooltipArgs{t: t, p: p, tones: tones, tx: tx, title: title, model: model, effort: effort, statusLabel: statusLabel, elapsedLabel: elapsedLabel, branch: branch, worktree: worktree, envLabel: envLabel, promptPreview: promptPreview, preview: tooltipPreview, status: status})
		}

		if showClaudeStop {
			ui.Row(c.Key("subagent-row-bar-" + firstNonEmptyString(it.ID, targetID, "item"))).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				renderRowBtn()
				a.renderAgentStopTaskButton(c, agentStopTaskButtonOpts{
					p: p, tones: tones, tx: tx,
					keyPrefix: "subagent-row-stop-" + firstNonEmptyString(it.ID, targetID, "item"), confirmKey: blockID + ":subagent:" + claudeTaskID, hint: stopHint,
					padX: 9, disableMotion: a.agentMotionDisabled(c),
					onConfirm: func() { a.stopClaudeTaskForSession(blockID, claudeTaskID) },
				})
			})
		} else {
			renderRowBtn()
		}

		if showBottomRule {
			ruleAlpha := float32(0.08)
			if dark {
				ruleAlpha = 0.10
			}
			ui.Box(c).FillWidth().Height(0.75).Margin(2, 0, 2, 0).Background(p.Text.Alpha(ruleAlpha))
		}
	})
	_ = detail
}

func (a *app) renderAgentSubagentGroup(c *ui.Context, args agentSubagentGroupArgs) {
	t, p, tones, tx, pv, blockID, sv, traceKey, g, forceOpen :=
		args.t, args.p, args.tones, args.tx, args.pv, args.blockID, args.sv, args.traceKey, args.g, args.forceOpen
	if len(g.items) == 0 {
		return
	}
	if len(g.items) == 1 {
		a.renderAgentSubagentRow(c, agentSubagentRowArgs{t: t, p: p, tones: tones, tx: tx, blockID: blockID, it: g.items[0]})
		return
	}

	nowMs := c.Now().UnixMilli()
	var workingCount, waitingCount, doneCount, failedCount, stoppedCount int
	var minStart, maxEnd int64
	anyActive := false
	for _, it := range g.items {
		meta, sess := agentSubagentMetaForItem(a, it)
		status := agentSubagentEffectiveStatus(it, meta, sess)
		switch status {
		case agentsvc.SubagentStatusSpawning, agentsvc.SubagentStatusRunning:
			workingCount++
			anyActive = true
		case agentsvc.SubagentStatusWaiting:
			waitingCount++
			anyActive = true
		case agentsvc.SubagentStatusFailed:
			failedCount++
		case agentsvc.SubagentStatusInterrupted:
			stoppedCount++
		default:
			doneCount++
		}
		startMs, endMs, _, _ := agentSubagentTiming(nowMs, it, meta, sess, status)
		if startMs > 0 && (minStart == 0 || startMs < minStart) {
			minStart = startMs
		}
		if endMs > maxEnd {
			maxEnd = endMs
		}
	}
	if anyActive && !c.WindowHidden() {
		c.After(time.Second)
	}
	wallEnd := maxEnd
	if anyActive {
		wallEnd = nowMs
	}
	var wallMs int64
	if minStart > 0 && wallEnd > minStart {
		wallMs = wallEnd - minStart
	}
	wallLabel := formatAgentWorkDuration(wallMs)

	var mix []string
	if workingCount > 0 {
		mix = append(mix, tx.AgentSubagentMixWorking(strconv.Itoa(workingCount)))
	}
	if waitingCount > 0 {
		mix = append(mix, tx.AgentSubagentMixWaiting(strconv.Itoa(waitingCount)))
	}
	if doneCount > 0 {
		mix = append(mix, tx.AgentSubagentMixDone(strconv.Itoa(doneCount)))
	}
	if failedCount > 0 {
		mix = append(mix, tx.AgentSubagentMixFailed(strconv.Itoa(failedCount)))
	}
	if stoppedCount > 0 {
		mix = append(mix, tx.AgentSubagentMixStopped(strconv.Itoa(stoppedCount)))
	}
	mixLabel := strings.Join(mix, " · ")
	countLabel := tx.AgentSubagentsCount(strconv.Itoa(len(g.items)))

	groupKey := traceKey + ":subgrp:" + g.key
	gs := sv.timelineGroupState(groupKey)
	expanded := agentResolveGroupExpanded(gs, forceOpen)

	col := ui.Column(c.Key("subagent-grp-col-" + groupKey)).FillWidth().MinWidth(0).Gap(5)
	prog := a.agentProgress(col, "subgrp-open-"+groupKey, expanded, c)
	if pv != nil && ((expanded && prog < 0.999) || (!expanded && prog > 0.005)) {
		pv.scrollAnchor.disclosureAnimating = true
	}

	col.Children(func() {
		rowFont := a.scaledDocFont(13.5)
		hdr := ui.ButtonBase(c.Key("subagent-grp-hdr-"+groupKey)).MaxWidthPercent(100).MinWidth(0).
			MinHeight(workspaceControlSize(c, 26)).Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).
			AlignItems(ui.Center).Justify(ui.Start).
			Label(countLabel + " · " + mixLabel)
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}

		activeRow := hdr.Hovered() || hdr.Pressed()
		labelCol := agentTraceLabelColor(t.Dark, p, activeRow)
		metaCol := agentTraceMetaColor(t.Dark, p, activeRow)

		hdr.Children(func() {
			if anyActive {
				renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), rowFont, t.Dark, p, a.agentMotionDisabled(c))
			}
			ui.Text(c, countLabel).FontSize(rowFont).TextColor(labelCol).
				FontFeatures("tnum").SingleLine().Shrink(0)
			if mixLabel != "" {
				ui.Text(c, "· "+mixLabel).FontSize(rowFont).TextColor(metaCol).
					FontFeatures("tnum").SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
			if wallLabel != "" && anyActive {
				ui.Text(c, wallLabel).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
			}
			renderAgentTraceChevron(c, prog*90, metaCol)
		})

		hdr.OnClick(func() {
			next := !expanded
			if next {
				gs.override = 1
			} else {
				gs.override = -1
			}
			c.Services().Invalidate()
		})

		if expanded || prog > 0.005 {
			body := ui.Column(c.Key("subagent-grp-body-"+groupKey)).FillWidth().MinWidth(0).
				Padding(3, 0, 4, 16).Gap(2).Clip().
				Opacity(max(0, min(1, prog))).IgnoreInput(!expanded)
			if prog < 0.999 {
				body.MaxHeight(max(1, 560*prog))
			}
			body.Children(func() {
				for _, item := range g.items {
					a.renderAgentSubagentRow(c, agentSubagentRowArgs{t: t, p: p, tones: tones, tx: tx, blockID: blockID, it: item, indented: true})
				}
			})
		}
	})
}

func (a *app) agentCloseCompanionTab(blk *UIBlock, targetSessionID string) {
	if a == nil || blk == nil {
		return
	}
	targetID := firstNonEmptyString(strings.TrimSpace(targetSessionID), blk.SessionID)
	sess, hasSess := a.agentFindSession(targetID)
	closeSideChat := hasSess && sess.IsSideChat()

	if len(blk.SideChatTabs) <= 1 {
		if a.closeSideChatPaneBlock(blk) {
			a.recordWorkspaceNav()
		}
		if closeSideChat {
			a.agentDiscardUnusedSideChat(targetID)
		}
		return
	}

	idx := slices.Index(blk.SideChatTabs, targetID)
	kept := slices.DeleteFunc(slices.Clone(blk.SideChatTabs), func(id string) bool {
		return id == targetID
	})
	blk.SideChatTabs = kept
	if len(kept) == 0 {
		if a.closeSideChatPaneBlock(blk) {
			a.recordWorkspaceNav()
		}
		if closeSideChat {
			a.agentDiscardUnusedSideChat(targetID)
		}
		return
	}
	if blk.SessionID == targetID || !slices.Contains(kept, blk.SessionID) {
		nextIdx := min(max(0, idx), len(kept)-1)
		blk.SessionID = ""
		a.switchBlockSession(blk, kept[nextIdx])
		a.syncAgentAttachments()
	}
	if closeSideChat {
		a.agentDiscardUnusedSideChat(targetID)
	}
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
}

func (a *app) renderAgentCompanionTabStrip(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, currentSess agentsvc.Session,
) {
	if blk == nil || len(blk.SideChatTabs) <= 1 {
		return
	}
	surf := a.agentSurfaces(t, p)
	sep := surf.HeaderHairline
	if sep.A == 0 {
		sep = tones.CardBorder
	}
	strip := ui.Row(c.Key("companion-tabs-"+blk.ID)).FillWidth().Height(28).Shrink(0).
		Padding(0, 10).Gap(4).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(sep)
	strip.Children(func() {
		win := a.ensureLayout().windowContainingBlock(blk.ID)
		for _, tabID := range blk.SideChatTabs {
			tabID := tabID
			tabSess, ok := a.agentFindSession(tabID)
			if !ok {
				continue
			}
			selected := currentSess.ID == tabID
			label := strings.TrimSpace(tabSess.Title)
			if tabSess.IsSubagent() {
				label = formatAgentSubagentSessionTitle(tabSess)
			} else if label == "" {
				if tabSess.IsRetainedSideChat() {
					label = tx.AgentSideChatBranch()
				} else {
					label = tx.AgentSideChatFleeting()
				}
			}
			tabRow := ui.Row(c.Key("companion-tab-"+blk.ID+"-"+tabID)).Height(22).Padding(0, 4, 0, 7).
				Radius(6).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0)
			if selected {
				tabRow.Background(p.Accent.Alpha(0.12)).Border(0.75, p.Accent.Alpha(0.35))
			} else {
				tabRow.Background(tones.CardBg.Alpha(0.65)).Border(0.5, tones.CardBorder)
			}
			tabRow.Children(func() {
				btn := ui.ButtonBase(c.Key("companion-tab-btn-"+blk.ID+"-"+tabID)).Height(20).
					Padding(0, 2).Radius(4).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).Label(label)
				if btn.Hovered() && !selected {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					if tabSess.IsSubagent() {
						st := ""
						if tabSess.ProviderSubagent != nil {
							st = tabSess.ProviderSubagent.Status
						}
						subStatus := firstNonEmptyString(st, agentsvc.SubagentStatusCompleted)
						ui.Box(c).Size(5, 5).Radius(2.5).Background(agentSubagentStatusTone(p, tones, subStatus)).Shrink(0)
					} else if need := a.agentSideChatAttentionKind(tabSess); need != "" {
						dotColor := p.Info
						if need == "approval" {
							dotColor = p.Warning
						}
						ui.Box(c).Size(5, 5).Radius(2.5).Background(dotColor).Shrink(0)
					}
					textCol := tones.Secondary
					if selected {
						textCol = p.Text
					}
					ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(textCol).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				})
				btn.OnClick(func() {
					if win != nil {
						a.activateSideChatTab(win, blk, tabID)
					}
				})

				xBtn := ui.ButtonBase(c.Key("companion-tab-close-"+blk.ID+"-"+tabID)).Size(16, 16).
					Radius(8).Center().Shrink(0).Label(tx.MenuClosePane())
				if xBtn.Hovered() {
					xBtn.Background(p.Hover)
				}
				xBtn.Children(func() {
					closeIcon.drawView(c, 9, p.Muted, 0, false).AccessHidden(true)
				})
				xBtn.OnClick(func() {
					a.agentCloseCompanionTab(blk, tabID)
				})
			})
		}
	})
}

func (a *app) renderAgentSubagentHeader(c *ui.Context, args agentCompanionHeaderArgs) {
	p, tones, tx, wl, blk, sess, leafW, headerActionTone, showUnzoom, showClose :=
		args.p, args.tones, args.tx, args.wl, args.blk, args.sess, args.leafW, args.headerActionTone, args.showUnzoom, args.showClose
	parent, hasParent := a.agentFindSession(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = parent.Title
		}
	}
	rawSt := ""
	if sess.ProviderSubagent != nil {
		rawSt = sess.ProviderSubagent.Status
	}
	subStatus := firstNonEmptyString(rawSt, agentsvc.SubagentStatusCompleted)
	if sess.Status == "running" && !agentsvc.IsSubagentSettledStatus(subStatus) && subStatus != agentsvc.SubagentStatusWaiting {
		subStatus = agentsvc.SubagentStatusRunning
	}
	active := agentsvc.IsSubagentActiveStatus(subStatus) || sess.Status == "running"
	title := formatAgentSubagentSessionTitle(sess)

	narrow := leafW > 0 && leafW < 340
	btnSize := float32(24)
	if usesTouchControls(c) {
		btnSize = 36
	}
	actionGap := float32(4)
	if leafW > 0 && leafW < 280 {
		actionGap = 2
	}
	modelText := strings.TrimSpace(sess.UserSelection.Model)
	showModel := modelText != "" && (leafW <= 0 || (!active && leafW >= 360) || (active && leafW >= 420))

	badgeLabel := tx.AgentSubagentLabel()
	stopHint := tx.AgentSubagentStopHint()
	if isAgentWorkflowSession(sess) {
		badgeLabel = tx.AgentWorkflowLabel()
		stopHint = tx.AgentWorkflowStopHint()
	}

	ui.Row(c.Key("subagent-hdr-title-" + blk.ID)).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Clip().Children(func() {
		badge := ui.Box(c.Key("subagent-badge-"+blk.ID)).Padding(2, 7).Radius(99).
			Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).Shrink(0)
		badge.Children(func() {
			ui.Text(c, badgeLabel).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
		})

		ui.Box(c).Size(6, 6).Radius(3).Background(agentSubagentStatusTone(p, tones, subStatus)).Shrink(0)

		ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(p.Text).
			SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Tooltip(title)

		if showModel {
			modelMaxW := float32(130)
			if leafW > 0 {
				modelMaxW = min(float32(130), max(float32(60), leafW*0.26))
			}
			ui.Text(c, modelText).FontSize(10.5).TextColor(tones.Tertiary).
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).MaxWidth(modelMaxW).Tooltip(modelText)
		}
	})

	ui.Row(c.Key("subagent-hdr-actions-" + blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		if active {
			stopBtn := ui.ButtonBase(c.Key("subagent-bar-stop-"+blk.ID)).Height(24).Padding(0, 8).Radius(6).
				Gap(4).AlignItems(ui.Center).Shrink(0).Label(tx.AgentSubagentStopAction()).Tooltip(stopHint)
			if stopBtn.Hovered() {
				stopBtn.Background(p.Danger.Alpha(0.12))
			}
			stopBtn.Children(func() {
				agentStopIcon.standardView(c, p.Danger).Shrink(0)
				if !narrow {
					ui.Text(c, tx.AgentSubagentStopAction()).FontSize(11.5).FontWeight(500).TextColor(p.Danger).SingleLine()
				}
			})
			stopBtn.OnClick(func() {
				a.agentInterruptTurn(sess.ID)
				c.Services().Invalidate()
			})
		}

		if hasParent && !narrow {
			parentBtn := ui.ButtonBase(c.Key("subagent-bar-parent-"+blk.ID)).Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
				Label(tx.AgentSubagentOpenParent()).Tooltip(tx.AgentSubagentOpenParent() + " · " + parentTitle)
			if parentBtn.Pressed() {
				parentBtn.Background(p.Pressed)
			} else if parentBtn.Hovered() {
				parentBtn.Background(p.Hover)
			}
			parentBtn.Children(func() {
				externalOpenIcon.actionView(c, headerActionTone)
			})
			parentBtn.OnClick(func() {
				a.agentSubagentParentNavigate(parent, blk.ID)
				c.Services().Invalidate()
			})
		}

		if showUnzoom {
			leafAction(c, p, headerActionTone, "zoom-"+blk.ID, unzoomIcon, tx.LayoutUnzoom(), func() {
				wl.toggleZoom(blk.ID)
			})
		}

		if showClose {
			leafAction(c, p, headerActionTone, "subagent-bar-close-"+blk.ID, closeIcon, tx.MenuClosePane(), func() {
				if a.closeSideChatPaneBlock(blk) {
					a.recordWorkspaceNav()
				}
			})
		}
	})
}

func (a *app) renderAgentSubagentContextBanner(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, sess agentsvc.Session,
) {
	if !sess.IsSubagent() || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
		return
	}
	parent, hasParent := a.agentFindSession(sess.Lineage.ParentSessionID)
	parentTitle := tx.AgentSideChatParentMissing()
	if hasParent {
		parentTitle = tx.AgentUntitledSession()
		if strings.TrimSpace(parent.Title) != "" {
			parentTitle = parent.Title
		}
	}
	row := ui.Row(c.Key("subagent-spawned-by-"+blk.ID)).FillWidth().Padding(4, 0, 2, 0).
		Gap(6).AlignItems(ui.Center).Justify(ui.Center).MinWidth(0)
	row.Children(func() {
		agentSubagentProviderIcon(sess.UserSelection.Model, sess.EffectiveEngine()).drawView(c, 13, tones.Tertiary, 0, false).Shrink(0)
		ui.Text(c, tx.AgentSubagentSpawnedBy()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		if hasParent {
			parentBtn := ui.ButtonBase(c.Key("subagent-context-open-"+blk.ID)).
				Height(22).Padding(0, 6).Radius(6).MinWidth(0).Shrink(1).
				Label(parentTitle).Tooltip(tx.AgentSubagentOpenParent())
			if parentBtn.Hovered() {
				parentBtn.Background(p.Hover)
			}
			parentBtn.Children(func() {
				ui.Text(c, parentTitle).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			parentBtn.OnClick(func() {
				a.agentSubagentParentNavigate(parent, blk.ID)
				c.Services().Invalidate()
			})
		} else {
			ui.Text(c, parentTitle).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
		}
	})
}

func (a *app) renderAgentProviderSubagentBar(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, sess agentsvc.Session, paneW float32,
) {
	rawSt := ""
	if sess.ProviderSubagent != nil {
		rawSt = sess.ProviderSubagent.Status
	}
	subStatus := firstNonEmptyString(rawSt, agentsvc.SubagentStatusCompleted)
	if sess.Status == "running" && !agentsvc.IsSubagentSettledStatus(subStatus) && subStatus != agentsvc.SubagentStatusWaiting {
		subStatus = agentsvc.SubagentStatusRunning
	}
	active := agentsvc.IsSubagentActiveStatus(subStatus) || sess.Status == "running"
	sidePad := float32(16)
	colMaxW := a.agentChatColumnMaxWidth(paneW)
	lane := a.resolveAgentChatLane(c, blk, a.agent.panes[blk.ID], paneW, sidePad, colMaxW)
	rootID := a.agentRootCompanionParentID(sess.ID)
	openTargetID := firstNonEmptyString(rootID, sess.Lineage.ParentSessionID)

	dock := ui.Row(c.Key("provider-subagent-dock-"+blk.ID)).FillWidth().Shrink(0).
		Padding(6, sidePad+lane.InsetEnd, 12, sidePad+lane.InsetStart).Justify(ui.Center)
	dock.Children(func() {
		card := ui.Row(c.Key("provider-subagent-bar-"+blk.ID)).Grow(1).MaxWidth(colMaxW).
			MinHeight(42).Padding(8, 12).Radius(12).Gap(10).AlignItems(ui.Center).
			Background(tones.CardBg).Border(0.75, tones.CardBorder)
		card.Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				renderAgentSubagentAvatar(c, agentSubagentAvatarOpts{p: p, tones: tones, model: sess.UserSelection.Model, engine: sess.EffectiveEngine(), status: subStatus, size: 20, showDot: true})
				ui.Text(c, tx.AgentSubagentRunsOnItsOwn()).FontSize(12).TextColor(tones.Secondary).
					SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if openTargetID != "" {
					openBtn := ui.ButtonBase(c.Key("provider-subagent-parent-"+blk.ID)).Height(26).Padding(0, 10).
						Radius(7).Gap(5).AlignItems(ui.Center).
						Background(p.Hover.Alpha(0.55)).Border(0.5, tones.CardBorder).
						Label(tx.AgentSubagentOpenParent())
					if openBtn.Hovered() {
						openBtn.Background(p.Hover)
					}
					openBtn.Children(func() {
						externalOpenIcon.drawView(c, 12, tones.Secondary, 0, false).AccessHidden(true)
						ui.Text(c, tx.AgentSubagentOpenParent()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					openBtn.OnClick(func() {
						a.agentFocusSessionBlock(openTargetID)
						c.Services().Invalidate()
					})
				}
				if active {
					stopBtn := ui.ButtonBase(c.Key("provider-subagent-stop-"+blk.ID)).Height(26).Padding(0, 10).
						Radius(7).Gap(5).AlignItems(ui.Center).
						Background(p.Danger.Alpha(0.12)).Border(0.5, p.Danger.Alpha(0.35)).
						Label(tx.AgentSubagentStopAction())
					if stopBtn.Hovered() {
						stopBtn.Background(p.Danger.Alpha(0.20))
					}
					stopBtn.Children(func() {
						agentStopIcon.drawView(c, 11, p.Danger, 0, false).AccessHidden(true)
						ui.Text(c, tx.AgentSubagentStopAction()).FontSize(11.5).FontWeight(600).TextColor(p.Danger).SingleLine()
					})
					stopBtn.OnClick(func() {
						a.agentInterruptTurn(sess.ID)
						c.Services().Invalidate()
					})
				}
			})
		})
	})
}
