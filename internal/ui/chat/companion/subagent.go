package companion

import (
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

func isGenericSubagentRoleTitle(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "explore", "root", "subagent", "general-purpose", "general purpose", "general", "agent", "worker":
		return true
	}
	return false
}

// FormatSubagentTimelineTitle extracts a specific task label for timeline rows
// (falling back to prompt preview when Title is a generic role like "Explore"),
// along with an optional secondary role badge when distinct.
func FormatSubagentTimelineTitle(meta agentproto.SubagentStateMeta, sess *agentproto.Session, it *RenderItem) (title, roleTag string) {
	rawTitle := strings.TrimSpace(meta.Title)
	rawRole := strings.TrimSpace(meta.Role)
	promptSource := strings.TrimSpace(meta.Message)
	if sess != nil {
		if rawTitle == "" {
			rawTitle = strings.TrimSpace(sess.Title)
		}
		if sess.ProviderSubagent != nil {
			if rawRole == "" {
				rawRole = strings.TrimSpace(sess.ProviderSubagent.Role)
			}
			if promptSource == "" {
				promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
			}
		}
	}
	if promptSource == "" && it != nil {
		promptSource = strings.TrimSpace(it.Text)
	}

	switch {
	case rawTitle != "" && !isGenericSubagentRoleTitle(rawTitle) && !agentproto.IsRootAgentPath(rawTitle):
		title = rawTitle
	case sess != nil && strings.TrimSpace(sess.Title) != "" && !isGenericSubagentRoleTitle(sess.Title) && !agentproto.IsRootAgentPath(sess.Title):
		title = strings.TrimSpace(sess.Title)
	default:
		if clean := agentproto.CleanSubagentResultPreview(promptSource, 96); clean != "" {
			title = SubagentMiddleTruncate(clean, 56)
		} else {
			title = FormatSubagentDisplayTitle(meta, sess)
		}
	}

	if rawRole != "" && !agentproto.IsRootAgentPath(rawRole) {
		formattedRole := agentproto.FormatSubagentDisplayTitle("", rawRole, "", "")
		if formattedRole != "" && !strings.EqualFold(formattedRole, "root") && !strings.EqualFold(formattedRole, "subagent") {
			roleTag = formattedRole
		}
	} else if isGenericSubagentRoleTitle(rawTitle) && rawTitle != "" && !strings.EqualFold(rawTitle, "root") && !strings.EqualFold(rawTitle, "subagent") {
		roleTag = rawTitle
	}
	if roleTag != "" && strings.EqualFold(roleTag, title) {
		roleTag = ""
	}
	return title, roleTag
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
	t            *ui.Theme
	p            kit.Palette
	tones        kit.AgentTones
	tx           locales.Messages
	title        string
	model        string
	effort       string
	statusLabel  string
	elapsedLabel string
	branch       string
	worktree     string
	envLabel     string
	blockID      string
	promptSource string
	resultSource string
	status       string
}

func (ctrl *Controller) renderSubagentTooltip(c *ui.Context, row ui.Element, args subagentTooltipArgs) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	title, model, effort, statusLabel, elapsedLabel := args.title, args.model, args.effort, args.statusLabel, args.elapsedLabel
	branch, worktree, envLabel, status := args.branch, args.worktree, args.envLabel, args.status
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
				if md, ok := ctrl.renderAgentLine(c, args.blockID, title, p.Text); ok {
					md.Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, cleanAgentLabel(title)).FontSize(12).FontWeight(600).TextColor(p.Text).
						Grow(1).Shrink(1).MinWidth(0)
				}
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
			if strings.TrimSpace(args.promptSource) != "" && strings.TrimSpace(args.promptSource) != strings.TrimSpace(args.resultSource) {
				ui.Box(c).FillWidth().Padding(0, 0, 0, 7).
					BorderWidth(0, 0, 0, 2).BorderColor(p.Accent.Alpha(0.35)).Children(func() {
					if _, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: args.blockID, Source: args.promptSource, Tone: tones.Tertiary, ToneOverride: true,
					}); !ok {
						ui.Text(c, agentproto.CleanSubagentResultPreview(args.promptSource, 220)).
							FontSize(11).TextColor(tones.Tertiary)
					}
				})
			}
			if strings.TrimSpace(args.resultSource) != "" {
				if _, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: args.blockID, Source: args.resultSource, Tone: tones.Secondary, ToneOverride: true,
				}); !ok {
					ui.Text(c, agentproto.CleanSubagentResultPreview(args.resultSource, 280)).
						FontSize(11.5).TextColor(tones.Secondary)
				}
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

type subagentRowView struct {
	meta           agentproto.SubagentStateMeta
	sess           *agentproto.Session
	status         string
	title          string
	roleTag        string
	model          string
	effort         string
	branch         string
	worktree       string
	envLabel       string
	elapsedLabel   string
	statusLabel    string
	promptSource   string
	previewSource  string
	targetID       string
	blkSessionID   string
	wfSummary      string
	stopTaskID     string
	stopHint       string
	confirmKey     string
	rowKey         string
	active         bool
	canOpen        bool
	isWorkflow     bool
	showStopAction bool
}

func (ctrl *Controller) resolveSubagentRowView(c *ui.Context, args SubagentRowArgs) subagentRowView {
	tx, blockID, it := args.Tx, args.BlockID, args.Item
	meta, sess := ctrl.SubagentMetaForItem(it)
	status := SubagentEffectiveStatus(it, meta, sess)
	title, roleTag := FormatSubagentTimelineTitle(meta, sess, it)
	if !args.TwoColumn && args.GutterMode == 0 {
		title = FormatSubagentDisplayTitle(meta, sess)
	}
	model, effort, branch, worktree, envLabel := meta.Model, meta.ReasoningEffort, meta.Branch, meta.WorktreePath, meta.RemoteEnvironmentLabel
	if sess != nil {
		model = firstNonEmptyString(model, sess.UserSelection.Model)
		effort = firstNonEmptyString(effort, sess.UserSelection.Effort)
		if sess.ProviderSubagent != nil {
			branch = firstNonEmptyString(branch, sess.ProviderSubagent.Branch)
			worktree = firstNonEmptyString(worktree, sess.ProviderSubagent.WorktreePath)
			envLabel = firstNonEmptyString(envLabel, sess.ProviderSubagent.RemoteEnvironmentLabel)
		}
	}
	_, _, elapsedMs, active := SubagentTiming(c.Now().UnixMilli(), it, meta, sess, status)
	if active && !c.WindowHidden() {
		c.After(time.Second)
	}
	promptSource := strings.TrimSpace(meta.Message)
	if promptSource == "" && sess != nil && sess.ProviderSubagent != nil {
		promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
	}
	previewSource := meta.Result
	if previewSource == "" && sess != nil && sess.ProviderSubagent != nil {
		previewSource = sess.ProviderSubagent.Result
	}
	if previewSource == "" {
		previewSource = firstNonEmptyString(it.Text, promptSource)
	}
	targetID := ""
	if sess != nil && sess.ID != "" {
		targetID = sess.ID
	}
	isWorkflow := IsWorkflowSubagent(meta, sess)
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
	stopHint := tx.AgentSubagentStopHint()
	if isWorkflow {
		stopHint = tx.AgentWorkflowStopHint()
	}
	return subagentRowView{
		meta: meta, sess: sess, status: status, title: title, roleTag: roleTag,
		model: model, effort: effort, branch: branch, worktree: worktree, envLabel: envLabel,
		elapsedLabel: ctrl.host.FormatWorkDuration(elapsedMs), statusLabel: SubagentStatusLabel(tx, status),
		promptSource: promptSource, previewSource: previewSource, targetID: targetID, blkSessionID: blkSessionID,
		wfSummary:  WorkflowProgressSummary(tx, EffectiveSubagentWorkflow(meta, sess)),
		stopTaskID: stopTaskID, stopHint: stopHint, confirmKey: blockID + ":subagent:" + stopTaskID,
		rowKey: firstNonEmptyString(it.ID, targetID, "item"), active: active, canOpen: targetID != "",
		isWorkflow: isWorkflow, showStopAction: active && stopTaskID != "" && ctrl.host.SupportsStopTask(stopSID, rowEngine),
	}
}

func (ctrl *Controller) renderSubagentRowGutter(
	c *ui.Context, args SubagentRowArgs, v subagentRowView, rowFont float32, dark, disableMotion bool,
) {
	p, tones := args.Palette, args.Tones
	_, secondary, tertiary := kit.PixelAccents(dark, p)
	switch {
	case args.GutterMode == 1:
		ui.Box(c).Width(20).Height(18).Center().Shrink(0).Children(func() {
			switch {
			case v.status == agentproto.SubagentStatusSpawning || v.status == agentproto.SubagentStatusRunning:
				base := secondary.Mix(tertiary, 0.45)
				hi := tertiary.Mix(ui.RGB(255, 255, 255), 0.30)
				kit.RenderPixelStateDot(c, 6, base, hi, true, disableMotion)
			case v.status == agentproto.SubagentStatusWaiting:
				kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.RGB(255, 255, 255), 0.30), true, disableMotion)
			case v.status == agentproto.SubagentStatusFailed:
				kit.RenderPixelStateDot(c, 6, p.Danger, p.Danger.Mix(p.Warning, 0.25), false, disableMotion)
			default:
				ui.Box(c).Size(3, 3).Background(tones.Tertiary.Alpha(0.45))
			}
		})
	case args.GutterMode == 2:
		nodeGutter := ui.Box(c.Key("trace-status")).Absolute().Left(-14).Top(0).Bottom(0).
			Width(12).Center().IgnoreInput(true).AccessHidden(true)
		nodeGutter.Children(func() {
			switch {
			case v.status == agentproto.SubagentStatusFailed:
				ui.Box(c).Size(10, 10).Radius(5).Center().Background(p.Canvas).Children(func() {
					kit.RenderPixelStateDot(c, 6, p.Danger, p.Danger.Mix(p.Warning, 0.25), false, disableMotion)
				})
			case v.status == agentproto.SubagentStatusWaiting:
				ui.Box(c).Size(10, 10).Radius(5).Center().Background(p.Canvas).Children(func() {
					kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.RGB(255, 255, 255), 0.30), true, disableMotion)
				})
			case v.status == agentproto.SubagentStatusSpawning || v.status == agentproto.SubagentStatusRunning:
				base := secondary.Mix(tertiary, 0.45)
				hi := tertiary.Mix(ui.RGB(255, 255, 255), 0.30)
				ui.Box(c).Size(10, 10).Radius(5).Center().Background(p.Canvas).Children(func() {
					kit.RenderPixelStateDot(c, 6, base, hi, true, disableMotion)
				})
			default:
				ui.Box(c).Size(8, 8).Radius(4).Center().Background(p.Canvas).Children(func() {
					ui.Box(c).Size(4, 4).Background(tones.Tertiary.Alpha(0.55))
				})
			}
		})
	case v.active:
		ctrl.host.RenderTimelineLoader(c, v.blkSessionID, rowFont, dark, p, disableMotion)
	case args.GutterMode == 3:
		ui.Box(c).Size(16, 16).Margin(0, 3, 0, 0).Center().Shrink(0).Children(func() {
			dotCol := tones.Tertiary.Alpha(0.45)
			if v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting {
				dotCol = SubagentStatusTone(p, tones, v.status)
			}
			ui.Box(c).Size(4, 4).Background(dotCol)
		})
	case v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting:
		dotCol := SubagentStatusTone(p, tones, v.status)
		var gutter ui.Element
		if args.TwoColumn && args.GutterMode == 0 {
			gutter = ui.Box(c.Key("trace-status")).Absolute().Left(-16).Top(0).Bottom(0).
				Width(10).Center().IgnoreInput(true).AccessHidden(true)
		} else {
			gutter = ctrl.host.TraceStatusGutter(c)
		}
		gutter.Children(func() {
			kit.RenderPixelStateDot(c, 6, dotCol, dotCol.Mix(ui.RGB(255, 255, 255), 0.25), v.status == agentproto.SubagentStatusWaiting, disableMotion)
		})
	}
}

func (ctrl *Controller) renderSubagentRowFields(
	c *ui.Context, args SubagentRowArgs, v subagentRowView, rowFont float32, labelCol, metaCol ui.Color,
) {
	p, tones := args.Palette, args.Tones
	renderEnvBadge := func() {
		badge := ui.Box(c).Padding(1, 5).Radius(99).
			Background(p.Accent.Alpha(0.10)).Border(0.5, p.Accent.Alpha(0.24)).Shrink(0)
		badge.Children(func() {
			ui.Text(c, v.envLabel).FontSize(10).FontWeight(500).TextColor(p.Accent).SingleLine()
		})
	}
	if args.TwoColumn {
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if md, ok := ctrl.renderAgentLine(c, args.BlockID, v.title, labelCol); ok {
				md.Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, v.title).FontSize(rowFont).TextColor(labelCol).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
			if args.ShowRoleTag && v.roleTag != "" {
				pillBg := p.Text.Alpha(0.045)
				pillBorder := p.Text.Alpha(0.08)
				pillFg := p.Text.Alpha(0.50)
				if args.Theme != nil && args.Theme.Dark {
					pillBg = p.Text.Alpha(0.065)
					pillBorder = p.Text.Alpha(0.10)
					pillFg = p.Text.Alpha(0.54)
				}
				ui.Box(c).Padding(1.5, 6).Radius(99).Background(pillBg).Border(0.5, pillBorder).Shrink(0).Children(func() {
					ui.Text(c, v.roleTag).FontSize(10.5).FontWeight(500).TextColor(pillFg).SingleLine()
				})
			}
			if v.envLabel != "" {
				renderEnvBadge()
			}
			if v.wfSummary != "" {
				ui.Text(c, v.wfSummary).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		})
		ui.Row(c).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
			hasStatus := v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting || v.status == agentproto.SubagentStatusInterrupted
			if hasStatus {
				statusColor := metaCol
				if v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting {
					statusColor = SubagentStatusTone(p, tones, v.status)
				}
				ui.Text(c, v.statusLabel).FontSize(max(11.0, rowFont-1)).TextColor(statusColor).SingleLine().Shrink(0)
			}
			if hasStatus && v.elapsedLabel != "" {
				ui.Text(c, "·").FontSize(max(11.0, rowFont-1)).TextColor(metaCol).SingleLine().Shrink(0)
			}
			if v.elapsedLabel != "" || v.canOpen {
				ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
					if v.elapsedLabel != "" {
						ui.Text(c, v.elapsedLabel).FontSize(max(11.0, rowFont-1)).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
					}
					if v.canOpen {
						ctrl.host.RenderTraceExternalArrow(c, metaCol)
					}
				})
			}
		})
		return
	}
	if md, ok := ctrl.renderAgentLine(c, args.BlockID, v.title, labelCol); ok {
		md.Grow(1).Shrink(1).MinWidth(0)
	} else {
		ui.Text(c, v.title).FontSize(rowFont).TextColor(labelCol).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	}
	if v.envLabel != "" {
		renderEnvBadge()
	}
	if v.wfSummary != "" {
		ui.RichText(c,
			ui.Span{Text: "· ", Size: rowFont, Color: metaCol},
			ui.Span{Text: v.wfSummary, Size: rowFont, Color: metaCol, Features: "tnum"},
		).SingleLine().Shrink(0)
	}
	statusColor := metaCol
	if v.active || v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting {
		statusColor = SubagentStatusTone(p, tones, v.status)
	}
	ui.RichText(c,
		ui.Span{Text: "· ", Size: rowFont, Color: metaCol},
		ui.Span{Text: v.statusLabel, Size: rowFont, Color: statusColor},
	).SingleLine().Shrink(0)
	if v.elapsedLabel != "" && v.active {
		ui.Text(c, v.elapsedLabel).FontSize(rowFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
	}
	if v.canOpen {
		ctrl.host.RenderTraceExternalArrow(c, metaCol)
	}
}

// RenderSubagentRow draws a single subagent timeline row with click-to-open companion navigation.
func (ctrl *Controller) RenderSubagentRow(c *ui.Context, args SubagentRowArgs) {
	if ctrl == nil || args.Item == nil {
		return
	}
	t, p, tones, tx, blockID := args.Theme, args.Palette, args.Tones, args.Tx, args.BlockID
	v := ctrl.resolveSubagentRowView(c, args)
	minHeight := kit.WorkspaceControlSize(c, 26)
	rowFont := ctrl.host.ScaledDocFont(13.5)
	if args.TwoColumn {
		rowFont = max(12.0, ctrl.host.ScaledDocFont(12.5))
		if args.GutterMode != 1 {
			minHeight = kit.WorkspaceControlSize(c, 23)
		}
	}
	dark := t.Dark
	disableMotion := ctrl.host.MotionDisabled(c)
	rowWrap := ui.Column(c.Key("subagent-row-wrap-" + v.rowKey)).FillWidth().MinWidth(0).Gap(0)
	rowWrap.Children(func() {
		rowBar := ui.Row(c.Key("subagent-row-bar-" + v.rowKey)).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center)
		rowBarHovered := rowBar.Hovered()
		showStop := v.showStopAction && (!args.HoverStop || rowBarHovered || kit.UsesTouchControls(c) || ctrl.host.IsStopTaskConfirming(c, v.confirmKey))
		rowBar.Children(func() {
			row, hovered, pressed := ctrl.buildSubagentRowElement(c, subagentRowElemArgs{
				p: p, tx: tx, rowKey: "subagent-row-" + v.rowKey, title: cleanAgentLabel(v.title), statusText: v.statusLabel,
				blockID: blockID, targetID: v.targetID, canOpen: v.canOpen, isWorkflow: v.isWorkflow,
				minHeight: minHeight, twoColumn: args.TwoColumn, gutterMode: args.GutterMode,
				flushRight: !showStop,
			})
			activeRow := hovered || pressed
			labelCol := ctrl.host.TraceLabelColor(dark, p, activeRow)
			if args.TwoColumn && args.GutterMode == 1 {
				labelCol = p.Text.Alpha(0.60)
				if activeRow {
					labelCol = p.Text.Alpha(0.84)
				}
			}
			metaCol := ctrl.host.TraceMetaColor(dark, p, activeRow)
			row.Children(func() {
				ctrl.renderSubagentRowGutter(c, args, v, rowFont, dark, disableMotion)
				ctrl.renderSubagentRowFields(c, args, v, rowFont, labelCol, metaCol)
			})
			ctrl.renderSubagentTooltip(c, row, subagentTooltipArgs{
				t: t, p: p, tones: tones, tx: tx, title: v.title, model: v.model, effort: v.effort,
				statusLabel: v.statusLabel, elapsedLabel: v.elapsedLabel, branch: v.branch, worktree: v.worktree,
				envLabel: v.envLabel, blockID: blockID, promptSource: v.promptSource, resultSource: v.previewSource, status: v.status,
			})
			if showStop {
				ctrl.host.RenderStopTaskButton(c, StopTaskButtonOpts{
					Palette: p, Tones: tones, Tx: tx,
					KeyPrefix: "subagent-row-stop-" + v.rowKey, ConfirmKey: v.confirmKey,
					Hint: v.stopHint, PadX: 8, DisableMotion: disableMotion,
					OnConfirm: func() { ctrl.host.StopClaudeTaskForSession(blockID, v.stopTaskID) },
				})
			}
		})
	})
}
