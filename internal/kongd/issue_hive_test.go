//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// TestAHiveWorksOnTheTaskOfItsChat: a chat with a task makes a hive, on the
// computer of the project or on another one. The task links the hive, gets the
// code of every member, and hears what came of it.
func TestAHiveWorksOnTheTaskOfItsChat(t *testing.T) {
	for _, tc := range []struct {
		name     string
		leadHere bool // the lead is on the computer of the project
	}{{"the lead's chat is with the project", true}, {"the lead's chat is elsewhere", false}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			hands := newHiveHands()
			b := &issueBench{chatHomePair: newChatHomePair(t, ctx, hands.on), t: t, ctx: ctx}
			// The task is always on the computer that the chat is not on.
			leadOn, home := b.chat, b.project
			params := map[string]any{"project_id": b.projectID, "engine": agentproto.EngineCodex, "title": "Build", "runtime_mode": agentproto.RuntimeModeWorkspaceWrite}
			if tc.leadHere {
				leadOn, home = b.project, b.chat
			} else {
				params["project_host"] = b.project.hostID
			}
			is := b.make(home, "Write the three files")
			other := b.make(home, "Something else")
			var made struct {
				Session agentproto.Session `json:"session"`
			}
			callInto(t, ctx, leadOn.rpc, "agent.session.create", params, &made)
			lead := made.Session.ID
			bind := func(id string) {
				t.Helper()
				callInto(t, ctx, leadOn.rpc, "agent.issue.bind", agentproto.IssueBindInput{SessionID: lead, Issue: agentproto.IssueRef{Device: home.hostID, ID: id}}, nil)
			}
			bind(is.ID)
			with, _ := json.Marshal([]any{
				map[string]any{"agent": "codex", "computer": b.project.hostID},
				map[string]any{"agent": "codex", "computer": b.chat.hostID},
			})
			callInto(t, ctx, leadOn.rpc, "agent.turn.start", map[string]any{"session_id": lead, "prompt": "make a hive with " + string(with), "skip_translation": true}, nil)
			hive := b.project.hive(t, b.projectID)
			of := func(id string) (link agentproto.ResourceLink, ok bool) {
				links := b.issue(home, id).Links
				i := slices.IndexFunc(links, func(l agentproto.ResourceLink) bool { return l.Kind == agentproto.ResourceHive && l.ID == hive.ID })
				if i < 0 {
					return link, false
				}
				return links[i], true
			}
			eventually(t, "the task to link the hive", func() bool {
				l, ok := of(is.ID)
				return ok && l.Device == b.project.hostID && l.Relation == agentproto.RelationWorksOn && l.From == agentproto.LinkFromFact
			})
			waitForCondition(t, 60*time.Second, "the hive to finish", func() bool {
				hive, _ = b.project.sched.Room.Room(hive.ID)
				return hive.State == agentproto.RoomStateFinished
			})

			// Its members know the task, and the lead knows it from its own chat.
			for _, mem := range hive.Members[1:] {
				if told := hands.told(mem.SessionID); !strings.Contains(told, `works on the person's task "Write the three files", kong://task/`) {
					t.Errorf("%s was not told of the task:\n%s", mem.Name, told)
				}
			}
			if told := hands.told(lead); strings.Contains(told, "The room works on the person's task") || !strings.Contains(told, "<kong_task>") {
				t.Errorf("the lead was told:\n%s", told)
			}

			// The conclusion is on the task, once, as a word of the chat.
			said := func() (out []agentproto.IssueCommentView) {
				for _, c := range b.issue(home, is.ID).Comments {
					if c.Text == hive.Conclusion {
						out = append(out, c)
					}
				}
				return out
			}
			eventually(t, "the conclusion on the task", func() bool { return len(said()) > 0 })
			if all := said(); len(all) != 1 || all[0].By.Kind != agentproto.IssueBySession || all[0].By.ID != lead {
				t.Errorf("the conclusion stands there as %+v", all)
			}
			eventually(t, "the hive to be at rest there", func() bool {
				l, _ := of(is.ID)
				return l.State == agentproto.SeenIdle && l.Note == hive.Conclusion
			})

			// The commits of every member are the task's.
			b.project.agent.LookForCode()
			eventually(t, "the files of every member", func() bool {
				var files []string
				for _, l := range b.issue(home, is.ID).Links {
					if l.Kind == agentproto.ResourceCommit {
						files = append(files, l.Files...)
					}
				}
				slices.Sort(files)
				return slices.Equal(slices.Compact(files), []string{"one.txt", "three.txt", "two.txt"})
			})

			// The chat turns to another task, and the hive with it.
			bind(other.ID)
			eventually(t, "the hive to work on the other task", func() bool {
				was, ok := of(is.ID)
				now, moved := of(other.ID)
				return ok && moved && was.Relation == agentproto.RelationRelated && now.Relation == agentproto.RelationWorksOn
			})
			callInto(t, ctx, leadOn.rpc, "agent.issue.unbind", agentproto.IssueUnbindInput{SessionID: lead, Undo: true}, nil)
			eventually(t, "nothing of it to be left there", func() bool { _, ok := of(other.ID); return !ok })
		})
	}
}

// TestANewHiveForATask: a hive that starts with a task has it from its first
// turn on, and a hive that is deleted stays on the task as gone.
func TestANewHiveForATask(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	hands := newHiveHands()
	b := &issueBench{chatHomePair: newChatHomePair(t, ctx, hands.on), t: t, ctx: ctx}
	is := b.make(b.project, "Write the three files")
	var opened struct {
		Room agentproto.Room `json:"room"`
	}
	callInto(t, ctx, b.project.rpc, "agent.room.open", map[string]any{
		"project_id": b.projectID, "goal": "Write them", "issue": agentproto.IssueRef{Device: b.project.hostID, ID: is.ID},
		"with": []any{map[string]any{"agent": "codex", "computer": b.chat.hostID}, map[string]any{"agent": "codex"}},
	}, &opened)
	home, helper := opened.Room.Members[0], opened.Room.Members[1]
	if sess := b.session(t, home.SessionID); sess.Issue == nil || sess.Issue.ID != is.ID {
		t.Fatalf("the chat of the hive works on %+v", sess.Issue)
	}
	eventually(t, "the hive to be done", func() bool {
		r, _ := b.project.sched.Room.Room(opened.Room.ID)
		return r.State == agentproto.RoomStateFinished
	})
	if first, _, _ := strings.Cut(hands.told(home.SessionID), "====="); !strings.Contains(first, "<kong_task>") {
		t.Errorf("the first turn does not tell of the task:\n%s", first)
	}
	if sess, _, _ := b.project.agent.FindSession(helper.SessionID); sess.Issue != nil {
		t.Errorf("the helper is on the task by itself: %+v", sess.Issue)
	}
	links := func(kind string) (out []agentproto.ResourceLink) {
		for _, l := range b.issue(b.project, is.ID).Links {
			if l.Kind == kind {
				out = append(out, l)
			}
		}
		return out
	}
	eventually(t, "the hive and its chat on the task", func() bool {
		return len(links(agentproto.ResourceHive)) == 1 && len(links(agentproto.ResourceSession)) == 1
	})
	callInto(t, ctx, b.project.rpc, "agent.room.delete", map[string]any{"room_id": opened.Room.ID}, nil)
	eventually(t, "the hive to be gone there", func() bool {
		all := links(agentproto.ResourceHive)
		return len(all) == 1 && all[0].State == agentproto.SeenGone && all[0].Title != ""
	})
}
