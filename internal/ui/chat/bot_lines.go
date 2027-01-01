package chat

import (
	"math"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// The chat with a bot reads like a messenger: what the two said as bubbles,
// cards for what needs the user, and short lines for what the bot did in
// between. This file tells the lines of a turn, and bot_chat.go draws them.

type botLineKind uint8

const (
	botLineBot   botLineKind = iota // a bubble of the bot
	botLineUser                     // a bubble of the user
	botLineEvent                    // a short line in the middle
	botLineCard                     // something for the user to answer
	botLineMade                     // something the bot made to look at
)

// botPart is what a line shows.
type botPart uint8

const (
	botPartTime    botPart = iota // when what follows was said
	botPartEarlier                // steps that are not loaded
	botPartNote                   // words in the middle
	botPartAct                    // something the bot did
	botPartSays                   // a message of the bot
	botPartSaid                   // a message of the user
	botPartPlain                  // words in a bubble that are no message
	botPartRow                    // a card of the chat's projection
	botPartRich                   // a step that shows something
	botPartPhoto
	botPartVoice
	botPartRoom
)

// botLineKey names a line in a turn. Counted by kind, a bubble stays the same
// one when a line for what the bot did comes in before it.
type botLineKey struct {
	Turn string
	Kind botLineKind
	Nth  int
}

// botLine is one thing in the chat.
type botLine struct {
	Key  botLineKey
	Part botPart
	// Name tells what it shows from anything else.
	Name string
	Item *AgentRenderItem
	// Text is what it says, or the emoji the bot put on what the user said.
	Text  string
	AtMs  int64
	Act   botAct
	Voice agentproto.BotSpoken
	Room  openedRoom
	// After and Before say that the same speaker has a bubble right above and
	// right under it, and First that it begins what one speaker says.
	After, Before, First bool
	// Gap is the room above it.
	Gap float32
}

func (l botLine) speaker() botLineKind {
	if l.Key.Kind == botLineMade {
		return botLineBot
	}
	return l.Key.Kind
}

// botTurnAt is a turn of the chat.
type botTurnAt struct {
	Key  string
	Turn []AgentTurnSegment
	// Prev is the turn before it, and Latest says that none follows.
	Prev   []AgentTurnSegment
	Latest bool
	// Seen gathers the questions whose answers stand in the turn.
	Seen map[string]bool
}

// botTurn lays out one turn of the chat.
type botTurn struct {
	chatPane
	at    botTurnAt
	lines []botLine
	// worked is true from the first step of the turn on. What the bot says
	// before it, such as "On it", is said to the user; later notes are work.
	worked bool
	// asked is true for a turn the user started.
	asked bool
	// routine is the line with the name of the routine that began the turn, -1
	// for none. What it looked at is behind that line.
	routine int
	// folder holds the bot's own files.
	folder string
	// pats are the double taps on the bot's face that have no line yet, and
	// name is whose face it is.
	pats []int64
	name string
	// said is what the bot said last, nil once the user wrote after it.
	said *AgentRenderItem
}

// botLines are the lines of a turn of a bot's chat.
func (cp chatPane) botLines(at botTurnAt) []botLine {
	b := &botTurn{chatPane: cp, at: at, routine: -1}
	turn, sv := at.Turn, cp.Sv
	if e, ok := cp.Host.Bots().FindByChat(cp.sid()); ok {
		b.folder = e.Folder
		b.pats, b.name = patsAfter(e.Pats, botTurnEnd(sv, at.Prev)), e.Name
		if len(at.Prev) == 0 {
			// Older ones belong to what is not loaded.
			b.pats = patsAfter(e.Pats, botTurnTime(sv, turn))
		}
	}
	if ms := botTurnTime(sv, turn); ms > 0 && kit.ChatTimeShows(botTurnTime(sv, at.Prev), ms) {
		b.add(botLineEvent, botLine{Part: botPartTime, Name: "time", AtMs: ms})
	}
	if len(turn) > 0 && sv.OlderPull.EarlierSteps[turn[0].TurnID] != nil {
		b.add(botLineEvent, botLine{Part: botPartEarlier, Name: turn[0].TurnID})
	}
	for i, seg := range turn {
		b.patted(botTurnTime(sv, turn[i:i+1]))
		b.segment(seg, turn[i+1:])
	}
	if at.Latest && sv.Interrupted {
		b.event("stopped-"+cp.sid(), botAct{icon: kit.AgentStopIcon, text: cp.Tx.BotsStopped()})
	}
	if at.Latest {
		b.patted(math.MaxInt64)
	}
	b.place()
	return b.lines
}

func (b *botTurn) add(kind botLineKind, l botLine) {
	l.Key = botLineKey{Turn: b.at.Key, Kind: kind}
	b.lines = append(b.lines, l)
}

// place tells each line where it stands among the others.
func (b *botTurn) place() {
	nth := map[botLineKind]int{}
	spoke := botSpokeLast(b.at.Prev) // who said the line above
	for i := range b.lines {
		l := &b.lines[i]
		kind := l.Key.Kind
		nth[kind]++
		l.Key.Nth = nth[kind]
		l.After = i > 0 && b.lines[i-1].Key.Kind == kind
		l.Before = i+1 < len(b.lines) && b.lines[i+1].Key.Kind == kind
		l.First, spoke = l.speaker() != spoke, l.speaker()
		switch {
		case i == 0:
		case l.After && (kind == botLineBot || kind == botLineUser):
			l.Gap = kit.BotBubbleGap
		default:
			l.Gap = kit.BotTurnGap
		}
	}
}

// botSpokeLast is who said the last thing in a turn: the bot, the user, or
// neither, with a card or a line for what happened.
func botSpokeLast(turn []AgentTurnSegment) botLineKind {
	if len(turn) == 0 {
		return botLineEvent
	}
	switch seg := turn[len(turn)-1]; {
	case seg.UserItem != nil && !IsInternalSchedulerHandoffPrompt(seg.UserItem.Text):
		return botLineUser
	case seg.AnswerItem != nil && agentSegmentAnswerReady(seg.AnswerItem):
		return botLineBot
	case isBotTimelineRow(seg.NotificationItem) && seg.NotificationItem.Source != botAutoStartSource && seg.NotificationItem.Source != botLiveRunSource:
		return botLineCard
	}
	return botLineEvent
}

// segment lays out one part of the turn. then is what follows it.
func (b *botTurn) segment(seg AgentTurnSegment, then []AgentTurnSegment) {
	switch {
	case seg.UserItem != nil:
		if it := seg.UserItem; !IsInternalSchedulerHandoffPrompt(it.Text) {
			b.asked, b.said = true, nil
			emoji := ""
			if !isBotAside(it) { // what the turn goes on to do is not about it
				emoji = botReaction(then, b.folder)
			}
			b.add(botLineUser, botLine{Part: botPartSaid, Name: agentchat.ItemKey(it), Item: it, Text: emoji})
		}
		return
	case seg.CompactionItem != nil:
		return
	case seg.NotificationItem != nil:
		b.notice(seg.NotificationItem)
		return
	}
	answered := seg.AnswerItem != nil && agentSegmentAnswerReady(seg.AnswerItem)
	b.work(seg.TraceItems, answered || !seg.IsActive)
	// Like somebody texting, it sends each message whole.
	if answered && !(seg.IsActive && agentTurnItemRunning(seg.AnswerItem)) {
		b.says(seg.AnswerItem)
	}
}

// notice lays out a row the projection of the chat made.
func (b *botTurn) notice(it *AgentRenderItem) {
	switch it.Source {
	case botAutoStartSource, botLiveRunSource:
		if name := FirstSingleLine(it.Text); name != "" {
			b.event("routine-"+it.ID, botAct{icon: kit.ClockIcon, text: name})
			b.routine = len(b.lines) - 1
		}
	case agentproto.TurnItemSourceBotHello:
	case botVoiceSource:
		b.voice(it.ID, *it.SchedulerEvent.Bot.Voice)
	case botCardSource:
		row := botRow{b.chatPane, it}
		if icon, outcome := row.outcome(); outcome != "" {
			b.event("card-"+it.ID, row.act(icon, outcome))
		}
	case botOfferSource, botConnectSource, botDraftSource, botSecretSource, botDeviceSource, botHandoverSource:
		b.add(botLineCard, botLine{Part: botPartRow, Name: agentchat.ItemKey(it), Item: it})
	}
}

// work lays out one stretch of work: what the bot said before it began, what it
// changed, what is worth a look, and one line for the rest.
func (b *botTurn) work(items []*AgentRenderItem, ended bool) {
	var steps []*AgentRenderItem
	flush := func(ended bool) {
		for _, act := range botActs(b.Tx, b.Root, b.folder, steps, ended) {
			if act.quiet && b.routine >= 0 {
				routine := &b.lines[b.routine].Act
				routine.steps = append(routine.steps, act.steps...)
				continue
			}
			b.event(act.key, act)
		}
		steps = nil
	}
	shows := func(it *AgentRenderItem, l botLine) {
		flush(true)
		b.worked = true
		l.Name = agentchat.ItemKey(it)
		b.add(botLineMade, l)
	}
	for _, it := range items {
		switch {
		case it == nil, isBotHook(it):
		case botEvent(it) != "":
			flush(true)
			switch botEvent(it) {
			case agentproto.BotEventNewChat:
				b.event(agentchat.ItemKey(it), botAct{icon: kit.RefreshIcon, text: b.Tx.BotsStartedOver()})
			case agentproto.BotEventChatRecreated:
				b.event(agentchat.ItemKey(it), botAct{icon: kit.RefreshIcon, text: b.Tx.BotsChatRecreated()})
			}
		case it.Kind == agentproto.TurnItemKindAnsweredInput:
			flush(true)
			markAnsweredInputItemSeen(b.at.Seen, it)
			b.answered(it)
		case it.Kind == agentproto.TurnItemKindSessionProposal && botRichItem(it): // for the user to answer
			flush(true)
			b.worked = true
			b.add(botLineCard, botLine{Part: botPartRich, Name: agentchat.ItemKey(it), Item: it})
		case botRichItem(it):
			shows(it, botLine{Part: botPartRich, Item: it})
		case botPhotoPath(it) != "":
			shows(it, botLine{Part: botPartPhoto, Item: it})
		case botSpoken(it) != nil:
			flush(true)
			b.worked = true
			b.voice(agentchat.ItemKey(it), *botSpoken(it))
		case botOpenedRoom(it):
			flush(true)
			b.worked = true
			opened, _ := botRoomOpened(it)
			b.add(botLineCard, botLine{Part: botPartRoom, Name: opened.ID, Room: opened})
		case agentIsToolTraceItem(it):
			b.worked = true
			steps = append(steps, it)
		case b.asked && !b.worked && (it.Kind == "commentary" || it.Kind == "assistant") && it.Completed && strings.TrimSpace(it.Text) != "":
			b.says(it)
		}
	}
	flush(ended)
}

func (b *botTurn) says(it *AgentRenderItem) {
	if b.said != nil && b.said.TurnID == it.TurnID && agentproto.RepeatsReply(b.said.Text, it.Text) {
		return // a quick answer beside the turn said so already
	}
	b.said = it
	b.add(botLineBot, botLine{Part: botPartSays, Name: agentchat.ItemKey(it), Item: it})
}

func (b *botTurn) event(key string, act botAct) {
	b.add(botLineEvent, botLine{Part: botPartAct, Name: key, Act: act})
}

func (b *botTurn) voice(key string, spoken agentproto.BotSpoken) {
	b.add(botLineBot, botLine{Part: botPartVoice, Name: key, Voice: spoken})
}

// answered lays out a question the bot asked and what the user chose.
func (b *botTurn) answered(it *AgentRenderItem) {
	if it.AnsweredInput == nil {
		return
	}
	for _, q := range it.AnsweredInput.Questions {
		key := agentchat.ItemKey(it) + ":" + q.ID
		question, answer := strings.TrimSpace(q.Question), strings.Join(it.AnsweredInput.Answers[q.ID], b.Tx.ListSeparator())
		if q.IsSecret && answer != "" {
			answer = "••••••"
		}
		if question != "" {
			b.add(botLineBot, botLine{Part: botPartPlain, Name: "asked-" + key, Text: question})
		}
		if answer != "" {
			b.add(botLineUser, botLine{Part: botPartPlain, Name: "answer-" + key, Text: answer})
		}
	}
}

// patted puts a line where the user patted the bot, up to a moment.
func (b *botTurn) patted(until int64) {
	for len(b.pats) > 0 && b.pats[0] <= until {
		b.add(botLineEvent, botLine{Part: botPartNote, Name: "pat", Text: b.Tx.BotsPatted(b.name)})
		b.pats = b.pats[1:]
	}
}

// patsAfter are the pats later than a moment.
func patsAfter(pats []int64, ms int64) []int64 {
	i := slices.IndexFunc(pats, func(p int64) bool { return p > ms })
	if ms <= 0 || i < 0 {
		return nil
	}
	return pats[i:]
}

// botTurnEnd is when the last thing in a turn was said or done.
func botTurnEnd(sv *SessionView, turn []AgentTurnSegment) int64 {
	for i := range turn {
		if ms := botTurnTime(sv, turn[len(turn)-1-i:len(turn)-i]); ms > 0 {
			return ms
		}
	}
	return 0
}

// botTurnTime is when a turn began, 0 when nothing in it tells.
func botTurnTime(sv *SessionView, turn []AgentTurnSegment) int64 {
	for _, seg := range turn {
		for _, it := range append([]*AgentRenderItem{seg.UserItem, seg.NotificationItem, seg.AnswerItem}, seg.TraceItems...) {
			if ms := botItemTime(sv, it); ms > 0 {
				return ms
			}
		}
	}
	return 0
}

// botItemTime is when something was said or done.
func botItemTime(sv *SessionView, it *AgentRenderItem) int64 {
	if it == nil {
		return 0
	}
	for _, ms := range []int64{it.SentAtMs, it.CompletedAtMs, it.StartedAtMs} {
		if ms > 0 {
			return ms
		}
	}
	if it.SchedulerEvent != nil && it.SchedulerEvent.CreatedAtMs > 0 {
		return it.SchedulerEvent.CreatedAtMs
	}
	if sv == nil || it.TurnID == "" {
		return 0
	}
	if ms := sv.Disclosures.TurnStartedAtMs[it.TurnID]; ms > 0 && it.Kind != "assistant" {
		return ms
	}
	return max(sv.Disclosures.TurnCompletedAtMs[it.TurnID], sv.Disclosures.TurnStartedAtMs[it.TurnID])
}
