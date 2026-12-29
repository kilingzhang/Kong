package workflows

import (
	"kong/internal/agentproto"
	"kong/locales"
)

// The texts that come with Kong stand in a drawing in English, and the user
// reads them in the language of the app. A model gets the drawing as the user
// reads it, so that they speak of the same and what it writes fits in; what it
// left alone goes back to how it is kept.

// wording gives what a text is kept as by what the user reads.
type wording map[string]string

// asRead is a drawing as the user reads it, and how its texts are kept.
func asRead(tx locales.Messages, d agentproto.FlowDrawing) (agentproto.FlowDrawing, wording) {
	out, kept := d.Clone(), wording{}
	textsOf(&out, func(s *string) {
		if read := say(tx, *s); read != *s {
			kept[read], *s = *s, read
		}
	})
	return out, kept
}

// back puts the texts that are still as the user read them back to how they are
// kept.
func (w wording) back(out *agentproto.FlowDrawn) {
	put := func(s *string) {
		if was, ok := w[*s]; ok {
			*s = was
		}
	}
	textsOf(&out.Drawing, put)
	for _, op := range out.Ops {
		if op.Node != nil {
			nodeTexts(op.Node, put)
		}
		if op.Wire != nil {
			put(&op.Wire.Why)
		}
	}
}

// textsOf goes over the texts of a drawing that the user reads.
func textsOf(d *agentproto.FlowDrawing, do func(*string)) {
	for i := range d.Nodes {
		nodeTexts(&d.Nodes[i], do)
	}
	for i := range d.Wires {
		do(&d.Wires[i].Why)
	}
}

func nodeTexts(n *agentproto.FlowNode, do func(*string)) {
	do(&n.Name)
	do(&n.Work)
	for i := range n.Exits {
		do(&n.Exits[i].Name)
	}
	for i := range n.Holds {
		do(&n.Holds[i].Words)
	}
	for _, c := range []*agentproto.FlowCondition{n.Needed, n.Rule} {
		if c != nil {
			do(&c.Words)
		}
	}
	if n.Script != nil {
		do(&n.Script.Words)
	}
	if n.Body != nil {
		textsOf(n.Body, do)
	}
}
