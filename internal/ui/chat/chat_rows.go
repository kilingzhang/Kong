package chat

import (
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// The messages of a chat are one list. What a turn has, from the message of the
// user to the answer, is a row each, so that of a turn with hundreds of answers
// only those in view are made.

type chatRowKind uint8

const (
	// chatRowTop is what stands before the first turn, and chatRowEnd what comes
	// after the last one.
	chatRowTop chatRowKind = iota
	chatRowSegment
	chatRowBotLine
	// chatRowStopped says that the user stopped the last turn.
	chatRowStopped
	// chatRowAnswered are answers to questions that no turn shows.
	chatRowAnswered
	// chatRowUnsent is a message that waits to be sent.
	chatRowUnsent
	chatRowEnd
)

const outboxRowPrefix = "outbox-"

// chatRow is a row of the list.
type chatRow struct {
	Kind chatRowKind
	Key  string
	// Turn is the turn it is of, by its place, -1 for none.
	Turn int
	// Top and Foot are the room above and below it.
	Top, Foot float32
	// Seg is the part of the turn it shows, and Trace the key of the work in it,
	// with Sum. Works says that the work shows, and Answers that the answer does.
	Seg            AgentTurnSegment
	Trace          string
	Sum            AgentTurnTraceSummary
	Works, Answers bool
	// Latest is set in the last turn, and NoReply for work that ended without an
	// answer. Footer says that the answer is the last one of its turn, and Ended
	// that no other will follow.
	Latest, NoReply, Footer, Ended bool
	Line                           botLine
	// Unsent is the ID of a message that waits.
	Unsent string
}

// message is the key of the message the row shows, if it can be held at the top.
func (r chatRow) message() string {
	switch {
	case r.Kind == chatRowUnsent:
		return r.Key
	case r.Kind == chatRowSegment && isPinnableMessage(r.Seg.UserItem):
		return agentchat.ItemKey(r.Seg.UserItem)
	}
	return ""
}

// shows reports whether the row has the item named, by its ID or key.
func (r chatRow) shows(name string) bool {
	return holdsItem([]*AgentRenderItem{r.Seg.UserItem, r.Seg.CompactionItem, r.Seg.NotificationItem, r.Seg.AnswerItem, r.Line.Item}, name) ||
		holdsItem(r.Seg.TraceItems, name)
}

// texts are those of the row, for it to be copied with the rest of the chat
// while it is not made.
func (r chatRow) texts() []string {
	for _, it := range []*AgentRenderItem{r.Seg.UserItem, r.Seg.AnswerItem, r.Line.Item} {
		if it != nil && strings.TrimSpace(it.Text) != "" {
			return []string{citation.PromptDisplayText(it.Text)}
		}
	}
	return nil
}

// chatRows are the rows of a chat, and what else there is to know of them.
type chatRows struct {
	List []chatRow
	// Turns are the first rows of the turns, and Labels what each is about.
	Turns  []int
	Labels []string
	// Answered are the questions whose answers stand in the turns.
	Answered map[string]bool
	// Writes says that an answer is being written.
	Writes bool
}

const (
	chatTop       = float32(18) // the room over the first thing in a chat
	chatTurnGap   = float32(26)
	chatPartGap   = float32(10) // between what belongs to one turn
	chatAroundGap = float32(14) // between the turns and what stands around them
)

func (cp chatPane) turnGap() float32 {
	if cp.Bot {
		return kit.BotTurnGap
	}
	return chatTurnGap
}

func (cp chatPane) aroundGap() float32 {
	if cp.Bot {
		return kit.BotTurnGap // what stands after the turns is part of the same chat
	}
	return chatAroundGap
}

// activeTurn is the turn that is worked on. One that was just sent has no ID yet.
func (cp chatPane) activeTurn() string {
	sv := cp.Sv
	if sv.ActiveTurnID != "" || len(sv.Items) == 0 || cp.Sess().Status != "running" && sv.Status != "running" {
		return sv.ActiveTurnID
	}
	if last := sv.Items[len(sv.Items)-1]; last != nil && last.Kind == "user" && last.Phase != "steer" && last.Optimistic {
		return "__pending_turn__"
	}
	return ""
}

func (cp chatPane) turns() [][]AgentTurnSegment {
	return cp.Sv.CachedDisplayTurnsFor(cp.activeTurn(), cp.Sess().ResourceProtection)
}

// rowsOf lays out turns, and what stands around them.
func (cp chatPane) rowsOf(turns [][]AgentTurnSegment) chatRows {
	sess := cp.Sess()
	b := chatRowsOf{cp: cp, sess: sess, active: cp.activeTurn(), turnKeys: map[string]int{}, traceKeys: map[string]int{}}
	b.rows = chatRows{Answered: map[string]bool{}, Labels: cp.Sv.TurnCache.CachedTurnLabels, Writes: sess.Status == "running" || cp.Sv.Status == "running"}
	b.add(chatRow{Kind: chatRowTop, Key: "top", Turn: -1})
	for i, turn := range turns {
		b.turn(turns, i, turn)
	}
	around := cp.aroundGap()
	if !cp.Bot && len(turns) > 0 && cp.Sv.Interrupted && !b.stoppedAnswer {
		b.add(chatRow{Kind: chatRowStopped, Key: "stopped", Turn: len(turns) - 1, Top: chatPartGap})
	}
	for id, rec := range cp.Sv.Disclosures.AnsweredUserInputs {
		if rec.TurnID == "" && !b.rows.Answered[id] {
			b.add(chatRow{Kind: chatRowAnswered, Key: "answered", Turn: -1, Top: around})
			break
		}
	}
	for _, entry := range cp.Host.Outbox().EntriesForSession(sess.ID) {
		b.add(chatRow{Kind: chatRowUnsent, Key: outboxRowPrefix + entry.ID, Turn: -1, Top: around, Unsent: entry.ID})
	}
	b.add(chatRow{Kind: chatRowEnd, Key: "end", Turn: -1})
	return b.rows
}

// chatRowsOf goes through the turns of a chat.
type chatRowsOf struct {
	cp     chatPane
	sess   agentproto.Session
	active string
	rows   chatRows
	// turnKeys and traceKeys count what has the same name, for each to have one
	// of its own.
	turnKeys, traceKeys map[string]int
	segments            int
	// stoppedAnswer says that the last answer shows itself that it was stopped.
	stoppedAnswer bool
}

func (b *chatRowsOf) add(r chatRow) { b.rows.List = append(b.rows.List, r) }

func (b *chatRowsOf) turn(turns [][]AgentTurnSegment, i int, turn []AgentTurnSegment) {
	key := agentDisplayTurnKey(turn, i)
	n := b.turnKeys[key]
	if b.turnKeys[key]++; n > 0 {
		key += "-" + strconv.Itoa(n)
	}
	first, latest := len(b.rows.List), i == len(turns)-1
	b.rows.Turns = append(b.rows.Turns, first)
	if b.cp.Bot {
		b.botTurn(turns, i, botTurnAt{Key: key, Turn: turn, Latest: latest, Seen: b.rows.Answered})
	} else {
		b.segmentsOf(turn, i, latest)
	}
	if len(b.rows.List) == first || i == 0 {
		return
	}
	// A turn that is gone to stands as far below the top as the first one does.
	gap := b.cp.turnGap()
	b.rows.List[first].Top = min(gap, chatTop)
	b.rows.List[first-1].Foot += max(0, gap-chatTop)
}

func (b *chatRowsOf) botTurn(turns [][]AgentTurnSegment, i int, at botTurnAt) {
	if i > 0 {
		at.Prev = turns[i-1]
	}
	for _, line := range b.cp.botLines(at) {
		r := chatRow{Kind: chatRowBotLine, Key: "line-" + at.Key + "-" + strconv.Itoa(int(line.Key.Kind)) + "-" + strconv.Itoa(line.Key.Nth), Turn: i, Latest: at.Latest, Line: line}
		b.add(r)
	}
}

// segmentsOf has a row for each part of a turn that shows something.
func (b *chatRowsOf) segmentsOf(turn []AgentTurnSegment, i int, latest bool) {
	sv := b.cp.Sv
	terminal := AgentTerminalAnswerKey(turn)
	active := latest && (b.sess.HasActiveWork() || sv.Status == "running" && (sv.ActiveTurnID == "" || agentTurnContainsID(turn, sv.ActiveTurnID)))
	lastWork, replied, answered := -1, false, false
	for pos, seg := range turn {
		replied = replied || seg.AnswerItem != nil || seg.NotificationItem != nil && agentchat.IsRestrictedAnswerItem(seg.NotificationItem)
		if seg.UserItem == nil && seg.CompactionItem == nil && seg.NotificationItem == nil && !seg.IsPostAnswerTail {
			lastWork = pos
		}
	}
	noReply := !active && !replied &&
		!(latest && (sv.Interrupted || sv.TurnError != "" || sv.Status == "interrupted" || sv.Status == "error" || sv.Status == "running"))
	for pos, seg := range turn {
		at := b.segments
		b.segments++
		r := chatRow{Kind: chatRowSegment, Turn: i, Top: chatPartGap, Seg: seg, Latest: latest}
		if pos == 0 {
			r.Top = 0
		}
		switch {
		case seg.UserItem != nil:
			if seg.UserItem.Source != "workflow_script" && IsInternalSchedulerHandoffPrompt(seg.UserItem.Text) {
				continue
			}
			r.Key = "user-" + agentchat.ItemKey(seg.UserItem)
		case seg.CompactionItem != nil:
			r.Key = "compaction-" + agentchat.ItemKey(seg.CompactionItem)
		case seg.NotificationItem != nil:
			r.Key = "notice-" + agentchat.ItemKey(seg.NotificationItem)
		default:
			r.Trace = agentAllocateTraceKey(seg, at, b.traceKeys)
			r.Key = "reply-" + r.Trace
			r.Sum = sv.cachedTraceSummaryFor(r.Trace, seg, b.active)
			r.Works, r.Answers = r.Sum.Show, agentSegmentAnswerReady(seg.AnswerItem)
			b.rows.Writes = b.rows.Writes || r.Sum.AnyTraceRunning || seg.AnswerItem != nil && !r.Answers
			for _, it := range seg.TraceItems {
				if it != nil && it.Kind == agentproto.TurnItemKindAnsweredInput {
					markAnsweredInputItemSeen(b.rows.Answered, it)
				}
			}
			if !r.Works && !r.Answers {
				if seg.AnswerItem == nil {
					b.cp.recordAgentTurnSkippedDiag(b.sess.ID, sv, seg, at)
				}
				continue
			}
			if answered {
				r.Top += 8
			}
			r.NoReply = noReply && pos == lastWork
			if r.Answers {
				r.Footer = terminal != "" && agentchat.ItemKey(seg.AnswerItem) == terminal
				r.Ended = r.Footer && !active
				answered, b.stoppedAnswer = true, seg.AnswerItem.Status == "interrupted"
			}
		}
		b.add(r)
	}
}

// AgentDisplayTurnPreviewLabel is what a turn is about, in few words.
func AgentDisplayTurnPreviewLabel(turn []AgentTurnSegment) string {
	const most = 42
	for _, seg := range turn {
		if seg.UserItem == nil || IsInternalSchedulerHandoffPrompt(seg.UserItem.Text) {
			continue
		}
		line := []rune(FirstSingleLine(citation.PromptDisplayText(seg.UserItem.Text)))
		if len(line) > most {
			return string(line[:most]) + "…"
		}
		if len(line) > 0 {
			return string(line)
		}
	}
	return ""
}
