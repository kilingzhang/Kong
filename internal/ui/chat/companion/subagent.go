package companion

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// FormatSubagentDisplayTitle formats a human-friendly title for a subagent item or session.
func FormatSubagentDisplayTitle(meta agentproto.SubagentStateMeta, sess *agentproto.Session) string {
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
	return agentproto.FormatSubagentDisplayTitle(agentPath, role, title, threadID)
}

// FormatSubagentSessionTitle formats a display title directly from a subagent Session.
func FormatSubagentSessionTitle(sess agentproto.Session) string {
	var agentPath, role string
	if sess.ProviderSubagent != nil {
		agentPath = sess.ProviderSubagent.AgentPath
		role = sess.ProviderSubagent.Role
	}
	return agentproto.FormatSubagentDisplayTitle(agentPath, role, sess.Title, sess.ActiveNativeThreadID())
}

// SubagentMiddleTruncate trims raw to maxRunes while keeping both ends readable.
func SubagentMiddleTruncate(raw string, maxRunes int) string {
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

// SubagentEffectiveStatus resolves the current status across item metadata and linked child session.
func SubagentEffectiveStatus(it *RenderItem, meta agentproto.SubagentStateMeta, sess *agentproto.Session) string {
	if sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.Status != "" {
		st := sess.ProviderSubagent.Status
		if agentproto.IsSubagentSettledStatus(st) || meta.Status == "" || agentproto.IsSubagentActiveStatus(st) {
			return st
		}
	}
	if meta.Status != "" {
		return meta.Status
	}
	if it != nil && it.Status != "" {
		return it.Status
	}
	return agentproto.SubagentStatusCompleted
}

// SubagentStatusLabel returns localized copy for a subagent status code.
func SubagentStatusLabel(tx locales.Messages, status string) string {
	switch status {
	case agentproto.SubagentStatusSpawning:
		return tx.AgentSubagentStatusSpawning()
	case agentproto.SubagentStatusRunning:
		return tx.AgentSubagentStatusRunning()
	case agentproto.SubagentStatusWaiting:
		return tx.AgentSubagentStatusWaiting()
	case agentproto.SubagentStatusFailed:
		return tx.AgentSubagentStatusFailed()
	case agentproto.SubagentStatusInterrupted:
		return tx.AgentSubagentStatusInterrupted()
	default:
		return tx.AgentSubagentStatusCompleted()
	}
}

// SubagentStatusTone picks the palette accent color for a subagent status code.
func SubagentStatusTone(p kit.Palette, tones kit.AgentTones, status string) ui.Color {
	switch status {
	case agentproto.SubagentStatusSpawning, agentproto.SubagentStatusRunning:
		return p.Accent
	case agentproto.SubagentStatusWaiting:
		return p.Warning
	case agentproto.SubagentStatusCompleted:
		return p.Success
	case agentproto.SubagentStatusFailed:
		return p.Danger
	case agentproto.SubagentStatusInterrupted:
		return tones.Tertiary
	default:
		return tones.Secondary
	}
}

// SubagentCardDetail extracts a compact single-line summary for a subagent timeline card.
func SubagentCardDetail(tx locales.Messages, it *RenderItem, meta agentproto.SubagentStateMeta, sess *agentproto.Session, status string) string {
	promptSource := strings.TrimSpace(meta.Message)
	if promptSource == "" && sess != nil && sess.ProviderSubagent != nil {
		promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
	}
	if agentproto.IsSubagentActiveStatus(status) {
		if progress := strings.TrimSpace(meta.Progress); progress != "" {
			return SubagentMiddleTruncate(progress, 68)
		}
		if status == agentproto.SubagentStatusWaiting {
			return tx.AgentSubagentWaitingApproval()
		}
		if clean := agentproto.CleanSubagentResultPreview(promptSource, 120); clean != "" {
			return SubagentMiddleTruncate(clean, 68)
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
	if clean := agentproto.CleanSubagentResultPreview(rawResult, 120); clean != "" {
		return SubagentMiddleTruncate(clean, 72)
	}
	return SubagentStatusLabel(tx, status)
}

// SubagentTiming computes start/end timestamps, elapsed milliseconds, and active flag.
func SubagentTiming(nowMs int64, it *RenderItem, meta agentproto.SubagentStateMeta, sess *agentproto.Session, status string) (startMs, endMs, elapsedMs int64, active bool) {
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

	active = agentproto.IsSubagentActiveStatus(status)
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

// SubagentProviderIcon selects the brand icon matching a subagent's engine or model.
func SubagentProviderIcon(model, engine string) kit.IconRef {
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	lowerEngine := strings.ToLower(strings.TrimSpace(engine))
	switch {
	case strings.Contains(lowerEngine, "antigravity"):
		return kit.AntigravityBrandIcon
	case strings.Contains(lowerModel, "claude"):
		return kit.ClaudeCodeBrandIcon
	case strings.Contains(lowerModel, "opencode"):
		return kit.OpenCodeBrandIcon
	default:
		return kit.CodexBrandIcon
	}
}

// RenderSubagentAvatar draws a circular provider avatar with an optional live status indicator dot.
func RenderSubagentAvatar(c *ui.Context, opts SubagentAvatarOpts) ui.Element {
	p, tones, model, engine, status, size, showDot :=
		opts.Palette, opts.Tones, opts.Model, opts.Engine, opts.Status, opts.Size, opts.ShowDot
	avatar := ui.Box(c).Size(size, size).Radius(size/2).Center().Shrink(0).
		Background(tones.CardBg).Border(0.75, tones.CardBorder)
	icon := SubagentProviderIcon(model, engine)
	avatar.Children(func() {
		iconSize := max(float32(10), size*0.64)
		icon.DrawView(c, iconSize, tones.Secondary, 0, false).AccessHidden(true)
		if showDot {
			dotSize := float32(6)
			if size >= 20 {
				dotSize = 7
			}
			dotColor := SubagentStatusTone(p, tones, status)
			ui.Box(c).Absolute().Right(-1).Bottom(-1).Size(dotSize, dotSize).Radius(dotSize/2).
				Background(dotColor).Border(1, tones.CardBg).AccessHidden(true)
		}
	})
	return avatar
}

// SubagentMetaForItem resolves the subagent metadata and matching active child Session for it.
func (ctrl *Controller) SubagentMetaForItem(it *RenderItem) (agentproto.SubagentStateMeta, *agentproto.Session) {
	var meta agentproto.SubagentStateMeta
	if it != nil && len(it.Subagents) > 0 {
		meta = it.Subagents[0]
	}
	if ctrl != nil {
		if sess, ok := ctrl.ResolveSubagentSession(meta.SessionID, meta.ThreadID); ok {
			return meta, &sess
		}
	}
	return meta, nil
}

type subagentTooltipArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         kit.AgentTones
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

func (ctrl *Controller) renderSubagentTooltip(c *ui.Context, row ui.Element, args subagentTooltipArgs) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	title, model, effort, statusLabel, elapsedLabel := args.title, args.model, args.effort, args.statusLabel, args.elapsedLabel
	branch, worktree, envLabel, promptPreview, preview, status := args.branch, args.worktree, args.envLabel, args.promptPreview, args.preview, args.status
	ui.TooltipBase(c, row, func(tip ui.Element) {
		surf := ctrl.host.AgentSurfaces(t, p)
		tip.AttachTo(row, ui.AnchorTopEnd, ui.AnchorTopStart).MarginStart(8).
			MaxWidth(320).Padding(10, 12).Radius(10).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22))
		tip.Column().Gap(6).MinWidth(0)
		tip.Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(SubagentStatusTone(p, tones, status)).Shrink(0)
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
					loc = append(loc, tx.AgentSubagentWorktreeLabel()+": "+SubagentMiddleTruncate(worktree, 40))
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

// SubagentEffectiveEngine infers the provider engine for a subagent item or linked Session.
func SubagentEffectiveEngine(meta agentproto.SubagentStateMeta, sess *agentproto.Session) string {
	if sess != nil {
		if eng := strings.TrimSpace(sess.EffectiveEngine()); eng != "" {
			return eng
		}
	}
	lowerID := strings.ToLower(strings.TrimSpace(meta.SubagentID))
	if strings.HasPrefix(lowerID, "antigravity:") || strings.HasPrefix(lowerID, "agy:") {
		return agentproto.EngineAntigravity
	}
	if strings.HasPrefix(lowerID, "claude:") || strings.HasPrefix(lowerID, "claudecode:") {
		return agentproto.EngineClaude
	}
	return agentproto.EngineCodex
}

// RenderSubagentRow draws a single subagent timeline row with click-to-open companion navigation.
func (ctrl *Controller) RenderSubagentRow(c *ui.Context, args SubagentRowArgs) {
	if ctrl == nil {
		return
	}
	t, p, tones, tx, blockID, it :=
		args.Theme, args.Palette, args.Tones, args.Tx, args.BlockID, args.Item
	if it == nil {
		return
	}
	meta, sess := ctrl.SubagentMetaForItem(it)
	status := SubagentEffectiveStatus(it, meta, sess)
	title := FormatSubagentDisplayTitle(meta, sess)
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
	_, _, elapsedMs, active := SubagentTiming(nowMs, it, meta, sess, status)
	if active && !c.WindowHidden() {
		c.After(time.Second)
	}
	elapsedLabel := ctrl.host.FormatWorkDuration(elapsedMs)
	statusLabel := SubagentStatusLabel(tx, status)
	_ = SubagentCardDetail(tx, it, meta, sess, status)
	promptSource := strings.TrimSpace(meta.Message)
	if promptSource == "" && sess != nil && sess.ProviderSubagent != nil {
		promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
	}
	promptPreview := agentproto.CleanSubagentResultPreview(promptSource, 220)
	previewSource := meta.Result
	if previewSource == "" && sess != nil && sess.ProviderSubagent != nil {
		previewSource = sess.ProviderSubagent.Result
	}
	if previewSource == "" {
		previewSource = firstNonEmptyString(it.Text, promptSource)
	}
	tooltipPreview := agentproto.CleanSubagentResultPreview(previewSource, 280)

	targetID := ""
	if sess != nil && sess.ID != "" {
		targetID = sess.ID
	}
	canOpen := targetID != ""
	isWorkflow := IsWorkflowSubagent(meta, sess)
	wfSummary := WorkflowProgressSummary(tx, EffectiveSubagentWorkflow(meta, sess))
	rowEngine := SubagentEffectiveEngine(meta, sess)
	var blkSessionID string
	if blk, ok := ctrl.host.BlockByID(blockID); ok {
		blkSessionID = blk.SessionID
		if sess == nil && blkSessionID != "" {
			if parentSess, found := ctrl.host.FindSession(blkSessionID); found && strings.TrimSpace(parentSess.EffectiveEngine()) != "" {
				lowerID := strings.ToLower(strings.TrimSpace(meta.SubagentID))
				if !strings.HasPrefix(lowerID, "antigravity:") && !strings.HasPrefix(lowerID, "agy:") &&
					!strings.HasPrefix(lowerID, "claude:") && !strings.HasPrefix(lowerID, "claudecode:") {
					rowEngine = parentSess.EffectiveEngine()
				}
			}
		}
	}
	stopTaskID := strings.TrimSpace(meta.SubagentID)
	if strings.HasPrefix(strings.ToLower(stopTaskID), "claude:") {
		stopTaskID = strings.TrimSpace(stopTaskID[len("claude:"):])
	} else if strings.HasPrefix(strings.ToLower(stopTaskID), "claudecode:") {
		stopTaskID = strings.TrimSpace(stopTaskID[len("claudecode:"):])
	}
	if stopTaskID == "" {
		stopTaskID = strings.TrimSpace(it.ID)
	}
	stopSID := ctrl.host.BlockWorkspaceServerID(blockID)
	if stopSID == ctrl.host.LocalServerID() && sess != nil && sess.ProjectID != "" {
		stopSID, _ = ctrl.host.SplitServerEntityID(sess.ProjectID)
	}
	showSubagentStop := active && stopTaskID != "" && ctrl.host.SupportsStopTask(stopSID, rowEngine)
	stopHint := tx.AgentSubagentStopHint()
	if isWorkflow {
		stopHint = tx.AgentWorkflowStopHint()
	}

	rowKey := "subagent-row-" + firstNonEmptyString(it.ID, targetID, "item")
	minHeight := kit.WorkspaceControlSize(c, 26)
	rowFont := ctrl.host.ScaledDocFont(13.5)
	dark := t.Dark
	disableMotion := ctrl.host.MotionDisabled(c)
	rowWrap := ui.Column(c.Key("subagent-row-wrap-" + firstNonEmptyString(it.ID, targetID, "item"))).FillWidth().MinWidth(0).Gap(0)
	rowWrap.Children(func() {
		renderRowBtn := func() {
			row, hovered, pressed := ctrl.buildSubagentRowElement(c, subagentRowElemArgs{
				p: p, tx: tx, rowKey: rowKey, title: title, statusText: statusLabel,
				blockID: blockID, targetID: targetID, canOpen: canOpen, isWorkflow: isWorkflow,
				minHeight: minHeight,
			})
			activeRow := hovered || pressed
			labelCol := ctrl.host.TraceLabelColor(dark, p, activeRow)
			metaCol := ctrl.host.TraceMetaColor(dark, p, activeRow)

			row.Children(func() {
				if active {
					ctrl.host.RenderTimelineLoader(c, blkSessionID, rowFont, dark, p, disableMotion)
				} else if status == agentproto.SubagentStatusFailed || status == agentproto.SubagentStatusWaiting {
					ctrl.host.TraceStatusGutter(c).Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(SubagentStatusTone(p, tones, status))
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
					ui.RichText(c,
						ui.Span{Text: "· ", Size: rowFont, Color: metaCol},
						ui.Span{Text: wfSummary, Size: rowFont, Color: metaCol, Features: "tnum"},
					).SingleLine().Shrink(0)
				}

				statusColor := metaCol
				if active || status == agentproto.SubagentStatusFailed || status == agentproto.SubagentStatusWaiting {
					statusColor = SubagentStatusTone(p, tones, status)
				}
				ui.RichText(c,
					ui.Span{Text: "· ", Size: rowFont, Color: metaCol},
					ui.Span{Text: statusLabel, Size: rowFont, Color: statusColor},
				).SingleLine().Shrink(0)
				if elapsedLabel != "" && active {
					ui.Text(c, elapsedLabel).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if canOpen {
					ctrl.host.RenderTraceChevron(c, 0, metaCol)
				}
			})

			ctrl.renderSubagentTooltip(c, row, subagentTooltipArgs{
				t: t, p: p, tones: tones, tx: tx, title: title, model: model, effort: effort,
				statusLabel: statusLabel, elapsedLabel: elapsedLabel, branch: branch, worktree: worktree,
				envLabel: envLabel, promptPreview: promptPreview, preview: tooltipPreview, status: status,
			})
		}

		ui.Row(c.Key("subagent-row-bar-" + firstNonEmptyString(it.ID, targetID, "item"))).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
			renderRowBtn()
			if showSubagentStop {
				ctrl.host.RenderStopTaskButton(c, StopTaskButtonOpts{
					Palette: p, Tones: tones, Tx: tx,
					KeyPrefix:  "subagent-row-stop-" + firstNonEmptyString(it.ID, targetID, "item"),
					ConfirmKey: blockID + ":subagent:" + stopTaskID,
					Hint:       stopHint,
					PadX:       9,
					DisableMotion: disableMotion,
					OnConfirm:  func() { ctrl.host.StopClaudeTaskForSession(blockID, stopTaskID) },
				})
			}
		})
	})
}

// RenderSubagentGroup draws either a single subagent row or a collapsible group of subagent rows.
func (ctrl *Controller) RenderSubagentGroup(c *ui.Context, args SubagentGroupArgs) {
	if ctrl == nil {
		return
	}
	t, p, tones, tx, blockID, traceKey := args.Theme, args.Palette, args.Tones, args.Tx, args.BlockID, args.TraceKey
	if len(args.Items) == 0 {
		return
	}
	if len(args.Items) == 1 {
		ctrl.RenderSubagentRow(c, SubagentRowArgs{Theme: t, Palette: p, Tones: tones, Tx: tx, BlockID: blockID, Item: args.Items[0]})
		return
	}

	nowMs := c.Now().UnixMilli()
	var workingCount, waitingCount, doneCount, failedCount, stoppedCount int
	var minStart, maxEnd int64
	anyActive := false
	for _, it := range args.Items {
		meta, sess := ctrl.SubagentMetaForItem(it)
		status := SubagentEffectiveStatus(it, meta, sess)
		switch status {
		case agentproto.SubagentStatusSpawning, agentproto.SubagentStatusRunning:
			workingCount++
			anyActive = true
		case agentproto.SubagentStatusWaiting:
			waitingCount++
			anyActive = true
		case agentproto.SubagentStatusFailed:
			failedCount++
		case agentproto.SubagentStatusInterrupted:
			stoppedCount++
		default:
			doneCount++
		}
		startMs, endMs, _, _ := SubagentTiming(nowMs, it, meta, sess, status)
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
	wallLabel := ctrl.host.FormatWorkDuration(wallMs)

	type subagentMixPart struct {
		text    string
		tone    ui.Color
		useMeta bool
	}
	var mix []string
	var mixParts []subagentMixPart
	addMix := func(text string, tone ui.Color, useMeta bool) {
		mix = append(mix, text)
		mixParts = append(mixParts, subagentMixPart{text: text, tone: tone, useMeta: useMeta})
	}
	if workingCount > 0 {
		addMix(tx.AgentSubagentMixWorking(strconv.Itoa(workingCount)), p.Accent, false)
	}
	if waitingCount > 0 {
		addMix(tx.AgentSubagentMixWaiting(strconv.Itoa(waitingCount)), p.Warning, false)
	}
	if doneCount > 0 {
		addMix(tx.AgentSubagentMixDone(strconv.Itoa(doneCount)), ui.Color{}, true)
	}
	if failedCount > 0 {
		addMix(tx.AgentSubagentMixFailed(strconv.Itoa(failedCount)), p.Danger, false)
	}
	if stoppedCount > 0 {
		addMix(tx.AgentSubagentMixStopped(strconv.Itoa(stoppedCount)), ui.Color{}, true)
	}
	mixLabel := strings.Join(mix, " · ")
	countLabel := tx.AgentSubagentsCount(strconv.Itoa(len(args.Items)))

	groupKey := traceKey + ":subgrp:" + args.GroupKey
	expanded, flip := ctrl.host.ToggleSubagentGroupExpanded(args.SessionID, args.SessionView, groupKey, args.ForceOpen)

	col := ui.Column(c.Key("subagent-grp-col-" + groupKey)).FillWidth().MinWidth(0).Gap(5)
	prog := ctrl.host.AgentProgress(col, "subgrp-open-"+groupKey, expanded, c)
	if (expanded && prog < 0.999) || (!expanded && prog > 0.005) {
		ctrl.host.SetDisclosureAnimating(blockID)
	}

	var blkSessionID string
	if blk, ok := ctrl.host.BlockByID(blockID); ok {
		blkSessionID = blk.SessionID
	}
	disableMotion := ctrl.host.MotionDisabled(c)
	col.Children(func() {
		rowFont := ctrl.host.ScaledDocFont(13.5)
		ui.Row(c.Key("subagent-grp-hdr-wrap-" + groupKey)).FillWidth().MinWidth(0).Children(func() {
			hdr := ui.ButtonBase(c.Key("subagent-grp-hdr-"+groupKey)).MaxWidthPercent(100).MinWidth(0).Shrink(1).
				MinHeight(kit.WorkspaceControlSize(c, 26)).Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).
				AlignItems(ui.Center).Justify(ui.Start).
				Label(countLabel + " · " + mixLabel)
			if hdr.Pressed() {
				hdr.Background(p.Pressed)
			} else if hdr.Hovered() {
				hdr.Background(p.Hover)
			}

			activeRow := hdr.Hovered() || hdr.Pressed()
			labelCol := ctrl.host.TraceLabelColor(t.Dark, p, activeRow)
			metaCol := ctrl.host.TraceMetaColor(t.Dark, p, activeRow)

			hdr.Children(func() {
				if anyActive {
					ctrl.host.RenderTimelineLoader(c, blkSessionID, rowFont, t.Dark, p, disableMotion)
				} else if failedCount > 0 || waitingCount > 0 {
					dotColor := p.Warning
					if failedCount > 0 {
						dotColor = p.Danger
					}
					ctrl.host.TraceStatusGutter(c).Children(func() {
						ui.Box(c).Size(4.5, 4.5).Radius(2.25).Background(dotColor)
					})
				}
				ui.Text(c, countLabel).FontSize(rowFont).TextColor(labelCol).
					FontFeatures("tnum").SingleLine().Shrink(0)
				if len(mixParts) > 0 {
					spans := make([]ui.Span, 0, len(mixParts)*2)
					for _, part := range mixParts {
						partCol := part.tone
						if part.useMeta {
							partCol = metaCol
						}
						spans = append(spans,
							ui.Span{Text: "· ", Size: rowFont, Color: metaCol},
							ui.Span{Text: part.text + " ", Size: rowFont, Color: partCol, Features: "tnum"},
						)
					}
					spans[len(spans)-1].Text = mixParts[len(mixParts)-1].text
					ui.RichText(c, spans...).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
				if wallLabel != "" && anyActive {
					ui.Text(c, wallLabel).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				ctrl.host.RenderTraceChevron(c, prog*90, metaCol)
			})

			hdr.OnClick(func() {
				if flip != nil {
					flip()
				}
				c.Services().Invalidate()
			})
		})

		if expanded || prog > 0.005 {
			body := ui.Column(c.Key("subagent-grp-body-"+groupKey)).FillWidth().MinWidth(0).
				Padding(3, 0, 4, 16).Gap(2).Clip().
				Opacity(max(0, min(1, prog))).IgnoreInput(!expanded)
			if prog < 0.999 {
				body.MaxHeight(max(1, 560*prog))
			}
			body.Children(func() {
				for _, item := range args.Items {
					ctrl.RenderSubagentRow(c, SubagentRowArgs{
						Theme: t, Palette: p, Tones: tones, Tx: tx,
						BlockID: blockID, Item: item,
					})
				}
			})
		}
	})
}
