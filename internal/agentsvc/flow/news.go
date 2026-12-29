//go:build !ios && !android

package flow

import "kong/internal/agentproto"

// What an agent changes in a Workflow counts at once, so the canvas says what
// it was (docs/specs/workflows.md 4.8).

// news are the nodes a drawing has that another one has not, or has otherwise,
// each with how. Ways alone make no news: the node does the same as before.
func news(was, now agentproto.FlowDrawing) map[string]string {
	var out map[string]string
	for _, f := range Fit(was, now) {
		if f.Gone || f.How == agentproto.FlowFitWays {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[f.Node] = f.How
	}
	return out
}

// KeepTemplate keeps a Workflow that an agent made or changed, as PlaceTemplate
// does with place and SaveTemplate does without.
func (m *Module) KeepTemplate(tpl agentproto.FlowTemplate, changed string, by *agentproto.IssueAuthor, place bool) (agentproto.FlowTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveTemplate(tpl, changed, by, place)
}

// tell writes into the next version of a Workflow which agent made it and what
// it did to the nodes, against the version before or against the Workflow it is
// a version of. m.mu is held.
func (m *Module) tell(tpl *agentproto.FlowTemplate, by *agentproto.IssueAuthor) {
	tpl.By, tpl.News = nil, nil
	if by == nil || by.Kind == agentproto.IssueByPerson {
		return
	}
	who := *by
	tpl.By = &who
	if was, ok := m.templates[tpl.ID]; ok {
		tpl.News = news(was.Drawing, tpl.Drawing)
	} else if was, err := m.template(tpl.Base, 0); tpl.Base != "" && err == nil {
		tpl.News = news(was.Drawing, tpl.Drawing)
	}
}
