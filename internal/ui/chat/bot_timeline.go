package chat

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Notification sources the bot chat projection produces. They never come from
// the server; they only exist between projection and rendering.
const (
	botReportCardSource = "bot_report_card"
	botQuietRunSource   = "bot_quiet_run"
	// botQuietCardSource is a report card listed under an opened quiet row.
	botQuietCardSource = "bot_quiet_card"
)

// botQuietKey names the disclosure that shows a quiet run's reports one by one.
func botQuietKey(first *AgentRenderItem) string { return "quiet:" + first.TurnID }

// isBotTimelineRow reports a report card or quiet row. Each one heads its
// own display turn: a routine run is not part of the turn before it, so the
// earlier turn keeps its footer and duration.
func isBotTimelineRow(it *AgentRenderItem) bool {
	return it != nil && (it.Source == botReportCardSource || it.Source == botQuietRunSource)
}

func isBotReportEvent(it *AgentRenderItem) bool {
	return it != nil && it.Kind == "scheduler_event" && it.SchedulerEvent != nil && it.SchedulerEvent.Bot != nil &&
		it.SchedulerEvent.Module == agentproto.SchedulerModuleBot && it.SchedulerEvent.EventKind == agentproto.BotEventReport
}

func isBotReportToolCall(it *AgentRenderItem) bool {
	if it == nil || it.Kind != "mcp_tool" {
		return false
	}
	name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName)
	return ok && name == agentproto.CtrlMCPToolBotReport
}

func botReportTurnID(it *AgentRenderItem) string {
	if it == nil || it.SchedulerEvent == nil {
		return ""
	}
	return strings.TrimSpace(kit.FirstNonEmptyString(it.SchedulerEvent.TargetTurnID, it.TurnID))
}

// projectBotReports folds every reported turn of a bot chat under its report:
// the routine row and the work collapse into one report card, and "Show work"
// (open[turnID]) brings the work back under the card. Consecutive "nothing"
// reports then merge into one quiet row. The raw bot_report tool call never
// shows, because the card already says what it reported.
func projectBotReports(items []*AgentRenderItem, open map[string]bool, activeTurnID string) []*AgentRenderItem {
	reports := make(map[string]*AgentRenderItem)
	toolCalls := false
	for _, it := range items {
		switch {
		case isBotReportEvent(it):
			if tid := botReportTurnID(it); tid != "" && tid != activeTurnID {
				reports[tid] = it
			}
		case isBotReportToolCall(it):
			toolCalls = true
		}
	}
	if len(reports) == 0 && !toolCalls {
		return items
	}
	out := make([]*AgentRenderItem, 0, len(items))
	emitted := make(map[string]bool, len(reports))
	for _, it := range items {
		if it == nil || isBotReportToolCall(it) {
			continue
		}
		tid := it.TurnID
		if isBotReportEvent(it) {
			tid = botReportTurnID(it)
			if tid == "" {
				// A routine that never started reports without a turn.
				out = append(out, botReportCard(it))
				continue
			}
		}
		rep := reports[tid]
		if tid == "" || rep == nil {
			out = append(out, it)
			continue
		}
		if !emitted[tid] {
			emitted[tid] = true
			out = append(out, botReportCard(rep))
		}
		if open[tid] && !isBotReportEvent(it) && it.Source != agentproto.TurnItemSourceBotRoutine {
			out = append(out, it)
		}
	}
	return mergeBotQuietRuns(out, open)
}

func botReportCard(rep *AgentRenderItem) *AgentRenderItem {
	ev := rep.SchedulerEvent
	key := kit.FirstNonEmptyString(agentchat.ItemKey(rep), botReportTurnID(rep), strconv.FormatInt(ev.CreatedAtMs, 10))
	return &AgentRenderItem{
		ID:             "bot-report-" + key,
		TurnID:         botReportTurnID(rep),
		Kind:           agentproto.TurnItemKindNotification,
		Source:         botReportCardSource,
		Status:         agentproto.SubagentStatusCompleted,
		Text:           ev.Bot.Headline,
		SchedulerEvent: ev,
		CompletedAtMs:  ev.CreatedAtMs,
		Completed:      true,
	}
}

func isQuietBotCard(it *AgentRenderItem) bool {
	return it != nil && it.Source == botReportCardSource && it.SchedulerEvent != nil &&
		it.SchedulerEvent.Bot.Status == agentproto.BotReportNothing
}

// mergeBotQuietRuns replaces each run of consecutive quiet reports with one
// quiet row. A run is cards plus any work the user opened under them, so
// opening one card's work keeps the run together. A run the user opened lists
// its cards under the row as members of the row's display turn.
func mergeBotQuietRuns(items []*AgentRenderItem, open map[string]bool) []*AgentRenderItem {
	out := make([]*AgentRenderItem, 0, len(items))
	for i := 0; i < len(items); {
		if !isQuietBotCard(items[i]) {
			out = append(out, items[i])
			i++
			continue
		}
		var cards []*AgentRenderItem
		j := i
		for j < len(items) && isQuietBotCard(items[j]) {
			card := items[j]
			cards = append(cards, card)
			j++
			for j < len(items) && card.TurnID != "" && items[j].TurnID == card.TurnID && items[j].Source != botReportCardSource {
				j++
			}
		}
		first, last := cards[0], cards[len(cards)-1]
		out = append(out, &AgentRenderItem{
			ID:            "bot-quiet-" + first.ID,
			TurnID:        first.TurnID,
			Kind:          agentproto.TurnItemKindNotification,
			Source:        botQuietRunSource,
			Status:        agentproto.SubagentStatusCompleted,
			StartedAtMs:   first.CompletedAtMs,
			CompletedAtMs: last.CompletedAtMs,
			Completed:     true,
			Folded:        cards,
		})
		if open[botQuietKey(first)] {
			for _, it := range items[i:j] {
				if it.Source == botReportCardSource {
					member := *it
					member.Source = botQuietCardSource
					it = &member
				}
				out = append(out, it)
			}
		}
		i = j
	}
	return out
}

// toggleBotWork flips one bot chat disclosure and invalidates the cached turns.
func (sv *SessionView) toggleBotWork(key string) {
	if sv.Disclosures.BotWork == nil {
		sv.Disclosures.BotWork = make(map[string]bool)
	}
	sv.Disclosures.BotWork[key] = !sv.Disclosures.BotWork[key]
	sv.Disclosures.BotWorkSeq++
}

type botTimelineRowArgs struct {
	T       *ui.Theme
	P       kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	Sv      *SessionView
	BlockID string
	Session agentproto.Session
	Item    *AgentRenderItem
}

// renderBotTimelineRow draws the rows the bot chat projection produced and
// reports whether it drew one.
func (a *Controller) renderBotTimelineRow(c *ui.Context, args botTimelineRowArgs) bool {
	switch args.Item.Source {
	case botReportCardSource, botQuietCardSource:
		a.renderBotReportCard(c, args)
		return true
	case botQuietRunSource:
		a.renderBotQuietRow(c, args)
		return true
	}
	return false
}

func (a *Controller) renderBotReportCard(c *ui.Context, args botTimelineRowArgs) {
	t, p, tones, tx, it := args.T, args.P, args.Tones, args.Tx, args.Item
	ev := it.SchedulerEvent
	rep := ev.Bot
	key := agentchat.ItemKey(it)
	colors := kit.SidebarSessionStatusColors(t.Dark)
	label, mark := tx.BotReportUpdate(), colors.Completed
	bg, border := tones.CardBg, tones.CardBorder
	headSize, headWeight, headColor := a.Host.ScaledDocFont(14), 600, p.Text
	switch rep.Status {
	case agentproto.BotReportNeedsYou:
		label, mark = tx.BotReportNeedsYou(), colors.Pending
		// The same attention tone as the sidebar badge, so the card and the
		// badge that sent the user here read as one thing.
		bg, border = colors.PendingBackground.Alpha(0.7), colors.Pending.Alpha(0.22)
		if t.Dark {
			bg, border = colors.Pending.Alpha(0.07), colors.Pending.Alpha(0.28)
		}
	case agentproto.BotReportNothing:
		label, mark = tx.BotReportNothing(), tones.Tertiary
		bg = tones.CardBg.Alpha(0.45)
		headSize, headWeight, headColor = a.Host.ScaledDocFont(13), 500, tones.Secondary
	}
	if title := strings.TrimSpace(citation.PromptDisplayText(rep.RoutineTitle)); title != "" {
		label += " · " + title
	}
	open := it.TurnID != "" && args.Sv.Disclosures.BotWork[it.TurnID]
	small := a.Host.ScaledDocFont(11.5)
	ui.Column(c.Key("bot-report-"+key)).FillWidth().MinWidth(0).Radius(10).Padding(10, 12).Gap(6).
		Background(bg).Border(0.5, border).Children(func() {
		ui.Row(c.Key("bot-report-hdr-" + key)).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(mark).Shrink(0)
			ui.Text(c, label).FontSize(small).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if ts := FormatAgentSentTime(ev.CreatedAtMs, c.Now()); ts != "" {
				ui.Text(c, ts).FontSize(small).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
			ui.Box(c).Grow(1)
			if it.TurnID != "" {
				a.renderBotDisclosureButton(c, args, "bot-report-work-"+key, it.TurnID, open, tx.BotReportShowWork(), tx.BotReportHideWork())
			}
		})
		ui.Text(c, rep.Headline).FontSize(headSize).FontWeight(headWeight).TextColor(headColor).
			LineHeight(1.35).MaxLines(3).Ellipsis("…").FillWidth().MinWidth(0)
		if details := strings.TrimSpace(rep.Details); details != "" {
			md := a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
				T: t, BlockID: args.BlockID, Tx: tx, Source: details, Style: agentMarkdownCardStyle,
				Tone: tones.Secondary, ToneOverride: true,
			})
			md.FillWidth().MinWidth(0)
		}
		if len(rep.SessionIDs) > 0 {
			a.renderBotReportSessionChips(c, args, key, rep.SessionIDs)
		}
	})
}

func (a *Controller) renderBotDisclosureButton(c *ui.Context, args botTimelineRowArgs, key, toggle string, open bool, show, hide string) {
	label := show
	if open {
		label = hide
	}
	btn := ui.ButtonBase(c.Key(key)).Padding(2, 7).Radius(6).Background(args.P.Hover).Label(label).Shrink(0)
	btn.Children(func() {
		ui.Text(c, label).FontSize(a.Host.ScaledDocFont(11)).TextColor(args.Tones.Secondary).SingleLine()
	})
	sv := args.Sv
	btn.OnClick(func() {
		sv.toggleBotWork(toggle)
		c.Services().Invalidate()
	})
}

// renderBotReportSessionChips links the sessions a report is about.
func (a *Controller) renderBotReportSessionChips(c *ui.Context, args botTimelineRowArgs, key string, ids []string) {
	ownerSID, _ := kit.SplitServerEntityID(args.Session.ID)
	ui.Row(c.Key("bot-report-links-" + key)).FillWidth().MinWidth(0).Gap(6).Wrap().Children(func() {
		for i, raw := range ids {
			target := kit.QualifyServerEntityID(ownerSID, raw)
			title := raw
			if sess, ok := a.AgentFindSessionAny(target); ok {
				title = kit.FirstNonEmptyString(strings.TrimSpace(citation.PromptDisplayText(sess.Title)), raw)
			}
			chip := ui.ButtonBase(c.Key("bot-report-link-"+key+"-"+strconv.Itoa(i))).Padding(3, 8).Radius(7).
				Background(args.P.Hover).Label(title).Tooltip(title).MaxWidth(260)
			chip.Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
					kit.AgentSideChatIcon.DrawView(c, 11, args.Tones.Tertiary, 0, true)
					ui.Text(c, title).FontSize(a.Host.ScaledDocFont(11.5)).TextColor(args.Tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0)
				})
			})
			blockID := args.BlockID
			chip.OnClick(func() {
				a.BindWorkspaceSession(target, blockID)
				c.Services().Invalidate()
			})
		}
	})
}

func (a *Controller) renderBotQuietRow(c *ui.Context, args botTimelineRowArgs) {
	tones, tx, it := args.Tones, args.Tx, args.Item
	if len(it.Folded) == 0 {
		return
	}
	first := it.Folded[0]
	now := c.Now()
	text := tx.BotQuietOnceFmt(FormatAgentSentTime(first.CompletedAtMs, now))
	if n := len(it.Folded); n > 1 {
		text = tx.BotQuietManyFmt(strconv.Itoa(n), FormatAgentSentTime(it.StartedAtMs, now), FormatAgentSentTime(it.CompletedAtMs, now))
	}
	key := agentchat.ItemKey(it)
	toggle := botQuietKey(first)
	open := args.Sv.Disclosures.BotWork[toggle]
	ui.Row(c.Key("bot-quiet-"+key)).FillWidth().MinWidth(0).Padding(3, 4).Gap(8).AlignItems(ui.Center).
		Label(text).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(tones.Tertiary.Alpha(0.7)).Shrink(0)
		ui.Text(c, text).FontSize(a.Host.ScaledDocFont(12)).FontFeatures("tnum").TextColor(tones.Tertiary).
			SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		a.renderBotDisclosureButton(c, args, "bot-quiet-toggle-"+key, toggle, open, tx.BotQuietShowEach(), tx.BotQuietCollapse())
	})
}
