package chat

import (
	"slices"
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
	// botAutoStartSource opens a turn the bot started on its own. A routine's
	// name stands above what the bot says; a check-in draws nothing.
	botAutoStartSource = "bot_auto_start"
	// botLiveRunSource is all a running routine or check-in shows of its work.
	botLiveRunSource = "bot_live_run"
	// botOfferSource is something the bot offers, with its buttons.
	botOfferSource = "bot_offer_card"
	// botCardSource is how the card about one action ended.
	botCardSource = "bot_card_row"
)

// isBotTimelineRow reports a row the bot chat projection made to head its own
// display turn: work the bot started itself is not part of the turn before
// it, so the earlier turn keeps its footer and duration. The card of an
// action stays in the turn that wanted it.
func isBotTimelineRow(it *AgentRenderItem) bool {
	if it == nil {
		return false
	}
	switch it.Source {
	case botAutoStartSource, botLiveRunSource, botOfferSource, botConnectSource, botDraftSource, botSecretSource, botDeviceSource,
		botHandoverSource:
		return true
	}
	return false
}

// isBotHello reports the hidden prompt of a new primary bot's first turn. It
// never shows: the bot's own hello is the first message in its chat.
func isBotHello(it *AgentRenderItem) bool {
	return it != nil && it.Kind == agentproto.TurnItemKindNotification && it.Source == agentproto.TurnItemSourceBotHello
}

// dropBotHelloWork removes the hidden hello prompt and, once the hello turn
// has settled, the work behind it, so the hello reads as a message and not
// as steps. While the turn runs its work stays, so the chat shows the bot
// at work.
func dropBotHelloWork(items []*AgentRenderItem, activeTurnID string) []*AgentRenderItem {
	i := slices.IndexFunc(items, isBotHello)
	if i < 0 {
		return items
	}
	hello := items[i].TurnID
	settled := hello != activeTurnID
	out := make([]*AgentRenderItem, 0, len(items))
	for _, it := range items {
		work := it != nil && it.TurnID == hello && it.Kind != "user" && !isBotAnswer(it) && botEvent(it) == ""
		if !isBotHello(it) && !(settled && work) {
			out = append(out, it)
		}
	}
	return out
}

// withoutKongsNotes leaves out what Kong told the bot in the middle of a turn.
// Antigravity lists it as a message, and the user would seem to have written it.
func withoutKongsNotes(items []*AgentRenderItem) []*AgentRenderItem {
	note := func(it *AgentRenderItem) bool {
		return it != nil && it.Kind == "user" && IsInternalSchedulerHandoffPrompt(it.Text)
	}
	if !slices.ContainsFunc(items, note) {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), note)
}

// isBotAnswer reports a message the bot wrote to the user.
func isBotAnswer(it *AgentRenderItem) bool {
	return it.Kind == "assistant" && it.Phase != "commentary"
}

// isBotAside reports a message of the user that was answered beside the turn.
func isBotAside(it *AgentRenderItem) bool {
	return it.Kind == "user" && it.Source == agentproto.TurnItemSourceBotAside
}

// botEvent returns the kind of a bot timeline event, or "" for anything else.
func botEvent(it *AgentRenderItem) string {
	if it == nil || it.Kind != "scheduler_event" || it.SchedulerEvent == nil || it.SchedulerEvent.Module != agentproto.SchedulerModuleBot {
		return ""
	}
	return it.SchedulerEvent.EventKind
}

// isBotChatTool reports a tool call whose result the chat shows in its own
// way: a report decides what shows, and an offer is a card.
func isBotChatTool(it *AgentRenderItem) bool {
	if it == nil || it.Kind != "mcp_tool" {
		return false
	}
	name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName)
	return ok && (name == agentproto.CtrlMCPToolBotSay || name == agentproto.CtrlMCPToolBotOffer)
}

// botAutoTurn is a turn a routine or a check-in started.
type botAutoTurn struct {
	start  *AgentRenderItem
	answer *AgentRenderItem           // the last thing the bot said in it
	report *agentproto.BotEventDetail // how it ended, nil when the turn has none
	joined bool                       // the user wrote into it
	spoke  bool                       // the bot had answered before the user wrote
}

// projectBotTurns turns a bot's chat into a conversation. What started a turn
// the bot began on its own never shows. While that turn runs it is one row, a
// quiet one then disappears, and the others read as messages of the bot with
// their work folded. From the message on that the user writes into such a
// turn, everything shows as in any chat; what the turn did before shows only
// when the bot had said something. Offers show as cards after the turn that
// made them. How the card about an action ended shows where it happened, in a
// quiet turn as well, and before the answer once the turn has ended.
func projectBotTurns(items []*AgentRenderItem, activeTurnID string) []*AgentRenderItem {
	items = quietBotGoOns(dropBotHelloWork(withoutKongsNotes(items), activeTurnID))
	autos := map[string]*botAutoTurn{}
	cards := newestBotCards(items)
	found := false
	for _, it := range items {
		switch {
		case it == nil:
		case isBotAutoStart(it):
			autos[it.TurnID] = &botAutoTurn{start: it}
		case isBotAside(it):
			found = true
		case it.Kind == "user" && autos[it.TurnID] != nil:
			autos[it.TurnID].joined = true
		case isBotAnswer(it) && autos[it.TurnID] != nil && !autos[it.TurnID].joined:
			autos[it.TurnID].spoke, autos[it.TurnID].answer = true, it
		case botEvent(it) == agentproto.BotEventReport && it.SchedulerEvent.Bot != nil:
			found = true
			if turn := autos[botReportTurnID(it)]; turn != nil {
				turn.report = it.SchedulerEvent.Bot
			}
		case botEvent(it) == agentproto.BotEventSideReply, botEvent(it) == agentproto.BotEventVoice, botEvent(it) == agentproto.BotEventOffer, botEvent(it) == agentproto.BotEventCard, slices.Contains(botCardEvents, botEvent(it)), isBotChatTool(it):
			found = true
		}
	}
	if !found && len(autos) == 0 {
		return items
	}
	out := make([]*AgentRenderItem, 0, len(items))
	var offers, voices []*AgentRenderItem
	offersTurn := ""
	flushOffers := func() {
		out = append(out, offers...)
		offers = nil
	}
	joined := map[string]bool{}
	opened := map[string]bool{}
	for _, it := range items {
		if it == nil || isBotChatTool(it) {
			continue
		}
		if it.TurnID != "" && it.TurnID != offersTurn {
			flushOffers()
		}
		if slices.Contains(botCardEvents, botEvent(it)) {
			if card := botAppCard(it, cards); card != nil {
				offers, offersTurn = append(offers, card), it.TurnID
			}
			continue
		}
		switch botEvent(it) {
		case agentproto.BotEventReport:
			if msg := botReportMessage(it); msg != nil && msg.TurnID != activeTurnID {
				if autos[msg.TurnID] == nil {
					// Its turn is out of reach, as after New chat.
					out = append(out, botStartRow(it, msg.TurnID))
				}
				out = append(out, msg)
			}
			continue
		case agentproto.BotEventSideReply:
			// Said beside the turn, so it shows while the turn runs.
			if msg := botReportMessage(it); msg != nil {
				out = append(out, msg)
			}
			continue
		case agentproto.BotEventVoice:
			if row := botVoiceRow(it); row != nil {
				voices = append(voices, row)
			}
			continue
		case agentproto.BotEventOffer:
			if card := botOfferCard(it); card != nil {
				offers, offersTurn = append(offers, card), it.TurnID
			}
			continue
		case agentproto.BotEventCard:
			row := botCardRow(it)
			if row == nil {
				continue
			}
			if turn := autos[row.TurnID]; turn != nil && !opened[row.TurnID] && !joined[row.TurnID] {
				// Its turn shows nothing else so far, so the row needs an opening.
				opened[row.TurnID] = true
				out = append(out, botStartRow(turn.start, row.TurnID))
			}
			out = append(out, row)
			continue
		case "":
		default:
			// A divider such as New chat marks the chat itself.
			out = append(out, it)
			continue
		}
		turn := autos[it.TurnID]
		if turn != nil && isBotAside(it) {
			// Talk beside a turn the bot began itself, which stays as hidden as it was.
			if !opened[it.TurnID] && !joined[it.TurnID] {
				opened[it.TurnID] = true
				out = append(out, botStartRow(turn.start, it.TurnID))
			}
			out = append(out, it)
			continue
		}
		if turn == nil || joined[it.TurnID] {
			out = append(out, it)
			continue
		}
		if it.Kind == "user" {
			joined[it.TurnID] = true
			out = append(out, it)
			continue
		}
		running := it.TurnID == activeTurnID && activeTurnID != ""
		quiet := turn.report != nil && turn.report.Status == agentproto.BotReportQuiet
		switch {
		case running && it == turn.start && !turn.joined:
			opened[it.TurnID] = true
			out = append(out, botLiveRow(it))
		case running || quiet || turn.joined && !turn.spoke:
		case it == turn.start:
			opened[it.TurnID] = true
			out = append(out, botStartRow(it, it.TurnID))
		case turn.report != nil && turn.report.Text != "" && isBotAnswer(it):
			// The report carries the message, so what the bot wrote besides is work.
			note := *it
			note.Phase = "commentary"
			out = append(out, &note)
		case it == turn.answer && turn.report != nil && turn.report.SayingID != "":
			// The turn's own last message is what it said of its own accord.
			unasked := *it
			unasked.Unasked = turn.report
			out = append(out, &unasked)
		default:
			out = append(out, it)
		}
	}
	flushOffers()
	return voicesUnderAnswers(quoteBotAnswers(cardsBeforeAnswers(out, activeTurnID), activeTurnID), voices)
}

// maxAnswerQuote is how much of a message its answer quotes.
const maxAnswerQuote = 80

// quoteBotAnswers has the answer a turn ended with quote the user's message it
// is for, when something other than the turn's own came in between: talk on the
// side, or a card.
func quoteBotAnswers(items []*AgentRenderItem, activeTurnID string) []*AgentRenderItem {
	last := map[string]int{} // the answer each turn ended with
	for i, it := range items {
		if isBotAnswer(it) && !isBotBeside(it) && it.TurnID != activeTurnID {
			last[it.TurnID] = i
		}
	}
	asked, between := (*AgentRenderItem)(nil), false
	for i, it := range items {
		switch {
		case isBotAside(it):
			between = true
		case it.Kind == "user":
			asked, between = it, false
		case isBotBeside(it):
			between = true
		case between && asked != nil && asked.TurnID == it.TurnID && isBotAnswer(it) && last[it.TurnID] == i:
			quoting := *it
			quoting.Quote = agentproto.TruncateRunes(strings.Join(strings.Fields(citation.PromptDisplayText(asked.Text)), " "), maxAnswerQuote)
			items[i] = &quoting
		}
	}
	return items
}

// isBotBeside reports what stands in the chat as a message or a card of its own
// and is none of the turn it stands in.
func isBotBeside(it *AgentRenderItem) bool {
	return strings.HasPrefix(it.ID, botMessageID) || it.Source == botCardSource || isBotTimelineRow(it) && it.Source != botAutoStartSource && it.Source != botLiveRunSource
}

// botMessageID begins the ID of a message that is no part of a turn's own.
const botMessageID = "bot-message-"

// cardsBeforeAnswers moves the card rows of ended turns down to the next
// answer, so that a row does not split the folded work of a turn in two.
func cardsBeforeAnswers(items []*AgentRenderItem, activeTurnID string) []*AgentRenderItem {
	out := make([]*AgentRenderItem, 0, len(items))
	var held []*AgentRenderItem
	for _, it := range items {
		if len(held) > 0 && (it.TurnID != held[0].TurnID || it.Kind == "user" || isBotAnswer(it)) {
			out = append(out, held...)
			held = nil
		}
		if it.Source == botCardSource && (activeTurnID == "" || it.TurnID != activeTurnID) {
			held = append(held, it)
			continue
		}
		out = append(out, it)
	}
	return append(out, held...)
}

func botReportTurnID(it *AgentRenderItem) string {
	return strings.TrimSpace(kit.FirstNonEmptyString(it.SchedulerEvent.TargetTurnID, it.TurnID))
}

// quietBotGoOns takes the messages out that Kong sent for the user when an
// answer on a card let the bot go on. The card already shows the answer.
func quietBotGoOns(items []*AgentRenderItem) []*AgentRenderItem {
	goesOn := func(it *AgentRenderItem) bool {
		return it != nil && it.Kind == "user" && agentproto.IsBotAskID(it.ClientMessageID)
	}
	if !slices.ContainsFunc(items, goesOn) {
		return items
	}
	out := slices.Clone(items)
	for i, it := range out {
		if !goesOn(it) {
			continue
		}
		row := botStartRow(it, it.TurnID)
		row.SentAtMs = it.SentAtMs
		out[i] = row
	}
	return out
}

// botStartRow opens a turn the bot started, so it does not join the turn
// before it. A routine's turn keeps the routine's name.
func botStartRow(from *AgentRenderItem, turnID string) *AgentRenderItem {
	row := &AgentRenderItem{
		ID: "bot-start-" + agentchat.ItemKey(from), TurnID: turnID, Kind: agentproto.TurnItemKindNotification,
		Source: botAutoStartSource, Status: "completed", Completed: true, StartedAtMs: from.StartedAtMs,
	}
	if from.Source == agentproto.TurnItemSourceBotRoutine {
		row.Text = from.Text
	}
	return row
}

func botLiveRow(start *AgentRenderItem) *AgentRenderItem {
	row := botStartRow(start, start.TurnID)
	row.Source, row.Status, row.Completed = botLiveRunSource, "running", false
	return row
}

// botReportMessage is the message a report carries, nil when the turn's own
// last message is the one to show, or none.
func botReportMessage(it *AgentRenderItem) *AgentRenderItem {
	d := it.SchedulerEvent.Bot
	if d == nil || d.Status == agentproto.BotReportQuiet || strings.TrimSpace(d.Text) == "" {
		return nil
	}
	msg := &AgentRenderItem{
		ID: botMessageID + agentchat.ItemKey(it), TurnID: botReportTurnID(it), Kind: "assistant", Text: d.Text,
		Status: "completed", Completed: true, CompletedAtMs: it.SchedulerEvent.CreatedAtMs,
	}
	msg.Quote = d.Quote
	if d.SayingID != "" {
		msg.Unasked = d
	}
	return msg
}

func botOfferCard(it *AgentRenderItem) *AgentRenderItem {
	if it.SchedulerEvent.Bot == nil || it.SchedulerEvent.Bot.Offer == nil {
		return nil
	}
	return &AgentRenderItem{
		ID: "bot-offer-" + it.SchedulerEvent.Bot.Offer.ID, TurnID: it.TurnID, Kind: agentproto.TurnItemKindNotification,
		Source: botOfferSource, Status: "completed", Completed: true, SchedulerEvent: it.SchedulerEvent,
	}
}

func botCardRow(it *AgentRenderItem) *AgentRenderItem {
	if it.SchedulerEvent.Bot == nil || it.SchedulerEvent.Bot.Card == nil {
		return nil
	}
	return &AgentRenderItem{
		ID: "bot-card-" + agentchat.ItemKey(it), TurnID: botReportTurnID(it), Kind: agentproto.TurnItemKindNotification,
		Source: botCardSource, Status: "completed", Completed: true, SchedulerEvent: it.SchedulerEvent,
	}
}

type botTimelineRowArgs struct {
	T       *ui.Theme
	P       kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	Session agentproto.Session
	Item    *AgentRenderItem
}

// renderBotTimelineRow draws the rows the bot chat projection produced and
// reports whether the item was one.
func (a *Controller) renderBotTimelineRow(c *ui.Context, args botTimelineRowArgs) bool {
	switch args.Item.Source {
	case botOfferSource:
		a.renderBotOffer(c, args)
	case botConnectSource:
		a.renderBotConnect(c, args)
	case botDraftSource:
		a.renderBotDraft(c, args)
	case botSecretSource:
		a.renderBotSecret(c, args)
	case botDeviceSource:
		a.renderBotDevice(c, args)
	case botHandoverSource:
		a.renderBotHandover(c, args)
	default:
		return false
	}
	return true
}

// botOfferState is an offer as it stands now. The event in the chat keeps how
// it was when the bot made it, so an offer the bot no longer keeps is over.
func botOfferState(e agentchat.BotEntry, o agentproto.BotOffer) string {
	if i := slices.IndexFunc(e.Offers, func(have agentproto.BotOffer) bool { return have.ID == o.ID }); i >= 0 {
		return e.Offers[i].State
	}
	return ""
}
