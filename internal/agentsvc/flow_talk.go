//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"kong/internal/agentproto"
)

// A chat in which the user says how a Workflow or a run is to be
// (docs/specs/workflows.md 4.8). Its agent is told with every message what the
// chat is about: the Workflow may have changed since, by hand or by a run.

// What the agent of such a chat does with what the user says.
const (
	flowTalkChange = `What the person says here is how they want it to be, unless they plainly mean something else. Do it at once with the flow tool, and the canvas shows it: they can take it back with one press, so do not ask first whether you may. `
	flowTalkAnswer = `Answer in a sentence or two, in the words of someone who will watch the work go through it: what happens now that did not before, and where it goes when it fails. Name nodes by their names; no ids, no JSON, no list of what you did. Do not do the work of the Workflow here.`
	flowTalkDraw   = `This chat makes a new Workflow with the person: what they say here is what the work is and how they want it done. Draw it at once with the flow tool, action save_template with name, about, drawing, and said, from what is known by now: they see it beside this chat and say what is to be otherwise. Ask only what the drawing cannot do without. Give the name, the nodes, and the work of each in the person's language. Work that has to be right gets a check or a review behind it and a way back; what reaches others, spends money, or cannot be undone gets reaches: true or an ask node before it. A Workflow does not start by itself: when they name a time or a rhythm, such as every morning, say so and offer a scheduled task that starts it, with the time you would take, and set it with schedule_save and workflow on their yes. How a drawing is written stands below; action guide says more on conditions, rules, and scripts. `
)

// talkNotes says to the agent of a chat which Workflow or run the user talks
// about in it.
func (s *Service) talkNotes(sess agentproto.Session) []string {
	mod := s.Flows()
	if mod == nil {
		return nil
	}
	talk, text := sess.Talk, ""
	at := ""
	if home := s.otherDevice(talk.Home); home != "" {
		at = fmt.Sprintf(" It is on the computer %q: give computer with every call.", s.computerName(home))
	}
	switch talk.About {
	case agentproto.FlowTalkNew:
		if text = flowTalkDraw; talk.Project != "" {
			text += fmt.Sprintf("It is for one project: give project_id %q. ", talk.Project)
		}
		if at != "" {
			text += fmt.Sprintf("Keep it on the computer %q: give computer with every call. ", s.computerName(talk.Home))
		}
		text += flowTalkAnswer + "\n\n" + flowDrawingGuide
	case agentproto.FlowTalkWorkflow:
		if text = "This chat stands beside the canvas of the Workflow " + talk.ID + "." + at; at == "" {
			tpl, err := mod.ForProject(talk.ID, nil)
			if err != nil || tpl.DeletedAtMs != 0 {
				return nil
			}
			text = fmt.Sprintf("This chat stands beside the canvas of the Workflow %q (%s), version %d.", tpl.Name, tpl.ID, tpl.Version)
			if tpl.BuiltIn {
				text += " It comes with Kong: the changed version runs in its place, in every project with everywhere: true, or in one with project_id when that is what the person wants. Say which of the two it is."
			}
		}
		text += " " + flowTalkChange + "Action read with workflow shows its nodes, and action change with workflow, ops, text, and said changes it; action guide shows how ops are written. " + flowTalkAnswer
	case agentproto.FlowTalkRun:
		if text = "This chat stands beside the canvas of the run " + talk.ID + "." + at; at == "" {
			f, err := mod.Flow(talk.ID)
			if err != nil {
				return nil
			}
			text = fmt.Sprintf("This chat stands beside the canvas of the run %q (%s).", f.Name, f.ID)
		}
		text += " " + flowTalkRunChange
	default:
		return s.ownRunNote(sess)
	}
	return []string{"<kong_workflow>\n" + text + "\n</kong_workflow>"}
}

// flowTalkRunChange is what an agent does with words about a run.
const flowTalkRunChange = flowTalkChange + "Action change with run, ops, and text fits its nodes; back, again, skip, give, and answer move it, each with said. When a change would be as good for later runs, ask in one short question whether the Workflow is to keep it, and on their yes put it there with save_template, run, and node. " + flowTalkAnswer

// flowOwnRun goes with every message while a run is under way, so it is short.
const flowOwnRun = `<kong_workflow>
A Workflow run of this chat is under way: %q (%s). When the person says how it is to go, change it at once with the flow tool, and do not ask first whether you may, since they can take it back with one press: change with run, ops, and text fits its nodes; back, again, skip, give, and answer move it, each with said. What is to hold for later runs too goes into the Workflow with save_template, run, and node. Kong tells this chat when the run asks or is over: do not wait for it. Everything else they say is for you.
</kong_workflow>`

// ownRunNote says to the agent of a chat that a run of its own is under way: the
// user may say there how it is to go on.
func (s *Service) ownRunNote(sess agentproto.Session) []string {
	owner, ok := sess.FlowOwner()
	if !ok || owner.Kind != agentproto.FlowOwnerChat {
		return nil
	}
	for _, sum := range s.flowsOf(owner.Kind, owner.ID) {
		if sum.State == agentproto.FlowOver {
			continue
		}
		return []string{fmt.Sprintf(flowOwnRun, strings.ReplaceAll(cmp.Or(sum.Name, sum.ID), "</kong_workflow>", ""), sum.ID)}
	}
	return nil
}

// talksOf has a chat that makes a new Workflow stand beside the one its agent
// just kept, and one beside a Workflow of Kong's beside the version made of it.
// out is what the tool answered, and home the other computer that did, "" for
// this one.
func (c flowCall) talksOf(out json.RawMessage, home string) {
	if c.caller == nil || c.in.Action != "save_template" || c.caller.Talk.About == "" || callFromElsewhere(c.ctx) != nil {
		return
	}
	var saved flowTemplateShown
	if json.Unmarshal(out, &saved) != nil || saved.Workflow == "" {
		return
	}
	c.moveTalk(c.caller.ID, saved, home)
}

func (s *Service) moveTalk(sessionID string, saved flowTemplateShown, home string) {
	_, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		was := st.Talk
		switch was.About {
		case agentproto.FlowTalkNew:
		case agentproto.FlowTalkWorkflow:
			if saved.VersionOf == "" || saved.VersionOf != was.ID {
				return false
			}
		default:
			return false
		}
		st.Talk = agentproto.FlowTalk{About: agentproto.FlowTalkWorkflow, ID: saved.Workflow, Home: home}
		return st.Talk != was
	})
	if err == nil && changed {
		s.notifyIndexChanged(snap)
	}
}
