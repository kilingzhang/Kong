//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botrt"
)

// A bot has Workflows run for its user as it has helpers work for them
// (docs/specs/workflows.md 7). The run belongs to the bot: it lives on the
// bot's computer, its chats are the bot's work, and the bot hears when it asks
// the user, when it was paused, and what came of it.

const (
	// botFlowDigest is how much of what the nodes of a run found the bot is
	// given with a piece of news, and botFlowNode how much of one node.
	botFlowDigest = botrt.GlanceRunes - 1000
	botFlowNode   = 900
	// botFlowSaid is how much of the user's message goes to a run.
	botFlowSaid = 8000
	// botFlowOverFor is how long the bot's list still shows a run that is
	// over, and botFlowsOver how many of them.
	botFlowOverFor = 24 * time.Hour
	botFlowsOver   = 5
	// flowResume is the answer that lets a paused run go on.
	flowResume = "resume"
)

// botFlowsOf are the runs of a bot, wherever they are, the last changed first.
func (s *Service) botFlowsOf(botID string) []agentproto.FlowSummary {
	return s.flowsOf(agentproto.FlowOwnerBot, botID)
}

// isBotFlow finds a run of a bot by its ID.
func (s *Service) isBotFlow(botID, id string) (agentproto.FlowSummary, bool) {
	runs := s.botFlowsOf(botID)
	i := slices.IndexFunc(runs, func(sum agentproto.FlowSummary) bool { return sum.ID == id })
	if i < 0 {
		return agentproto.FlowSummary{}, false
	}
	return runs[i], true
}

// botFlowBegin gives the start of a run what every run of a bot has: the bot
// as its owner, the agent and the permission mode of the bot's chat, and,
// where nobody waits for it, the effort of work the bot does by itself.
func (s *Service) botFlowBegin(ctx context.Context, b agentproto.Bot, begin agentproto.FlowBegin, own bool, routine string) agentproto.FlowBegin {
	begin.Owner = agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: b.ID, Title: b.Name, Own: own, Routine: routine}
	begin.From = b.ChatSessionID
	if chat, _, ok := s.store.FindSession(b.ChatSessionID); ok && own {
		begin.Who.Effort = s.ownWorkEffort(ctx, b, chat)
	}
	return begin
}

// startBotFlow has a Workflow run in place of a helper.
func (s *Service) startBotFlow(ctx context.Context, b agentproto.Bot, chat agentproto.Session, in botWorkArgs) (json.RawMessage, error) {
	bad := func(field, reason string) (json.RawMessage, error) {
		return nil, &agentproto.BotInvalidError{Field: field, Reason: reason}
	}
	engine := s.FlowEngine()
	if s.Flows() == nil || engine == nil {
		return bad("workflow", errNoFlowsHere.Error())
	}
	task := strings.TrimSpace(in.Task)
	switch {
	case task == "":
		return bad("task", "say what the Workflow is to reach, complete on its own")
	case len(in.After) > 0:
		return bad("after", "a Workflow waits for no helper. Start it when they have answered, with what they found in the task")
	}
	origin := s.TurnOrigin(chat.ID)
	own := origin != "" && !s.TurnUserDirected(chat.ID)
	if wrote := s.lastWritten(chat); wrote != "" && !own {
		task += "\n\nThe user's message this is for:\n> " + agentproto.TruncateRunes(wrote, botFlowSaid)
	}
	begin := agentproto.FlowBegin{
		Change: newID("flowstart"), Wanted: task,
		Name: agentproto.TruncateRunes(strings.Join(strings.Fields(firstNonEmptyString(in.About, firstLine(in.Task))), " "), 80),
	}
	// It runs on the computer of its project, and without one on the bot's.
	at := ""
	if name := strings.TrimSpace(in.Project); name != "" {
		id, host, err := s.projectNamed(ctx, name)
		if err != nil {
			return bad("project", err.Error())
		}
		at, begin.ProjectID = host, id
	}
	if name := strings.TrimSpace(in.Computer); name != "" {
		if id, err := s.resolveComputer(name); err != nil {
			return bad("computer", err.Error())
		} else if s.otherDevice(id) != at {
			return bad("computer", "a Workflow runs on the computer of its project, and without one on your own, "+s.thisComputerName()+". Name a project that is there")
		}
	}
	c := flowCall{Service: s, ctx: ctx, engine: engine, caller: &chat}
	begin = s.botFlowBegin(ctx, b, begin, own, "")
	tpl, grants, err := c.workflowFor(at, in.Workflow, &begin)
	switch {
	case errors.Is(err, errNoWorkflow):
		return bad("workflow", "there is none called "+in.Workflow+". work with action list shows them")
	case err != nil:
		return bad("workflow", err.Error())
	}
	if len(grants) > 0 && (!in.GrantsOK || s.askedNow(chat) == nil) {
		return bad("workflow", c.newGrants(tpl, at, grants)+" Tell the user, and start it with grants_ok in the turn in which they agree")
	}
	c.takeAlong(at, chat, &begin)
	f, err := c.beginOn(at, nil, begin)
	if err != nil {
		return nil, err
	}
	s.notifyBotsChanged()
	return json.Marshal(map[string]any{
		"id": f.Run, "started": true, "workflow": tpl.Name, "about": f.Name,
		"next": "Kong runs it and starts a new turn of yours when it asks the user, stands still, or is over. There is nothing to wait for: end this turn.",
	})
}

// flowAsks is what a run waits for from the user, with the answers it takes:
// a node that asks, a node that needs a yes before it begins, or a run that
// was paused.
func flowAsks(f agentproto.Flow) (node string, answers []agentproto.FlowExit) {
	if f.State == agentproto.FlowPaused {
		return "", []agentproto.FlowExit{{ID: flowResume}}
	}
	for _, v := range f.Visits {
		w := v.Wait
		if v.LeftMs != 0 || v.Off || w == nil {
			continue
		}
		switch w.For {
		case agentproto.FlowWaitFirst:
			return v.Node, []agentproto.FlowExit{{ID: agentproto.FlowExitOK}}
		case agentproto.FlowWaitUser:
			if w.Step > 0 {
				return v.Node, w.Answers
			}
			n, _ := f.Drawing.Node(v.Node)
			for _, exit := range agentproto.FlowExitsOf(n) {
				if exit != agentproto.FlowExitStuck {
					answers = append(answers, agentproto.FlowExit{ID: exit})
				}
			}
			return v.Node, answers
		}
	}
	return "", nil
}

// askedNow is the user's message that a turn of a bot's chat is about, or nil
// in a turn they do not direct.
func (s *Service) askedNow(chat agentproto.Session) *agentproto.IssueQuote {
	said := s.lastWritten(chat)
	if said == "" || !s.TurnUserDirected(chat.ID) {
		return nil
	}
	return &agentproto.IssueQuote{Device: s.thisComputer(), SessionID: chat.ID, Text: agentproto.TruncateRunes(said, botFlowSaid)}
}

// answerBotFlow passes what the user said on to a run that asks them, or that
// stands still until they let it go on. Their last message goes with it.
func (s *Service) answerBotFlow(ctx context.Context, b agentproto.Bot, chat agentproto.Session, in botWorkArgs) (json.RawMessage, error) {
	bad := func(field, reason string) (json.RawMessage, error) {
		return nil, &agentproto.BotInvalidError{Field: field, Reason: reason}
	}
	sum, ok := s.isBotFlow(b.ID, strings.TrimSpace(in.ID))
	if !ok {
		return bad("id", "there is no run "+in.ID+". work with action list shows yours")
	}
	quote := s.askedNow(chat)
	if quote == nil {
		return bad("action", "only the user answers a run. Ask them, and pass on what they say")
	}
	now := s.stands(sum)
	node, answers := now.Node, now.Answers
	if len(answers) == 0 {
		return bad("id", "that run asks nothing now")
	}
	// "ok+merge" is a yes that is for the node merge as well.
	exit, also, _ := strings.Cut(strings.TrimSpace(in.Exit), "+")
	if !slices.ContainsFunc(answers, func(a agentproto.FlowExit) bool { return a.ID == exit }) {
		return bad("exit", "it takes "+strings.Join(flowAnswerWords(answers), ", "))
	}
	act := agentproto.FlowAct{Flow: sum.ID, Do: agentproto.FlowDoAnswer, Node: node, Exit: exit, Text: quote.Text}
	if also != "" {
		act.Covers = strings.Split(also, "+")
	}
	if exit == flowResume && node == "" {
		act.Do, act.Exit, act.Text = agentproto.FlowDoResume, "", ""
	}
	state, at, err := s.actOnBotFlow(ctx, chat, sum, quote, act)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"ok": true, "state": state, "at": at})
}

// actOnBotFlow does something to a run of a bot, on the computer that has it.
func (s *Service) actOnBotFlow(ctx context.Context, chat agentproto.Session, sum agentproto.FlowSummary, said *agentproto.IssueQuote, act agentproto.FlowAct) (state string, at []string, err error) {
	c := flowCall{Service: s, ctx: ctx, caller: &chat}
	if home := s.otherDevice(sum.Home); home != "" {
		f, err := c.act(home, said, map[string]any{"action": act.Do, "run": sum.ID, "node": act.Node, "exit": act.Exit, "text": act.Text, "yes": act.Covers})
		return f.State, f.At, err
	}
	act.Change = newID("flowact")
	f, err := s.FlowEngine().Act(ctx, c.by(), said, act)
	return f.State, f.At, err
}

// stopBotFlow ends a run of a bot: one it began itself when it wants to, and
// one the user asked for on their word.
func (s *Service) stopBotFlow(ctx context.Context, chat agentproto.Session, sum agentproto.FlowSummary) (json.RawMessage, error) {
	if sum.State == agentproto.FlowOver {
		return json.RawMessage(`{"ok":true,"why":"It is over already."}`), nil
	}
	quote := s.askedNow(chat)
	if quote == nil && !sum.Owner.Own {
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: "the user asked for that run, so it ends when they say so. Ask them"}
	}
	if _, _, err := s.actOnBotFlow(ctx, chat, sum, quote, agentproto.FlowAct{Flow: sum.ID, Do: agentproto.FlowDoEnd}); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"ok":true}`), nil
}

// botFlowShown is a run of a bot as the bot's list shows it.
type botFlowShown struct {
	ID       string   `json:"id"`
	About    string   `json:"about"`
	Workflow string   `json:"workflow,omitempty"`
	State    string   `json:"state"`
	At       []string `json:"at,omitempty"`
	Asks     string   `json:"asks,omitempty"`
	Answers  []string `json:"answers,omitempty"`
	Why      string   `json:"why,omitempty"`
	Ended    string   `json:"ended,omitempty"`
	Routine  string   `json:"routine,omitempty"`
	Computer string   `json:"computer,omitempty"`
}

// botFlowList is what the bot's list shows of Workflows: its runs that are not
// over or were not long ago, and what it can start.
func (s *Service) botFlowList(ctx context.Context, botID string) (runs []botFlowShown, workflows []string) {
	mod := s.Flows()
	if mod == nil {
		return nil, nil
	}
	names := map[string]string{}
	list := func(shelf flowShelf) {
		for _, t := range shelf.Templates {
			if shelf.device != "" && t.BuiltIn {
				continue // it is here too
			}
			names[t.ID] = t.Name
			if t.Base != "" {
				continue // a project's own version runs where the one it is of is started
			}
			line := t.Name
			if shelf.device != "" {
				line += " (of " + s.computerName(shelf.device) + ")"
			}
			if t.About != "" {
				line += ": " + agentproto.TruncateRunes(strings.Join(strings.Fields(t.About), " "), 160)
			}
			workflows = append(workflows, line)
		}
	}
	list(flowShelf{FlowShelfOutput: agentproto.FlowShelfOutput{Templates: mod.Templates()}})
	others, _ := s.flowShelves(ctx, false)
	for _, shelf := range others {
		list(shelf)
	}
	over := 0
	for _, sum := range s.botFlowsOf(botID) {
		v := botFlowShown{ID: sum.ID, About: sum.Name, Workflow: names[sum.Template], State: sum.State, At: sum.At, Asks: sum.Asks, Why: sum.Why, Routine: s.botRoutineName(sum.Owner.Routine)}
		if sum.State == agentproto.FlowOver {
			if over++; over > botFlowsOver || s.nowMs()-sum.EndedAtMs > botFlowOverFor.Milliseconds() {
				continue
			}
			v.Ended = firstNonEmptyString(sum.EndName, sum.EndedHow)
		} else {
			v.Answers = flowAnswerWords(s.stands(sum).Answers)
		}
		if at := s.otherDevice(sum.Home); at != "" {
			v.Computer = s.computerName(at)
		}
		runs = append(runs, v)
	}
	return runs, workflows
}

// botFlowLines are a bot's runs under way, for its desk.
func (s *Service) botFlowLines(botID string) []string {
	var out []string
	for _, sum := range s.botFlowsOf(botID) {
		if sum.State == agentproto.FlowOver {
			continue
		}
		at := ""
		if len(sum.At) > 0 {
			at = fmt.Sprintf(" at %q", strings.Join(sum.At, ", "))
		}
		state := "at work" + at
		switch sum.State {
		case agentproto.FlowWaiting:
			state = "waits for the user" + at + ": " + agentproto.TruncateRunes(strings.Join(strings.Fields(sum.Asks), " "), 200)
		case agentproto.FlowPaused:
			state = strings.TrimSuffix("paused: "+strings.TrimSpace(sum.Why), ": ")
		}
		out = append(out, fmt.Sprintf("- Workflow run %q (%s)%s: %s", sum.Name, sum.ID, s.flowPlace(sum), state))
	}
	return out
}

// flowDigest is what the nodes of a run found, each with what it said last, in
// the order they said it. The newest stay when it is long.
func flowDigest(f agentproto.Flow) string {
	last := map[string]agentproto.FlowVisit{}
	var order []string
	for _, v := range f.Visits {
		if v.Off || v.Text == "" && len(v.Results) == 0 && len(v.Findings) == 0 && f.Answered(v) == "" {
			continue
		}
		order = append(slices.DeleteFunc(order, func(id string) bool { return id == v.Node }), v.Node)
		last[v.Node] = v
	}
	var out []string
	left := botFlowDigest
	for _, id := range slices.Backward(order) {
		v := last[id]
		n, _ := f.Drawing.Node(id)
		parts := []string{strings.TrimSpace(v.Text)}
		for _, key := range slices.Sorted(maps.Keys(v.Results)) {
			parts = append(parts, key+": "+strings.TrimSpace(v.Results[key]))
		}
		if said := f.Answered(v); said != "" {
			// What it asked about was found by others, and stands there.
			parts = append([]string{"the user answered " + strconv.Quote(said)}, parts...)
		} else {
			for _, g := range v.Findings {
				parts = append(parts, "- "+strings.TrimSpace(g.Text+" "+g.Where))
			}
		}
		text := agentproto.TruncateRunes(strings.TrimSpace(strings.Join(parts, "\n")), botFlowNode)
		if left -= len([]rune(text)); left < 0 {
			break
		}
		out = append(out, fmt.Sprintf("%s: %s", firstNonEmptyString(n.Name, id), text))
	}
	slices.Reverse(out)
	return strings.Join(out, "\n")
}

// tellBotOfFlow starts a turn of a bot with what a run of its has for the
// user. A run they asked for is told to them; of one that the bot or its
// routine began, the bot decides with say what they hear.
func (s *Service) tellBotOfFlow(n agentproto.FlowStands) {
	b, ok := s.Bot(n.Flow.Owner.ID)
	if !ok || b.ChatSessionID == "" {
		return
	}
	s.notifyBotsChanged()
	title, text := botFlowNews(n, s.flowPlace(n.Flow), s.botRoutineName(n.Flow.Owner.Routine))
	_ = s.wakeBot(b, title, text)
}

// botFlowNews is what a run of a bot has for the user, as the bot reads it,
// and what the turn is started as. place says where the run is, when that is
// another computer.
func botFlowNews(n agentproto.FlowStands, place, routine string) (title, text string) {
	f := n.Flow
	own := f.Owner.Own
	title = wakeRunNews
	began := "which the user asked you for,"
	if own {
		title, began = wakeOwnRunNews, "which you began yourself,"
		if routine != "" {
			began = fmt.Sprintf("which your routine %q began,", routine)
		}
	}
	at := strings.Join(f.At, ", ")
	var sb strings.Builder
	fmt.Fprintf(&sb, "This is Kong, not the user. The Workflow run %q (%s)%s, %s ", f.Name, f.ID, place, began)
	then := ""
	switch f.State {
	case agentproto.FlowWaiting:
		sb.WriteString("waits for the user")
		if at != "" {
			fmt.Fprintf(&sb, " at %q", at)
		}
		sb.WriteString(".\n")
		if n.InWords != "" {
			fmt.Fprintf(&sb, "%s\n", n.InWords)
		} else if asks := strings.TrimSpace(f.Asks); asks != "" {
			fmt.Fprintf(&sb, "It asks:\n%s\n", asks)
		}
		then = "They answer on the Workflow line above the message box."
		if len(n.Answers) > 0 {
			then = fmt.Sprintf("They answer on the Workflow line above the message box, or here in their own words: then pass that on with work, action answer, whose exit is one of: %s.", strings.Join(flowAnswerWords(n.Answers), ", "))
		}
		then = "Tell the user what is asked and what they have to know to decide. " + then + " Never answer for them."
	case agentproto.FlowPaused:
		sb.WriteString("was paused")
		if why := strings.TrimSpace(f.Why); why != "" {
			fmt.Fprintf(&sb, ": %s", why)
		}
		sb.WriteString(".\n")
		then = "Tell the user why it stands still. It goes on when they say so: on the Workflow line above the message box, or here; then use work, action answer, with exit " + flowResume + "."
	default:
		sb.WriteString("is over")
		switch end := strings.TrimSpace(f.EndName); {
		case end != "":
			fmt.Fprintf(&sb, ": it reached the end %q", end)
		case f.EndedHow != "" && f.EndedHow != agentproto.FlowEnded:
			fmt.Fprintf(&sb, ": %s", f.EndedHow)
		}
		sb.WriteString(".\n")
		if n.Branch != "" {
			fmt.Fprintf(&sb, "The work is on the branch %s.\n", n.Branch)
		}
		if n.InWords != "" {
			fmt.Fprintf(&sb, "What came of it:\n%s\n", n.InWords)
		}
		then = "Tell the user what came of it, in your own words."
	}
	if n.Digest != "" {
		fmt.Fprintf(&sb, "What its nodes said:\n%s\n", n.Digest)
	}
	if own {
		then += " They did not ask for this just now: decide with say what they hear of it, and when."
	}
	sb.WriteString("\n" + then)
	return title, sb.String()
}

// tellBotForFlow passes a message that a script of a run has for the user on
// to them through the bot.
func (s *Service) tellBotForFlow(f agentproto.FlowSummary, node, text string) error {
	b, ok := s.Bot(f.Owner.ID)
	if !ok || b.ChatSessionID == "" {
		return errors.New("its bot is gone")
	}
	title, then := wakeRunNews, "Pass it on to the user as it stands."
	if f.Owner.Own {
		title, then = wakeOwnRunNews, "Decide with say what they hear of it, and when."
	}
	return s.wakeBot(b, title, fmt.Sprintf("This is Kong, not the user. The Workflow run %q (%s)%s has a message for the user from its node %q:\n%s\n\n%s The run goes on by itself and waits for no answer.", f.Name, f.ID, s.flowPlace(f), node, text, then))
}
