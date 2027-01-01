package companion

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// IsWorkflowSession reports whether sess represents a local workflow coordinator session.
func IsWorkflowSession(sess agentproto.Session) bool {
	if sess.ProviderSubagent == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(sess.ProviderSubagent.TaskType), "local_workflow") ||
		sess.ProviderSubagent.Workflow != nil
}

// IsWorkflowSubagent reports whether subagent metadata or linked session is a workflow coordinator.
func IsWorkflowSubagent(meta agentproto.SubagentStateMeta, sess *agentproto.Session) bool {
	if strings.EqualFold(strings.TrimSpace(meta.TaskType), "local_workflow") || meta.Workflow != nil {
		return true
	}
	return sess != nil && IsWorkflowSession(*sess)
}

// EffectiveSubagentWorkflow returns workflow metadata from meta or its linked Session.
func EffectiveSubagentWorkflow(meta agentproto.SubagentStateMeta, sess *agentproto.Session) *agentproto.SubagentWorkflowMeta {
	if meta.Workflow != nil {
		return meta.Workflow
	}
	if sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.Workflow != nil {
		return sess.ProviderSubagent.Workflow
	}
	return nil
}

// WorkflowProgressCounts returns (settled, total) member counts for wf.
func WorkflowProgressCounts(wf *agentproto.SubagentWorkflowMeta) (settled, total int) {
	if wf == nil {
		return 0, 0
	}
	total = len(wf.Agents)
	for _, ag := range wf.Agents {
		if agentproto.IsWorkflowMemberSettled(ag.State) {
			settled++
		}
	}
	return settled, total
}

// WorkflowProgressSummary formats localized "settled/total" workflow progress copy.
func WorkflowProgressSummary(tx locales.Messages, wf *agentproto.SubagentWorkflowMeta) string {
	settled, total := WorkflowProgressCounts(wf)
	if total <= 0 {
		return ""
	}
	return tx.AgentWorkflowProgressCount(settled, total)
}

func workflowMemberStatusTone(p kit.Palette, tones kit.AgentTones, state string) ui.Color {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "queued":
		return tones.Tertiary
	case "running":
		return p.Accent
	case "completed":
		return p.Success
	case "failed":
		return p.Danger
	case "cancelled":
		return p.Warning
	default:
		return tones.Secondary
	}
}

func workflowMemberStatusLabel(tx locales.Messages, state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "queued":
		return tx.AgentWorkflowStatusQueued()
	case "running":
		return tx.AgentWorkflowStatusRunning()
	case "completed":
		return tx.AgentWorkflowStatusCompleted()
	case "failed":
		return tx.AgentWorkflowStatusFailed()
	case "cancelled":
		return tx.AgentWorkflowStatusCancelled()
	default:
		return tx.AgentWorkflowStatusRunning()
	}
}

// renderWorkflowMemberMark draws an agent of a workflow, which is the same
// character on its own page. It is pale until its turn comes.
func (ctrl *Controller) renderWorkflowMemberMark(c *ui.Context, ag agentproto.SubagentWorkflowAgent, size float32) {
	seed := firstNonEmptyString(kit.SubagentSeed(agentproto.SubagentStateMeta{SubagentID: ag.AgentID, SessionID: ag.ChildSessionID}), ag.Label)
	if sess, ok := ctrl.ResolveSubagentSession(ag.ChildSessionID, ""); ok {
		seed = kit.HelperSeed(&sess)
	}
	face := kit.RenderHelperFace(c, seed, ag.State, size)
	if ag.State == "queued" {
		face.Opacity(.45)
	}
}

func (ctrl *Controller) formatWorkflowMemberMetrics(tx locales.Messages, ag agentproto.SubagentWorkflowAgent) string {
	var parts []string
	if ag.ToolCalls > 0 {
		parts = append(parts, tx.AgentWorkflowToolCallsCount(ag.ToolCalls))
	}
	if ag.TotalTokens > 0 {
		parts = append(parts, kit.FormatCompactTokenCount(ag.TotalTokens)+" tok")
	}
	if ag.DurationMs > 0 {
		if dur := ctrl.host.FormatWorkDuration(ag.DurationMs); dur != "" {
			parts = append(parts, dur)
		}
	}
	return strings.Join(parts, " · ")
}

type subagentRowElemArgs struct {
	p          kit.Palette
	tx         locales.Messages
	rowKey     string
	title      string
	statusText string
	blockID    string
	targetID   string
	canOpen    bool
	isWorkflow bool
	minHeight  float32
	twoColumn  bool
	gutterMode uint8
	flushRight bool
}

func (ctrl *Controller) buildSubagentRowElement(c *ui.Context, args subagentRowElemArgs) (el ui.Element, hovered, pressed bool) {
	padY := float32(3)
	padL := float32(6)
	padR := float32(6)
	marginL := float32(-6)
	marginR := float32(0)
	if args.twoColumn {
		padY = 2
	}
	if args.gutterMode == 1 {
		padL = 4
		padR = 6
		marginL = -4
		if args.flushRight {
			marginR = -6
		}
	} else if args.gutterMode == 2 || (args.twoColumn && args.gutterMode == 0) {
		padL = 6
		padR = 6
		marginL = -6
		if args.flushRight {
			marginR = -6
		}
	}
	if args.canOpen {
		openHint := args.tx.AgentSubagentOpenHint()
		if args.isWorkflow {
			openHint = args.tx.AgentWorkflowOpenHint()
		}
		btn := ui.ButtonBase(c.Key(args.rowKey)).MinWidth(0).
			MinHeight(args.minHeight).Radius(7).Padding(padY, padR, padY, padL).Margin(0, marginR, 0, marginL).
			Gap(4).AlignItems(ui.Center).Justify(ui.Start).
			Label(args.title + " · " + args.statusText).
			Description(openHint)
		if args.twoColumn {
			btn.Grow(1)
		} else {
			btn.MaxWidthPercent(100).Shrink(1)
		}
		if btn.Pressed() {
			btn.Background(args.p.Pressed)
			pressed = true
		} else if btn.Hovered() {
			btn.Background(args.p.Hover)
			hovered = true
		}
		targetID := args.targetID
		blockID := args.blockID
		btn.OnClick(func() {
			if targetID != "" {
				ctrl.OpenSubagentPane(targetID, blockID)
				c.Services().Invalidate()
			}
		})
		return btn, hovered, pressed
	}
	row := ui.Row(c.Key(args.rowKey)).MinWidth(0).
		MinHeight(args.minHeight).Radius(7).Padding(padY, padR, padY, padL).Margin(0, marginR, 0, marginL).
		Gap(4).AlignItems(ui.Center).Justify(ui.Start)
	if args.twoColumn {
		row.Grow(1)
	} else {
		row.MaxWidthPercent(100).Shrink(1)
	}
	return row, false, false
}

func workflowAgentsForPhase(wf *agentproto.SubagentWorkflowMeta, ph agentproto.SubagentWorkflowPhase) []agentproto.SubagentWorkflowAgent {
	if wf == nil {
		return nil
	}
	var out []agentproto.SubagentWorkflowAgent
	for _, ag := range wf.Agents {
		if ag.PhaseIndex != nil && *ag.PhaseIndex == ph.Index {
			out = append(out, ag)
		} else if ag.PhaseIndex == nil && ag.PhaseTitle != "" && ag.PhaseTitle == ph.Title {
			out = append(out, ag)
		}
	}
	return out
}

func workflowUnphasedAgents(wf *agentproto.SubagentWorkflowMeta) []agentproto.SubagentWorkflowAgent {
	if wf == nil {
		return nil
	}
	phaseSet := make(map[int]bool, len(wf.Phases))
	titleSet := make(map[string]bool, len(wf.Phases))
	for _, ph := range wf.Phases {
		phaseSet[ph.Index] = true
		if ph.Title != "" {
			titleSet[ph.Title] = true
		}
	}
	var out []agentproto.SubagentWorkflowAgent
	for _, ag := range wf.Agents {
		if ag.PhaseIndex != nil && phaseSet[*ag.PhaseIndex] {
			continue
		}
		if ag.PhaseIndex == nil && ag.PhaseTitle != "" && titleSet[ag.PhaseTitle] {
			continue
		}
		out = append(out, ag)
	}
	return out
}

func (ctrl *Controller) renderWorkflowOpeningMemberRow(
	c *ui.Context,
	args WorkflowOpeningBlockArgs,
	ag agentproto.SubagentWorkflowAgent,
	rowKey string,
) {
	t, p, tones, tx := args.Theme, args.Palette, args.Tones, args.Tx
	canOpen := strings.TrimSpace(ag.ChildSessionID) != ""
	agentLabel := citation.PromptDisplayText(ag.Label)
	statusLabel := workflowMemberStatusLabel(tx, ag.State)
	tone := workflowMemberStatusTone(p, tones, ag.State)
	metrics := ctrl.formatWorkflowMemberMetrics(tx, ag)

	var rowEl ui.Element
	if canOpen {
		btn := ui.ButtonBase(c.Key(rowKey)).FillWidth().MinWidth(0).
			MinHeight(kit.WorkspaceControlSize(c, 28)).Radius(7).Padding(4, 8, 4, 8).
			Gap(6).AlignItems(ui.Center).Justify(ui.Start).
			Label(cleanAgentLabel(agentLabel) + " · " + statusLabel).
			Description(tx.AgentWorkflowMemberOpenHint())
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		}
		childID := ag.ChildSessionID
		blkID := args.BlockID
		btn.OnClick(func() {
			ctrl.OpenSubagentPane(childID, blkID)
			c.Services().Invalidate()
		})
		rowEl = btn
	} else {
		rowEl = ui.Row(c.Key(rowKey)).FillWidth().MinWidth(0).
			MinHeight(kit.WorkspaceControlSize(c, 28)).Radius(7).Padding(4, 8, 4, 8).
			Gap(6).AlignItems(ui.Center).Justify(ui.Start)
	}

	rowEl.Children(func() {
		ctrl.renderWorkflowMemberMark(c, ag, 18)
		if md, ok := ctrl.renderAgentLine(c, args.BlockID, agentLabel, p.Text); ok {
			md.Grow(1).Shrink(1).MinWidth(0)
		} else {
			ui.Text(c, cleanAgentLabel(agentLabel)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		}
		if metrics != "" {
			ui.Text(c, metrics).FontSize(kit.FontCaption).TextColor(tones.Tertiary).FontFeatures("tnum").
				SingleLine().Shrink(0)
		}
		ui.Text(c, statusLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tone).
			SingleLine().Shrink(0)
		if canOpen {
			kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
		}
	})

	elapsedLabel := ""
	if ag.DurationMs > 0 {
		elapsedLabel = ctrl.host.FormatWorkDuration(ag.DurationMs)
	}
	ctrl.renderSubagentCard(c, rowEl, subagentTooltipArgs{
		t: t, p: p, tones: tones, tx: tx, title: ag.Label, model: ag.Model, effort: ag.Effort,
		rowKey:      rowKey,
		statusLabel: statusLabel, elapsedLabel: elapsedLabel,
		blockID:      args.BlockID,
		promptSource: ag.Prompt,
		resultSource: firstNonEmptyString(ag.Result, ag.Prompt),
		status:       ag.State,
	})
}

func (ctrl *Controller) renderWorkflowOpeningPhaseSection(
	c *ui.Context,
	args WorkflowOpeningBlockArgs,
	title string,
	members []agentproto.SubagentWorkflowAgent,
	phaseKey string,
) {
	if len(members) == 0 && title == "" {
		return
	}
	tones, tx := args.Tones, args.Tx
	settled := 0
	for _, ag := range members {
		if agentproto.IsWorkflowMemberSettled(ag.State) {
			settled++
		}
	}
	ui.Column(c.Key(phaseKey)).FillWidth().MinWidth(0).Gap(3).Children(func() {
		if title != "" {
			ui.Row(c).FillWidth().Padding(2, 4, 2, 4).Gap(6).AlignItems(ui.Center).Children(func() {
				if md, ok := ctrl.renderAgentLine(c, args.BlockID, title, tones.Secondary); ok {
					md.Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, cleanAgentLabel(title)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(tones.Secondary).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				}
				if len(members) > 0 {
					ui.Text(c, tx.AgentWorkflowProgressCount(settled, len(members))).
						FontSize(kit.FontCaption).TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
				}
			})
		}
		for _, ag := range members {
			ctrl.renderWorkflowOpeningMemberRow(c, args, ag, phaseKey+"-ag-"+strconv.Itoa(ag.Index))
		}
	})
}

// RenderWorkflowOpeningBlock draws a structured workflow overview card with phases, agents, and collapsible script.
func (ctrl *Controller) RenderWorkflowOpeningBlock(c *ui.Context, args WorkflowOpeningBlockArgs) {
	if ctrl == nil {
		return
	}
	p, tones, tx, sess := args.Palette, args.Tones, args.Tx, args.Session
	var wf *agentproto.SubagentWorkflowMeta
	if sess.ProviderSubagent != nil {
		wf = sess.ProviderSubagent.Workflow
	}
	cardKey := "wf-opening-" + firstNonEmptyString(args.ScriptKey, sess.ID, "card")
	title := FormatSubagentSessionTitle(sess)
	if title == "" {
		title = tx.AgentWorkflowLabel()
	}
	summary := WorkflowProgressSummary(tx, wf)
	var aggParts []string
	if wf != nil {
		if wf.ToolCalls > 0 {
			aggParts = append(aggParts, tx.AgentWorkflowToolCallsCount(wf.ToolCalls))
		}
		if wf.TotalTokens > 0 {
			aggParts = append(aggParts, kit.FormatCompactTokenCount(wf.TotalTokens)+" tok")
		}
		if wf.DurationMs > 0 {
			if dur := ctrl.host.FormatWorkDuration(wf.DurationMs); dur != "" {
				aggParts = append(aggParts, dur)
			}
		}
	}

	card := ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(10).
		Padding(10, 12, 10, 12).Gap(8).
		Background(tones.CardBg).Border(0.5, tones.CardBorder)
	card.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			badge := ui.Box(c).Padding(2, 7).Radius(99).
				Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28)).Shrink(0)
			badge.Children(func() {
				ui.Text(c, tx.AgentWorkflowLabel()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
			})
			if md, ok := ctrl.renderAgentLine(c, args.BlockID, title, p.Text); ok {
				md.Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, cleanAgentLabel(title)).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}
			if len(aggParts) > 0 {
				ui.Text(c, strings.Join(aggParts, " · ")).FontSize(kit.FontCaption).TextColor(tones.Tertiary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
			if summary != "" {
				ui.Text(c, summary).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(tones.Secondary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
		})

		if wf == nil || (len(wf.Phases) == 0 && len(wf.Agents) == 0) {
			ui.Text(c, tx.AgentWorkflowMembersEmpty()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).Padding(2, 4)
		} else {
			for _, ph := range wf.Phases {
				members := workflowAgentsForPhase(wf, ph)
				ctrl.renderWorkflowOpeningPhaseSection(c, args, ph.Title, members, cardKey+"-ph-"+strconv.Itoa(ph.Index))
			}
			if unphased := workflowUnphasedAgents(wf); len(unphased) > 0 {
				hdr := ""
				if len(wf.Phases) > 0 {
					hdr = tx.AgentWorkflowUnphasedLabel()
				}
				ctrl.renderWorkflowOpeningPhaseSection(c, args, hdr, unphased, cardKey+"-unphased")
			}
		}

		scriptText := strings.TrimSpace(args.ScriptText)
		if scriptText != "" {
			sKey := firstNonEmptyString(args.ScriptKey, "wf-script:"+sess.ID)
			expanded := ctrl.host.ExpandedScriptOpen(sess.ID, sKey)
			label := tx.AgentWorkflowScriptShow()
			if expanded {
				label = tx.AgentWorkflowScriptHide()
			}
			toggleBtn := ui.ButtonBase(c.Key(cardKey+"-script-toggle")).MaxWidthPercent(100).MinWidth(0).
				Height(24).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).
				Label(label)
			if toggleBtn.Hovered() {
				toggleBtn.Background(p.Hover)
			} else if toggleBtn.Pressed() {
				toggleBtn.Background(p.Pressed)
			}
			toggleBtn.Children(func() {
				col := tones.Secondary
				if toggleBtn.Hovered() || toggleBtn.Pressed() {
					col = p.Text
				}
				ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
				rot := float32(90)
				if expanded {
					rot = -90
				}
				kit.RenderDisclosureChevron(c, 11, 1, rot, col)
			})
			toggleBtn.OnClick(func() {
				ctrl.host.TouchHapticSelection(c)
				ctrl.host.ToggleExpandedScript(sess.ID, sKey)
				c.Services().Invalidate()
			})
			if expanded {
				ui.Box(c.Key(cardKey+"-script-body")).FillWidth().MinWidth(0).Radius(8).
					Padding(8, 10, 8, 10).
					Background(p.Text.Alpha(0.04)).Border(0.5, tones.CardBorder).
					Children(func() {
						ui.Text(c, scriptText).Font(ctrl.host.MonoFontFamily()).FontSize(kit.FontLabel).
							TextColor(tones.Secondary).MinWidth(0)
					})
			}
		}
	})
}

func (ctrl *Controller) renderTDWorkflowMemberRow(
	c *ui.Context, args WorkflowLineageRowArgs, ag agentproto.SubagentWorkflowAgent, key string,
) {
	p, tones, surf, tx := args.Palette, args.Tones, args.Surface, args.Tx
	canOpen := strings.TrimSpace(ag.ChildSessionID) != ""
	agentLabel := citation.PromptDisplayText(ag.Label)
	statusLabel := workflowMemberStatusLabel(tx, ag.State)
	metrics := ctrl.formatWorkflowMemberMetrics(tx, ag)

	var rowEl ui.Element
	if canOpen {
		btn := ui.ButtonBase(c.Key(key)).FillWidth().Label(cleanAgentLabel(agentLabel)).
			Tooltip(tx.AgentWorkflowMemberOpenHint() + " · " + statusLabel)
		kit.StyleThreadDetailsRow(c, btn, kit.ThreadDetailsRowOpts{
			Palette:       p,
			Surface:       surf,
			DisableMotion: ctrl.host.MotionDisabled(c),
			MinHeight:     ctrl.host.TouchControlSize(c, 34),
			OnHaptic:      func() { ctrl.host.TouchHapticSelection(c) },
		})
		btn.OnClick(func() {
			ctrl.host.DismissTDTransient(args.BlockID)
			ctrl.OpenSubagentPane(ag.ChildSessionID, args.BlockID)
			c.Services().Invalidate()
		})
		rowEl = btn
	} else {
		rowEl = ui.Row(c.Key(key)).FillWidth().MinWidth(0).Padding(4, 8).Gap(6).AlignItems(ui.Center)
	}
	rowEl.Children(func() {
		ctrl.renderWorkflowMemberMark(c, ag, 18)
		if md, ok := ctrl.renderAgentLine(c, args.BlockID, agentLabel, p.Text); ok {
			md.Grow(1).Shrink(1).MinWidth(0)
		} else {
			ui.Text(c, cleanAgentLabel(agentLabel)).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		}
		if metrics != "" {
			ui.Text(c, metrics).FontSize(kit.FontCaption).TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
		}
		if ag.State == "failed" {
			ui.Text(c, statusLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Danger).SingleLine().Shrink(0)
		}
		if canOpen {
			kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
		}
	})
}

// RenderTDWorkflowLineageRow draws an expandable workflow hierarchy row inside Thread Details.
func (ctrl *Controller) RenderTDWorkflowLineageRow(c *ui.Context, args WorkflowLineageRowArgs) {
	if ctrl == nil {
		return
	}
	p, tones, surf, tx, blockID, sub := args.Palette, args.Tones, args.Surface, args.Tx, args.BlockID, args.Session
	subSt := ""
	var wf *agentproto.SubagentWorkflowMeta
	if sub.ProviderSubagent != nil {
		subSt = sub.ProviderSubagent.Status
		wf = sub.ProviderSubagent.Workflow
	}
	subStatus := firstNonEmptyString(subSt, agentproto.SubagentStatusCompleted)
	active := agentproto.IsSubagentActiveStatus(subStatus) || sub.Status == "running"
	subTitle := FormatSubagentSessionTitle(sub)
	wfSummary := WorkflowProgressSummary(tx, wf)

	isOpen := ctrl.host.TDWorkflowExpanded(blockID, sub.ID, active)

	ui.Column(c.Key("td-wf-col-" + blockID + "-" + sub.ID)).FillWidth().MinWidth(0).Gap(2).Children(func() {
		ui.Row(c.Key("td-wf-row-" + blockID + "-" + sub.ID)).FillWidth().MinWidth(0).Gap(2).AlignItems(ui.Center).Children(func() {
			expBtn := ui.ButtonBase(c.Key("td-wf-toggle-"+blockID+"-"+sub.ID)).Size(22, 22).Radius(6).Center().Shrink(0).
				Label(tx.AgentWorkflowExpandHint()).Tooltip(tx.AgentWorkflowExpandHint())
			if expBtn.Hovered() {
				expBtn.Background(p.Hover)
			}
			expBtn.Children(func() {
				rot := float32(0)
				if isOpen {
					rot = 90
				}
				ui.Box(c).Size(12, 12).Center().Rotate(rot).Children(func() {
					kit.WSChevronRightIcon.StandardView(c, tones.Tertiary)
				})
			})
			expBtn.OnClick(func() {
				ctrl.host.ToggleTDWorkflowExpanded(blockID, sub.ID, !isOpen)
				c.Services().Invalidate()
			})

			openBtn := ui.ButtonBase(c.Key("td-wf-open-" + blockID + "-" + sub.ID)).
				Grow(1).MinWidth(0).Label(cleanAgentLabel(subTitle)).
				Tooltip(tx.AgentWorkflowOpenHint() + " · " + SubagentStatusLabel(tx, subStatus))
			kit.StyleThreadDetailsRow(c, openBtn, kit.ThreadDetailsRowOpts{
				Palette:       p,
				Surface:       surf,
				DisableMotion: ctrl.host.MotionDisabled(c),
				MinHeight:     ctrl.host.TouchControlSize(c, 34),
				OnHaptic:      func() { ctrl.host.TouchHapticSelection(c) },
			})
			openBtn.Children(func() {
				kit.RenderStatusDot(c, 6, SubagentStatusTone(p, tones, subStatus))
				if md, ok := ctrl.renderAgentLine(c, blockID, subTitle, p.Text); ok {
					md.Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, cleanAgentLabel(subTitle)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				}
				if wfSummary != "" {
					ui.Text(c, wfSummary).FontSize(kit.FontCaption).TextColor(tones.Tertiary).FontFeatures("tnum").
						SingleLine().Shrink(0)
				}
				kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
			})
			openBtn.OnClick(func() {
				ctrl.host.DismissTDTransient(blockID)
				ctrl.OpenSubagentPane(sub.ID, blockID)
				c.Services().Invalidate()
			})

			if active {
				stopBtn := ui.ButtonBase(c.Key("td-wf-stop-"+blockID+"-"+sub.ID)).Size(22, 22).Radius(6).Center().Shrink(0).
					Label(tx.AgentSubagentStopAction()).Tooltip(tx.AgentWorkflowStopHint())
				if stopBtn.Hovered() {
					stopBtn.Background(p.Danger.Alpha(0.12))
				}
				stopBtn.Children(func() {
					kit.AgentStopIcon.StandardView(c, p.Danger)
				})
				stopBtn.OnClick(func() {
					ctrl.host.InterruptTurn(sub.ID)
					c.Services().Invalidate()
				})
			}
		})

		if isOpen && wf != nil {
			ui.Column(c.Key("td-wf-tree-"+blockID+"-"+sub.ID)).FillWidth().MinWidth(0).Padding(0, 0, 2, 16).Gap(2).Children(func() {
				for _, ph := range wf.Phases {
					members := workflowAgentsForPhase(wf, ph)
					phKey := sub.ID + ":" + strconv.Itoa(ph.Index)
					phOpen := ctrl.host.TDWorkflowPhaseOpen(blockID, phKey)
					phDone := 0
					for _, m := range members {
						if agentproto.IsWorkflowMemberSettled(m.State) {
							phDone++
						}
					}
					phBtn := ui.ButtonBase(c.Key("td-wf-ph-"+blockID+"-"+phKey)).FillWidth().MinWidth(0).
						Radius(6).Padding(3, 6, 3, 6).Gap(5).AlignItems(ui.Center).Label(cleanAgentLabel(ph.Title))
					if phBtn.Hovered() {
						phBtn.Background(p.Hover)
					}
					phBtn.Children(func() {
						rot := float32(0)
						if phOpen {
							rot = 90
						}
						ui.Box(c).Size(10, 10).Center().Rotate(rot).Shrink(0).Children(func() {
							kit.WSChevronRightIcon.StandardView(c, tones.Tertiary)
						})
						if md, ok := ctrl.renderAgentLine(c, blockID, ph.Title, tones.Secondary); ok {
							md.Grow(1).Shrink(1).MinWidth(0)
						} else {
							ui.Text(c, cleanAgentLabel(ph.Title)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(tones.Secondary).
								SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						}
						ui.Text(c, tx.AgentWorkflowProgressCount(phDone, len(members))).FontSize(kit.FontCaption).
							TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
					})
					phBtn.OnClick(func() {
						ctrl.host.ToggleTDWorkflowPhaseOpen(blockID, phKey, !phOpen)
						c.Services().Invalidate()
					})
					if phOpen {
						ui.Column(c.Key("td-wf-ph-m-"+blockID+"-"+phKey)).FillWidth().MinWidth(0).Padding(0, 0, 0, 10).Gap(1).Children(func() {
							for _, m := range members {
								ctrl.renderTDWorkflowMemberRow(c, args, m, "td-wf-ag-"+blockID+"-"+phKey+"-"+strconv.Itoa(m.Index))
							}
						})
					}
				}
				for _, m := range workflowUnphasedAgents(wf) {
					ctrl.renderTDWorkflowMemberRow(c, args, m, "td-wf-uag-"+blockID+"-"+sub.ID+"-"+strconv.Itoa(m.Index))
				}
			})
		}
	})
}
