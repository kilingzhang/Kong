package chat

import (
	"strconv"
	"strings"
	"time"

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
	// botLiveRunSource is the one row a running routine shows instead of its work.
	botLiveRunSource = "bot_live_run"
)

// Live row steps, from the newest work item of a running routine.
const (
	botLiveStepWorking = iota
	botLiveStepThinking
	botLiveStepReading
	botLiveStepCommand
	botLiveStepReporting
)

// botQuietKey names the disclosure that shows a quiet run's reports one by one.
func botQuietKey(first *AgentRenderItem) string { return "quiet:" + first.TurnID }

// isBotTimelineRow reports a report card or quiet row. Each one heads its
// own display turn: a routine run is not part of the turn before it, so the
// earlier turn keeps its footer and duration.
func isBotTimelineRow(it *AgentRenderItem) bool {
	return it != nil && (it.Source == botReportCardSource || it.Source == botQuietRunSource || it.Source == botLiveRunSource)
}

// isBotHello reports the hidden prompt of a new assistant's first turn. It
// never shows: the bot's own hello is the first message in its chat.
func isBotHello(it *AgentRenderItem) bool {
	return it != nil && it.Kind == agentproto.TurnItemKindNotification && it.Source == agentproto.TurnItemSourceBotHello
}

// dropBotHelloWork removes the hidden hello prompt and, once the hello turn
// has settled, the work behind it, so the hello reads as a message and not
// as steps (OpenClaw's bootstrap and Hermes Agent's onboarding never narrate
// their tools). While the turn runs its work stays, so the chat shows the bot
// at work.
func dropBotHelloWork(items []*AgentRenderItem, activeTurnID string) []*AgentRenderItem {
	var hello string
	for _, it := range items {
		if isBotHello(it) {
			hello = it.TurnID
			break
		}
	}
	if hello == "" {
		return items
	}
	settled := hello != activeTurnID
	out := make([]*AgentRenderItem, 0, len(items))
	for _, it := range items {
		switch {
		case isBotHello(it):
		case settled && it.TurnID == hello && !botTalkItem(it, true):
		default:
			out = append(out, it)
		}
	}
	return out
}

func isBotReportEvent(it *AgentRenderItem) bool {
	return it != nil && it.Kind == "scheduler_event" && it.SchedulerEvent != nil && it.SchedulerEvent.Bot != nil &&
		it.SchedulerEvent.Module == agentproto.SchedulerModuleBot && it.SchedulerEvent.EventKind == agentproto.BotEventReport
}

// isBotChatMarker reports whether it is a bot event that marks the chat, such
// as the New chat divider, rather than a report.
func isBotChatMarker(it *AgentRenderItem) bool {
	return it != nil && it.Kind == "scheduler_event" && it.SchedulerEvent != nil &&
		it.SchedulerEvent.Module == agentproto.SchedulerModuleBot && it.SchedulerEvent.EventKind != agentproto.BotEventReport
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

// botTalkItem reports whether a routine turn item is part of the
// conversation: a message the user steered into the routine, or a reply the
// bot wrote after one. Those stay in the chat while the routine's work folds.
func botTalkItem(it *AgentRenderItem, steered bool) bool {
	if it.Kind == "user" {
		return true
	}
	return steered && it.Kind == "assistant" && it.Phase != "commentary"
}

// projectBotReports drops the hello's prompt and settled work, and folds
// every reported turn of a bot chat under its report: the routine row and the work collapse
// into one report card, and "Show work" (open[turnID]) brings the work back
// under the card. Consecutive "nothing"
// reports then merge into one quiet row. The raw bot_report tool call never
// shows, because the card already says what it reported. Messages the user
// steered into a routine, and the replies after them, stay in the chat.
func projectBotReports(items []*AgentRenderItem, open map[string]bool, activeTurnID string) []*AgentRenderItem {
	items = dropBotHelloWork(items, activeTurnID)
	reports := make(map[string]*AgentRenderItem)
	toolCalls := false
	var live *AgentRenderItem
	for _, it := range items {
		switch {
		case isBotReportEvent(it):
			if tid := botReportTurnID(it); tid != "" && tid != activeTurnID {
				reports[tid] = it
			}
		case isBotReportToolCall(it):
			toolCalls = true
		case activeTurnID != "" && it.TurnID == activeTurnID && isBotRoutineStart(it):
			live = it
		}
	}
	if len(reports) == 0 && !toolCalls && live == nil {
		return items
	}
	out := make([]*AgentRenderItem, 0, len(items))
	emitted := make(map[string]bool, len(reports))
	steered := make(map[string]bool)
	var liveRow *AgentRenderItem
	for _, it := range items {
		if it == nil {
			continue
		}
		if it.Kind == "user" && it.TurnID != "" {
			steered[it.TurnID] = true
		}
		if live != nil && it.TurnID == activeTurnID {
			// A running routine shows one row; Show work lists its work under it.
			if liveRow == nil {
				liveRow = botLiveRow(live)
				out = append(out, liveRow)
			}
			if it == live {
				continue
			}
			if isBotReportToolCall(it) {
				liveRow.Status = agentproto.SubagentStatusRunning
				liveRow.Query = "report"
				continue
			}
			if botTalkItem(it, steered[it.TurnID]) {
				out = append(out, it)
				continue
			}
			liveRow.Folded = append(liveRow.Folded, it)
			if open[activeTurnID] {
				out = append(out, it)
			}
			continue
		}
		if isBotReportToolCall(it) {
			continue
		}
		if isBotChatMarker(it) {
			// A divider such as New chat marks the chat itself, never a
			// report's work, whichever turn it was filed under.
			out = append(out, it)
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
		if (open[tid] || botTalkItem(it, steered[tid])) && !isBotReportEvent(it) && it.Source != agentproto.TurnItemSourceBotRoutine {
			out = append(out, it)
		}
	}
	return mergeBotQuietRuns(out, open)
}

// botToolSessionRead is the control tool a routine reads a session with.
const botToolSessionRead = "session_read"

func firstNonZeroMs(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

// botLiveRow is the row a running routine shows: its title, the step it is
// on, and how long it has run. Folded collects the turn's work so far.
func botLiveRow(routine *AgentRenderItem) *AgentRenderItem {
	return &AgentRenderItem{
		ID:          "bot-live-" + routine.TurnID,
		TurnID:      routine.TurnID,
		Kind:        agentproto.TurnItemKindNotification,
		Source:      botLiveRunSource,
		Status:      agentproto.SubagentStatusRunning,
		Text:        routine.Text,
		StartedAtMs: firstNonZeroMs(routine.StartedAtMs, routine.SentAtMs, routine.CompletedAtMs),
	}
}

// botLiveStep names what a running routine is doing from its newest work,
// and how many sessions it has read.
func botLiveStep(row *AgentRenderItem) (step, sessionsRead int) {
	read := map[string]bool{}
	for _, it := range row.Folded {
		if name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName); ok && it.Kind == "mcp_tool" && name == botToolSessionRead {
			read[kit.FirstNonEmptyString(strings.TrimSpace(it.Query), it.ID)] = true
		}
	}
	if row.Query == "report" {
		return botLiveStepReporting, len(read)
	}
	for i := len(row.Folded) - 1; i >= 0; i-- {
		it := row.Folded[i]
		switch it.Kind {
		case "mcp_tool":
			if name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName); ok && strings.HasPrefix(name, "session_") {
				return botLiveStepReading, max(1, len(read))
			}
			return botLiveStepWorking, len(read)
		case "command":
			return botLiveStepCommand, len(read)
		case "thought", "commentary":
			return botLiveStepThinking, len(read)
		case "assistant":
			return botLiveStepWorking, len(read)
		}
	}
	return botLiveStepThinking, len(read)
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
	case botLiveRunSource:
		a.renderBotLiveRow(c, args)
		return true
	}
	return false
}

// renderBotLiveRow shows a running routine as one line: a loader, the
// routine, the step it is on in plain words, the elapsed time, and Show work.
// botLiveLabel is what a live row says: the routine's title and its step.
func botLiveLabel(tx locales.Messages, it *AgentRenderItem) string {
	title := strings.TrimSpace(citation.PromptDisplayText(it.Text))
	step, read := botLiveStep(it)
	var stepText string
	switch step {
	case botLiveStepReading:
		stepText = tx.BotsLiveReading(read)
	case botLiveStepCommand:
		stepText = tx.BotsLiveCommand()
	case botLiveStepReporting:
		stepText = tx.BotsLiveReporting()
	case botLiveStepThinking:
		stepText = tx.BotsLiveThinking()
	default:
		stepText = tx.BotsLiveWorking()
	}
	if title == "" {
		return stepText
	}
	return title + " · " + stepText
}

// BotChatLiveLabel returns what the bot chat's live row says while a routine
// runs there, such as "Morning brief · Running a command", so Activity can
// show the same words. ok is false when no routine is running in the chat,
// or the chat has not been loaded.
func (a *Controller) BotChatLiveLabel(tx locales.Messages, sessionID string) (label string, ok bool) {
	row := botChatLiveRow(a.State.Sessions[sessionID])
	if row == nil {
		return "", false
	}
	return botLiveLabel(tx, row), true
}

// botChatLiveRow builds the live row of the routine running in a bot chat,
// with the work it has done so far, or returns nil when none runs.
func botChatLiveRow(sv *SessionView) *AgentRenderItem {
	if sv == nil || sv.ActiveTurnID == "" {
		return nil
	}
	// The active turn is at the end of the timeline; walk back to its start.
	var turn []*AgentRenderItem
	var live *AgentRenderItem
	inTurn := false
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil || it.TurnID != sv.ActiveTurnID {
			if inTurn && it != nil && it.TurnID != "" {
				break // past the turn: a user turn has no routine row
			}
			continue
		}
		inTurn = true
		if isBotRoutineStart(it) {
			live = it
			break
		}
		turn = append(turn, it)
	}
	if live == nil {
		return nil
	}
	row := botLiveRow(live)
	for i := len(turn) - 1; i >= 0; i-- {
		if isBotReportToolCall(turn[i]) {
			row.Query = "report"
		} else {
			row.Folded = append(row.Folded, turn[i])
		}
	}
	return row
}

func (a *Controller) renderBotLiveRow(c *ui.Context, args botTimelineRowArgs) {
	t, p, tones, tx, it := args.T, args.P, args.Tones, args.Tx, args.Item
	key := agentchat.ItemKey(it)
	label := botLiveLabel(tx, it)
	elapsed := ""
	if it.StartedAtMs > 0 {
		ms := c.Now().UnixMilli() - it.StartedAtMs
		elapsed = FormatAgentWorkDuration(max(ms, 1000))
		c.After(time.Second)
	}
	open := args.Sv.Disclosures.BotWork[it.TurnID]
	colors := kit.SidebarSessionStatusColors(t.Dark)
	small := a.Host.ScaledDocFont(12)
	ui.Row(c.Key("bot-live-"+key)).FillWidth().MinWidth(0).Padding(7, 8, 7, 12).Gap(9).AlignItems(ui.Center).
		Radius(10).Border(0.5, tones.CardBorder).Background(tones.CardBg.Alpha(0.5)).Label(label).Children(func() {
		ui.Box(c).Size(14, 14).Center().Shrink(0).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 11, t.Dark, kit.SidebarStatusSpritePalette(colors.Running), a.Host.AgentMotionDisabled(c))
		})
		ui.Text(c, label).FontSize(small).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		if elapsed != "" {
			ui.Text(c, elapsed).FontSize(small).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
		}
		a.renderBotDisclosureButton(c, args, "bot-live-work-"+key, it.TurnID, open, tx.BotReportShowWork(), tx.BotReportHideWork())
	})
	_ = p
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

func botChatSuggestions(tx locales.Messages) []sideChatSuggestion {
	return []sideChatSuggestion{
		{id: "needs-me", prompt: tx.BotsSuggestNeedsMe()},
		{id: "ci", prompt: tx.BotsSuggestCI()},
		{id: "tests", prompt: tx.BotsSuggestTests()},
	}
}

// botChatPastFirstRun reports whether the first-run suggestions are done
// with: the user has written in the bot chat, or it has more history than is
// loaded, so it is no longer new.
func botChatPastFirstRun(sv *SessionView) bool {
	if sv.Truncated {
		return true
	}
	for _, it := range sv.Items {
		if it != nil && it.Kind == "user" {
			return true
		}
	}
	return false
}

// renderBotChatSuggestions offers things to say until the user first writes
// in the bot chat: under the face and a hint when the chat is empty, and
// under the routine runs once it is not. They wait while a turn runs, since
// a click then would steer the routine.
type botChatSuggestionsArgs struct {
	Session agentproto.Session
	View    *SessionView
	Block   *kit.UIBlock
	Pane    *PaneView
	// Empty is true when the chat has no items yet.
	Empty bool
}

func (a *Controller) renderBotChatSuggestions(c *ui.Context, p kit.Palette, tones kit.AgentTones, args botChatSuggestionsArgs) {
	tx := a.Host.Tx(c)
	sess, sv, blk, pv, empty := args.Session, args.View, args.Block, args.Pane, args.Empty
	working := sv.ActiveTurnID != "" || sess.HasActiveWork()
	if !empty && (working || botChatPastFirstRun(sv)) {
		return
	}
	touch := kit.UsesTouchControls(c)
	disableMotion := a.Host.AgentMotionDisabled(c)
	// No suggestions while the bot works, as during its hello.
	showChips := sideChatComposerEmpty(pv) && !working
	t := c.Theme()
	pad := float32(16)
	if empty {
		pad = 40
	}
	ui.Column(c.Key("bot-chat-suggestions-"+sess.ID)).FillWidth().Padding(pad, 18, 18, 18).Gap(9).AlignItems(ui.Center).Children(func() {
		if empty {
			ui.Box(c).Size(44, 44).Radius(11).Center().Background(tones.CardBg).Border(0.5, tones.CardBorder).Children(func() {
				seed := uint64(0)
				if e, ok := a.Host.Bots().FindByChat(sess.ID); ok {
					seed = e.AvatarSeed
				}
				kit.RenderPixelBotAvatar(c, seed, 30, t.Dark, p, false)
			})
			ui.Text(c, tx.BotsEmptyChatHint()).FontSize(13.5).TextColor(tones.Secondary).TextAlign(ui.Center).MaxWidth(320)
		}
		if showChips {
			ui.Column(c.Key("bot-chat-suggestion-list-"+blk.ID)).FillWidth().MaxWidth(320).Gap(6).Padding(6, 0, 0, 0).Children(func() {
				for _, s := range botChatSuggestions(tx) {
					a.renderSideChatSuggestion(c, p, tones, disableMotion, touch, blk.ID, s)
				}
			})
		}
	})
}
