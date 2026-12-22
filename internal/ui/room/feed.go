package room

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// rowKind is how a conversation row looks.
type rowKind int

const (
	// rowPerson is the person's message, on the right.
	rowPerson rowKind = iota
	// rowMember is a member's message, with its logo and name.
	rowMember
	// rowSystem is a quiet line in the middle: joins, tasks taken, merges.
	rowSystem
	// rowWarn is a line in the middle that needs a look: trouble, conflicts.
	rowWarn
	// rowStep is a member's step on its task, a small line under its name.
	rowStep
	// rowTaskDone is a member finishing a task: its result and checks.
	rowTaskDone
	// rowQuestion is a member asking the person about a task.
	rowQuestion
	// rowFinished is a conclusion of the room, with the answers it stands
	// for and the rest of its round folded under it.
	rowFinished
	// rowRound is an earlier round folded into one line: the person's
	// question and the first line of its conclusion.
	rowRound
)

// feedRow is one row of the room's conversation.
type feedRow struct {
	kind   rowKind
	seq    int64
	atMs   int64
	author string
	text   string
	// to is who a message is for: a member id, or the person; all marks
	// the person's word to every member, and said the person's word to the
	// room rather than an answer or the goal.
	to   string
	all  bool
	said bool
	// members is how many members the room had when the person said it.
	members int
	task    string
	files   []agentproto.RoomFile
	// take marks a task taken, so takes in a row share one line; added
	// counts the tasks a line of added tasks names; review marks Kong
	// asking a member to review the whole.
	take   bool
	added  int
	review bool
	// answers are the members' answers a conclusion stands for, and work
	// the rest of its round; both fold under it. last marks the room's
	// latest conclusion, which carries the room's checks and changes.
	answers, work []feedRow
	last          bool
	// inner is a folded round as it shows once opened; summary is its
	// conclusion's first line, and tasks the number of tasks it worked on.
	inner   []feedRow
	summary string
	tasks   int
}

// names gives the display name of a record's author or a member id.
type names struct {
	e  *agentchat.RoomEntry
	tx locales.Messages
}

func (n names) of(id string) string {
	switch id {
	case agentproto.RoomAuthorPerson:
		return n.tx.RoomYou()
	case agentproto.RoomAuthorKong, "":
		return "Kong"
	}
	if m, ok := n.e.Member(id); ok && m.Name != "" {
		return m.Name
	}
	return id
}

func (n names) task(id string) string {
	if t, ok := n.e.Task(id); ok && strings.TrimSpace(t.Title) != "" {
		return taskTitle(n.tx, n.e, t)
	}
	return id
}

// taskTitle is a task's title as the person reads it. Kong names the tasks of
// a hive where each member answers alone after the member, in English; they
// read as that member's answer in the person's language.
func taskTitle(tx locales.Messages, e *agentchat.RoomEntry, t agentproto.RoomTask) string {
	if e.Mode == agentproto.RoomModeEach && t.For != "" {
		if m, ok := e.Member(t.For); ok && t.Title == m.Name+"'s answer" {
			return tx.RoomEachAnswerFmt(m.Name)
		}
	}
	return t.Title
}

func joinNames(tx locales.Messages, list []string) string {
	switch len(list) {
	case 0:
		return ""
	case 1:
		return list[0]
	}
	return tx.RoomNamesAndFmt(strings.Join(list[:len(list)-1], tx.RoomNamesSep()), list[len(list)-1])
}

// buildChatFeed turns a room's records into its conversation, for a room
// that grew out of one of the person's chats (fromChat) or was started fresh.
// Runs of joins and of added tasks fold into one line; merges and checks show
// on the card of the task they belong to, not as rows of their own.
func buildChatFeed(e *agentchat.RoomEntry, tx locales.Messages, fromChat bool) []feedRow {
	n := names{e: e, tx: tx}
	var rows []feedRow
	// inRoom is how many members the room had at each record, for the line
	// under a word to everyone.
	inRoom := 0
	var joined []string
	var joinedRow *feedRow
	flushJoined := func() {
		if joinedRow != nil {
			joinedRow.text = tx.RoomJoinedFmt(joinNames(tx, joined))
			rows = append(rows, *joinedRow)
		}
		joined, joinedRow = nil, nil
	}
	var added []string
	var addedRow *feedRow
	flushAdded := func() {
		if addedRow != nil {
			addedRow.text = tx.RoomTasksAddedFmt(n.of(addedRow.author), strings.Join(added, " · "))
			addedRow.added = len(added)
			rows = append(rows, *addedRow)
		}
		added, addedRow = nil, nil
	}
	// A room that grew out of a chat has that chat's agent as its first
	// member: it was there already, so it does not join.
	homeJoined := e.Home == "" || !fromChat
	sys := func(rec agentproto.RoomRecord, kind rowKind, text string) {
		rows = append(rows, feedRow{kind: kind, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author, text: text})
	}
	for _, rec := range e.Records {
		// Where each member answers alone, Kong hands everybody their own
		// task at the start; saying so is noise.
		if e.Mode == agentproto.RoomModeEach && rec.Author == agentproto.RoomAuthorKong &&
			(rec.Kind == agentproto.RoomRecordTaskAdd || (rec.Kind == agentproto.RoomRecordTask && rec.Task != nil && rec.Task.Action == agentproto.RoomTaskGive)) {
			continue
		}
		if rec.Kind != agentproto.RoomRecordMember {
			flushJoined()
		}
		if rec.Kind != agentproto.RoomRecordTaskAdd || (addedRow != nil && addedRow.author != rec.Author) {
			flushAdded()
		}
		switch rec.Kind {
		case agentproto.RoomRecordOpen:
			if rec.Open == nil {
				continue
			}
			kind := rowMember
			if rec.Author == agentproto.RoomAuthorPerson {
				kind = rowPerson
			}
			rows = append(rows, feedRow{kind: kind, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author, text: rec.Open.Goal})
		case agentproto.RoomRecordMember:
			if rec.Member == nil {
				continue
			}
			inRoom++
			if !homeJoined {
				homeJoined = true
				continue
			}
			if joinedRow == nil {
				joinedRow = &feedRow{kind: rowSystem, seq: rec.Seq, atMs: rec.AtMs, author: agentproto.RoomAuthorKong}
			}
			joined = append(joined, rec.Member.Name)
		case agentproto.RoomRecordMemberLeft:
			if rec.MemberLeft == nil {
				continue
			}
			inRoom--
			text := tx.RoomLeftFmt(n.of(rec.MemberLeft.Member))
			if why := strings.TrimSpace(rec.MemberLeft.Why); why != "" {
				text = tx.RoomLeftWhyFmt(n.of(rec.MemberLeft.Member), why)
			}
			sys(rec, rowSystem, text)
		case agentproto.RoomRecordSay:
			if rec.Say == nil || rec.Say.Opening {
				continue
			}
			kind := rowMember
			switch rec.Author {
			case agentproto.RoomAuthorPerson:
				kind = rowPerson
			case agentproto.RoomAuthorKong:
				kind = rowSystem
			}
			rows = append(rows, feedRow{kind: kind, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author, text: rec.Say.Text, to: rec.Say.To, all: rec.Say.All,
				said: kind == rowPerson, members: inRoom, task: rec.Say.Task, files: rec.Say.Files})
		case agentproto.RoomRecordTaskAdd:
			if rec.TaskAdd == nil {
				continue
			}
			if addedRow == nil {
				addedRow = &feedRow{kind: rowSystem, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author}
			}
			added = append(added, rec.TaskAdd.Title)
		case agentproto.RoomRecordTask:
			if rec.Task == nil {
				continue
			}
			rows = appendTaskRow(rows, n, rec)
		case agentproto.RoomRecordConflict:
			if rec.Conflict == nil {
				continue
			}
			sys(rec, rowWarn, tx.RoomConflictFmt(n.task(rec.Conflict.Task), strings.Join(rec.Conflict.Files, ", ")))
		case agentproto.RoomRecordPause:
			if rec.Pause == nil {
				continue
			}
			switch {
			case !rec.Pause.On:
				sys(rec, rowSystem, tx.RoomResumed())
			case strings.TrimSpace(rec.Pause.Why) != "":
				sys(rec, rowWarn, tx.RoomPausedWhyFmt(rec.Pause.Why))
			case rec.Pause.By == agentproto.RoomAuthorPerson:
				sys(rec, rowSystem, tx.RoomPausedByYou())
			default:
				sys(rec, rowSystem, tx.RoomPausedByFmt(n.of(rec.Pause.By)))
			}
		case agentproto.RoomRecordTrouble:
			if rec.Trouble == nil {
				continue
			}
			if rec.Trouble.Clear {
				sys(rec, rowSystem, tx.RoomTroubleClearFmt(n.of(rec.Trouble.Member)))
			} else {
				sys(rec, rowWarn, tx.RoomTroubleFmt(n.of(rec.Trouble.Member), strings.TrimSpace(rec.Trouble.Why)))
			}
		case agentproto.RoomRecordReview:
			if rec.Review == nil {
				continue
			}
			text := tx.RoomReviewFmt(n.of(rec.Review.Reviewer))
			if e.Mode == agentproto.RoomModeEach {
				text = tx.RoomEachReviewFmt(n.of(rec.Review.Reviewer))
			}
			sys(rec, rowSystem, text)
			rows[len(rows)-1].review = true
		case agentproto.RoomRecordFinished:
			if rec.Finished == nil {
				continue
			}
			if rec.Finished.Ended {
				sys(rec, rowSystem, tx.RoomEndedLine())
				continue
			}
			rows = append(rows, feedRow{kind: rowFinished, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author, text: rec.Finished.Conclusion})
		}
	}
	flushJoined()
	flushAdded()
	if e.Mode == agentproto.RoomModeEach {
		// Where each member answers alone, a task is only the place for one
		// answer: its result reads as that member's answer, so the
		// conclusion gathers it with the others.
		for i := range rows {
			switch rows[i].kind {
			case rowTaskDone:
				rows[i].kind, rows[i].task = rowMember, ""
			case rowStep:
				rows[i].task = ""
			}
		}
	}
	return rows
}

// appendTaskRow adds the row of one change to a task.
func appendTaskRow(rows []feedRow, n names, rec agentproto.RoomRecord) []feedRow {
	tx := n.tx
	ch := rec.Task
	title := n.task(ch.Task)
	row := feedRow{kind: rowSystem, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author, task: ch.Task}
	switch ch.Action {
	case agentproto.RoomTaskTake:
		row.text, row.take = tx.RoomTookFmt(n.of(rec.Author), title), true
		// Takes in a row share one line.
		if last := len(rows) - 1; last >= 0 && rows[last].take {
			rows[last].text += tx.RoomNamesSep() + row.text
			return rows
		}
	case agentproto.RoomTaskGive:
		row.text = tx.RoomGaveFmt(title, n.of(ch.Member))
	case agentproto.RoomTaskStep:
		step := strings.TrimSpace(ch.Step)
		if step == "" && len(ch.Steps) > 0 {
			return rows
		}
		row.kind, row.text = rowStep, step
	case agentproto.RoomTaskFinish:
		row.kind, row.text = rowTaskDone, ch.Result
	case agentproto.RoomTaskDrop:
		row.kind = rowWarn
		row.text = tx.RoomDroppedFmt(n.of(rec.Author), title)
		if why := strings.TrimSpace(ch.Reason); why != "" {
			row.text = tx.RoomDroppedWhyFmt(n.of(rec.Author), title, why)
		}
	case agentproto.RoomTaskAsk:
		row.kind, row.text = rowQuestion, ch.Question
	case agentproto.RoomTaskAnswer:
		row.kind, row.text, row.to = rowPerson, ch.Answer, ""
	case agentproto.RoomTaskWait:
		row.kind = rowWarn
		row.text = tx.RoomWaitsFmt(title)
		if why := strings.TrimSpace(ch.Reason); why != "" {
			row.text = tx.RoomWaitsWhyFmt(title, why)
		}
	case agentproto.RoomTaskNote:
		if strings.TrimSpace(ch.Note) == "" {
			return rows
		}
		// A note is a compact line, so Markdown marks would show as typed.
		row.text = n.of(rec.Author) + " · " + strings.TrimSpace(kit.MarkdownMarks.Replace(ch.Note))
	default:
		return rows
	}
	if strings.TrimSpace(row.text) == "" && row.kind != rowTaskDone {
		return rows
	}
	return append(rows, row)
}
