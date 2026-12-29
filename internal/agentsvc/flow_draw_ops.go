//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// What a model wrote of a change is read here, and what is wrong with it goes
// back to the model (flow_draw.go).

// flowWhoIs looks at the agents that new and changed nodes name: each is one
// that Kong knows, on a computer of the user, and with a model only where the
// user named one. A model likes to make them up.
func (s *Service) flowWhoIs(in agentproto.FlowDraw, ops []agentproto.FlowOp) error {
	for _, op := range ops {
		if op.Node == nil {
			continue
		}
		had := map[agentproto.FlowAgent]bool{}
		if was, ok := in.Drawing.Node(op.Node.ID); ok {
			_ = eachAgent(&was, func(who *agentproto.FlowAgent) error { had[*who] = true; return nil })
		}
		if err := eachAgent(op.Node, func(who *agentproto.FlowAgent) error {
			if had[*who] {
				return nil
			}
			if who.Agent != "" {
				known, ok := agentproto.ParseEngine(who.Agent)
				if !ok {
					return fmt.Errorf("the node %s: there is no agent %q. Leave who out unless the person names an agent", op.Node.ID, who.Agent)
				}
				who.Agent = known
			}
			if who.Model != "" && !speaksOf(in.Words, who.Model) {
				return fmt.Errorf("the node %s: the person named no model %q. Leave who.model and who.effort out", op.Node.ID, who.Model)
			}
			if who.Computer == "" {
				return nil
			}
			at, err := s.FlowLink().Find(who.Computer)
			who.Computer = cmp.Or(at, s.thisComputer())
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// speaksOf reports whether words name a model, as people do: by a part of its
// name that is a word of its own, such as "opus", or by its number.
func speaksOf(words, model string) bool {
	parts := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' })
	}
	said := strings.ToLower(words)
	for _, part := range parts(model[strings.LastIndexByte(model, '/')+1:]) {
		if known, ok := agentproto.ParseEngine(part); ok && known != "" || part == "gpt" {
			continue // that is the agent
		}
		if len(part) > 1 && strings.Contains(said, part) {
			return true
		}
	}
	return false
}

// flowDrawOps reads the changes to the letter, each changed node with what the
// drawing has of it.
func flowDrawOps(d agentproto.FlowDrawing, all []json.RawMessage) ([]agentproto.FlowOp, error) {
	const shape = "A change is one of {op: add, node}, {op: set, node}, {op: remove, id}, {op: off, id}, {op: on, id}, {op: wire, wire}, and {op: unwire, id}"
	nodes := map[string]agentproto.FlowNode{}
	for _, n := range d.Nodes {
		nodes[n.ID] = n
	}
	// A wire that is there already is drawn once, and one that went with its node
	// is not taken away again: a model likes to write the whole way out.
	type way struct{ from, exit, to string }
	ways := map[string]way{}
	for _, w := range d.Wires {
		ways[w.ID] = way{w.From, w.Exit, w.To}
	}
	drawn := func(op agentproto.FlowOp) bool {
		switch {
		case op.Op == agentproto.FlowOpUnwire:
			_, there := ways[op.ID]
			delete(ways, op.ID)
			return !there && slices.ContainsFunc(d.Wires, func(w agentproto.FlowWire) bool { return w.ID == op.ID })
		case op.Op == agentproto.FlowOpRemove:
			maps.DeleteFunc(ways, func(_ string, w way) bool { return w.from == op.ID || w.to == op.ID })
		case op.Op == agentproto.FlowOpWire && op.Wire != nil:
			new := way{op.Wire.From, op.Wire.Exit, op.Wire.To}
			for id, w := range ways {
				if w == new && id != op.Wire.ID {
					return true
				}
			}
			ways[cmp.Or(op.Wire.ID, fmt.Sprintf("~%d", len(ways)))] = new
		}
		return false
	}
	ops := make([]agentproto.FlowOp, 0, len(all))
	for i, raw := range all {
		var part struct {
			Op   string          `json:"op"`
			ID   string          `json:"id"`
			Node json.RawMessage `json:"node"`
		}
		if err := json.Unmarshal(raw, &part); err != nil {
			return nil, fmt.Errorf("in ops, change %d: %w. %s", i+1, err, shape)
		}
		if part.Op == agentproto.FlowOpSet {
			var named struct{ ID string }
			_ = json.Unmarshal(part.Node, &named)
			// The change may name the node, as it does to take one out.
			named.ID = cmp.Or(named.ID, part.ID)
			was, ok := nodes[named.ID]
			if !ok {
				return nil, fmt.Errorf("in ops, change %d: there is no node %q to set", i+1, named.ID)
			}
			whole, err := overlay(was, part.Node)
			if err != nil {
				return nil, fmt.Errorf("in ops, change %d: %w", i+1, err)
			}
			raw, _ = json.Marshal(map[string]json.RawMessage{"op": json.RawMessage(`"set"`), "node": whole})
		}
		var op agentproto.FlowOp
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&op); err != nil {
			return nil, fmt.Errorf("in ops, change %d: %s. %s. A node is {id, kind, name, work, who, holds, needed, reaches, exits, rule, script, own, fields}, where rule, needed and each of holds is a condition such as {kind: \"rule\", words, rule}, and a wire {from, exit, to}",
				i+1, strings.TrimPrefix(err.Error(), "json: "), shape)
		}
		if op.Op == agentproto.FlowOpWire && op.Wire != nil && op.Wire.From == op.Wire.To {
			return nil, fmt.Errorf("in ops, change %d: the node %s would lead to itself and never end. The way back goes to the node whose work it is about, and a way that is not drawn needs no wire", i+1, op.Wire.From)
		}
		if op.Node != nil && op.Node.ID != "" {
			nodes[op.Node.ID] = *op.Node
		}
		if !drawn(op) {
			ops = append(ops, op)
		}
	}
	return ops, nil
}

// overlay lays what a change says of a node over the node as it is: what is
// left out stays, null takes away, and a list comes whole.
func overlay(was agentproto.FlowNode, change json.RawMessage) (json.RawMessage, error) {
	raw, err := json.Marshal(was)
	if err != nil {
		return nil, err
	}
	var base, over map[string]any
	if err := json.Unmarshal(raw, &base); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(change, &over); err != nil {
		return nil, err
	}
	var lay func(base, over map[string]any)
	lay = func(base, over map[string]any) {
		for k, v := range over {
			switch v := v.(type) {
			case nil:
				delete(base, k)
			case map[string]any:
				// A condition of another kind is another condition: nothing of
				// the old one stays in it.
				if in, ok := base[k].(map[string]any); ok && (v["kind"] == nil || v["kind"] == in["kind"]) {
					lay(in, v)
					continue
				}
				base[k] = v
			default:
				base[k] = v
			}
		}
	}
	lay(base, over)
	return json.Marshal(base)
}

// flowCodeReads says what is wrong with the rules and scripts of new and
// changed nodes, without running them. A rule is one expression: what a model
// puts behind it is taken off.
func (s *Service) flowCodeReads(was agentproto.FlowDrawing, ops []agentproto.FlowOp) error {
	engine := s.FlowEngine()
	var look func(n *agentproto.FlowNode) error
	look = func(n *agentproto.FlowNode) error {
		if n == nil {
			return nil
		}
		rules := []*agentproto.FlowCondition{n.Needed, n.Rule}
		for i := range n.Holds {
			rules = append(rules, &n.Holds[i])
		}
		for _, r := range rules {
			if r == nil || r.Kind != agentproto.FlowFactRule {
				continue
			}
			if r.Rule = strings.TrimSpace(strings.TrimRight(r.Rule, "; \t\r\n")); r.Rule == "" {
				return fmt.Errorf("the rule %q of the node %s has no code in rule", r.Words, n.ID)
			}
			if err := engine.CheckRule(r.Rule); err != nil {
				return fmt.Errorf("the rule %q of the node %s: %w", r.Words, n.ID, err)
			}
		}
		if n.Script != nil && n.Own == "" && strings.TrimSpace(n.Script.Code) != "" {
			if err := engine.CheckScript(n.Script.Code, len(n.Fields) > 0); err != nil {
				return fmt.Errorf("the script of the node %s: %w", n.ID, err)
			}
			// A script that stays as it is keeps what the user granted it.
			if old, ok := was.Node(n.ID); !ok || old.Script == nil || old.Script.Code != n.Script.Code {
				if err := flowScriptFits(n.Script, n.Exits); err != nil {
					return fmt.Errorf("the script of the node %s: %w", n.ID, err)
				}
			}
		}
		if n.Body != nil {
			for i := range n.Body.Nodes {
				if err := look(&n.Body.Nodes[i]); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, op := range ops {
		if err := look(op.Node); err != nil {
			return err
		}
	}
	return nil
}

// flowAddsUp says what a change left that does not add up: what it brought
// about itself, or for one that mends all of it.
func flowAddsUp(was, now agentproto.FlowDrawing, mends bool) error {
	before := was.Marks()
	if mends {
		before = nil
	}
	wrong := newFaults(before, now)
	if len(wrong) == 0 {
		return nil
	}
	return errors.New("with it the drawing does not add up:\n- " + strings.Join(wrong, "\n- "))
}

// flowJudgeOps puts the review or the script a model wrote in the place of the
// node whose code cannot tell what it was to, and moves the wires of its ways
// over: the first is ok now, and the last no.
func flowJudgeOps(in agentproto.FlowDraw, ops []agentproto.FlowOp) ([]agentproto.FlowOp, error) {
	at := slices.IndexFunc(ops, func(op agentproto.FlowOp) bool {
		return op.Node != nil && (op.Node.Kind == agentproto.FlowNodeReview || op.Node.Kind == agentproto.FlowNodeScript)
	})
	old, ok := in.Drawing.Node(in.Node)
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: there is no node %q in the drawing", flow.ErrRefused, in.Node)
	case at < 0 || ops[at].Node.Kind == old.Kind:
		return nil, fmt.Errorf("the node %s is still a %s, and that is what cannot tell it", old.ID, old.Kind)
	}
	n := *ops[at].Node
	for i := 1; ; i++ {
		n.ID = fmt.Sprintf("%s-%d", n.Kind, i)
		if _, used := in.Drawing.Node(n.ID); !used {
			break
		}
	}
	n.Stage, n.X, n.Y, n.Exits, n.Rule = cmp.Or(n.Stage, old.Stage), old.X, old.Y, nil, nil
	if n.Kind == agentproto.FlowNodeReview {
		n.Script = nil
	}
	// The old one takes its wires along.
	out := []agentproto.FlowOp{{Op: agentproto.FlowOpRemove, ID: old.ID}, {Op: agentproto.FlowOpAdd, Node: &n}}
	ways := agentproto.FlowExitsOf(old)
	for _, w := range in.Drawing.Wires {
		if w.From != old.ID && w.To != old.ID {
			continue
		}
		moved := agentproto.FlowWire{From: w.From, Exit: w.Exit, To: w.To}
		if w.To == old.ID {
			moved.To = n.ID
		}
		if w.From == old.ID {
			switch at := slices.Index(ways, w.Exit); {
			case at == 0:
				moved.Exit = agentproto.FlowExitOK
			case at == len(ways)-1:
				moved.Exit = agentproto.FlowExitNo
			default:
				return nil, fmt.Errorf("%w: the node %s goes on in more ways than a review or a script has", flow.ErrRefused, old.ID)
			}
			moved.From = n.ID
		}
		out = append(out, agentproto.FlowOp{Op: agentproto.FlowOpWire, Wire: &moved})
	}
	return out, nil
}

// closed is a JSON text with the brackets closed that were left open, and
// without those that close nothing. Deep in
// an answer a small model loses count of them, and loses it again when asked
// once more.
func closed(text string) []byte {
	if json.Valid([]byte(text)) {
		return []byte(text)
	}
	var out, open []byte
	inside, escaped := false, false
	for i := range len(text) {
		c := text[i]
		switch {
		case inside:
			inside, escaped = c != '"' || escaped, c == '\\' && !escaped
		case c == '"':
			inside = true
		case c == '{':
			open = append(open, '}')
		case c == '[':
			open = append(open, ']')
		case c == '}' || c == ']':
			at, next := bytes.LastIndexByte(open, c), strings.TrimSpace(text[i+1:])
			if at < 0 || at < len(open)-1 && next != "" && next[0] == open[len(open)-1] {
				continue // one too many
			}
			for len(open)-1 > at {
				out, open = append(out, open[len(open)-1]), open[:len(open)-1]
			}
			open = open[:at]
		}
		out = append(out, c)
	}
	for len(open) > 0 {
		out, open = append(out, open[len(open)-1]), open[:len(open)-1]
	}
	return out
}
