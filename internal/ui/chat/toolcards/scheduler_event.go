package toolcards

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SchedulerEventKindLabel returns the localized fallback title for a scheduler event kind.
func SchedulerEventKindLabel(tx locales.Messages, kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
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
	switchModel           string // the model of the agent a chat switched to
	kindLower             string
	switchToEngine        string
	preview               string
	compSummary           string
	compEvidence          string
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

func (ctrl *Controller) buildSchedCardRenderState(args SchedulerEventCardArgs) schedCardRenderState {
	t, p, tones, tx, sv, item := args.T, args.P, args.Tones, args.Tx, args.Session, args.Item
	itemKey := cardItemKey(item)
	meta := item.SchedulerEvent
	eventKind := ""
	title := strings.TrimSpace(item.Text)
	detail := strings.TrimSpace(item.Output)
	switchModel := ""
	if meta != nil {
		eventKind = meta.EventKind
		if strings.TrimSpace(meta.Title) != "" {
			title = strings.TrimSpace(meta.Title)
		}
		if strings.TrimSpace(meta.Detail) != "" {
			detail = strings.TrimSpace(meta.Detail)
		}
		if strings.EqualFold(eventKind, agentproto.EventKindProviderSwitch) {
			switchModel = strings.TrimSpace(meta.ToSlot)
		}
	}
	title, detail = ResolveSchedulerEventCopy(tx, meta, title, detail)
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
	hasDetails := detail != ""
	if isProviderSwitch {
		hasDetails = false
	}
	if (kindLower == "goal_set" || kindLower == "goal_resumed") && !strings.Contains(detail, "\n") {
		hasDetails = false
	}

	return schedCardRenderState{
		itemKey: itemKey, title: title, detail: detail, switchModel: switchModel,
		kindLower: kindLower, switchToEngine: switchToEngine, preview: preview,
		compSummary: compSummary, compEvidence: compEvidence,
		accentColor: accentColor, cardBg: cardBg, cardBorder: cardBorder, titleColor: titleColor,
		goalIcon: goalIcon, isProviderSwitch: isProviderSwitch, isGoalEvent: isGoalEvent,
		hasStructuredComplete: hasStructuredComplete, expanded: expanded, hasDetails: hasDetails,
	}
}

// RenderSchedulerEventCard renders a chronological 26pt collapsible card for
// goal milestones, agent switches, and other events of the chat.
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
	t, p, tones, tx, sv, item := args.T, args.P, args.Tones, args.Tx, args.Session, args.Item
	itemKey, title, detail, switchModel := st.itemKey, st.title, st.detail, st.switchModel
	switchToEngine, preview, compSummary, compEvidence := st.switchToEngine, st.preview, st.compSummary, st.compEvidence
	accentColor, cardBg, cardBorder, titleColor := st.accentColor, st.cardBg, st.cardBorder, st.titleColor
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
						kit.RenderStatusDot(c, 6, accentColor)
					}
					if preview != "" && !expanded {
						titleEl := ctrl.renderSchedulerEventMarkdown(c, args, title, titleColor, 1)
						titleEl.Shrink(0).MaxWidthPercent(45)
						ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						ctrl.renderSchedulerEventMarkdown(c, args, preview, tones.Secondary, 1)
					} else {
						ctrl.renderSchedulerEventMarkdown(c, args, title, titleColor, 1)
					}
					if switchModel != "" {
						ui.Box(c).Padding(1.5, 6.5).Radius(4).Background(accentColor.Alpha(0.14)).Shrink(2).MinWidth(0).Children(func() {
							ui.Text(c, switchModel).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(accentColor).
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
								ui.Text(c, tx.SchedGoalEventSummaryLabel()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
									TextColor(tones.Tertiary).SingleLine()
								ctrl.renderSchedulerEventMarkdown(c, args, compSummary, p.Text, 0)
							})
						}
						if compEvidence != "" {
							ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.SchedGoalEventEvidenceLabel()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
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
