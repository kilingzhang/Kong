//go:build !ios && !android

package workflow

import (
	"fmt"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// What the session of a node leaves for the user to read
// (docs/specs/workflows.md 7.1). A question without it is a question nobody can
// answer, so a node that the user is asked about right after it is finished only
// with it.

// maxPictures is how many pictures one node may show.
const maxPictures = 12

// shownBy puts in order what a node gives the user, and refuses a node that
// leaves them nothing to decide by.
func shownBy(st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit, in agentproto.FlowSay) (*agentproto.FlowShown, error) {
	out := in.Shown.Clone()
	if out == nil {
		out = &agentproto.FlowShown{}
	}
	out.Short, out.Leaves = strings.TrimSpace(out.Short), strings.TrimSpace(out.Leaves)
	items := out.Items[:0]
	for _, item := range out.Items {
		if item.Text, item.Proof = strings.TrimSpace(item.Text), strings.TrimSpace(item.Proof); item.Text != "" {
			items = append(items, item)
		}
	}
	out.Items = items
	folder := worksIn(st, v).Path
	pictures := out.Pictures[:0]
	for _, p := range out.Pictures {
		if p.Path = strings.TrimSpace(p.Path); p.Path == "" || len(pictures) == maxPictures {
			continue
		}
		if !strings.HasPrefix(p.Path, "/") && !strings.HasPrefix(p.Path, "~") && !filepath.IsAbs(p.Path) && !windowsPath(p.Path) && folder != "" {
			p.Path = filepath.Join(folder, p.Path)
		}
		if v.Session != nil && p.Device == "" {
			p.Device = v.Session.Device
		}
		pictures = append(pictures, p)
	}
	out.Pictures = pictures

	if in.Say == agentproto.FlowSayVerdict && in.Holds {
		if out.Empty() {
			return nil, nil
		}
		return out, nil
	}
	if out.Short != "" && (st.Graph().AskedNext(node.ID) || st.Graph().EndsNext(node.ID)) {
		if why := notPlain(out.Short, st.Start().Wanted); why != "" {
			return nil, fmt.Errorf("%w: the user reads short on a small card and does not write code: %s. Say it again with one plain sentence on %s", flow.ErrRefused, why, whatShort(node))
		}
	}
	if st.Graph().AskedNext(node.ID) {
		switch {
		case out.Short == "":
			return nil, fmt.Errorf("%w: the user decides right after this node and reads only what you give them. Say it again with short: one plain sentence in their language, without file names or technical words, on %s", flow.ErrRefused, whatShort(node))
		case node.Plans && len(out.Items) == 0:
			return nil, fmt.Errorf("%w: the user decides on the plan right after this node. Say it again with items: the pieces of the plan in their language, each as text with proof, how one can tell that it is done", flow.ErrRefused)
		}
	}
	if !node.Plans && len(out.Items) == 0 && st.Graph().ItemsNext(node.ID) {
		if left, total := st.ItemsLeft(nil); len(left) > 0 {
			return nil, fmt.Errorf("%w: the plan has %d items, and Kong looks at them next. Say it again with items: each with its text as in the plan, done true or false, and in proof what shows it. Still open:\n- %s", flow.ErrRefused, total, strings.Join(left, "\n- "))
		}
	}
	if out.Empty() {
		return nil, nil
	}
	return out, nil
}

func whatShort(node agentproto.FlowNode) string {
	switch {
	case node.Kind == agentproto.FlowNodeReview:
		return "what you found"
	case node.Reaches:
		return `where it is now, such as "It is in the main version of the project"`
	case node.Plans:
		return `what they will have once it is done, such as "One note can be deleted by its number, and a wrong number is explained", and never that a plan was made`
	}
	return `what they have now that they had not before, such as "One note can be deleted by its number", and never that the work is done`
}

// windowsPath reports a path such as C:\work on a computer that has no such
// paths itself.
func windowsPath(p string) bool {
	return len(p) > 2 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// showing tells a session what the user is to read of its node.
func showing(st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) string {
	text := ""
	switch {
	case st.Graph().AskedNext(node.ID):
		text = "\n\nThe user decides right after you, on a small card, and may read nothing else. "
	case st.Graph().EndsNext(node.ID):
		text = "\n\nThe run is over after you, and the user reads on a small card what came of it. "
	case node.Kind == agentproto.FlowNodeReview:
		return ""
	default:
		return itemsWanted(st, node)
	}
	text += "Give with it, in the language they write in and as you would tell somebody who does not write code:\n- short: one sentence on " + whatShort(node) + "."
	if node.Kind == agentproto.FlowNodeAgent && !node.Plans && !node.Reaches {
		text += " It is about all that this run has made for them, not only about your node or this round."
		if last := lastShort(st, v); last != "" {
			text += fmt.Sprintf(" They have read this so far: %q. Say it anew with what this round changes, and keep what is still true of it.", last)
		}
	}
	switch {
	case node.Reaches:
	case node.Plans:
		text += "\n- items: the pieces of the plan, each as something they get or will notice, with proof, how one can tell that it is done.\n- leaves: one sentence on what you leave alone and how large the work is.\nThe whole plan goes into text: they can open it."
	case node.Kind == agentproto.FlowNodeReview:
		text += "\n- findings: each so that they can tell whether it matters to them."
	default:
		text += "\n- pictures: when there is something to see, take screenshots of what changed and give their paths."
	}
	return text + itemsWanted(st, node)
}

// lastShort is the sentence the user has read of the rounds of a node before.
func lastShort(st *flow.State, v agentproto.FlowVisit) string {
	visits := st.Visits()
	for i := len(visits) - 1; i >= 0; i-- {
		if u := visits[i]; u.Node == v.Node && u.ID != v.ID && !u.Off && u.Shown != nil && u.Shown.Short != "" {
			return u.Shown.Short
		}
	}
	return ""
}

func itemsWanted(st *flow.State, node agentproto.FlowNode) string {
	if node.Plans || node.Kind != agentproto.FlowNodeAgent || !st.Graph().ItemsNext(node.ID) {
		return ""
	}
	left, total := st.ItemsLeft(nil)
	if len(left) == 0 {
		return ""
	}
	return fmt.Sprintf("\n- items: each of the %d items of the plan with its text, done true or false, and in proof what shows it. Open now: %s.", total, cut(strings.Join(left, "; "), 600))
}
