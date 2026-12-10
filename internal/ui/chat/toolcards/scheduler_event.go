package toolcards

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SchedulerEventKindLabel returns the localized fallback title for a scheduler event kind.
func SchedulerEventKindLabel(tx locales.Messages, kind string) string {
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

// IsSuppressedGoalTimelineEvent reports whether item is a redundant inline goal_set milestone.
func IsSuppressedGoalTimelineEvent(item *Item) bool {
	if item == nil || item.Kind != "scheduler_event" || item.SchedulerEvent == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(item.SchedulerEvent.EventKind), "goal_set")
}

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

func formatSchedulerToken(tx locales.Messages, tok string) string {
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

func (ctrl *Controller) buildSchedCardRenderState(args SchedulerEventCardArgs) schedCardRenderState {
	t, p, tones, tx, sv, item := args.T, args.P, args.Tones, args.Tx, args.Session, args.Item
	itemKey := cardItemKey(item)
	meta := item.SchedulerEvent
	eventKind := ""
	title := strings.TrimSpace(item.Text)
	detail := strings.TrimSpace(item.Output)
	transition := ""
	var targetSeq int64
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
				transition = formatSchedulerToken(tx, meta.FromPhase) + " → " + formatSchedulerToken(tx, meta.ToPhase)
			} else if meta.FromSlot != "" && meta.ToSlot != "" {
				transition = formatSchedulerToken(tx, meta.FromSlot) + " → " + formatSchedulerToken(tx, meta.ToSlot)
			} else if meta.ToPhase != "" {
				transition = formatSchedulerToken(tx, meta.ToPhase)
			} else if meta.ToSlot != "" {
				transition = formatSchedulerToken(tx, meta.ToSlot)
			}
		}
	}
	if ctrl != nil && ctrl.host != nil {
		title, detail = ctrl.host.ResolveSchedulerEventCopy(tx, meta, title, detail)
	}
	if title == "" {
		title = SchedulerEventKindLabel(tx, eventKind)
	}

	kindLower := strings.ToLower(strings.TrimSpace(eventKind))
	isProviderSwitch := kindLower == agentproto.EventKindProviderSwitch
	switchToEngine := ""
	if isProviderSwitch && meta != nil && strings.TrimSpace(meta.ToPhase) != "" {
		switchToEngine = agentproto.NormalizeEngine(meta.ToPhase)
	}
	isGoalEvent := false
	goalIcon := kit.AgentGoalIcon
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
		compSummary, compEvidence, hasStructuredComplete = ctrl.host.ParseGoalCompletedDetail(detail)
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

	expanded := sv != nil && sv.IsToolExpanded(itemKey, item.ID)
	hasDetails := detail != "" || targetSeq > 0
	if isProviderSwitch && targetSeq == 0 {
		hasDetails = false
	}
	if (kindLower == "goal_set" || kindLower == "goal_resumed") && targetSeq == 0 && !strings.Contains(detail, "\n") {
		hasDetails = false
	}

	return schedCardRenderState{
		itemKey: itemKey, title: title, detail: detail, transition: transition,
		kindLower: kindLower, switchToEngine: switchToEngine, preview: preview,
		compSummary: compSummary, compEvidence: compEvidence, targetSeq: targetSeq,
		accentColor: accentColor, cardBg: cardBg, cardBorder: cardBorder, titleColor: titleColor,
		goalIcon: goalIcon, isProviderSwitch: isProviderSwitch, isGoalEvent: isGoalEvent,
		hasStructuredComplete: hasStructuredComplete, expanded: expanded, hasDetails: hasDetails,
	}
}

// RenderSchedulerEventCard renders a chronological 26pt collapsible card
// for phase handoffs, soft-gate escalations, hot promotions, failover switches, and goal milestones.
func (ctrl *Controller) RenderSchedulerEventCard(c *ui.Context, args SchedulerEventCardArgs) {
	item := args.Item
	if item == nil || IsSuppressedGoalTimelineEvent(item) {
		return
	}
	if item.SchedulerEvent != nil && strings.EqualFold(strings.TrimSpace(item.SchedulerEvent.EventKind), "goal_completed") {
		if args.Session != nil && args.Session.IsMergedGoalCompleted(args.BlockID, item.ID) {
			return
		}
	}
	st := ctrl.buildSchedCardRenderState(args)
	ctrl.renderSchedulerEventCardBody(c, args, st)
}

func (ctrl *Controller) renderSchedulerEventCardBody(c *ui.Context, args SchedulerEventCardArgs, st schedCardRenderState) {
	t, p, tones, tx, sv, blockID, item := args.T, args.P, args.Tones, args.Tx, args.Session, args.BlockID, args.Item
	itemKey, title, detail, transition := st.itemKey, st.title, st.detail, st.transition
	switchToEngine, preview, compSummary, compEvidence := st.switchToEngine, st.preview, st.compSummary, st.compEvidence
	targetSeq, accentColor, cardBg, cardBorder, titleColor := st.targetSeq, st.accentColor, st.cardBg, st.cardBorder, st.titleColor
	goalIcon, isProviderSwitch, isGoalEvent := st.goalIcon, st.isProviderSwitch, st.isGoalEvent
	hasStructuredComplete, expanded, hasDetails := st.hasStructuredComplete, st.expanded, st.hasDetails
	ui.Box(c.Key("sched-event-wrap-"+itemKey)).FillWidth().MinWidth(0).Shrink(0).Padding(2, 0).Children(func() {
		card := ui.Column(c.Key("sched-event-card-"+itemKey)).FillWidth().MinWidth(0).Shrink(0).Gap(0).
			Radius(8).Clip().Background(cardBg).Border(0.5, cardBorder)
		card.Children(func() {
			hdr := ui.ButtonBase(c.Key("sched-event-hdr-"+itemKey)).
				FillWidth().MinWidth(0).Height(26).Padding(0, 10).
				Label(agentproto.CleanSubagentResultPreview(title, 0))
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
						ui.Box(c).Size(12, 16).Center().Shrink(0).Children(func() {
							kit.EngineBrandIcon(switchToEngine).DrawView(
								c, kit.EngineBrandOpticalSize(switchToEngine, 10), tones.Secondary, 0, false,
							).Translate(0, 0.5)
						})
					} else if isGoalEvent {
						goalIcon.StandardView(c, accentColor).Shrink(0)
					} else {
						ui.Box(c).Size(6, 6).Radius(3).Background(accentColor).Shrink(0)
					}
					if preview != "" && !expanded {
						titleEl := ctrl.renderSchedulerEventMarkdown(c, args, title, titleColor, 1)
						titleEl.Shrink(0).MaxWidthPercent(45)
						ui.Text(c, "·").FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						ctrl.renderSchedulerEventMarkdown(c, args, preview, tones.Secondary, 1)
					} else {
						ctrl.renderSchedulerEventMarkdown(c, args, title, titleColor, 1)
					}
					if transition != "" {
						ui.Box(c).Padding(1.5, 6.5).Radius(4).Background(accentColor.Alpha(0.14)).Shrink(2).MinWidth(0).Children(func() {
							ui.Text(c, transition).FontSize(10.5).FontWeight(500).TextColor(accentColor).
								SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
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
						sv.SetToolExpanded(itemKey, item.ID, !expanded)
						ctrl.host.InvalidateAllWindows()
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
								ctrl.renderSchedulerEventMarkdown(c, args, compSummary, p.Text, 0)
							})
						}
						if compEvidence != "" {
							ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.SchedGoalEventEvidenceLabel()).FontSize(10.5).FontWeight(600).
									TextColor(tones.Tertiary).SingleLine()
								ctrl.renderSchedulerEventMarkdown(c, args, compEvidence, tones.Secondary, 0)
							})
						}
					})
				} else {
					ui.Row(c.Key("sched-event-body-"+itemKey)).FillWidth().MinWidth(0).
						Padding(7, 10, 8, 11).Gap(8).Children(func() {
						ui.Box(c).Width(1.5).FillHeight().Radius(0.75).Background(accentColor.Alpha(0.45)).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
							if detail != "" {
								ctrl.renderSchedulerEventMarkdown(c, args, detail, tones.Secondary, 0)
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
									ctrl.host.OpenSwarmBoardAtSeq(blockID, seq)
								})
							}
						})
					})
				}
			}
		})
	})
}

func (ctrl *Controller) renderSchedulerEventMarkdown(
	c *ui.Context,
	args SchedulerEventCardArgs,
	src string,
	tone ui.Color,
	maxLines int,
) ui.Element {
	src = strings.TrimSpace(src)
	if src == "" {
		return ui.Element{}
	}
	opts := args.ProseMdOpts
	if maxLines == 1 && args.PreviewMdOpts != nil {
		opts = args.PreviewMdOpts
	}
	if opts == nil && ctrl != nil && ctrl.host != nil {
		opts = ctrl.host.CardMarkdownOptions(c, MarkdownOptsArgs{
			T: args.T, P: args.P, Tones: args.Tones,
			BlockID: args.BlockID, ProjectRoot: args.ProjectRoot, Tx: args.Tx,
		})
	}
	return RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
		Source: src, Opts: opts, Tone: tone, ToneOverride: true, MaxLines: maxLines,
	})
}
