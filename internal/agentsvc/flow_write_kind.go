//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// A node of the user's own written from a sentence (docs/specs/workflows.md
// 3.6): what it is called, its mark, what whoever uses it fills in, its exits,
// and its script. The sheet shows all of it, and nothing is kept until the user
// says so.

const flowKindAnswer = `A NODE OF THE PERSON'S OWN is a script kept under a name, for every Workflow. They say what it is to do, and you write all of it.

YOUR ANSWER has two parts and nothing else. First a ` + "```json" + ` block:
{"name": "...", "about": "...", "mark": "...", "fields": [{"id": "...", "label": "...", "kind": "...", "options": ["..."], "default": "..."}], "exits": [{"id": "...", "name": "..."}]}
- name has two or three words, and about is one short line, without a full stop, that stands beside it in a menu.
- mark is the small picture of its nodes, one of: %s.
- fields are what differs from one use to the next, and no more than that: none when nothing does. The script reads each as the string flow.fields.<id>, where id is a short word in small English letters. label is what the person reads. kind is text (one line), lines, choice (options says what can be chosen), or switch ("true" when on, empty when off).
- A key, an account, or an address that the person alone has is a field, and its label says what goes in: the script cannot know it. A message to a team chat, for one, goes with kong.fetch to the webhook address that the person fills in, and grants name its host. What it says is flow.before and flow.wanted, and a field only when the words ask for a text of their own.
- exits are ways on beside the two that every script has, "" for what went well and "no" for what did not. Leave them out unless the work can go on in more ways than those.
Then the script, the body of an async function, in a ` + "```js" + ` block, and after that block one line that begins with GRANTS: and gives script.grants as JSON, with exactly what the code uses and no more; {} when it uses nothing.
The code is the body alone: no function around it, or it would never run.`

// flowKindPrompt asks for the kind.
func flowKindPrompt(words, language string, now *agentproto.FlowKind) string {
	var b strings.Builder
	b.WriteString("You write a node for the Workflows of the app Kong: nodes joined by wires, which a run goes through from node to node. This is how scripts are written.\n\n")
	b.WriteString(flowScriptGuide + "\n\n")
	fmt.Fprintf(&b, flowKindAnswer, strings.Join(agentproto.FlowKindMarks, ", "))
	if now != nil && strings.TrimSpace(now.Script.Code) != "" {
		was := agentproto.FlowKind{Name: now.Name, About: now.About, Mark: now.Mark, Fields: now.Fields, Exits: now.Exits}
		raw, _ := json.Marshal(was)
		grants, _ := json.Marshal(now.Script.Grants)
		fmt.Fprintf(&b, "\n\nTHE NODE AS IT IS NOW. Keep what the words do not change, the ids of its fields and exits above all:\n```json\n%s\n```\n```js\n%s\n```\nGRANTS: %s", raw, now.Script.Code, grants)
	}
	b.WriteString("\n\nTHE PERSON SAYS:\n\"\"\"\n" + agentproto.TruncateRunes(words, flowChooseRunes) + "\n\"\"\"\n" + flowSpeaks(language) + "Write name, about, every label, and every text that the script returns in the language of these words.")
	return b.String()
}

// fenced takes the blocks out of a model's answer: the language each names,
// what is in it, and what stands behind it.
func fenced(answer string) (blocks []struct{ lang, body, after string }) {
	rest := answer
	for {
		_, in, ok := strings.Cut(rest, "```")
		if !ok {
			return blocks
		}
		lang, body, _ := strings.Cut(in, "\n")
		body, after, ok := strings.Cut(body, "```")
		blocks = append(blocks, struct{ lang, body, after string }{strings.ToLower(strings.TrimSpace(lang)), body, after})
		if !ok {
			return blocks
		}
		rest = after
	}
}

// flowKindIn reads the kind out of a model's answer.
func flowKindIn(answer, words string) (k agentproto.FlowKind, err error) {
	blocks := fenced(answer)
	at := slices.IndexFunc(blocks, func(b struct{ lang, body, after string }) bool { return b.lang != "json" })
	if at < 0 {
		return k, errors.New("there is no ```js block in it")
	}
	about := ""
	if at > 0 {
		about = blocks[0].body
	} else {
		about, _, _ = strings.Cut(answer, "```")
	}
	open, end := strings.Index(about, "{"), strings.LastIndex(about, "}")
	if open < 0 || end < open {
		return k, errors.New("there is no ```json block in it")
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(about[open : end+1])))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&k); err != nil {
		return k, fmt.Errorf("the ```json block: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	code, grants := flowWrittenParts("```js\n" + blocks[at].body + "```" + blocks[at].after)
	k.Name, k.About = strings.TrimSpace(k.Name), strings.TrimRight(strings.TrimSpace(k.About), ".。")
	k.Script = agentproto.FlowScript{Words: words, Code: code, Grants: grants}
	switch {
	case k.Name == "":
		return k, errors.New("name is missing")
	case code == "":
		return k, errors.New("there is no code in it")
	}
	if !slices.Contains(agentproto.FlowKindMarks, k.Mark) {
		k.Mark = agentproto.FlowKindMarks[0]
	}
	k.Exits = slices.DeleteFunc(k.Exits, func(e agentproto.FlowExit) bool {
		return e.ID == "" || e.ID == agentproto.FlowExitOK || e.ID == agentproto.FlowExitNo
	})
	for i, f := range k.Fields {
		switch f.Kind {
		case "", agentproto.FlowFieldText, agentproto.FlowFieldLines, agentproto.FlowFieldChoice, agentproto.FlowFieldSwitch:
		default:
			return k, fmt.Errorf("a field has no kind %q", f.Kind)
		}
		if f.ID == "" {
			return k, fmt.Errorf("field %d has no id", i+1)
		}
		k.Fields[i].Label = cmp.Or(strings.TrimSpace(f.Label), f.ID)
	}
	return k, nil
}

// writeFlowKind has the AI provider of the settings write a node of the user's
// own from words. What stands in the sheet already is changed as they say.
func (s *Service) writeFlowKind(ctx context.Context, in agentproto.FlowWrite) (out agentproto.FlowWritten, err error) {
	words, engine := strings.TrimSpace(in.Words), s.FlowEngine()
	if words == "" {
		return out, fmt.Errorf("%w: say in words what it is to do first", flow.ErrRefused)
	}
	gw, ok := s.gatewayAuxSource()
	if !ok {
		return out, ErrNoIssueModel
	}
	prompt := flowKindPrompt(words, in.Language, in.Own)
	var refused error
	wide := false
	for try := range flowTries {
		ask := prompt
		if refused != nil {
			ask += "\n\nYour last answer could not be used: " + refused.Error() + "\nAnswer again in the same form."
		}
		answer, err := gw.ask(ctx, ask, flowWriteTokens, try == flowTries-1)
		if err != nil {
			return out, err
		}
		var k agentproto.FlowKind
		if k, refused = flowKindIn(answer, words); refused != nil {
			continue
		}
		if refused = engine.CheckScript(k.Script.Code, true); refused == nil {
			refused = flowScriptFits(&k.Script, k.Exits)
		}
		if refused == nil && !wide && slices.Contains(k.Script.Grants.Addresses, "*") {
			// It says so once: the user may mean any address.
			wide, refused = true, errors.New("its grants open every address there is. Name the host that the words mean, such as hooks.slack.com for Slack. Give * again only when the person fills in an address that can be anywhere")
		}
		if refused == nil {
			if in.Own != nil {
				k.ID, k.Home, k.Version = in.Own.ID, in.Own.Home, in.Own.Version
			}
			out.Kind = &k
			return out, nil
		}
	}
	return out, errNothingWritten(refused)
}

// errNothingWritten is what the user hears when a model wrote no code at all.
func errNothingWritten(refused error) error {
	return fmt.Errorf("%w: the model wrote nothing that can be used (%s). Try again, or say it in other words", flow.ErrRefused, strings.TrimRight(refused.Error(), "."))
}
