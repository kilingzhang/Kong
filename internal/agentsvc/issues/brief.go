//go:build !ios && !android

package issues

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"kong/internal/agentproto"
)

// What the agent of a session is told of its task (docs/specs/tasks.md 5).
const (
	// maxBrief is how much a turn carries of its task, in bytes. The agent
	// reads the rest with the task tool.
	maxBrief       = 2 << 10
	briefLine      = 240 // characters of one decision, result, or comment
	BriefText      = 800 // bytes of the description
	briefDecisions = 5
	briefResults   = 3
)

const briefRules = `Keep the task true as this chat goes on, with the task tool and without asking first: its title (short, without the details), description, boxes, stage, priority, and labels, each as soon as you and the person settle or change it. The description is for someone who never saw this chat: what is wanted, what was agreed, and what is still open, in the person's language, without the title again and without how you two work here, such as when to begin. Keep what they wrote there unless this chat changed it. Comment what else still matters later, such as a cause you found or what is left when you stop. The rest stays in this chat; Kong records commits, changed files, and checks itself. Close the task only when the person asks for it. To the person, call it by its title or number, never by an ID.`

// briefInRun stands in place of them for a session that does a node of a
// Workflow run for the task: the run itself moves the stage and writes down what
// came of it.
const briefInRun = `This chat does one node of a Workflow run for this task. The run keeps its stage and writes down what came of it: leave both to it, and the title and description too, unless the person asks. Tick the boxes that your work settles. Comment with the task tool only what matters later and the run does not know, such as a cause you found: never what your node did, that it is done, or what comes next. Kong records commits, changed files, and checks itself. Never close the task. To the person, call it by its title or number, never by an ID.`

// briefClosed stands in place of them for a task that is closed.
const briefClosed = `Leave it as it is, unless the person asks to open it again; a comment is still welcome. To the person, call it by its title or number, never by an ID.`

// Brief is what the agent of the session reader is told of a task here before
// a turn: what matters of it when told is 0, and otherwise what others changed
// after that record. device is the name of this device, and run the Workflow run
// the session does a node of, if any.
func (m *Module) Brief(id string, reader agentproto.IssueAuthor, told int64, device, run string) (agentproto.IssueTurn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load(id)
	if err != nil {
		return agentproto.IssueTurn{}, err
	}
	if s.deletedMs != 0 {
		return agentproto.IssueTurn{}, ErrDeleted
	}
	turn := agentproto.IssueTurn{Ref: m.home(s.Summary()).Ref(), Told: s.lastSeq, Closed: s.closed()}
	if m.away(s.movedTo) {
		turn.Told = 0
		return turn, nil
	}
	if !s.worksOn(reader) {
		turn.Unlinked = true
		return turn, nil
	}
	name := agentproto.TaskName(s.number, device)
	if told <= 0 {
		turn.Text = s.brief(name, reader, s.underWay(run))
	} else {
		turn.Text = s.news(name, reader, told, run)
	}
	return turn, nil
}

func (s *State) worksOn(reader agentproto.IssueAuthor) bool {
	return slices.ContainsFunc(s.links, func(l link) bool {
		return l.Kind == agentproto.ResourceSession && l.Device == reader.Device && l.ID == reader.ID && l.Relation == agentproto.RelationWorksOn
	})
}

// runWorksOn reports whether by names a run of a Workflow that works on the
// task.
func (s *State) runWorksOn(by agentproto.IssueAuthor) bool {
	return by.ID != "" && slices.ContainsFunc(s.links, func(l link) bool {
		return l.Kind == agentproto.ResourceFlow && l.Device == by.Device && l.ID == by.ID && l.Relation == agentproto.RelationWorksOn
	})
}

// underWay reports whether a run works on the task and is not over.
func (s *State) underWay(run string) bool {
	return run != "" && slices.ContainsFunc(s.links, func(l link) bool {
		return l.Kind == agentproto.ResourceFlow && l.ID == run && l.Relation == agentproto.RelationWorksOn && l.State != agentproto.SeenClosed
	})
}

func (s *State) brief(name string, reader agentproto.IssueAuthor, inRun bool) string {
	b := newBriefing()
	b.line("This chat works on the task %s, %q. %s", name, s.title, s.standing())
	if text := strings.TrimSpace(s.description); text != "" {
		b.line("What it is:\n%s", cutBytes(text, BriefText))
	}
	var decisions, results []string
	for i := len(s.comments) - 1; i >= 0; i-- {
		c := s.comments[i]
		switch {
		case c.Decision && len(decisions) < briefDecisions:
			decisions = append(decisions, "- "+oneLine(c.Text))
		case !c.Decision && !c.By.Same(reader) && len(results) < briefResults:
			results = append(results, "- "+who(c.By)+": "+oneLine(c.Text))
		}
	}
	slices.Reverse(results)
	b.list("What the person decided:", decisions)
	b.list("What was written last:", results)
	if s.closed() {
		return b.done(briefClosed)
	}
	if inRun {
		return b.done(briefInRun)
	}
	return b.done(briefRules)
}

// news tells what others changed after the record told. What the session's own
// run did is no news to it.
func (s *State) news(name string, reader agentproto.IssueAuthor, told int64, run string) string {
	b := newBriefing()
	var lines []string
	add := func(format string, args ...any) { lines = append(lines, "- "+fmt.Sprintf(format, args...)) }
	described := false
	for _, e := range s.timeline {
		if e.Seq <= told || e.By.Same(reader) || run != "" && e.By.ID == run {
			continue
		}
		switch e.Kind {
		case agentproto.IssueRecordEdit, agentproto.IssueRecordProposal:
			switch e.Field {
			case agentproto.IssueFieldTitle:
				add("The title is now %q.", e.Now)
			case agentproto.IssueFieldStage:
				if e.Now == "" {
					add("It has no stage any more.")
				} else {
					add("The stage is now %s.", e.Now)
				}
			case agentproto.IssueFieldDescription:
				described = true
			case agentproto.IssueFieldPriority, agentproto.IssueFieldLabels, agentproto.IssueFieldProject:
				if e.Now == "" {
					add("It has no %s any more.", e.Field)
				} else {
					add("New %s: %s.", e.Field, oneLine(e.Now))
				}
			}
		case agentproto.IssueRecordBox:
			if e.Now == "" {
				add("Not done after all: %s", oneLine(e.Field))
			} else {
				add("Done: %s", oneLine(e.Field))
			}
		case agentproto.IssueRecordClose:
			add("%s closed it: %s.", capital(who(e.By)), closedWord(e.Now))
		case agentproto.IssueRecordReopen:
			add("%s opened it again.", capital(who(e.By)))
		}
	}
	for _, c := range s.comments {
		switch {
		case c.last <= told || c.lastBy.Same(reader) || run != "" && c.lastBy.ID == run:
		case c.Decision:
			add("The person decided: %s", oneLine(c.Text))
		default:
			add("%s wrote: %s", capital(who(c.By)), oneLine(c.Text))
		}
	}
	if len(lines) == 0 && !described {
		return ""
	}
	b.list("New on the task "+name+":", lines)
	if described {
		b.line("The description of %s changed. It is now:\n%s", name, cutBytes(strings.TrimSpace(s.description), BriefText))
	}
	return b.done("")
}

// standing is the state, or the stage, priority, and labels, in one line.
func (s *State) standing() string {
	if s.closed() {
		return "It is closed: " + closedWord(s.closedAs) + "."
	}
	var out []string
	if s.stage() != "" {
		out = append(out, "Its stage is "+s.stage()+".")
	}
	if s.priority != "" {
		out = append(out, "Its priority is "+s.priority+".")
	}
	if len(s.labels) > 0 {
		out = append(out, "Its labels: "+oneLine(strings.Join(s.labels, ", "))+".")
	}
	return strings.Join(out, " ")
}

func closedWord(as string) string {
	switch as {
	case agentproto.IssueNotPlanned:
		return "not planned"
	case agentproto.IssueDuplicate:
		return "it repeats another task"
	}
	return "completed"
}

func who(a agentproto.IssueAuthor) string {
	switch a.Kind {
	case agentproto.IssueByPerson:
		return "the person"
	case agentproto.IssueByKong:
		return "Kong"
	}
	if a.Name == "" {
		return "another chat"
	}
	return fmt.Sprintf("the chat %q", a.Name)
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func oneLine(s string) string {
	return agentproto.ShortText(strings.Join(strings.Fields(s), " "), briefLine)
}

// cutBytes keeps the beginning of a text, on a whole character.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimSpace(s[:n]) + "… (the task tool reads the rest)"
}

// briefing collects lines up to maxBrief.
type briefing struct {
	b    strings.Builder
	left int
}

const (
	briefOpen  = "<kong_task>\n"
	briefClose = "</kong_task>"
	briefMore  = "- … and more, which the task tool reads\n"
)

func newBriefing() *briefing {
	return &briefing{left: maxBrief - len(briefOpen) - len(briefClose) - len(briefRules) - 2*len(briefMore) - 1}
}

func (b *briefing) line(format string, args ...any) {
	text := strings.TrimSpace(fmt.Sprintf(format, args...)) + "\n"
	if len(text) > b.left {
		text = cutBytes(text, max(0, b.left-60)) + "\n"
	}
	b.b.WriteString(text)
	b.left -= len(text)
}

// list writes the lines that fit under a heading, the first ones first.
func (b *briefing) list(heading string, lines []string) {
	if len(lines) == 0 || len(heading)+1+len(lines[0])+1 > b.left {
		if len(lines) > 0 {
			b.b.WriteString(briefMore)
		}
		return
	}
	b.line("%s", heading)
	for _, l := range lines {
		if len(l)+1 > b.left {
			b.b.WriteString(briefMore)
			return
		}
		b.line("%s", l)
	}
}

func (b *briefing) done(rules string) string {
	if rules != "" {
		rules += "\n"
	}
	return briefOpen + b.b.String() + rules + briefClose
}
