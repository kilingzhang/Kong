package main

import (
	"kong/internal/agentproto"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	threaddetails "kong/internal/ui/threaddetails"
	"kong/locales"
)

func (a *app) isSessionBoundInWorkspace(sessionID string) bool {
	if a == nil || sessionID == "" {
		return false
	}
	wl := a.ensureLayout()
	for _, win := range wl.Windows {
		for _, id := range leafBlockIDsInWindow(win) {
			blk := wl.Blocks[id]
			if blk == nil {
				continue
			}
			if blk.SessionID == sessionID {
				return true
			}
			for _, tabID := range blk.SideChatTabs {
				if tabID == sessionID {
					return true
				}
			}
		}
	}
	return false
}

func (a *app) agentSubagentParentNavigate(parent agentproto.Session, blockID string) {
	if parent.ID == "" {
		return
	}
	if parent.IsSubagent() {
		a.agentOpenSubagentPane(parent.ID, blockID)
		return
	}
	a.agentFocusSessionBlock(parent.ID)
}

func isAgentWorkflowSession(sess agentproto.Session) bool {
	if sess.ProviderSubagent == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(sess.ProviderSubagent.TaskType), "local_workflow") ||
		sess.ProviderSubagent.Workflow != nil
}

func isAgentWorkflowSubagent(meta agentproto.SubagentStateMeta, sess *agentproto.Session) bool {
	if strings.EqualFold(strings.TrimSpace(meta.TaskType), "local_workflow") || meta.Workflow != nil {
		return true
	}
	return sess != nil && isAgentWorkflowSession(*sess)
}

func effectiveSubagentWorkflow(meta agentproto.SubagentStateMeta, sess *agentproto.Session) *agentproto.SubagentWorkflowMeta {
	if meta.Workflow != nil {
		return meta.Workflow
	}
	if sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.Workflow != nil {
		return sess.ProviderSubagent.Workflow
	}
	return nil
}

func agentSessionHasWorkflowScriptItem(items []*agentRenderItem) bool {
	for _, it := range items {
		if it != nil && it.Source == "workflow_script" {
			return true
		}
	}
	return false
}

func agentWorkflowProgressCounts(wf *agentproto.SubagentWorkflowMeta) (settled, total int) {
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

func agentWorkflowProgressSummary(tx locales.Messages, wf *agentproto.SubagentWorkflowMeta) string {
	settled, total := agentWorkflowProgressCounts(wf)
	if total <= 0 {
		return ""
	}
	return tx.AgentWorkflowProgressCount(settled, total)
}

func agentWorkflowMemberStatusTone(p kit.Palette, tones agentTones, state string) ui.Color {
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

func agentWorkflowMemberStatusLabel(tx locales.Messages, state string) string {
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

func formatWorkflowMemberMetrics(tx locales.Messages, ag agentproto.SubagentWorkflowAgent) string {
	var parts []string
	if ag.ToolCalls > 0 {
		parts = append(parts, tx.AgentWorkflowToolCallsCount(ag.ToolCalls))
	}
	if ag.TotalTokens > 0 {
		parts = append(parts, kit.FormatCompactTokenCount(ag.TotalTokens)+" tok")
	}
	if ag.DurationMs > 0 {
		if dur := formatAgentWorkDuration(ag.DurationMs); dur != "" {
			parts = append(parts, dur)
		}
	}
	return strings.Join(parts, " · ")
}

type agentSubagentRowElemArgs struct {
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
}

func (a *app) buildAgentSubagentRowElement(c *ui.Context, args agentSubagentRowElemArgs) (el ui.Element, hovered, pressed bool) {
	if args.canOpen {
		openHint := args.tx.AgentSubagentOpenHint()
		if args.isWorkflow {
			openHint = args.tx.AgentWorkflowOpenHint()
		}
		btn := ui.ButtonBase(c.Key(args.rowKey)).MaxWidthPercent(100).MinWidth(0).Shrink(1).
			MinHeight(args.minHeight).Radius(7).Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).
			Gap(4).AlignItems(ui.Center).Justify(ui.Start).
			Label(args.title + " · " + args.statusText).
			Description(openHint)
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
				a.agentOpenSubagentPane(targetID, blockID)
				c.Services().Invalidate()
			}
		})
		return btn, hovered, pressed
	}
	row := ui.Row(c.Key(args.rowKey)).MaxWidthPercent(100).MinWidth(0).Shrink(1).
		MinHeight(args.minHeight).Radius(7).Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).
		Gap(4).AlignItems(ui.Center).Justify(ui.Start)
	return row, false, false
}

type agentWorkflowOpeningBlockArgs struct {
	t          *ui.Theme
	p          kit.Palette
	tones      agentTones
	tx         locales.Messages
	blk        *UIBlock
	sv         *agentSessionView
	sess       agentproto.Session
	scriptKey  string
	scriptText string
	paneW      float32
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

func (a *app) renderWorkflowOpeningMemberRow(
	c *ui.Context,
	args agentWorkflowOpeningBlockArgs,
	ag agentproto.SubagentWorkflowAgent,
	rowKey string,
) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	canOpen := strings.TrimSpace(ag.ChildSessionID) != ""
	statusLabel := agentWorkflowMemberStatusLabel(tx, ag.State)
	tone := agentWorkflowMemberStatusTone(p, tones, ag.State)
	metrics := formatWorkflowMemberMetrics(tx, ag)

	var rowEl ui.Element
	if canOpen {
		btn := ui.ButtonBase(c.Key(rowKey)).FillWidth().MinWidth(0).
			MinHeight(kit.WorkspaceControlSize(c, 28)).Radius(7).Padding(4, 8, 4, 8).
			Gap(6).AlignItems(ui.Center).Justify(ui.Start).
			Label(ag.Label + " · " + statusLabel).
			Description(tx.AgentWorkflowMemberOpenHint())
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		}
		childID := ag.ChildSessionID
		blkID := args.blk.ID
		btn.OnClick(func() {
			a.agentOpenSubagentPane(childID, blkID)
			c.Services().Invalidate()
		})
		rowEl = btn
	} else {
		rowEl = ui.Row(c.Key(rowKey)).FillWidth().MinWidth(0).
			MinHeight(kit.WorkspaceControlSize(c, 28)).Radius(7).Padding(4, 8, 4, 8).
			Gap(6).AlignItems(ui.Center).Justify(ui.Start)
	}

	rowEl.Children(func() {
		if ag.State == "running" {
			renderAgentTimelineLoader(c, args.sess.ID, 12.5, t.Dark, p, a.agentMotionDisabled(c))
		} else {
			ui.Box(c).Size(6, 6).Radius(3).Background(tone).Shrink(0)
		}
		ui.Text(c, ag.Label).FontSize(12.5).FontWeight(500).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if metrics != "" {
			ui.Text(c, metrics).FontSize(11).TextColor(tones.Tertiary).FontFeatures("tnum").
				SingleLine().Shrink(0)
		}
		ui.Text(c, statusLabel).FontSize(11.5).FontWeight(500).TextColor(tone).
			SingleLine().Shrink(0)
		if canOpen {
			kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
		}
	})

	elapsedLabel := ""
	if ag.DurationMs > 0 {
		elapsedLabel = formatAgentWorkDuration(ag.DurationMs)
	}
	a.renderAgentSubagentTooltip(c, rowEl, agentSubagentTooltipArgs{
		t:             t,
		p:             p,
		tones:         tones,
		tx:            tx,
		title:         ag.Label,
		model:         ag.Model,
		effort:        ag.Effort,
		statusLabel:   statusLabel,
		elapsedLabel:  elapsedLabel,
		promptPreview: agentproto.CleanSubagentResultPreview(ag.Prompt, 220),
		preview:       agentproto.CleanSubagentResultPreview(firstNonEmptyString(ag.Result, ag.Prompt), 280),
		status:        ag.State,
	})
}

func (a *app) renderWorkflowOpeningPhaseSection(
	c *ui.Context,
	args agentWorkflowOpeningBlockArgs,
	title string,
	members []agentproto.SubagentWorkflowAgent,
	phaseKey string,
) {
	if len(members) == 0 && title == "" {
		return
	}
	p, tones, tx := args.p, args.tones, args.tx
	settled := 0
	for _, ag := range members {
		if agentproto.IsWorkflowMemberSettled(ag.State) {
			settled++
		}
	}
	ui.Column(c.Key(phaseKey)).FillWidth().MinWidth(0).Gap(3).Children(func() {
		if title != "" {
			ui.Row(c).FillWidth().Padding(2, 4, 2, 4).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(tones.Secondary).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if len(members) > 0 {
					ui.Text(c, tx.AgentWorkflowProgressCount(settled, len(members))).
						FontSize(11).TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
				}
			})
		}
		for _, ag := range members {
			a.renderWorkflowOpeningMemberRow(c, args, ag, phaseKey+"-ag-"+strconv.Itoa(ag.Index))
		}
		_ = p
	})
}

func (a *app) renderAgentWorkflowOpeningBlock(c *ui.Context, args agentWorkflowOpeningBlockArgs) {
	p, tones, tx, sess, sv := args.p, args.tones, args.tx, args.sess, args.sv
	var wf *agentproto.SubagentWorkflowMeta
	if sess.ProviderSubagent != nil {
		wf = sess.ProviderSubagent.Workflow
	}
	cardKey := "wf-opening-" + firstNonEmptyString(args.scriptKey, sess.ID, "card")
	title := formatAgentSubagentSessionTitle(sess)
	if title == "" {
		title = tx.AgentWorkflowLabel()
	}
	summary := agentWorkflowProgressSummary(tx, wf)
	var aggParts []string
	if wf != nil {
		if wf.ToolCalls > 0 {
			aggParts = append(aggParts, tx.AgentWorkflowToolCallsCount(wf.ToolCalls))
		}
		if wf.TotalTokens > 0 {
			aggParts = append(aggParts, kit.FormatCompactTokenCount(wf.TotalTokens)+" tok")
		}
		if wf.DurationMs > 0 {
			if dur := formatAgentWorkDuration(wf.DurationMs); dur != "" {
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
				ui.Text(c, tx.AgentWorkflowLabel()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
			ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if len(aggParts) > 0 {
				ui.Text(c, strings.Join(aggParts, " · ")).FontSize(11).TextColor(tones.Tertiary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
			if summary != "" {
				ui.Text(c, summary).FontSize(11.5).FontWeight(600).TextColor(tones.Secondary).
					FontFeatures("tnum").SingleLine().Shrink(0)
			}
		})

		if wf == nil || (len(wf.Phases) == 0 && len(wf.Agents) == 0) {
			ui.Text(c, tx.AgentWorkflowMembersEmpty()).FontSize(12).TextColor(tones.Tertiary).Padding(2, 4)
		} else {
			for _, ph := range wf.Phases {
				members := workflowAgentsForPhase(wf, ph)
				a.renderWorkflowOpeningPhaseSection(c, args, ph.Title, members, cardKey+"-ph-"+strconv.Itoa(ph.Index))
			}
			if unphased := workflowUnphasedAgents(wf); len(unphased) > 0 {
				hdr := ""
				if len(wf.Phases) > 0 {
					hdr = tx.AgentWorkflowUnphasedLabel()
				}
				a.renderWorkflowOpeningPhaseSection(c, args, hdr, unphased, cardKey+"-unphased")
			}
		}

		scriptText := strings.TrimSpace(args.scriptText)
		if scriptText != "" {
			sKey := firstNonEmptyString(args.scriptKey, "wf-script:"+sess.ID)
			expanded := sv != nil && sv.disclosures.expandedUserMsgs[sKey]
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
				ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(col).SingleLine()
				rot := float32(90)
				if expanded {
					rot = -90
				}
				kit.RenderDisclosureChevron(c, 11, 1, rot, col)
			})
			toggleBtn.OnClick(func() {
				a.touchHapticSelection(c)
				if sv != nil {
					if sv.disclosures.expandedUserMsgs == nil {
						sv.disclosures.expandedUserMsgs = make(map[string]bool)
					}
					sv.disclosures.expandedUserMsgs[sKey] = !expanded
				}
				c.Services().Invalidate()
			})
			if expanded {
				ui.Box(c.Key(cardKey+"-script-body")).FillWidth().MinWidth(0).Radius(8).
					Padding(8, 10, 8, 10).
					Background(p.Text.Alpha(0.04)).Border(0.5, tones.CardBorder).
					Children(func() {
						ui.Text(c, scriptText).Font(a.monoFontFamily()).FontSize(11.5).
							TextColor(tones.Secondary).MinWidth(0)
					})
			}
		}
	})
}

func (a *app) renderTDWorkflowMemberRow(
	c *ui.Context, args threaddetails.WorkflowLineageRowArgs, pv *agentPaneView, ag agentproto.SubagentWorkflowAgent, key string,
) {
	p, tones, surf, tx := args.Palette, args.Tones, args.Surface, args.Tx
	canOpen := strings.TrimSpace(ag.ChildSessionID) != ""
	statusLabel := agentWorkflowMemberStatusLabel(tx, ag.State)
	tone := agentWorkflowMemberStatusTone(p, tones, ag.State)
	metrics := formatWorkflowMemberMetrics(tx, ag)

	var rowEl ui.Element
	if canOpen {
		btn := ui.ButtonBase(c.Key(key)).FillWidth().Label(ag.Label).
			Tooltip(tx.AgentWorkflowMemberOpenHint() + " · " + statusLabel)
		kit.StyleThreadDetailsRow(c, btn, kit.ThreadDetailsRowOpts{
			Palette:       p,
			Surface:       surf,
			DisableMotion: a.agentMotionDisabled(c),
			MinHeight:     a.touchControlSize(c, 34),
			OnHaptic:      func() { a.touchHapticSelection(c) },
		})
		btn.OnClick(func() {
			pv.tdState().DismissTransient()
			a.agentOpenSubagentPane(ag.ChildSessionID, args.BlockID)
			c.Services().Invalidate()
		})
		rowEl = btn
	} else {
		row := ui.Row(c.Key(key)).FillWidth().MinWidth(0).Padding(4, 8).Gap(6).AlignItems(ui.Center)
		rowEl = row
	}
	rowEl.Children(func() {
		ui.Box(c).Size(5, 5).Radius(2.5).Background(tone).Shrink(0)
		ui.Text(c, ag.Label).FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if metrics != "" {
			ui.Text(c, metrics).FontSize(10.5).TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
		}
		if canOpen {
			kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
		}
	})
}

func (a *app) renderTDWorkflowLineageRow(c *ui.Context, args threaddetails.WorkflowLineageRowArgs) {
	p, tones, surf, tx, blockID, sub := args.Palette, args.Tones, args.Surface, args.Tx, args.BlockID, args.Session
	pv := a.agent.panes[blockID]
	if pv == nil {
		return
	}
	subSt := ""
	var wf *agentproto.SubagentWorkflowMeta
	if sub.ProviderSubagent != nil {
		subSt = sub.ProviderSubagent.Status
		wf = sub.ProviderSubagent.Workflow
	}
	subStatus := firstNonEmptyString(subSt, agentproto.SubagentStatusCompleted)
	active := agentproto.IsSubagentActiveStatus(subStatus) || sub.Status == "running"
	subTitle := formatAgentSubagentSessionTitle(sub)
	wfSummary := agentWorkflowProgressSummary(tx, wf)

	isOpen := active
	if pv.tdLayout.WorkflowExpanded != nil {
		if v, ok := pv.tdLayout.WorkflowExpanded[sub.ID]; ok {
			isOpen = v
		}
	}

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
				if pv.tdLayout.WorkflowExpanded == nil {
					pv.tdLayout.WorkflowExpanded = make(map[string]bool)
				}
				pv.tdLayout.WorkflowExpanded[sub.ID] = !isOpen
				c.Services().Invalidate()
			})

			openBtn := ui.ButtonBase(c.Key("td-wf-open-" + blockID + "-" + sub.ID)).
				Grow(1).MinWidth(0).Label(subTitle).
				Tooltip(tx.AgentWorkflowOpenHint() + " · " + agentSubagentStatusLabel(tx, subStatus))
			kit.StyleThreadDetailsRow(c, openBtn, kit.ThreadDetailsRowOpts{
				Palette:       p,
				Surface:       surf,
				DisableMotion: a.agentMotionDisabled(c),
				MinHeight:     a.touchControlSize(c, 34),
				OnHaptic:      func() { a.touchHapticSelection(c) },
			})
			openBtn.Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(agentSubagentStatusTone(p, tones, subStatus)).Shrink(0)
				ui.Text(c, subTitle).FontSize(12.5).FontWeight(500).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if wfSummary != "" {
					ui.Text(c, wfSummary).FontSize(11).TextColor(tones.Tertiary).FontFeatures("tnum").
						SingleLine().Shrink(0)
				}
				kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
			})
			openBtn.OnClick(func() {
				pv.tdState().DismissTransient()
				a.agentOpenSubagentPane(sub.ID, blockID)
				c.Services().Invalidate()
			})

			if active {
				stopBtn := ui.ButtonBase(c.Key("td-wf-stop-"+blockID+"-"+sub.ID)).Size(22, 22).Radius(6).Center().Shrink(0).
					Label(tx.AgentSubagentStopAction()).Tooltip(tx.AgentWorkflowStopHint())
				if stopBtn.Hovered() {
					stopBtn.Background(p.Danger.Alpha(0.12))
				}
				stopBtn.Children(func() {
					agentStopIcon.StandardView(c, p.Danger)
				})
				stopBtn.OnClick(func() {
					a.agentInterruptTurn(sub.ID)
					c.Services().Invalidate()
				})
			}
		})

		if isOpen && wf != nil {
			ui.Column(c.Key("td-wf-tree-"+blockID+"-"+sub.ID)).FillWidth().MinWidth(0).Padding(0, 0, 2, 16).Gap(2).Children(func() {
				for _, ph := range wf.Phases {
					members := workflowAgentsForPhase(wf, ph)
					phKey := sub.ID + ":" + strconv.Itoa(ph.Index)
					phOpen := true
					if pv.tdLayout.WorkflowPhaseOpen != nil {
						if v, ok := pv.tdLayout.WorkflowPhaseOpen[phKey]; ok {
							phOpen = v
						}
					}
					phDone := 0
					for _, m := range members {
						if agentproto.IsWorkflowMemberSettled(m.State) {
							phDone++
						}
					}
					phBtn := ui.ButtonBase(c.Key("td-wf-ph-"+blockID+"-"+phKey)).FillWidth().MinWidth(0).
						Radius(6).Padding(3, 6, 3, 6).Gap(5).AlignItems(ui.Center).Label(ph.Title)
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
						ui.Text(c, ph.Title).FontSize(11.5).FontWeight(600).TextColor(tones.Secondary).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						ui.Text(c, tx.AgentWorkflowProgressCount(phDone, len(members))).FontSize(10.5).
							TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
					})
					phBtn.OnClick(func() {
						if pv.tdLayout.WorkflowPhaseOpen == nil {
							pv.tdLayout.WorkflowPhaseOpen = make(map[string]bool)
						}
						pv.tdLayout.WorkflowPhaseOpen[phKey] = !phOpen
						c.Services().Invalidate()
					})
					if phOpen {
						ui.Column(c.Key("td-wf-ph-m-"+blockID+"-"+phKey)).FillWidth().MinWidth(0).Padding(0, 0, 0, 10).Gap(1).Children(func() {
							for _, m := range members {
								a.renderTDWorkflowMemberRow(c, args, pv, m, "td-wf-ag-"+blockID+"-"+phKey+"-"+strconv.Itoa(m.Index))
							}
						})
					}
				}
				for _, m := range workflowUnphasedAgents(wf) {
					a.renderTDWorkflowMemberRow(c, args, pv, m, "td-wf-uag-"+blockID+"-"+sub.ID+"-"+strconv.Itoa(m.Index))
				}
			})
		}
	})
}
