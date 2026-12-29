//go:build !ios && !android

package agentsvc

import (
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

// Code written from words (docs/specs/workflows.md 3.6). In the app the user
// writes a sentence under a rule or a script, and the AI provider of the
// settings writes the code that stands under it. In a chat the agent writes
// the code itself (flow_tool_scripts.go). Nothing is kept here: the app puts
// what comes back into the Workflow, where the user reads what it may use.

// flowWriteTokens is room for a script of a few screens.
const flowWriteTokens = 6000

// flowTries is how often a model is asked until it says something that can be
// used. The last time it may think first, which takes far longer.
const flowTries = 3

const (
	// flowWriteCases has the model say what the words mean apart from its code,
	// and Kong holds the one against the other.
	flowWriteCases = ` After the block write one line that begins with CASES: and gives three to six examples as a JSON list, [{"knows": {"files": ["a/b.go", "c.md"]}, "gives": <what the rule gives then>}]. knows has the names the rule reads. Take the examples from the words, not from your code: some where it holds, some where it does not, and the ones it would be easy to get wrong, with paths as deep and as named as this project has them. Kong works the rule out for each of them.`
	// flowWriteCannot is the answer to words that no code can do.
	flowWriteCannot = `answer with one line instead of any code:
CANNOT: one short sentence to the person that says why, and that %s can do it instead. In the language the person reads, in everyday words, with none of the names that code uses. That the project has no such file yet is no reason.`
)

// flowWriteAsk reads what is to be written: the words, the code as it is,
// and what kind of code the place takes.
func flowWriteAsk(in agentproto.FlowWrite) (words, now, what string, err error) {
	n := in.Node
	if in.Script {
		if n.Script != nil {
			words, now = n.Script.Words, n.Script.Code
		}
		what = "the script of this node: the body of an async function."
	} else {
		var cond *agentproto.FlowCondition
		switch {
		case in.Cond == agentproto.FlowCondNeeded:
			cond, what = n.Needed, "the rule that says whether this node is needed: true or false."
		case in.Cond == agentproto.FlowCondRule && n.Kind == agentproto.FlowNodeEach:
			cond, what = n.Rule, "the rule of this each: the list its body runs over."
		case in.Cond == agentproto.FlowCondRule:
			cond, what = n.Rule, "the rule of this branch: the id of one of its exits."
		case in.Cond >= 0 && in.Cond < len(n.Holds):
			cond, what = &n.Holds[in.Cond], "a rule this node holds on: true or false."
		}
		if cond == nil {
			return "", "", "", fmt.Errorf("%w: the node has no rule at that place", flow.ErrRefused)
		}
		words, now = cond.Words, cond.Rule
	}
	if words = strings.TrimSpace(words); words == "" {
		return "", "", "", fmt.Errorf("%w: say in words what it is to do first", flow.ErrRefused)
	}
	return words, strings.TrimSpace(now), what, nil
}

// flowWriteProject tells where the files are of the project the code works in
// next: what a rule calls the interface has a folder there.
func (s *Service) flowWriteProject(ctx context.Context, in agentproto.FlowWrite) string {
	proj, ok := s.store.FindProject(in.ProjectID)
	if !ok {
		return ""
	}
	files := flowProjectFiles(ctx, proj.RootPath)
	if files == "" {
		return ""
	}
	said := "\nTHE PROJECT " + fmt.Sprintf("%q", proj.Name) + ", which the next run works in. Where its files are, so that the code names the folders that are there:\n" + files + "\n"
	if in.Everywhere {
		said += "The Workflow goes with other projects too, which have other folders: name what most projects have, and the folders of this one beside them.\n"
	}
	return said
}

// flowWritePrompt is what the model is asked: how rules and scripts are
// written, the node and the nodes around it, and the words.
func flowWritePrompt(in agentproto.FlowWrite, d agentproto.FlowDrawing, project, words, now, what string) string {
	var b strings.Builder
	b.WriteString("You write code for a Workflow of the app Kong: nodes joined by wires, which a run goes through from node to node. This is how its rules and scripts are written.\n\n")
	b.WriteString(flowCodeGuide)
	n := in.Node
	fmt.Fprintf(&b, "\n\nTHE NODE: id %q, kind %s, name %q.\n", n.ID, n.Kind, n.Name)
	if exits := agentproto.FlowExitsOf(n); len(exits) > 0 {
		b.WriteString("ITS EXITS:")
		for _, id := range exits {
			fmt.Fprintf(&b, " %q", id)
			if i := slices.IndexFunc(n.Exits, func(e agentproto.FlowExit) bool { return e.ID == id }); i >= 0 && n.Exits[i].Name != "" {
				fmt.Fprintf(&b, " (%s)", n.Exits[i].Name)
			}
		}
		b.WriteString(".\n")
	}
	if len(in.Fields) > 0 {
		// A kind of the person's own: whoever uses a node of it fills these
		// in, and the words name them as the person does.
		b.WriteString("ITS FIELDS, each a string the script reads as flow.fields.<id>:\n")
		for _, f := range in.Fields {
			fmt.Fprintf(&b, "- %s: %q", f.ID, f.Label)
			switch f.Kind {
			case agentproto.FlowFieldChoice:
				fmt.Fprintf(&b, ", one of %q", f.Options)
			case agentproto.FlowFieldSwitch:
				fmt.Fprintf(&b, ", a switch: %q when on, empty when off", agentproto.FlowFieldOn)
			case agentproto.FlowFieldLines:
				b.WriteString(", several lines")
			}
			if f.Default != "" {
				fmt.Fprintf(&b, ", at first %q", f.Default)
			}
			b.WriteString("\n")
		}
	} else if len(n.Fields) > 0 {
		b.WriteString("ITS FIELDS (flow.fields):")
		for _, name := range slices.Sorted(func(yield func(string) bool) {
			for name := range n.Fields {
				if !yield(name) {
					return
				}
			}
		}) {
			fmt.Fprintf(&b, " %s = %q", name, n.Fields[name])
		}
		b.WriteString(".\n")
	}
	if len(d.Nodes) > 0 {
		b.WriteString("THE NODES OF THE WORKFLOW (id, kind, name):\n")
		for _, o := range d.Nodes {
			fmt.Fprintf(&b, "- %s, %s, %q\n", o.ID, o.Kind, o.Name)
		}
	}
	b.WriteString(project + "\nWRITE " + what + "\nFROM THESE WORDS:\n\"\"\"\n" + words + "\n\"\"\"\n" + flowSpeaks(in.Language) + "\n")
	if now != "" {
		b.WriteString("THE CODE AS IT IS NOW (keep what the words do not change):\n```js\n" + now + "\n```\n")
	}
	if in.Script {
		b.WriteString("\nA script can run every command, read every file, compare and count. Only when the words ask how good, right or risky something is, ")
		fmt.Fprintf(&b, flowWriteCannot, "a review")
	} else {
		b.WriteString("\nWhen the words ask for what no rule can tell, ")
		fmt.Fprintf(&b, flowWriteCannot, "a review, which judges, or a script, which looks and measures,")
	}
	b.WriteString("\n")
	b.WriteString("\nElse answer with the code alone in one ```js block.")
	if in.Script {
		b.WriteString(" The code is the body alone: no function around it, or it would never run. After the block write one line that begins with GRANTS: and gives script.grants as JSON, with exactly what the code uses and no more; {} when it uses nothing.")
	} else {
		b.WriteString(flowWriteCases)
	}
	b.WriteString(" Write nothing else.")
	return b.String()
}

// flowWriteRefusal is why the model says that no code can do what the words
// ask for, "" when it wrote some.
func flowWriteRefusal(answer string) string {
	why, ok := strings.CutPrefix(strings.TrimSpace(answer), "CANNOT:")
	if !ok || strings.Contains(why, "```") {
		return ""
	}
	return strings.TrimSpace(why)
}

// flowWrittenParts takes a model's answer apart: the code of its block, and
// the grants named after it.
func flowWrittenParts(answer string) (code string, grants agentproto.FlowGrants) {
	code, after := answer, answer
	if open := strings.Index(answer, "```"); open >= 0 {
		rest := answer[open+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:] // the first line names the language
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			code, after = rest[:end], rest[end+3:]
		}
	} else {
		code, _, _ = strings.Cut(code, "GRANTS:")
		code, _, _ = strings.Cut(code, "CASES:")
	}
	if at := strings.Index(after, "GRANTS:"); at >= 0 {
		tail := after[at:]
		if open, end := strings.Index(tail, "{"), strings.LastIndex(tail, "}"); open >= 0 && end > open {
			_ = json.Unmarshal([]byte(tail[open:end+1]), &grants)
		}
	}
	clean := func(list []string) []string {
		var out []string
		for _, s := range list {
			if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return out
	}
	grants.Commands, grants.Addresses, grants.Sessions = clean(grants.Commands), clean(grants.Addresses), clean(grants.Sessions)
	return strings.TrimSpace(code), grants
}

// flowNamedExits finds what a script gives as its exit, and flowNamed the words
// in that which stand for an exit and are not compared with something.
var (
	flowNamedExits = regexp.MustCompile(`\bexit\s*:\s*([^,}\n]*)`)
	flowNamed      = regexp.MustCompile("(?:^|[?:])\\s*[\"'`]([^\"'`]*)[\"'`]")
)

// flowScriptFits gives a script a model wrote what its code uses, where that is
// plain from the code: the files, the task and a message to the user, and no more
// than that. Which commands, addresses and computers only the model can name. It
// is told when it named none for a call it makes, and when the script leaves by
// an exit that is not there.
func flowScriptFits(sc *agentproto.FlowScript, exits []agentproto.FlowExit) error {
	uses := func(call string) bool { return strings.Contains(sc.Code, "kong."+call) }
	g := &sc.Grants
	g.Files, g.Task, g.Tell = uses("files."), uses("task("), uses("tell(")
	for _, k := range []struct {
		call, name string
		list       []string
	}{{"run(", "commands", g.Commands}, {"fetch(", "addresses", g.Addresses}, {"agent(", "sessions", g.Sessions}} {
		if uses(k.call) && len(k.list) == 0 {
			return fmt.Errorf("the code calls kong.%s) and its grants name no %s", k.call, k.name)
		}
	}
	for _, at := range flowNamedExits.FindAllStringSubmatch(sc.Code, -1) {
		for _, m := range flowNamed.FindAllStringSubmatch(at[1], -1) {
			known := m[1] == "" || m[1] == agentproto.FlowExitOK || m[1] == agentproto.FlowExitNo
			if !known && !slices.ContainsFunc(exits, func(e agentproto.FlowExit) bool { return e.ID == m[1] }) {
				return fmt.Errorf("the code leaves by the exit %q, which is not there: \"\" is the way for what holds, and \"no\" for what does not", m[1])
			}
		}
	}
	return nil
}

// errDisagree says that a rule and what the model says its words mean do not
// agree.
var errDisagree = errors.New("the rule and your examples do not agree")

// flowWriteFits works a rule out for the examples the model gave with it, and
// says where the two do not agree.
func flowWriteFits(ctx context.Context, engine FlowEngine, n agentproto.FlowNode, code, answer string) error {
	_, tail, ok := strings.Cut(answer, "CASES:")
	if !ok {
		return nil
	}
	var cases []struct {
		Knows map[string]any `json:"knows"`
		Gives any            `json:"gives"`
	}
	if err := json.NewDecoder(strings.NewReader(tail)).Decode(&cases); err != nil {
		return fmt.Errorf("CASES cannot be read: %w", err)
	}
	var wrong []string
	for _, k := range cases {
		knows, _ := json.Marshal(k.Knows)
		want, _ := json.Marshal(k.Gives)
		got, err := engine.RuleGives(ctx, code, k.Knows)
		if err != nil {
			wrong = append(wrong, fmt.Sprintf("for %s the rule fails: %v", knows, err))
			continue
		}
		if exit, named := got.(string); named && n.Kind == agentproto.FlowNodeBranch && !slices.Contains(agentproto.FlowExitsOf(n), exit) {
			return fmt.Errorf("the rule gives %q, and the exits of the node are %q", exit, agentproto.FlowExitsOf(n))
		}
		if is, _ := json.Marshal(got); string(is) != string(want) {
			wrong = append(wrong, fmt.Sprintf("for %s the rule gives %s, and your example says %s", knows, is, want))
		}
	}
	if len(wrong) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s. Read the words again and put right whichever is wrong. Leave out an example that the words do not settle", errDisagree, strings.Join(wrong, "; "))
}

// WriteFlowCode has the AI provider of the settings write the code of a rule
// or a script from its words. Code that cannot be read is sent back to the
// model with what is wrong with it, and so is a rule that does not do what the
// model itself says the words mean.
func (s *Service) WriteFlowCode(ctx context.Context, in agentproto.FlowWrite) (agentproto.FlowWritten, error) {
	var out agentproto.FlowWritten
	mod, engine := s.sched.flows.mod, s.FlowEngine()
	if mod == nil || engine == nil {
		return out, errors.New("Workflows are not running on this computer")
	}
	if in.Words != "" || in.Own != nil {
		return s.writeFlowKind(ctx, in)
	}
	words, now, what, err := flowWriteAsk(in)
	if err != nil {
		return out, err
	}
	gw, ok := s.gatewayAuxSource()
	if !ok {
		return out, ErrNoIssueModel
	}
	var drawing agentproto.FlowDrawing
	if id := strings.TrimSpace(in.Template); id != "" {
		if tpl, err := mod.Template(id, 0); err == nil {
			drawing = tpl.Drawing
		}
	} else if id := strings.TrimSpace(in.Flow); id != "" {
		if st, err := mod.State(id); err == nil {
			drawing = st.Drawing()
		}
	}
	prompt := flowWritePrompt(in, drawing, s.flowWriteProject(ctx, in), words, now, what)
	var refused error
	var answer string
	elsewhere, vague := false, ""
	for try := range flowTries {
		ask := prompt
		if refused != nil {
			ask += "\n\nYour last answer could not be used: " + refused.Error() + "\nThis was it:\n" + answer + "\nAnswer again in the same form."
		}
		answer, err = gw.ask(ctx, ask, flowWriteTokens, try == flowTries-1)
		if err != nil {
			return out, err
		}
		if out.Cannot = flowWriteRefusal(answer); out.Cannot != "" {
			return out, nil
		}
		code, grants := flowWrittenParts(answer)
		switch {
		case code == "":
			refused = errors.New("there was no code in it")
		case in.Script:
			sc := &agentproto.FlowScript{Words: words, Code: code, Grants: grants}
			if refused = engine.CheckScript(code, len(in.Fields)+len(in.Node.Fields) > 0); refused == nil {
				refused = flowScriptFits(sc, in.Node.Exits)
			}
			if refused == nil {
				out.Script = sc
				return out, nil
			}
		default:
			// A rule is one expression: a semicolon after it would make it
			// a statement that gives nothing.
			code = strings.TrimSpace(strings.TrimRight(code, "; \t\r\n"))
			if refused = engine.CheckRule(code); refused == nil {
				refused = flowWriteFits(ctx, engine, in.Node, code, answer)
			}
			picks := s.flowPicks(ctx, in.ProjectID, code)
			if errors.Is(refused, errDisagree) && picks != nil && picks.Files > 0 {
				vague = code
			}
			if refused == nil && !elsewhere && picks != nil && picks.Files == 0 {
				// It says so once: the project may have none of what the words name.
				elsewhere = true
				refused = errors.New("not one file of the project makes a difference to this rule: what it looks for is not there. Name the folders of the list above that are what the words mean. When the project has none of that, give the same rule again, and not CANNOT: there may be some later")
			}
			if refused == nil {
				out.Rule = code
				return out, nil
			}
		}
	}
	if vague != "" {
		// The words leave open which files they mean. The user sees which ones it
		// came to, and says it more exactly.
		out.Rule = vague
		return out, nil
	}
	return out, errNothingWritten(refused)
}
