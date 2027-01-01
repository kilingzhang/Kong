package toolcards

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// eventKind is the kind of event a step is, or empty.
func (it Item) eventKind() string {
	if it.SchedulerEvent == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(it.SchedulerEvent.EventKind))
}

// IsSuppressedGoalTimelineEvent reports whether item is a redundant inline goal_set milestone.
func IsSuppressedGoalTimelineEvent(item Item) bool {
	return item.Kind == "scheduler_event" && item.eventKind() == "goal_set"
}

// ParseGoalCompletedDetail takes the summary and the evidence apart that an agent
// gives as it completes a goal ("Summary: …\nEvidence: …").
func ParseGoalCompletedDetail(raw string) (summary, evidence string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(raw), "Summary:")
	if !ok {
		return "", "", false
	}
	summary, evidence, _ = strings.Cut(strings.TrimSpace(rest), "\nEvidence:")
	summary, evidence = strings.TrimSpace(summary), strings.TrimSpace(evidence)
	return summary, evidence, summary != "" || evidence != ""
}

// eventCard is an event of a chat as its card shows it.
type eventCard struct {
	SchedulerEventCardArgs
	item          Item
	title, detail string
	// line is what of the text shows beside the title.
	line string
	// summary and evidence are the text of a completed goal, taken apart.
	summary, evidence string
	// engine and model are those a chat switched to.
	engine, model string
	icon          kit.IconRef
	isGoal        bool
	// tone is the color of its mark, and titleTone of its title.
	tone, titleTone, ground, edge s.Color
}

// RenderSchedulerEventCard draws an event of a chat, as that a goal was reached or
// another agent took over: a line, with the rest of its text below once opened.
func (ctrl *Controller) RenderSchedulerEventCard(args SchedulerEventCardArgs) {
	type event struct {
		item         Item
		gone, opened bool
	}
	live.From(func() event {
		item := args.Item()
		gone := IsSuppressedGoalTimelineEvent(item) || item.eventKind() == "goal_completed" && args.Session.IsMergedGoalCompleted(args.BlockID, item.ID)
		return event{item, gone, args.Session.IsToolExpanded(item.key(), item.ID)}
	}, func(ev event) {
		if !ev.gone {
			args.read(ctrl, ev.item).draw(ev.opened)
		}
	})
}

func (args SchedulerEventCardArgs) read(ctrl *Controller, item Item) eventCard {
	p, tones, dark := args.P, args.Tones, kit.IsDark()
	if args.ProseMdOpts == nil {
		args.ProseMdOpts = ctrl.host.CardMarkdownOptions(MarkdownOptsArgs{P: p, Tones: tones, Tx: args.Tx, BlockID: args.BlockID, ProjectRoot: args.ProjectRoot})
	}
	if args.PreviewMdOpts == nil {
		args.PreviewMdOpts = args.ProseMdOpts
	}
	ev := eventCard{SchedulerEventCardArgs: args, item: item, icon: kit.AgentGoalIcon,
		tone: p.Accent, titleTone: p.Text, ground: p.Text.Alpha(kit.MapBoolFloat(dark, .04, .03)), edge: tones.CardBorder}
	title, detail, kind := strings.TrimSpace(item.Text), strings.TrimSpace(item.Output), item.eventKind()
	if meta := item.SchedulerEvent; meta != nil {
		title = kit.FirstNonEmptyString(strings.TrimSpace(meta.Title), title)
		detail = kit.FirstNonEmptyString(strings.TrimSpace(meta.Detail), detail)
		if kind == agentproto.EventKindProviderSwitch {
			ev.model = strings.TrimSpace(meta.ToSlot)
			if strings.TrimSpace(meta.ToPhase) != "" {
				ev.engine = agentproto.NormalizeEngine(meta.ToPhase)
			}
		}
	}
	title, ev.detail = ResolveSchedulerEventCopy(args.Tx, item.SchedulerEvent, title, detail)
	ev.title = kit.FirstNonEmptyString(title, SchedulerEventKindLabel(args.Tx, kind))
	colored := func(tone s.Color, groundDark, groundLight, edgeDark, edgeLight float32) {
		ev.tone, ev.ground, ev.edge = tone, tone.Alpha(kit.MapBoolFloat(dark, groundDark, groundLight)), tone.Alpha(kit.MapBoolFloat(dark, edgeDark, edgeLight))
	}
	first, _, _ := strings.Cut(ev.detail, "\n")
	switch kind {
	case agentproto.EventKindProviderSwitch:
		ev.tone, ev.titleTone, ev.ground = tones.Secondary, tones.Secondary, p.Text.Alpha(kit.MapBoolFloat(dark, .035, .025))
		// All of it is in the line.
		ev.line, ev.detail = ev.detail, ""
		return ev
	case "goal_set", "goal_resumed":
		colored(p.Accent, .075, .045, .25, .18)
		if !strings.Contains(ev.detail, "\n") {
			ev.detail = ""
		}
	case "goal_completed":
		colored(p.Success, .085, .055, .28, .22)
		ev.icon = kit.StatusDoneIcon
		ev.summary, ev.evidence, _ = ParseGoalCompletedDetail(ev.detail)
		first = kit.FirstNonEmptyString(ev.summary, first)
	case "goal_paused":
		colored(p.Warning, .085, .055, .30, .22)
	case "goal_cleared":
		ev.tone, ev.titleTone = tones.Tertiary, tones.Secondary
	default:
		return ev
	}
	ev.isGoal, ev.line = true, strings.TrimSpace(first)
	return ev
}

func (ev eventCard) draw(opened bool) {
	opened = opened && ev.detail != ""
	ui.Box().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.PaddingY(2)).Children(func() {
		ui.Column().Key("sched-event-card-"+ev.item.key()).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Radius(8), s.Overflow(s.Clip),
			s.Background(ev.ground), s.BorderWidth(.5), s.BorderColor(ev.edge)).Children(func() {
			ev.header(opened)
			if opened {
				rule(ev.edge)
				ev.body()
			}
		})
	})
}

func (ev eventCard) header(opened bool) {
	p, tones, dark := ev.P, ev.Tones, kit.IsDark()
	look := s.Of(s.Width(s.Fill), s.MinWidth(0), s.Height(26), s.PaddingX(10), s.Gap(7), s.Align(s.Center), s.Justify(s.Start))
	row := ui.Row
	if ev.detail != "" {
		row = ui.ButtonBase
	}
	line := row().Style(look).Children(func() {
		switch {
		case ev.engine != "":
			ui.Box().Style(s.Width(12), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				kit.EngineBrandIcon(ev.engine).DrawView(kit.EngineBrandOpticalSize(ev.engine, 10), tones.Secondary, 0, false).Style(s.Y(.5))
			})
		case ev.isGoal:
			ev.icon.StandardView(ev.tone)
		default:
			kit.RenderStatusDot(6, ev.tone)
		}
		if ev.line != "" && !opened {
			ev.text(ev.title, ev.titleTone, 1, s.Of(s.NoShrink(true), s.MaxWidth(s.Percent(45))))
			ui.Text("·").Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
			ev.text(ev.line, tones.Secondary, 1, s.Of())
		} else {
			ev.text(ev.title, ev.titleTone, 1, s.Of())
		}
		if ev.model != "" {
			ui.Box().Style(s.Padding(1.5, 6.5), s.Radius(4), s.Background(ev.tone.Alpha(.14)), s.Shrink(2), s.MinWidth(0)).Children(func() {
				ui.Text(ev.model).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(ev.tone), s.SingleLine(true), s.MinWidth(0))
			})
		}
		if ev.detail != "" {
			arrow := kit.ProfileDisclosureClosedIcon
			if opened {
				arrow = kit.ProfileDisclosureOpenIcon
			}
			arrow.StandardView(tones.Tertiary)
		}
	})
	if ev.detail == "" {
		return
	}
	line.Key("sched-event-hdr-"+ev.item.key()).Label(agentproto.CleanSubagentResultPreview(ev.title, 0)).Expanded(opened).
		Style(kit.Hovered(s.Background(p.Text.Alpha(kit.MapBoolFloat(dark, .045, .032)))), s.Pressed(s.Background(p.Text.Alpha(kit.MapBoolFloat(dark, .08, .06))))).
		OnClick(func() { ev.Session.SetToolExpanded(ev.item.key(), ev.item.ID, !opened) })
}

func (ev eventCard) body() {
	if ev.summary == "" && ev.evidence == "" {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(7, 10, 8, 11), s.Gap(8), s.Align(s.Stretch)).Children(func() {
			ui.Box().Style(s.Width(1.5), s.Radius(.75), s.Background(ev.tone.Alpha(.45)), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() { ev.text(ev.detail, ev.Tones.Secondary, 0, s.Of()) })
		})
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(8, 12, 9, 12), s.Gap(7)).Children(func() {
		part := func(title, text string, tone s.Color) {
			if text == "" {
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(ev.Tones.Tertiary), s.SingleLine(true))
				ev.text(text, tone, 0, s.Of())
			})
		}
		part(ev.Tx.SchedGoalEventSummaryLabel(), ev.summary, ev.P.Text)
		part(ev.Tx.SchedGoalEventEvidenceLabel(), ev.evidence, ev.Tones.Secondary)
	})
}

func (ev eventCard) text(text string, tone s.Color, most int, look s.Attr) {
	md := ev.ProseMdOpts
	if most == 1 {
		md = ev.PreviewMdOpts
	}
	RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(text), Opts: md, Tone: tone, ToneOverride: true, MaxLines: most, Look: look})
}
