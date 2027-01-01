package room

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// toEveryone is the recipient that wakes every member: the person names
	// them all on purpose, since each spends a turn (docs/specs/hive.md 4.3).
	toEveryone = "everyone"
	// startsWithin is how long after a message its reader takes at most to
	// start working, and readsFor how long the first look at it takes.
	startsWithin = 20 * time.Second
	readsFor     = 2 * time.Minute
	// landsWithin is how long what the person said stands on its own once the
	// hive's computer has it, before its record is here.
	landsWithin = 8 * time.Second
)

// ---- Whom a message goes to ----

// lead is the member that leads the hive.
func (v *view) lead() (agentproto.RoomMember, bool) {
	m, ok := v.e().Member(v.e().Lead)
	return m, ok && !m.Left
}

// question is what a member waits for the person to answer: the question of
// its task, or with no task its last word to the person.
type question struct {
	m    agentproto.RoomMember
	task string
}

// questionsOpen are the questions that wait for the person, the latest last.
func (v *view) questionsOpen() []question {
	e := v.e()
	if !e.Live() {
		return nil
	}
	tasks := slices.DeleteFunc(slices.Clone(e.Tasks), func(t agentproto.RoomTask) bool { return !asks(t) })
	slices.SortStableFunc(tasks, func(a, b agentproto.RoomTask) int { return int(a.ChangedSeq - b.ChangedSeq) })
	var out []question
	for _, t := range tasks {
		if m, ok := e.Member(t.Holder); ok && !m.Left {
			out = append(out, question{m: m, task: t.ID})
		}
	}
	if m, ok := v.asked(); ok {
		out = append(out, question{m: m})
	}
	return out
}

// hearers is whom a message goes to.
type hearers struct {
	// to is what the hive is told: a member, everyone, or "" for the lead, and
	// task the task whose question the message answers.
	to, task string
	// who are the members it wakes. answers says that it answers one of them.
	who     []agentproto.RoomMember
	answers bool
	// standsIn says that it goes to the member that stands in for the lead.
	standsIn bool
}

// hears is whom text goes to: whoever it names, or whoever asked last, or the
// lead, or while the lead is stuck its stand-in.
func (v *view) hears(text string) hearers {
	if namesEveryone(v.tx, text) {
		return hearers{to: toEveryone, who: v.activeMembers()}
	}
	list := v.questionsOpen()
	if named := agentproto.MentionedMembers(text, v.e().Members); len(named) > 0 {
		h := hearers{to: named[0]}
		for _, id := range named {
			if m, ok := v.e().Member(id); ok {
				h.who = append(h.who, m)
			}
		}
		// Naming one member alone that asked something answers it.
		if len(named) == 1 {
			for _, q := range list {
				if q.m.ID == named[0] {
					h.task, h.answers = q.task, true
				}
			}
		}
		return h
	}
	if len(list) > 0 {
		q := list[len(list)-1]
		return hearers{to: q.m.ID, task: q.task, who: []agentproto.RoomMember{q.m}, answers: true}
	}
	if m, ok := v.e().Member(v.e().StandIn); ok {
		return hearers{to: m.ID, who: []agentproto.RoomMember{m}, standsIn: true}
	}
	if m, ok := v.lead(); ok {
		return hearers{who: []agentproto.RoomMember{m}}
	}
	return hearers{}
}

// talkTo starts a message to m: its name goes to the start of what the person
// is writing.
func (v *view) talkTo(m agentproto.RoomMember) {
	st := v.st
	st.composer.card, st.composer.focus, st.shown.tasks = false, true, false
	if !v.beside() {
		st.shown.details = false
	}
	if !slices.Contains(agentproto.MentionedMembers(st.composer.draft, v.e().Members), m.ID) {
		st.composer.write("@" + m.Name + " " + strings.TrimLeft(st.composer.draft, " "))
	}
}

// ---- Saying it ----

// sentWords is what the person said that the conversation does not have yet:
// it shows at once, at its end.
type sentWords struct {
	text string
	who  []string
	// after is the last record there was before it.
	after int64
	// taken says the hive's computer has it, since at.
	taken bool
	at    time.Time
}

// send says what is in the composer, or runs it as a goal of the lead's chat.
func (v *view) send() {
	st := v.st
	text := strings.TrimSpace(st.composer.draft)
	if text == "" || st.composer.sending || v.e().Starting {
		return
	}
	to := v.hears(text)
	// A goal is set on the chat the room lives in, which is the lead's.
	if (to.to == "" || to.standsIn) && v.ctrl.host.RunGoalCommand(v.args.BlockID, v.e().Home, text) {
		st.composer.write("")
		return
	}
	if to.task != "" {
		text = leadingMention(text, to.who[0].Name)
	}
	if v.say(text, to) {
		st.composer.write("")
	}
}

// say puts text into the conversation and on its way to the hive's computer.
// When it does not get there, the words go back to the composer.
func (v *view) say(text string, to hearers) bool {
	st, e, tx := v.st, v.e(), v.tx
	if st.composer.sending {
		return false
	}
	st.composer.sending = true
	sent := &sentWords{text: text, after: e.ReadSeq, at: v.now()}
	for _, m := range to.who {
		sent.who = append(sent.who, m.ID)
	}
	st.composer.sent = sent
	if st.feed.list != nil {
		st.feed.list.ScrollToEnd()
	}
	done := func(err error) {
		st.composer.sending = false
		if err == nil {
			sent.taken, sent.at = true, v.ctrl.now()
			return
		}
		v.ctrl.fail(tx, err)
		st.composer.sent = nil
		if strings.TrimSpace(st.composer.draft) == "" {
			st.composer.write(text)
		}
	}
	if to.task != "" {
		v.ctrl.host.Rooms().Answer(e.Key, to.task, text, done)
	} else {
		v.ctrl.host.Rooms().Say(e.Key, to.to, text, done)
	}
	return true
}

// sentLands takes what the person just said off the end of the conversation once
// it has a record there, or when none comes.
func (v *view) sentLands() {
	st := v.st
	s := st.composer.sent
	if s == nil {
		return
	}
	for _, rec := range slices.Backward(v.e().Records) {
		if rec.Seq <= s.after {
			break
		}
		if rec.Author == agentproto.RoomAuthorPerson && (rec.Say != nil || rec.Task != nil && rec.Task.Answer != "") {
			// Its row takes the place of the bubble, without coming in again.
			st.composer.sent, st.composer.landed = nil, rec.Seq
			return
		}
	}
	if !s.taken {
		return
	}
	if left := landsWithin - v.now().Sub(s.at); left > 0 {
		live.Again(left)
	} else {
		st.composer.sent = nil
	}
}

// sentBubble is what the person just said, while the hive's computer takes it.
func (v *view) sentBubble(s *sentWords) {
	at := s.at.UnixMilli()
	r := feedRow{kind: rowPerson, author: agentproto.RoomAuthorPerson, atMs: at, text: s.text, show: keepLines(boldMentions(v.tx, s.text, v.e().Members), true)}
	live.From(func() line {
		l, last := line{row: r, top: 12}, feedRow{}
		if lines := v.lines(); len(lines) > 0 {
			last = lines[len(lines)-2].row
		}
		switch {
		case last.seq > 0 && kit.ChatTimeShows(last.atMs, at):
			l.timed, l.top = true, 0
		case follows(last, r):
			l.after, l.top = true, kit.BotBubbleGap
		}
		return l
	}, func(l line) {
		if l.timed {
			v.when(at)
		}
		box := ui.Box().Key("sent-"+strconv.FormatInt(s.after, 10)).Style(style.Width(style.Fill), style.MinWidth(0), style.Margin(l.top, 0, 0, 0))
		if !v.still() {
			box.Style(ui.Animate(&ui.Transition{Position: true, Pose: true, Opacity: true, Animation: kit.MotionSelectionGlideAnim(kit.MotionContextMode())}),
				style.Enter(style.Y(26), style.Scale(.96), style.Opacity(0)))
		}
		box.Children(func() { v.personSays("sent", l, nil) })
	})
}

// ---- Who is looking at it ----

// reading are the members the person's last words went to, until each of them
// says something or its first look at them is over.
func (v *view) reading() map[string]bool {
	out := map[string]bool{}
	if v.st != nil && v.st.composer.sent != nil {
		for _, id := range v.st.composer.sent.who {
			out[id] = true
		}
		return out
	}
	since := v.now().Add(-readsFor).UnixMilli()
	spoke := map[string]bool{}
	for _, rec := range slices.Backward(v.e().Records) {
		if rec.AtMs < since {
			return out
		}
		if rec.Author != agentproto.RoomAuthorPerson {
			spoke[rec.Author] = true
			continue
		}
		who, said := v.heard(rec)
		if !said {
			continue
		}
		for _, id := range who {
			out[id] = !spoke[id]
		}
		return out
	}
	return out
}

// heard are the members one of the person's records went to, and whether it is
// something the person said.
func (v *view) heard(rec agentproto.RoomRecord) ([]string, bool) {
	all := func() (ids []string) {
		for _, m := range v.activeMembers() {
			ids = append(ids, m.ID)
		}
		return ids
	}
	switch {
	case rec.Open != nil && v.e().Mode == agentproto.RoomModeEach:
		return all(), true
	case rec.Open != nil:
		return []string{v.e().Lead}, true
	case rec.Say != nil && rec.Say.Opening:
		return nil, false
	case rec.Say != nil && rec.Say.All:
		return all(), true
	case rec.Say != nil:
		ids := agentproto.MentionedMembers(rec.Say.Text, v.e().Members)
		if to := rec.Say.To; to != "" && !slices.Contains(ids, to) {
			ids = append(ids, to)
		}
		if len(ids) == 0 {
			ids = []string{v.e().Lead}
		}
		return ids, true
	case rec.Task != nil && rec.Task.Answer != "":
		t, _ := v.e().Task(rec.Task.Task)
		return []string{t.Holder}, true
	}
	return nil, false
}

// startsIn is how long a member that has the person's words but has not started
// on them yet, as its session wakes, takes to at most; 0 when nobody does.
func (v *view) startsIn() time.Duration {
	if v.st == nil {
		return 0
	}
	if v.st.composer.sent != nil {
		return startsWithin
	}
	for _, rec := range slices.Backward(v.e().Records) {
		if _, said := v.heard(rec); rec.Author == agentproto.RoomAuthorPerson && said {
			return max(0, startsWithin-v.now().Sub(time.UnixMilli(rec.AtMs)))
		}
	}
	return 0
}
