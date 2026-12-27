//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// flowWritePrompt is what the model is asked: how rules and scripts are
// written, the node and the nodes around it, and the words.
func flowWritePrompt(in agentproto.FlowWrite, d agentproto.FlowDrawing, words, now, what string) string {
	var b strings.Builder
	b.WriteString("You write code for a Workflow of the app Kong: nodes joined by wires, which a run goes through from node to node. This is how its rules and scripts are written.\n\n")
	b.WriteString(flowGuide)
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
	b.WriteString("\nWRITE " + what + "\nFROM THESE WORDS:\n\"\"\"\n" + words + "\n\"\"\"\n")
	if now != "" {
		b.WriteString("THE CODE AS IT IS NOW (keep what the words do not change):\n```js\n" + now + "\n```\n")
	}
	b.WriteString("\nAnswer with the code alone in one ```js block.")
	if in.Script {
		b.WriteString(" After the block write one line that begins with GRANTS: and gives script.grants as JSON, with exactly what the code uses and no more; {} when it uses nothing.")
	}
	b.WriteString(" Write nothing else.")
	return b.String()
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
	} else if at := strings.Index(code, "GRANTS:"); at >= 0 {
		code = code[:at]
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

// WriteFlowCode has the AI provider of the settings write the code of a rule
// or a script from its words. Code that cannot be read is sent back to the
// model once with what is wrong with it.
func (s *Service) WriteFlowCode(ctx context.Context, in agentproto.FlowWrite) (agentproto.FlowWritten, error) {
	var out agentproto.FlowWritten
	mod, engine := s.sched.flows.mod, s.FlowEngine()
	if mod == nil || engine == nil {
		return out, errors.New("Workflows are not running on this computer")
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
	prompt := flowWritePrompt(in, drawing, words, now, what)
	var refused error
	for range 2 {
		ask := prompt
		if refused != nil {
			ask += "\n\nYour last answer could not be used: " + refused.Error() + "\nAnswer again in the same form."
		}
		answer, err := gw.ask(ctx, ask, flowWriteTokens)
		if err != nil {
			return out, err
		}
		code, grants := flowWrittenParts(answer)
		switch {
		case code == "":
			refused = errors.New("there was no code in it")
		case in.Script:
			if refused = engine.CheckScript(code); refused == nil {
				out.Script = &agentproto.FlowScript{Words: words, Code: code, Grants: grants}
				return out, nil
			}
		default:
			// A rule is one expression: a semicolon after it would make it
			// a statement that gives nothing.
			code = strings.TrimSpace(strings.TrimRight(code, "; \t\r\n"))
			if refused = engine.CheckRule(code); refused == nil {
				out.Rule = code
				return out, nil
			}
		}
	}
	return out, fmt.Errorf("%w: the model wrote nothing that can be used (%s). Try again, or say it in other words", flow.ErrRefused, strings.TrimRight(refused.Error(), "."))
}
