package room

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// rowKind is how a conversation row looks.
type rowKind int

const (
	// rowPerson is the person's message, on the right.
	rowPerson rowKind = iota
	// rowMember is a member's message, beside its character.
	rowMember
	// rowTaskDone is a member finishing a task: its result and checks.
	rowTaskDone
	// rowQuestion is a member asking the person about a task.
	rowQuestion
	// rowFinished is the last word of a job: the hive's conclusion.
	rowFinished
	// rowSystem is a quiet line in the middle: joins, tasks taken, pauses.
	rowSystem
	// rowWarn is a line in the middle that needs a look: trouble, conflicts.
	rowWarn
)

// feedRow is one row of the room's conversation.
type feedRow struct {
	kind   rowKind
	seq    int64
	atMs   int64
	author string
	text   string
	// to is who a message is for: a member id, or the person; all marks
	// the person's word to every member.
	to    string
	all   bool
	task  string
	files []agentproto.RoomFile
	// stands is what a line says is still so: a pause, a member's trouble or
	// a task that waits. While it is, the end of the chat says it instead.
	stands stands
	// last marks the latest conclusion, which carries the checks and changes.
	last bool
	// show is a message's Markdown with its mentions in bold, and with whom
	// it is for at its start when the words leave that out.
	show string
}

// stands names something that goes on until the person acts.
type stands struct {
	paused bool
	member string
	task   string
}

// bubble reports whether a row is something said, in a bubble.
func (r feedRow) bubble() bool { return r.kind != rowSystem && r.kind != rowWarn }

// names gives the display name of a record's author or a member id.
type names struct {
	e  func() *agentchat.RoomEntry
	tx locales.Messages
}

func (n names) of(id string) string {
	switch id {
	case agentproto.RoomAuthorPerson:
		return n.tx.RoomYou()
	case agentproto.RoomAuthorKong, "":
		return "Kong"
	}
	if m, ok := n.e().Member(id); ok && m.Name != "" {
		return m.Name
	}
	return id
}

func (n names) task(id string) string {
	if t, ok := n.e().Task(id); ok && strings.TrimSpace(t.Title) != "" {
		return taskTitle(n.tx, n.e(), t)
	}
	return id
}

// quoted is a task's name as it stands in a sentence.
func (n names) quoted(id string) string { return n.tx.RoomTaskQuoteFmt(n.task(id)) }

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

// taskNews is what happened to one task in a run of such news.
type taskNews struct {
	verb  string
	who   string
	tasks []string
}

// taskRun gathers the news about tasks between two messages into one line, so
// planning and picking up work never crowd out what people say.
type taskRun struct {
	row  *feedRow
	news []taskNews
}

// tell adds one task's news. What a later word already says is left out: a
// member that starts a task has added it or been given it.
func (t *taskRun) tell(rec agentproto.RoomRecord, verb, who, task string) {
	if t.row == nil {
		t.row = &feedRow{kind: rowSystem, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author}
	}
	for i := range t.news {
		n := &t.news[i]
		n.tasks = slices.DeleteFunc(n.tasks, func(id string) bool { return id == task })
	}
	t.news = slices.DeleteFunc(t.news, func(n taskNews) bool { return len(n.tasks) == 0 })
	if last := len(t.news) - 1; last >= 0 && t.news[last].verb == verb && t.news[last].who == who {
		t.news[last].tasks = append(t.news[last].tasks, task)
		return
	}
	t.news = append(t.news, taskNews{verb: verb, who: who, tasks: []string{task}})
}

// line says the run in words.
func (t *taskRun) line(n names) string {
	tx := n.tx
	parts := make([]string, 0, len(t.news))
	for _, one := range t.news {
		if one.verb == taskAdded && len(one.tasks) > 1 {
			parts = append(parts, closeUp(tx.RoomTasksAddedFmt(n.of(one.who), len(one.tasks)), n.of(one.who)))
			continue
		}
		titles := make([]string, 0, len(one.tasks))
		for _, id := range one.tasks {
			titles = append(titles, n.quoted(id))
		}
		list := joinNames(tx, titles)
		switch one.verb {
		case taskAdded:
			parts = append(parts, closeUp(tx.RoomTaskAddedFmt(n.of(one.who), list), n.of(one.who)))
		case agentproto.RoomTaskGive:
			parts = append(parts, tx.RoomGaveFmt(list, n.of(one.who)))
		default:
			parts = append(parts, tx.RoomTookFmt(n.of(one.who), list))
		}
	}
	return strings.Join(parts, " · ")
}

// taskAdded is the news of a task put on the list.
const taskAdded = "add"

// feedBuild puts a room's conversation together, record by record.
type feedBuild struct {
	n    names
	rows []feedRow
	// each marks a room where each member answers alone.
	each bool
	// joined is the line of members that joined in a row, and run the line of
	// news about tasks: they end where somebody speaks.
	joined    []string
	joinedRow *feedRow
	run       taskRun
	// homeJoined says the chat's own agent is accounted for.
	homeJoined bool
	// stuck is what the conversation says keeps a member from going on. It is
	// tried again whenever the person speaks, and says the same only once.
	stuck map[string]string
}

func (b *feedBuild) flush() {
	if b.joinedRow != nil {
		b.joinedRow.text = b.n.tx.RoomJoinedFmt(joinNames(b.n.tx, b.joined))
		b.rows = append(b.rows, *b.joinedRow)
		b.joined, b.joinedRow = nil, nil
	}
	if b.run.row != nil {
		b.run.row.text = b.run.line(b.n)
		b.rows = append(b.rows, *b.run.row)
		b.run = taskRun{}
	}
}

func (b *feedBuild) add(row feedRow) {
	b.flush()
	b.rows = append(b.rows, row)
}

func (b *feedBuild) line(rec agentproto.RoomRecord, kind rowKind, text string, still stands) {
	b.add(feedRow{kind: kind, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author, text: text, stands: still})
}

// tell adds news about a task to the running line. Where each member answers
// alone, a task is only the place for one answer: who has which is noise.
func (b *feedBuild) tell(rec agentproto.RoomRecord, verb, who, task string) {
	if b.each {
		return
	}
	if b.run.row == nil {
		b.flush()
	}
	b.run.tell(rec, verb, who, task)
}

// buildChatFeed turns a room's records into its conversation, for a room
// that grew out of one of the person's chats (fromChat) or was started fresh.
// Everything somebody said is a message; runs of joins and of news about tasks
// fold into one line. Steps show at the end of the chat while they go on, and
// merges and checks on the message of the task they belong to.
func buildChatFeed(e *agentchat.RoomEntry, tx locales.Messages, fromChat bool) []feedRow {
	// A room that grew out of a chat has that chat's agent as its first
	// member: it was there already, so it does not join.
	b := &feedBuild{n: names{e: live.Just(e), tx: tx}, each: e.Mode == agentproto.RoomModeEach, homeJoined: e.Home == "" || !fromChat, stuck: map[string]string{}}
	for _, rec := range e.Records {
		if rec.Trouble == nil {
			delete(b.stuck, rec.Author)
		}
		switch {
		case rec.Open != nil || rec.Say != nil || rec.Finished != nil:
			b.words(rec)
		case rec.Member != nil || rec.MemberLeft != nil:
			b.comings(rec)
		case rec.TaskAdd != nil:
			b.tell(rec, taskAdded, rec.Author, rec.TaskAdd.ID)
		case rec.Task != nil:
			b.taskChange(rec)
		default:
			b.event(rec)
		}
	}
	b.flush()
	rows := b.rows
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].kind == rowFinished {
			rows[i].last = true
			break
		}
	}
	for i := range rows {
		if rows[i].bubble() {
			rows[i].show = shownText(b.n, rows, i)
		}
	}
	return rows
}

// words adds what somebody said: the goal, a message, or a conclusion.
func (b *feedBuild) words(rec agentproto.RoomRecord) {
	row := feedRow{kind: rowMember, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author}
	switch rec.Author {
	case agentproto.RoomAuthorPerson:
		row.kind = rowPerson
	case agentproto.RoomAuthorKong:
		row.kind = rowSystem
	}
	switch {
	case rec.Open != nil:
		row.text = rec.Open.Goal
	case rec.Say != nil:
		// The opening message repeats the goal already shown.
		if rec.Say.Opening {
			return
		}
		row.text, row.to, row.all, row.task, row.files = rec.Say.Text, rec.Say.To, rec.Say.All, rec.Say.Task, rec.Say.Files
	case rec.Finished.Ended:
		b.line(rec, rowSystem, b.n.tx.RoomEndedLine(), stands{})
		return
	default:
		row.kind, row.text = rowFinished, rec.Finished.Conclusion
	}
	b.add(row)
}

// comings adds who joined and who left.
func (b *feedBuild) comings(rec agentproto.RoomRecord) {
	tx := b.n.tx
	if left := rec.MemberLeft; left != nil {
		text := tx.RoomLeftFmt(b.n.of(left.Member))
		if kind, _ := agentproto.ParseRoomWhy(left.Why); kind == agentproto.RoomWhyRemoved {
			text = tx.RoomYouRemovedFmt(b.n.of(left.Member))
		} else if why := strings.TrimSpace(left.Why); why != "" {
			text = tx.RoomLeftWhyFmt(b.n.of(left.Member), b.n.why(why))
		}
		b.line(rec, rowSystem, text, stands{})
		return
	}
	if !b.homeJoined {
		b.homeJoined = true
		return
	}
	if b.joinedRow == nil {
		b.flush()
		b.joinedRow = &feedRow{kind: rowSystem, seq: rec.Seq, atMs: rec.AtMs, author: agentproto.RoomAuthorKong}
	}
	b.joined = append(b.joined, rec.Member.Name)
}

// taskChange adds what happened to a task.
func (b *feedBuild) taskChange(rec agentproto.RoomRecord) {
	switch ch := rec.Task; ch.Action {
	case agentproto.RoomTaskTake:
		b.tell(rec, ch.Action, rec.Author, ch.Task)
	case agentproto.RoomTaskGive:
		b.tell(rec, ch.Action, ch.Member, ch.Task)
	default:
		row, ok := taskRow(b.n, rec)
		if !ok {
			return
		}
		if b.each && row.kind == rowTaskDone {
			// The result reads as that member's answer.
			if row.text == "" {
				return
			}
			row.kind, row.task = rowMember, ""
		}
		b.add(row)
	}
}

// event adds what happened to the room itself.
func (b *feedBuild) event(rec agentproto.RoomRecord) {
	n, tx := b.n, b.n.tx
	switch {
	case rec.Conflict != nil:
		b.line(rec, rowWarn, tx.RoomConflictFmt(n.quoted(rec.Conflict.Task), strings.Join(rec.Conflict.Files, ", ")), stands{})
	case rec.Pause != nil:
		switch {
		case !rec.Pause.On:
			b.line(rec, rowSystem, tx.RoomResumed(), stands{})
		case strings.TrimSpace(rec.Pause.Why) != "":
			b.line(rec, rowWarn, tx.RoomPausedWhyFmt(n.why(rec.Pause.Why)), stands{paused: true})
		case rec.Pause.By == agentproto.RoomAuthorPerson:
			b.line(rec, rowSystem, tx.RoomPausedByYou(), stands{paused: true})
		default:
			b.line(rec, rowSystem, tx.RoomPausedByFmt(n.of(rec.Pause.By)), stands{paused: true})
		}
	case rec.Trouble != nil:
		member, why := rec.Trouble.Member, n.why(rec.Trouble.Why)
		if rec.Trouble.Clear {
			delete(b.stuck, member)
			b.line(rec, rowSystem, tx.RoomTroubleClearFmt(n.of(member)), stands{})
			return
		}
		if b.stuck[member] == why {
			return
		}
		b.stuck[member] = why
		b.line(rec, rowWarn, tx.RoomTroubleFmt(n.of(member), why), stands{member: member})
	case rec.Review != nil:
		text := tx.RoomReviewFmt(n.of(rec.Review.Reviewer))
		if b.each {
			text = tx.RoomEachReviewFmt(n.of(rec.Review.Reviewer))
		}
		b.line(rec, rowSystem, text, stands{})
	case rec.Brought != nil && rec.Brought.Commit != "":
		b.line(rec, rowSystem, tx.RoomBroughtIntoFmt(n.e().BaseBranch, len(rec.Brought.Files)), stands{})
	}
}

// shownText is what row i's bubble says, as Markdown.
func shownText(n names, rows []feedRow, i int) string {
	r := rows[i]
	text := keepLines(boldMentions(n.tx, r.text, n.e().Members), r.kind == rowPerson)
	to := ""
	switch {
	case r.all:
		if !namesEveryone(n.tx, r.text) {
			to = n.tx.RoomCardEveryone()
		}
	case r.kind == rowPerson && r.task != "":
		// An answer right under its question needs no name.
		if t, ok := n.e().Task(r.task); ok && t.Holder != "" && (i == 0 || rows[i-1].kind != rowQuestion || rows[i-1].task != r.task) {
			to = n.of(t.Holder)
		}
	case r.to != "" && r.to != agentproto.RoomAuthorPerson:
		if !slices.Contains(agentproto.MentionedMembers(r.text, n.e().Members), r.to) {
			to = n.of(r.to)
		}
	}
	if to == "" {
		return text
	}
	sep := " "
	if kit.StartsMarkdownBlock(text) {
		sep = "\n\n"
	}
	return "**@" + to + "**" + sep + text
}

// taskRow is the row of one change to a task, for the changes that have one of
// their own.
func taskRow(n names, rec agentproto.RoomRecord) (feedRow, bool) {
	tx := n.tx
	ch := rec.Task
	title := n.quoted(ch.Task)
	row := feedRow{kind: rowWarn, seq: rec.Seq, atMs: rec.AtMs, author: rec.Author, task: ch.Task}
	switch ch.Action {
	case agentproto.RoomTaskFinish:
		row.kind, row.text = rowTaskDone, strings.TrimSpace(ch.Result)
		return row, true
	case agentproto.RoomTaskDrop:
		row.text = tx.RoomDroppedFmt(n.of(rec.Author), title)
		if why := strings.TrimSpace(ch.Reason); why != "" {
			row.text = tx.RoomDroppedWhyFmt(n.of(rec.Author), title, n.why(why))
		}
	case agentproto.RoomTaskAsk:
		row.kind, row.text = rowQuestion, ch.Question
	case agentproto.RoomTaskAnswer:
		row.kind, row.text = rowPerson, ch.Answer
	case agentproto.RoomTaskWait:
		row.stands = stands{task: ch.Task}
		row.text = tx.RoomWaitsFmt(title)
		if why := strings.TrimSpace(ch.Reason); why != "" {
			row.text = tx.RoomWaitsWhyFmt(title, n.why(why))
		}
	case agentproto.RoomTaskNote:
		note := strings.TrimSpace(kit.MarkdownMarks.Replace(n.why(ch.Note)))
		if note == "" {
			return row, false
		}
		// A note is a compact line, so Markdown marks would show as typed.
		row.kind, row.text = rowSystem, n.of(rec.Author)+" · "+note
	default:
		return row, false
	}
	return row, strings.TrimSpace(row.text) != ""
}
