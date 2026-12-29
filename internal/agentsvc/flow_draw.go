//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// A drawing changed at the user's word (docs/specs/workflows.md 4.5). The chat
// beside the canvas can do anything and takes its time; what is said at a node,
// between two, or of a condition goes to the AI provider of the settings, which
// answers in seconds. It writes the changes an agent would write in the flow
// tool, and what does not add up goes back to it before the user sees it.

// flowDrawTokens is room for a few new nodes with their work and a script.
const flowDrawTokens = 8000

// flowDrawAnswer is how the model answers. A changed node comes with what
// changes alone: a small model that writes a whole node again loses some of it.
const flowDrawAnswer = `YOUR ANSWER is one JSON object and nothing else: {"ops": [...], "say": "..."}

ops are the changes, one after another:
- {"op": "add", "node": {...}} puts a node in, with an id that no node has. It is joined to nothing until wires lead to it and on from it.
- {"op": "set", "node": {"id": "...", ...}} changes a node: its id, and the fields that change alone. What you leave out stays. null takes a field away. A list, such as holds or exits, comes whole, with the entries that stay. The kind of a node cannot be changed: take it out and put another in.
- {"op": "remove", "id": "..."} takes a node out, with its wires. Wire what stood before it to what stood behind it.
- {"op": "off", "id": "..."} leaves a node out for now, and {"op": "on", "id": "..."} brings it back.
- {"op": "wire", "wire": {"from": "...", "exit": "...", "to": "..."}} draws a wire, and {"op": "unwire", "id": "..."} takes one away.
To put a node between two others, unwire what joins them, add the node, and wire it on both sides, with a way back when it judges or asks.

say tells the person what happens now that did not before: one short sentence, two at the most, in their words. Call nodes by the names they read on the canvas. No ids, no code, no list of what you did.

HOW TO CHANGE IT
- Do what they say and nothing else. Everything they did not speak of stays as it is. Words about one node are about that one: another of the same kind stays, such as the question about the result when they speak of the plan.
- Take the kind that does it at the least cost: running the tests, the linter, or a build is a check with the command for it, never an agent, and so is any other fact, such as a file that is there or a request that is approved; a judgement is a review; the person's own decision is an ask; work is an agent; only what none of these can do is a script.
- What judges or asks gets a way back from no to the node whose work it is about.
- Two things at the same time stand side by side: each has a wire of its own from the same exit of the node before them, both lead to one join, and the work goes on from there. Where one leads to the other, they run one after the other.
- who stays out unless they name an agent, a model, or a computer. Then set in who what they named and nothing beside it, and leave the work of the node as it is: "let Codex do this one" is {"op": "set", "node": {"id": "...", "who": {"agent": "codex"}}}.
- What no fact can tell, such as whether code is clean or a text reads well, is a judgement and never a condition or a rule: a review judges it.
- Wires that are there stay by themselves: write only new ones.
- An address, a name, or a number that they give stands in the node as they wrote it.
- A message to an address that they give, such as the webhook of a chat, is a script that sends it there with kong.fetch. Without an address it is an agent, whose work says to end with what is missing when it has no way to send there; then say also tells them that giving the webhook address of the chat lets Kong send it by itself.
- What reaches others, spends money, or cannot be undone has reaches: true or an ask before it.
- A command is one that the person names, or one that the project has, as it stands below. Never make one up. Where there is none that fits, use a review whose work says what to run.
- name has two or three words. Write name, work, words, and say in the language of the person, and as they write.
- When you cannot do it without knowing something that they alone know, leave ops empty and ask for it in say, in one short question. What a message says is not such a thing: unless they say otherwise, it says how the work went and what came of it.`

// flowDrawFor says what the words are about.
func flowDrawFor(in agentproto.FlowDraw, called func(id string) string) (string, error) {
	node := func() (string, error) {
		n, ok := in.Drawing.Node(in.Node)
		if !ok {
			return "", fmt.Errorf("%w: there is no node %q in the drawing", flow.ErrRefused, in.Node)
		}
		return fmt.Sprintf("the node %s, which they read as %q", n.ID, called(n.ID)), nil
	}
	switch in.For {
	case agentproto.FlowDrawChange:
		if in.Node == "" {
			return "What they say is how they want the Workflow to be.", nil
		}
		at, err := node()
		return "They stand at " + at + ": \"this\", \"it\", and words without a place mean that one, and how it is to do its work belongs into its work. Keep the sentences of its work that they do not speak of word for word. Put in another node only when they want something done before it, behind it, or beside it that is not its own work.", err
	case agentproto.FlowDrawStep:
		if in.Wire != "" {
			i := slices.IndexFunc(in.Drawing.Wires, func(w agentproto.FlowWire) bool { return w.ID == in.Wire })
			if i < 0 {
				return "", fmt.Errorf("%w: there is no wire %q in the drawing", flow.ErrRefused, in.Wire)
			}
			w := in.Drawing.Wires[i]
			return fmt.Sprintf("They say what is to happen between %q and %q: put it into the wire %s, which goes from %s to %s by the exit %s. It may take more than one node.",
				called(w.From), called(w.To), w.ID, w.From, w.To, w.Exit), nil
		}
		if in.Node == "" {
			return "They say what is to happen besides. Put it where it belongs in the order of the work. It may take more than one node.", nil
		}
		at, err := node()
		return "They say what is to happen behind " + at + ": put it there, between that node and what comes after it. It may take more than one node.", err
	case agentproto.FlowDrawHolds:
		at, err := node()
		return "They say what has to hold for " + at + ". Put it into the holds of that node as a condition, or as several where they name several, each with words, and keep those that are there. Take a command or another plain fact before a rule. When no fact can tell it, leave the holds as they are: add it to the work of the review that judges this, or put a review for it behind the node. Change nothing else.", err
	case agentproto.FlowDrawNeeded:
		at, err := node()
		return "They say when " + at + ", is needed at all: set needed of that node, with words. A run passes the node over when it does not hold. Change nothing else.", err
	case agentproto.FlowDrawJudge:
		at, err := node()
		return "Their words are what the code of " + at + ", was to tell, and code of its kind cannot tell it. Make that node one that can, with a single op: set, with the same id, another kind, and a name that says what it does. " +
			"When the words name something that is counted, measured or timed, it is a script, with words, code and grants, that measures the very thing they name. " +
			"When they ask how good, right or risky something is, it is a review, and its work says what it judges and that it holds just when the words are true. " +
			"It has the two ways ok and no. Kong moves the wires: what the first way of the old node led to follows ok, and what the last led to follows no.", err
	case agentproto.FlowDrawMend:
		return flowMendHow(in, called), nil
	case agentproto.FlowDrawKeep:
		return "The drawing is how one run went, for one piece of work, and the person keeps it as a Workflow for all work like it. Take out of the texts of its nodes what belonged to that one piece of work, such as its subject, its files, and its names, so that they fit the next one. Every other sentence stays word for word: change no text that does not speak of that one piece of work. " +
			"Every step stays, with its order and what judges it: take none out and leave none off. " +
			`Give the Workflow a name of two or three words that says which work it is for, such as "Fix a crash" and not "Development", and a line on when to take it: answer {"ops": [...], "say": "...", "name": "...", "about": "..."}. No ops are needed when nothing belonged to that one piece of work.`, nil
	}
	return "", fmt.Errorf("%w: a drawing knows no change %q", flow.ErrRefused, in.For)
}

// flowDrawPrompt is what the model is asked.
func (s *Service) flowDrawPrompt(ctx context.Context, in agentproto.FlowDraw) (string, error) {
	called := func(id string) string {
		n, _ := in.Drawing.Node(id)
		return cmp.Or(strings.TrimSpace(n.Name), id)
	}
	about, err := flowDrawFor(in, called)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("In the app Kong a Workflow is nodes joined by wires, which a run goes through from node to node. The person says how they want one to be, and you change its drawing. They see the change on the canvas at once and take it back at a press, so do it and do not ask whether you may.\n\nHOW A DRAWING IS WRITTEN\n\n")
	b.WriteString(flowDrawingHow + "\n\n" + flowConditionGuide + "\n\n" + flowScriptGuide + "\n\n" + flowDrawAnswer)

	b.WriteString("\n\nTHE WORKFLOW")
	if in.Name != "" {
		fmt.Fprintf(&b, " is called %q", in.Name)
	}
	if in.About != "" {
		fmt.Fprintf(&b, " and is for this: %s", in.About)
	}
	b.WriteString("\n" + flowDrawText(in))
	if len(in.Passed) > 0 {
		fmt.Fprintf(&b, "\nA run is on its way through it. It has these behind it or works on them: %s. What is to happen still goes behind them.\n", strings.Join(in.Passed, ", "))
	}
	if marks := in.Drawing.Marks(); len(marks) > 0 {
		b.WriteString("\nWHAT DOES NOT ADD UP IN IT:\n")
		for _, m := range marks {
			fmt.Fprintf(&b, "- %s\n", in.Drawing.MarkWords(m))
		}
	}
	s.flowDrawAround(ctx, &b, in)
	if words := strings.TrimSpace(in.Words); words != "" {
		fmt.Fprintf(&b, "\nTHE PERSON SAYS:\n\"\"\"\n%s\n\"\"\"\n", agentproto.TruncateRunes(words, flowChooseRunes))
	}
	b.WriteString("\n" + about + "\n")
	b.WriteString(flowSpeaks(in.Language))
	if in.Words != "" {
		b.WriteString("Write every text in the language of their words.")
	} else {
		b.WriteString("Write every text in that language, name and about too.")
	}
	b.WriteString(" Answer with the JSON object alone.")
	return b.String(), nil
}

// flowSpeaks tells a model which language the app of the person speaks: a few
// words alone do not always say.
func flowSpeaks(language string) string {
	if language == "" {
		return ""
	}
	return "The person's app speaks the language " + language + ". "
}

// flowDrawText is the drawing as the model reads it: without places, and with
// the code of scripts at the node the words are about alone.
func flowDrawText(in agentproto.FlowDraw) string {
	d := tidy(in.Drawing)
	for i := range d.Nodes {
		if n := &d.Nodes[i]; n.Script != nil && (n.Own != "" || n.ID != in.Node) {
			n.Script.Code = ""
		}
	}
	var b strings.Builder
	line := func(v any) string {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(v)
		return strings.TrimSpace(out.String())
	}
	b.WriteString("nodes:\n")
	for _, n := range d.Nodes {
		b.WriteString(line(n) + "\n")
	}
	b.WriteString("wires:\n")
	for _, w := range d.Wires {
		b.WriteString(line(w) + "\n")
	}
	return b.String()
}

// flowDrawAround tells the model what else a change can name: the user's own
// kinds of nodes, agents, computers, and the commands of the project.
func (s *Service) flowDrawAround(ctx context.Context, b *strings.Builder, in agentproto.FlowDraw) {
	if mod := s.Flows(); mod != nil && in.Keeps {
		if own := mod.Kinds(); len(own) > 0 {
			b.WriteString("\nTHE PERSON'S OWN KINDS OF NODES, made for work like this. A node of one is {id, kind: \"script\", name, own: <the id of the kind>, fields: {<id of a field>: <what it holds>}}:\n")
			for _, k := range own {
				fmt.Fprintf(b, "- %s, %q", k.ID, k.Name)
				if k.About != "" {
					fmt.Fprintf(b, ": %s", k.About)
				}
				for _, f := range k.Fields {
					fmt.Fprintf(b, "; field %s %q", f.ID, f.Label)
					if len(f.Options) > 0 {
						fmt.Fprintf(b, ", one of %q", f.Options)
					}
				}
				b.WriteString("\n")
			}
		}
	}
	if agents := s.InstalledAgents(ctx); len(agents) > 0 {
		fmt.Fprintf(b, "\nTHE AGENTS of this computer, for who.agent: %s. Name one only when they do.\n", strings.Join(agents, ", "))
	}
	var computers []string
	for _, c := range s.FlowDevices() {
		computers = append(computers, c.Name)
	}
	if len(computers) > 1 {
		fmt.Fprintf(b, "\nTHE PERSON'S COMPUTERS, for who.computer: %s. Name one only when they do.\n", strings.Join(computers, ", "))
	}
	if in.ProjectID == "" {
		return
	}
	proj, ok := s.store.FindProject(in.ProjectID)
	if !ok {
		return
	}
	facts := flowProjectFacts(proj)
	if facts == "" {
		return
	}
	fmt.Fprintf(b, "\nTHE PROJECT %q, which the next run works in:\n%s\n", proj.Name, facts)
	if files := flowProjectFiles(ctx, proj.RootPath); files != "" {
		fmt.Fprintf(b, "Where its files are, for a rule or a condition that tells them apart:\n%s\n", files)
	}
	if in.Everywhere {
		b.WriteString("The Workflow is for every project so far, and others have other commands. Name one of this project's only when what they say is about this project or about a command.\n")
	}
}

// DrawFlow changes a drawing as the words of the user say. Nothing is kept by
// it. A change that cannot be read or does not add up goes back to the model
// with what is wrong.
func (s *Service) DrawFlow(ctx context.Context, in agentproto.FlowDraw) (out agentproto.FlowDrawn, err error) {
	if strings.TrimSpace(in.Words) == "" && in.For != agentproto.FlowDrawMend && in.For != agentproto.FlowDrawKeep {
		return out, fmt.Errorf("%w: there are no words", flow.ErrRefused)
	}
	if s.sched.flows.mod == nil || s.FlowEngine() == nil {
		return out, errors.New("Workflows are not running on this computer")
	}
	gw, ok := s.gatewayAuxSource()
	if !ok {
		return out, ErrNoIssueModel
	}
	in.Drawing = in.Drawing.Clone()
	flowCall{Service: s}.computersByName(in.Drawing)
	prompt, err := s.flowDrawPrompt(ctx, in)
	if err != nil {
		return out, err
	}
	var refused error
	var answer string
	var first *agentproto.FlowDrawn
	for try := range flowTries {
		ask := prompt
		if refused != nil {
			ask += "\n\nYour last answer could not be used: " + refused.Error() + "\nThis was it:\n" + agentproto.TruncateRunes(answer, flowDrawTokens) +
				"\nPut that right and answer again with the whole JSON object. Its changes go into the drawing as it stands above, not into what your last answer made of it."
		}
		if answer, err = gw.ask(ctx, ask, flowDrawTokens, try == flowTries-1); err != nil {
			return out, err
		}
		if out, refused = s.flowDrawnIn(in, answer); refused != nil {
			continue
		}
		again := flowDrawAgain(in, out)
		if again == "" || first != nil {
			return out, nil
		}
		was := out
		first, refused = &was, errors.New(again)
	}
	if first != nil {
		return *first, nil
	}
	return agentproto.FlowDrawn{}, fmt.Errorf("%w: the model gave no change that can be used (%s). Try again, or say it in other words", flow.ErrRefused, strings.TrimRight(agentproto.TruncateRunes(strings.Join(strings.Fields(refused.Error()), " "), 240), "."))
}

// flowOnce finds a command in a script that must not happen twice.
var flowOnce = regexp.MustCompile(`\bonce\s*:\s*true\b`)

// flowAddress finds the addresses in a script.
var flowAddress = regexp.MustCompile("https?://[^\\s\"'`$<>)]+")

// flowDrawAgain says why a model is to look at its answer once more, which is
// empty for most.
func flowDrawAgain(in agentproto.FlowDraw, out agentproto.FlowDrawn) string {
	was, _ := json.Marshal(in.Drawing)
	for _, op := range out.Ops {
		if op.Node == nil || op.Node.Script == nil {
			continue
		}
		for _, at := range flowAddress.FindAllString(op.Node.Script.Code, -1) {
			if !strings.Contains(in.Words, at) && !bytes.Contains(was, []byte(at)) {
				return "it names the address " + at + ", which they did not give. Keep it only when it is public and you know that it is right. The webhook of a chat or anything that belongs to an account they alone know: without it an agent does the work, and say tells them which address Kong needs to do it by itself"
			}
		}
	}
	switch in.For {
	case agentproto.FlowDrawHolds, agentproto.FlowDrawNeeded:
		// What is to hold has an ordinary meaning nearly always, and a question
		// costs the user a turn.
		if len(out.Ops) == 0 {
			return "it changes nothing and says to the person: " + out.Say + " Ask only for what they alone know. Whatever else they left open, take in its ordinary meaning, and make the change"
		}
	case agentproto.FlowDrawStep:
		// What a new step does is not guessed, so a question stands. Wires moved
		// with nothing new between them are a guess, and a node that goes for
		// the new one is work the user still counts on.
		does := func(what ...string) bool {
			return slices.ContainsFunc(out.Ops, func(op agentproto.FlowOp) bool { return slices.Contains(what, op.Op) })
		}
		switch {
		case len(out.Ops) == 0:
		case !does(agentproto.FlowOpAdd):
			return "they said what is to happen there, and it adds no node that does that. Add one and keep the way on to what comes after it, or, when they alone know what is meant, leave ops empty and ask"
		case does(agentproto.FlowOpRemove, agentproto.FlowOpOff):
			return "they said what is to happen besides, and it takes a node out that was there. Every node stays, with the way on to it, unless their words speak of taking it out"
		case does(agentproto.FlowOpSet):
			return "they said what is to happen besides, and it changes what a node does that was there. Leave the others as they are and let the new node do it, unless their words speak of the other one"
		case slices.ContainsFunc(out.Ops, func(op agentproto.FlowOp) bool {
			return op.Node != nil && op.Node.Script != nil && flowOnce.MatchString(op.Node.Script.Code)
		}):
			return "it runs a command that cannot be taken back, such as a release. Keep that only when their words say plainly that this is what is to happen. When they leave open what is meant, leave ops empty and ask"
		}
	}
	return ""
}

// flowDrawnIn reads the change out of a model's answer and puts it into the
// drawing.
func (s *Service) flowDrawnIn(in agentproto.FlowDraw, answer string) (out agentproto.FlowDrawn, err error) {
	var got struct {
		Ops   []json.RawMessage `json:"ops"`
		Say   string            `json:"say"`
		Name  string            `json:"name"`
		About string            `json:"about"`
	}
	open, end := strings.Index(answer, "{"), strings.LastIndex(answer, "}")
	if open < 0 || end < open {
		return out, errors.New("it is not the JSON object that was asked for")
	}
	if err := json.Unmarshal(closed(answer[open:end+1]), &got); err != nil {
		return out, fmt.Errorf("it is not the JSON object that was asked for: %w", err)
	}
	oneLine := func(s string) string { return strings.Join(strings.Fields(agentproto.PlainDigestText(s)), " ") }
	out = agentproto.FlowDrawn{Drawing: in.Drawing, Say: oneLine(got.Say), Name: oneLine(got.Name), About: oneLine(got.About)}
	if out.Say == "" {
		return out, errors.New("say is missing")
	}
	if in.For == agentproto.FlowDrawKeep && out.Name == "" {
		return out, errors.New("name is missing")
	}
	if len(got.Ops) == 0 {
		switch in.For {
		case agentproto.FlowDrawMend:
			if !strings.ContainsAny(out.Say, "?？") {
				return out, errors.New("nothing was put right, and say asks nothing")
			}
		case agentproto.FlowDrawJudge:
			return out, errors.New("nothing was put in the place of the node")
		}
		return out, nil
	}
	ops, err := flowDrawOps(in.Drawing, got.Ops)
	if err != nil {
		return out, err
	}
	if in.For == agentproto.FlowDrawJudge {
		if ops, err = flowJudgeOps(in, ops); err != nil {
			return out, err
		}
	}
	if err := s.flowWhoIs(in, ops); err != nil {
		return out, err
	}
	mod := s.sched.flows.mod
	if in.Keeps {
		if ops, err = mod.OwnOps(ops); err != nil {
			return out, err
		}
	}
	if err := s.flowCodeReads(in.Drawing, ops); err != nil {
		return out, err
	}
	out.Ops = flow.NameOps(in.Drawing, ops)
	if out.Drawing, err = flow.Edit(in.Drawing, out.Ops); err != nil {
		return out, err
	}
	if in.For == agentproto.FlowDrawMend && in.Words == "" {
		if err := flowMendFits(in.Drawing, out.Drawing); err != nil {
			return out, err
		}
	}
	return out, flowAddsUp(in.Drawing, out.Drawing, in.For == agentproto.FlowDrawMend)
}
