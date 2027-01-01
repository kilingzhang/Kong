package companion

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

func workflowMemberStatusTone(p kit.Palette, tones kit.AgentTones, state string) s.Color {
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
func (ctrl *Controller) renderWorkflowMemberMark(ag agentproto.SubagentWorkflowAgent) {
	live.From(func() string {
		if sess, ok := ctrl.ResolveSubagentSession(ag.ChildSessionID, ""); ok {
			return kit.HelperSeed(&sess)
		}
		return firstNonEmptyString(kit.SubagentSeed(agentproto.SubagentStateMeta{SubagentID: ag.AgentID, SessionID: ag.ChildSessionID}), ag.Label)
	}, func(seed string) {
		face := kit.RenderHelperFace(seed, live.Just(ag.State), 18)
		if ag.State == "queued" {
			face.Style(s.Opacity(.45))
		}
	})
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
	p                 kit.Palette
	tx                locales.Messages
	rowKey            string
	title, statusText func() string
	blockID           string
	targetID          string
	isWorkflow        func() bool
	minHeight         float32
	twoColumn         bool
	gutterMode        uint8
	flushRight        func() bool
}

// buildSubagentRowElement makes the row of a helper: a button where there is a
// chat of it to open.
func (ctrl *Controller) buildSubagentRowElement(args subagentRowElemArgs) ui.Element {
	padY, padL, marginL := float32(3), float32(6), float32(-6)
	if args.twoColumn {
		padY = 2
	}
	if args.gutterMode == 1 {
		padL, marginL = 4, -4
	}
	reaches := args.gutterMode == 1 || args.gutterMode == 2 || (args.twoColumn && args.gutterMode == 0)
	look := s.Of(s.MinWidth(0), s.MinHeight(args.minHeight), s.Radius(7), s.Padding(padY, 6, padY, padL), s.Gap(4), s.Align(s.Center), s.Justify(s.Start),
		live.Style(func() s.Attr {
			if reaches && args.flushRight() {
				return s.Margin(0, -6, 0, marginL)
			}
			return s.Margin(0, 0, 0, marginL)
		}))
	if args.twoColumn {
		look = s.Of(look, s.Grow(1))
	} else {
		look = s.Of(look, s.MaxWidth(s.Percent(100)), s.Shrink(1))
	}
	if args.targetID == "" {
		return ui.Row().Key(args.rowKey).Style(look)
	}
	return ui.ButtonBase().Key(args.rowKey).
		Style(look, s.Hover(s.Background(args.p.Hover)), s.Pressed(s.Background(args.p.Pressed))).
		Label(live.Of(func() string { return args.title() + " · " + args.statusText() })).
		Description(live.Of(func() string {
			if args.isWorkflow() {
				return args.tx.AgentWorkflowOpenHint()
			}
			return args.tx.AgentSubagentOpenHint()
		})).
		OnClick(func() { ctrl.OpenSubagentPane(args.targetID, args.blockID) })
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

	args WorkflowOpeningBlockArgs,
	ag agentproto.SubagentWorkflowAgent,
	rowKey string,
) {
	t, p, tones, tx := args.Theme, args.Palette, args.Tones, args.Tx
	canOpen := strings.TrimSpace(ag.ChildSessionID) != ""
	agentLabel := live.Of(func() string { return citation.PromptDisplayText(ag.Label) })
	statusLabel := live.Of(func() string { return workflowMemberStatusLabel(tx, ag.State) })
	tone := workflowMemberStatusTone(p, tones, ag.State)
	metrics := live.Of(func() string { return ctrl.formatWorkflowMemberMetrics(tx, ag) })

	var rowEl ui.Element
	if canOpen {
		btn := ui.ButtonBase().Key(rowKey).Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(28)), s.Radius(7), s.Padding(4, 8, 4, 8), s.Gap(6), s.Align(s.Center), s.Justify(s.Start)).
			Label(live.Of(func() string { return cleanAgentLabel(agentLabel()) + " · " + statusLabel() })).
			Description(tx.AgentWorkflowMemberOpenHint())
		btn.Style(s.Hover(s.Background(p.Hover)))
		btn.Style(s.Pressed(s.Background(p.Pressed)))
		childID := ag.ChildSessionID
		blkID := args.BlockID
		btn.OnClick(func() {
			ctrl.OpenSubagentPane(childID, blkID)
		})
		rowEl = btn
	} else {
		rowEl = ui.Row().Key(rowKey).Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(28)), s.Radius(7), s.Padding(4, 8, 4, 8), s.Gap(6), s.Align(s.Center), s.Justify(s.Start))
	}

	rowEl.Children(func() {
		ctrl.renderWorkflowMemberMark(ag)
		ctrl.agentLine(args.BlockID, agentLabel, live.Just(p.Text))
		live.Show(func() bool { return metrics() != "" }, func() {
			ui.Text(metrics).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		})
		ui.Text(statusLabel).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true), s.NoShrink(true))
		if canOpen {
			kit.WSChevronRightIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
		}
	})

	elapsed := ""
	if ag.DurationMs > 0 {
		elapsed = ctrl.host.FormatWorkDuration(ag.DurationMs)
	}
	ctrl.renderSubagentCard(rowEl, subagentCardArgs{
		t: t, p: p, tones: tones, tx: tx, rowKey: rowKey, blockID: args.BlockID, elapsed: live.Just(elapsed),
		now: live.Just(subagentCardText{
			title: ag.Label, model: ag.Model, effort: ag.Effort, status: ag.State, statusLabel: statusLabel(),
			prompt: ag.Prompt, result: firstNonEmptyString(ag.Result, ag.Prompt),
		}),
	})
}

func (ctrl *Controller) renderWorkflowOpeningPhaseSection(

	args WorkflowOpeningBlockArgs,
	title func() string,
	members func() []agentproto.SubagentWorkflowAgent,
	phaseKey string,
) {
	live.Show(func() bool { return len(members()) != 0 || title() != "" }, func() {
		tones, tx := args.Tones, args.Tx
		settled := live.Of(func() int {
			settled := 0
			for _, ag := range members() {
				if agentproto.IsWorkflowMemberSettled(ag.State) {
					settled++
				}
			}
			return settled
		})
		ui.Column().Key(phaseKey).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(3)).Children(func() {
			live.Show(func() bool { return title() != "" }, func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4, 2, 4), s.Gap(6), s.Align(s.Center)).Children(func() {
					ctrl.agentLine(args.BlockID, title, live.Just(tones.Secondary))
					live.Show(func() bool { return len(members()) > 0 }, func() {
						ui.Text(live.Of(func() string { return tx.AgentWorkflowProgressCount(settled(), len(members())) })).
							Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
					})
				})
			})
			for _, ag := range live.Read(members) {
				ctrl.renderWorkflowOpeningMemberRow(args, ag, phaseKey+"-ag-"+strconv.Itoa(ag.Index))
			}
		})
	})
}

// RenderWorkflowOpeningBlock draws a structured workflow overview card with phases, agents, and collapsible script.
func (ctrl *Controller) RenderWorkflowOpeningBlock(args WorkflowOpeningBlockArgs) {
	live.View(func() {
		if ctrl == nil {
			return
		}
		p := args.Palette
		tones := args.Tones
		tx := args.Tx
		sess := live.Of(args.Session)
		wf := live.Of(func() *agentproto.SubagentWorkflowMeta {
			if sess().ProviderSubagent != nil {
				return sess().ProviderSubagent.Workflow
			}
			return nil
		})
		cardKey := live.Of(func() string { return "wf-opening-" + firstNonEmptyString(args.ScriptKey, sess().ID, "card") })
		title := live.Of(func() string {
			title := FormatSubagentSessionTitle(sess())
			if title == "" {
				title = tx.AgentWorkflowLabel()
			}
			return title
		})
		summary := live.Of(func() string { return WorkflowProgressSummary(tx, wf()) })
		aggParts := live.Of(func() []string {
			var aggParts []string
			if wf() != nil {
				if wf().ToolCalls > 0 {
					aggParts = append(aggParts, tx.AgentWorkflowToolCallsCount(wf().ToolCalls))
				}
				if wf().TotalTokens > 0 {
					aggParts = append(aggParts, kit.FormatCompactTokenCount(wf().TotalTokens)+" tok")
				}
				if wf().DurationMs > 0 {
					if dur := ctrl.host.FormatWorkDuration(wf().DurationMs); dur != "" {
						aggParts = append(aggParts, dur)
					}
				}
			}
			return aggParts
		})

		card := ui.Column().Key(live.Read(cardKey)).Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(10), s.Padding(10, 12, 10, 12), s.Gap(8), s.Background(tones.CardBg), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder))
		card.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
				badge := ui.Box().Style(s.Padding(2, 7), s.Radius(99), s.Background(p.Accent.Alpha(0.12)), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.28)), s.NoShrink(true))
				badge.Children(func() {
					ui.Text(tx.AgentWorkflowLabel()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true))
				})
				ctrl.agentLine(args.BlockID, title, live.Just(p.Text))
				live.Show(func() bool { return len(aggParts()) > 0 }, func() {
					ui.Text(live.Of(func() string { return strings.Join(aggParts(), " · ") })).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
				})
				live.Show(func() bool { return summary() != "" }, func() {
					ui.Text(summary).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Secondary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
				})
			})

			live.Show(func() bool { return wf() == nil || (len(wf().Phases) == 0 && len(wf().Agents) == 0) }, func() {
				ui.Text(tx.AgentWorkflowMembersEmpty()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.Padding(2, 4))
			}, func() {
				for _, ph := range live.Read(func() []agentproto.SubagentWorkflowPhase { return wf().Phases }) {
					members := live.Of(func() []agentproto.SubagentWorkflowAgent { return workflowAgentsForPhase(wf(), ph) })
					ctrl.renderWorkflowOpeningPhaseSection(args, live.Just(ph.Title), members, live.Read(func() string { return cardKey() + "-ph-" + strconv.Itoa(ph.Index) }))
				}
				if unphased := live.Read(func() []agentproto.SubagentWorkflowAgent { return workflowUnphasedAgents(wf()) }); len(unphased) > 0 {
					hdr := live.Of(func() string {
						if len(wf().Phases) > 0 {
							return tx.AgentWorkflowUnphasedLabel()
						}
						return ""
					})
					ctrl.renderWorkflowOpeningPhaseSection(args, hdr, live.Just(unphased), live.Read(func() string { return cardKey() + "-unphased" }))
				}
			})

			scriptText := live.Of(func() string { return strings.TrimSpace(args.ScriptText()) })
			live.Show(func() bool { return scriptText() != "" }, func() {
				sKey := live.Of(func() string { return firstNonEmptyString(args.ScriptKey, "wf-script:"+sess().ID) })
				expanded := live.Of(func() bool { return ctrl.host.ExpandedScriptOpen(sess().ID, sKey()) })
				label := live.Of(func() string {
					if expanded() {
						return tx.AgentWorkflowScriptHide()
					}
					return tx.AgentWorkflowScriptShow()
				})
				toggleBtn := ui.ButtonBase().Key(cardKey()+"-script-toggle").Style(s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Height(24), s.Padding(0, 6), s.Radius(6), s.Gap(4), s.Align(s.Center)).
					Label(label)
				toggleBtnOver := kit.Over(toggleBtn)
				toggleBtnDown := kit.Down(toggleBtn)
				toggleBtn.Style(s.Hover(s.Background(p.Hover)))
				toggleBtn.Style(s.Pressed(s.Background(p.Pressed)))
				toggleBtn.Children(func() {
					col := live.Of(func() s.Color {
						if toggleBtnOver() || toggleBtnDown() {
							return p.Text
						}
						return tones.Secondary
					})
					ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(col), s.SingleLine(true))
					rot := live.Of(func() float32 {
						if expanded() {
							return -90
						}
						return 90
					})
					live.View(func() {
						kit.RenderDisclosureChevron(11, 1, live.Read(rot), col)
					})
				})
				toggleBtn.OnClick(func() {
					kit.PlayTouchHapticSelection()
					ctrl.host.ToggleExpandedScript(sess().ID, sKey())
				})
				live.Show(expanded, func() {
					ui.Box().Key(cardKey()+"-script-body").Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(8), s.Padding(8, 10, 8, 10), s.Background(p.Text.Alpha(0.04)), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder)).
						Children(func() {
							ui.Text(scriptText).Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.MinWidth(0))
						})
				})
			})
		})
	})
}

func (ctrl *Controller) renderTDWorkflowMemberRow(
	args WorkflowLineageRowArgs, ag agentproto.SubagentWorkflowAgent, key string,
) {
	p, tones, surf, tx := args.Palette, args.Tones, args.Surface, args.Tx
	canOpen := strings.TrimSpace(ag.ChildSessionID) != ""
	agentLabel := live.Of(func() string { return citation.PromptDisplayText(ag.Label) })
	statusLabel := live.Of(func() string { return workflowMemberStatusLabel(tx, ag.State) })
	metrics := live.Of(func() string { return ctrl.formatWorkflowMemberMetrics(tx, ag) })

	var rowEl ui.Element
	if canOpen {
		btn := ui.ButtonBase().Key(key).Style(s.Width(s.Fill)).Label(live.Of(func() string { return cleanAgentLabel(agentLabel()) })).
			Tooltip(live.Of(func() string { return tx.AgentWorkflowMemberOpenHint() + " · " + statusLabel() }))
		kit.StyleThreadDetailsRow(btn, kit.ThreadDetailsRowOpts{
			Palette:   p,
			Surface:   surf,
			MinHeight: kit.WorkspaceControlSize(34),
			OnHaptic:  func() { kit.PlayTouchHapticSelection() },
		})
		btn.OnClick(func() {
			ctrl.host.DismissTDTransient(args.BlockID)
			ctrl.OpenSubagentPane(ag.ChildSessionID, args.BlockID)
		})
		rowEl = btn
	} else {
		rowEl = ui.Row().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(4, 8), s.Gap(6), s.Align(s.Center))
	}
	rowEl.Children(func() {
		ctrl.renderWorkflowMemberMark(ag)
		ctrl.agentLine(args.BlockID, agentLabel, live.Just(p.Text))
		live.Show(func() bool { return metrics() != "" }, func() {
			ui.Text(metrics).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		})
		if ag.State == "failed" {
			ui.Text(statusLabel).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Danger), s.SingleLine(true), s.NoShrink(true))
		}
		if canOpen {
			kit.WSChevronRightIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
		}
	})
}

// RenderTDWorkflowLineageRow draws an expandable workflow hierarchy row inside Thread Details.
func (ctrl *Controller) RenderTDWorkflowLineageRow(args WorkflowLineageRowArgs) {
	live.View(func() {
		if ctrl == nil {
			return
		}
		p, tones, surf, tx, blockID, sub := args.Palette, args.Tones, args.Surface, args.Tx, args.BlockID, args.Session
		subSt := live.Of(func() string {
			if sub.ProviderSubagent != nil {
				return sub.ProviderSubagent.Status
			}
			return ""
		})
		wf := live.Of(func() *agentproto.SubagentWorkflowMeta {
			if sub.ProviderSubagent != nil {
				return sub.ProviderSubagent.Workflow
			}
			return nil
		})
		subStatus := live.Of(func() string { return firstNonEmptyString(subSt(), agentproto.SubagentStatusCompleted) })
		active := live.Of(func() bool { return agentproto.IsSubagentActiveStatus(subStatus()) || sub.Status == "running" })
		subTitle := live.Of(func() string { return FormatSubagentSessionTitle(sub) })
		wfSummary := live.Of(func() string { return WorkflowProgressSummary(tx, wf()) })

		isOpen := live.Of(func() bool { return ctrl.host.TDWorkflowExpanded(blockID, sub.ID, active()) })

		ui.Column().Key("td-wf-col-"+blockID+"-"+sub.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Key("td-wf-row-"+blockID+"-"+sub.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(2), s.Align(s.Center)).Children(func() {
				expBtn := ui.ButtonBase().Key("td-wf-toggle-"+blockID+"-"+sub.ID).Style(s.Width(22), s.Height(22), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
					Label(tx.AgentWorkflowExpandHint()).Tooltip(tx.AgentWorkflowExpandHint())
				expBtn.Style(s.Hover(s.Background(p.Hover)))
				expBtn.Children(func() {
					ui.Box().Style(s.Width(12), s.Height(12), s.Align(s.Center), s.Justify(s.Center), s.When(isOpen, s.Rotate(90))).Children(func() {
						kit.WSChevronRightIcon.StandardView(tones.Tertiary)
					})
				})
				expBtn.OnClick(func() {
					ctrl.host.ToggleTDWorkflowExpanded(blockID, sub.ID, !isOpen())
				})

				openBtn := ui.ButtonBase().Key("td-wf-open-"+blockID+"-"+sub.ID).
					Style(s.Grow(1), s.MinWidth(0)).Label(live.Of(func() string { return cleanAgentLabel(subTitle()) })).
					Tooltip(live.Of(func() string { return tx.AgentWorkflowOpenHint() + " · " + SubagentStatusLabel(tx, subStatus()) }))
				kit.StyleThreadDetailsRow(openBtn, kit.ThreadDetailsRowOpts{
					Palette:   p,
					Surface:   surf,
					MinHeight: kit.WorkspaceControlSize(34),
					OnHaptic:  func() { kit.PlayTouchHapticSelection() },
				})
				openBtn.Children(func() {
					kit.RenderStatusDot(6, live.Of(func() s.Color { return SubagentStatusTone(p, tones, subStatus()) }))
					ctrl.agentLine(blockID, subTitle, live.Just(p.Text))
					live.Show(func() bool { return wfSummary() != "" }, func() {
						ui.Text(wfSummary).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
					})
					kit.WSChevronRightIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
				})
				openBtn.OnClick(func() {
					ctrl.host.DismissTDTransient(blockID)
					ctrl.OpenSubagentPane(sub.ID, blockID)
				})

				live.Show(active, func() {
					stopBtn := ui.ButtonBase().Key("td-wf-stop-"+blockID+"-"+sub.ID).Style(s.Width(22), s.Height(22), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
						Label(tx.AgentSubagentStopAction()).Tooltip(tx.AgentWorkflowStopHint())
					stopBtn.Style(s.Hover(s.Background(p.Danger.Alpha(0.12))))
					stopBtn.Children(func() {
						kit.AgentStopIcon.StandardView(p.Danger)
					})
					stopBtn.OnClick(func() {
						ctrl.host.InterruptTurn(sub.ID)
					})
				})
			})

			live.Show(func() bool { return isOpen() && wf() != nil }, func() {
				ui.Column().Key("td-wf-tree-"+blockID+"-"+sub.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 0, 2, 16), s.Gap(2)).Children(func() {
					for _, ph := range live.Read(func() []agentproto.SubagentWorkflowPhase { return wf().Phases }) {
						members := live.Of(func() []agentproto.SubagentWorkflowAgent { return workflowAgentsForPhase(wf(), ph) })
						phKey := sub.ID + ":" + strconv.Itoa(ph.Index)
						phOpen := live.Of(func() bool { return ctrl.host.TDWorkflowPhaseOpen(blockID, phKey) })
						phDone := live.Of(func() int {
							phDone := 0
							for _, m := range members() {
								if agentproto.IsWorkflowMemberSettled(m.State) {
									phDone++
								}
							}
							return phDone
						})
						phBtn := ui.ButtonBase().Key("td-wf-ph-"+blockID+"-"+phKey).Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(6), s.Padding(3, 6, 3, 6), s.Gap(5), s.Align(s.Center)).Label(live.Of(func() string { return cleanAgentLabel(ph.Title) }))
						phBtn.Style(s.Hover(s.Background(p.Hover)))
						phBtn.Children(func() {
							ui.Box().Style(s.Width(10), s.Height(10), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.When(phOpen, s.Rotate(90))).Children(func() {
								kit.WSChevronRightIcon.StandardView(tones.Tertiary)
							})
							ctrl.agentLine(blockID, live.Just(ph.Title), live.Just(tones.Secondary))
							ui.Text(live.Of(func() string { return tx.AgentWorkflowProgressCount(phDone(), len(members())) })).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
						})
						phBtn.OnClick(func() {
							ctrl.host.ToggleTDWorkflowPhaseOpen(blockID, phKey, !phOpen())
						})
						live.Show(phOpen, func() {
							ui.Column().Key("td-wf-ph-m-"+blockID+"-"+phKey).Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 0, 0, 10), s.Gap(1)).Children(func() {
								for _, m := range live.Read(members) {
									ctrl.renderTDWorkflowMemberRow(args, m, "td-wf-ag-"+blockID+"-"+phKey+"-"+strconv.Itoa(m.Index))
								}
							})
						})
					}
					for _, m := range live.Read(func() []agentproto.SubagentWorkflowAgent { return workflowUnphasedAgents(wf()) }) {
						ctrl.renderTDWorkflowMemberRow(args, m, "td-wf-uag-"+blockID+"-"+sub.ID+"-"+strconv.Itoa(m.Index))
					}
				})
			})
		})
	})
}
