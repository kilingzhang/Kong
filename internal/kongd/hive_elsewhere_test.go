//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
)

// handDriver is Codex as a computer has it installed, played by a script.
type handDriver struct {
	*scriptedMockDriver
	agentsvc.BinaryManagerProvider
}

func (d *handDriver) BinaryStatus(context.Context) (agentproto.ProviderBinaryState, error) {
	return agentproto.ProviderBinaryState{Driver: d.name, Installed: true}, nil
}

func (d *handDriver) ConfigureBinary(ctx context.Context, _ agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

func (d *handDriver) AutoCheckBinary(ctx context.Context, _ bool) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
}

// hiveHands are agents in a hive that do what their brief says, and nothing
// that it does not.
type hiveHands struct {
	mu     sync.Mutex
	given  map[string][]string // the turns of each chat
	failed []string
	// stopAt stops whoever has the task of that title before it is done, once,
	// until the test lets it go on.
	stopAt  string
	stopped chan string // the chat
	goOn    chan struct{}
	// uses is how many tokens each turn uses, 0 for a count nobody gives.
	uses int64
}

func newHiveHands() *hiveHands {
	return &hiveHands{given: map[string][]string{}, stopped: make(chan string, 1), goOn: make(chan struct{})}
}

func (h *hiveHands) on(hs *homeServer) {
	hs.agent.RegisterDriver(&handDriver{scriptedMockDriver: newScriptedMockDriver(agentproto.EngineCodex, func(ctx context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		h.mu.Lock()
		h.given[req.SessionID] = append(h.given[req.SessionID], req.Prompt+"\n"+strings.Join(req.UserTurnContext, "\n"))
		h.mu.Unlock()
		reply, status := h.turn(context.WithoutCancel(ctx), hs, ps, req, turnID), "completed"
		if ps.InterruptCount() > 0 {
			status = "interrupted"
		}
		if h.uses > 0 {
			h.mu.Lock()
			all := h.uses * int64(len(h.given[req.SessionID]))
			h.mu.Unlock()
			hs.agent.RecordCodexTokenUsage(ps.nativeTID, turnID, agentproto.TokenUsageSnapshot{
				TotalTokens: all, InputTokens: all, LastTurnTotalTokens: h.uses, LastInputTokens: h.uses,
			})
		}
		ps.CompleteTurn(turnID, status, reply, "")
	})})
}

func (h *hiveHands) trouble(format string, args ...any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failed = append(h.failed, fmt.Sprintf(format, args...))
}

func (h *hiveHands) told(sessionID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.given[sessionID], "\n=====\n")
}

var (
	handTaskRE = regexp.MustCompile(`(?:Your task|Kong offers you task) (t\d+) "([^"]+)"`)
	handSaidRE = regexp.MustCompile(`The person to you(?:, the lead)?: (answer|wait|share) (\S+)`)
	handFreeRE = regexp.MustCompile(`(?m)^- (t\d+) "([^"]+)"`)
)

func (h *hiveHands) turn(ctx context.Context, hs *homeServer, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) string {
	call := func(tool string, args map[string]any) (string, error) {
		raw, _ := json.Marshal(args)
		out, err := hs.sched.Gateway.CallTool(ctx, req.SessionID, tool, raw)
		return string(out), err
	}
	brief := strings.Join(req.UserTurnContext, "\n")
	// What the person says to it: a word to answer with, or a file.
	if said := handSaidRE.FindStringSubmatch(brief); said != nil {
		switch said[1] {
		case "answer":
			return said[2]
		case "wait":
			h.stopped <- req.SessionID
			for end := time.Now().Add(20 * time.Second); ps.InterruptCount() == 0 && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
			return "PASS"
		case "share":
			if _, err := call(ctrlmcp.ToolRoomSay, map[string]any{"text": "Here it is.", "files": []string{said[2]}}); err != nil {
				h.trouble("room_say: %v", err)
			}
			return "PASS"
		}
	}
	if !strings.Contains(brief, "<kong_room>") {
		if with, ok := strings.CutPrefix(req.Prompt, "make a hive with "); ok {
			var members []any
			if err := json.Unmarshal([]byte(with), &members); err != nil {
				h.trouble("%v", err)
			}
			if out, err := call(ctrlmcp.ToolRoomOpen, map[string]any{"title": "Build it", "goal": "Build it", "with": members}); err != nil {
				h.trouble("room_open: %s %v", out, err)
			}
		}
		return "PASS"
	}
	if strings.Contains(brief, "You are the opener. If the job splits") {
		out, err := call(ctrlmcp.ToolRoomTask, map[string]any{"action": "add", "tasks": []any{
			map[string]any{"title": "one", "details": "write one", "changes": []string{"one.txt"}},
			map[string]any{"title": "two", "details": "write two", "changes": []string{"two.txt"}},
			map[string]any{"title": "three", "details": "write three", "changes": []string{"three.txt"}},
		}})
		if err != nil {
			h.trouble("add tasks: %v", err)
			return "PASS"
		}
		brief = out
	}
	if strings.Contains(brief, "and you review the whole") {
		if _, err := call(ctrlmcp.ToolRoomTask, map[string]any{"action": "done", "task": "review", "result": "It is all there."}); err != nil {
			h.trouble("review: %v", err)
		}
		return "PASS"
	}
	brief = strings.ReplaceAll(brief, `\"`, `"`)
	mine := handTaskRE.FindStringSubmatch(brief)
	if mine == nil {
		mine = handFreeRE.FindStringSubmatch(strings.ReplaceAll(brief, `\n`, "\n"))
	}
	if mine == nil {
		return "PASS"
	}
	id, title := mine[1], mine[2]
	if !strings.Contains(brief, "Your task "+id) {
		if _, err := call(ctrlmcp.ToolRoomTask, map[string]any{"action": "take", "task": id}); err != nil {
			return "PASS" // somebody was faster
		}
	}
	h.mu.Lock()
	stop := h.stopAt == title
	if stop {
		h.stopAt = ""
	}
	h.mu.Unlock()
	if stop {
		h.stopped <- req.SessionID
		<-h.goOn
	}
	// It writes its file where its folder really is.
	sess, _, _ := hs.agent.FindSession(req.SessionID)
	command := "printf " + title + " > " + title + ".txt"
	if sess.ProjectHost != "" {
		if out, err := call(ctrlmcp.ToolWorkspaceExec, map[string]any{"command": command}); err != nil || !strings.Contains(out, `"exit_code":0`) {
			return "PASS" // cut off
		}
	} else if err := os.WriteFile(filepath.Join(sess.WorktreePath, title+".txt"), []byte(title), 0o600); err != nil {
		h.trouble("write %s: %v", title, err)
	}
	exit := int32(0)
	ps.cfg.OnEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: req.SessionID, ThreadID: ps.nativeTID, TurnID: turnID, ItemID: turnID + "-check",
		Item: &agentproto.TurnItem{ID: turnID + "-check", Kind: "command", Status: "completed", Command: "go test ./" + title, ExitCode: &exit}})
	time.Sleep(5 * time.Millisecond) // a check counts for the task held at its time
	_, _ = call(ctrlmcp.ToolRoomTask, map[string]any{"action": "done", "task": id, "result": "Wrote " + title + "."})
	return "PASS"
}

// hive waits for the one hive on hs.
func (hs *homeServer) hive(t *testing.T, projectID string) agentproto.Room {
	t.Helper()
	var hives []agentproto.Room
	eventually(t, "the hive", func() bool {
		hives, _ = hs.sched.Room.Rooms(projectID)
		return len(hives) == 1
	})
	return hives[0]
}

// A hive's agents run on two computers, each in a chat of its own computer, and
// the job gets done though either computer restarts in the middle
// (docs/specs/chat-home.md 8, 15).
func TestAHiveOnTwoComputersFinishesItsJob(t *testing.T) {
	for _, tc := range []struct {
		name string
		// leadHere has the lead on the computer of the project.
		leadHere bool
		restart  func(*chatHomePair) **homeServer
	}{
		{name: "the lead's chat is with the project", leadHere: true},
		{name: "the lead's chat is elsewhere"},
		{name: "the computer of the chats restarts", restart: func(p *chatHomePair) **homeServer { return &p.chat }},
		{name: "the computer of the project restarts", restart: func(p *chatHomePair) **homeServer { return &p.project }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			hands := newHiveHands()
			p := newChatHomePair(t, ctx, hands.on)
			if tc.restart != nil {
				hands.stopAt = "one"
			}
			leadOn := p.chat
			params := map[string]any{"project_id": p.projectID, "engine": agentproto.EngineCodex, "title": "Build", "runtime_mode": agentproto.RuntimeModeWorkspaceWrite}
			if tc.leadHere {
				leadOn = p.project
			} else {
				params["project_host"] = p.project.hostID
			}
			var made struct {
				Session agentproto.Session `json:"session"`
			}
			callInto(t, ctx, leadOn.rpc, "agent.session.create", params, &made)
			lead := made.Session.ID
			with, _ := json.Marshal([]any{
				map[string]any{"agent": "codex", "computer": p.project.hostID},
				map[string]any{"agent": "codex", "computer": p.chat.hostID},
			})
			t.Cleanup(func() {
				if !t.Failed() {
					return
				}
				hands.mu.Lock()
				defer hands.mu.Unlock()
				for id, turns := range hands.given {
					t.Logf("%s was given:\n%s", id, strings.Join(turns, "\n=====\n"))
				}
				hives, _ := p.project.sched.Room.Rooms(p.projectID)
				for _, r := range hives {
					d, _ := p.project.sched.Room.Delta(r.ID, 0, 0)
					for _, rec := range d.Records {
						b, _ := json.Marshal(rec)
						t.Logf("record %s", b)
					}
				}
			})
			callInto(t, ctx, leadOn.rpc, "agent.turn.start", map[string]any{"session_id": lead, "prompt": "make a hive with " + string(with), "skip_translation": true}, nil)
			hive := p.project.hive(t, p.projectID)
			if len(hive.Members) != 3 || hive.Files != agentproto.RoomFilesOwn {
				t.Fatalf("hive %+v", hive)
			}

			// Every member's chat lives with its agent.
			for _, mem := range hive.Members {
				at, other := p.project, p.chat
				if mem.Computer != "" {
					at, other = p.chat, p.project
				}
				sess, _, ok := at.agent.FindSession(mem.SessionID)
				if !ok {
					t.Fatalf("%s's chat is not on its computer", mem.Name)
				}
				if _, _, ok := other.agent.FindSessionAny(mem.SessionID); ok {
					t.Fatalf("%s's chat is on both computers", mem.Name)
				}
				if mem.SessionID != lead && (sess.Lineage.Kind != agentproto.LineageKindRoomMember || sess.Lineage.SpawnedBySessionID != lead || sess.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite) {
					t.Fatalf("%s's chat: %+v", mem.Name, sess)
				}
				eventually(t, mem.Name+" to know its hive", func() bool {
					sess, _, _ := at.agent.FindSession(mem.SessionID)
					return sess.Schedulers.Room != nil && sess.Schedulers.Room.RoomID == hive.ID && sess.Schedulers.Room.MemberID == mem.ID && sess.WorktreePath != ""
				})
			}

			if tc.restart != nil {
				select {
				case <-hands.stopped:
				case <-ctx.Done():
					t.Fatal("nobody took the first task")
				}
				p.restart(t, ctx, tc.restart(p))
				close(hands.goOn)
			}
			waitForCondition(t, 60*time.Second, "the hive to finish", func() bool {
				hive, _ = p.project.sched.Room.Room(hive.ID)
				return hive.State == agentproto.RoomStateFinished
			})
			hands.mu.Lock()
			failed := slices.Clone(hands.failed)
			hands.mu.Unlock()
			if len(failed) > 0 {
				t.Fatalf("the agents ran into:\n%s", strings.Join(failed, "\n"))
			}
			if len(hive.Tasks) != 3 {
				t.Fatalf("tasks %+v", hive.Tasks)
			}
			for _, task := range hive.Tasks {
				if task.State != agentproto.RoomTaskDone || !task.Merged {
					t.Fatalf("task %+v", task)
				}
				if tc.restart != nil {
					continue // a turn that was cut off says nothing of what it ran
				}
				eventually(t, "the check of "+task.Title, func() bool {
					now, _ := p.project.sched.Room.Room(hive.ID)
					return slices.ContainsFunc(now.Tasks, func(t agentproto.RoomTask) bool {
						return t.ID == task.ID && slices.ContainsFunc(t.Checks, func(c agentproto.RoomCheck) bool { return c.Passed && c.Command == "go test ./"+t.Title })
					})
				})
			}
			var brought struct {
				Files     []string `json:"files"`
				Conflicts []string `json:"conflicts"`
			}
			eventually(t, "the work to come into the project", func() bool {
				return p.project.rpc.Call(ctx, "agent.room.bring", map[string]any{"room_id": hive.ID}, &brought) == nil
			})
			for _, name := range []string{"one", "two", "three"} {
				if got, err := os.ReadFile(filepath.Join(p.repo, name+".txt")); err != nil || string(got) != name {
					t.Fatalf("%s.txt = %q, %v (brought %+v)", name, got, err, brought)
				}
			}
		})
	}
}

// What the person does with a hive reaches the chats of its members on another
// computer, and what they say comes back (docs/specs/chat-home.md 8).
func TestAHiveReachesItsMembersOnAnotherComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	hands := newHiveHands()
	p := newChatHomePair(t, ctx, hands.on)
	lead := p.create(t, ctx, map[string]any{"engine": agentproto.EngineCodex, "title": "Old notes", "runtime_mode": agentproto.RuntimeModeWorkspaceWrite})
	p.project.holds(t, lead.ID)

	// The person makes a chat of the other computer a hive, with a goal.
	var opened struct {
		Room agentproto.Room `json:"room"`
	}
	callInto(t, ctx, p.project.rpc, "agent.room.open", map[string]any{
		"project_id": p.projectID, "session_id": lead.ID, "title": "Sort the notes", "goal": "Sort the notes", "keep_going": true, "files": agentproto.RoomFilesShared,
		"with": []any{map[string]any{"agent": "codex", "computer": p.chat.hostID, "name": "Ada"}, map[string]any{"agent": "codex", "computer": p.chat.hostID, "name": "Bo"}},
	}, &opened)
	id := opened.Room.ID
	member := func(name string) agentproto.RoomMember {
		t.Helper()
		room, _ := p.project.sched.Room.Room(id)
		for _, mem := range room.Members {
			if mem.Name == name {
				return mem
			}
		}
		t.Fatalf("no %s in %+v", name, room.Members)
		return agentproto.RoomMember{}
	}
	ada, bo := member("Ada"), member("Bo")
	if got := p.session(t, ada.SessionID); got.Lineage.SpawnedBySessionID != lead.ID {
		t.Fatalf("Ada's chat was started by %q", got.Lineage.SpawnedBySessionID)
	}
	eventually(t, "Ada's chat to be called after her", func() bool { return p.session(t, ada.SessionID).Title == "Ada · Sort the notes" })
	eventually(t, "the lead to have the goal", func() bool {
		g := p.session(t, lead.ID).Schedulers.Goal
		return g != nil && g.Objective == "Sort the notes"
	})
	eventually(t, "the job to be done", func() bool {
		room, _ := p.project.sched.Room.Room(id)
		return room.State == agentproto.RoomStateFinished
	})

	records := func() string {
		d, _ := p.project.sched.Room.Delta(id, 0, 0)
		raw, _ := json.Marshal(d.Records)
		return string(raw)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("Ada was given:\n%s\nrecords: %s", hands.told(ada.SessionID), records())
		}
	})
	say := func(to, text string, files ...string) {
		t.Helper()
		callInto(t, ctx, p.project.rpc, "agent.room.say", map[string]any{"room_id": id, "to": to, "text": text, "files": files}, nil)
	}
	// It answers the person.
	say("Ada", "answer forty-two")
	eventually(t, "the answer", func() bool { return strings.Contains(records(), `"say":{"text":"forty-two","to":"you"`) })

	// It can open a file the person shares, and the person one of its own.
	notes := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(notes, []byte("buy milk"), 0o600); err != nil {
		t.Fatal(err)
	}
	say("Ada", "answer seen", notes)
	eventually(t, "the file to arrive", func() bool {
		m := regexp.MustCompile(`\[file notes\.md: ([^\]]+)\]`).FindStringSubmatch(hands.told(ada.SessionID))
		if m == nil {
			return false
		}
		got, err := os.ReadFile(m[1])
		if err != nil || string(got) != "buy milk" || !strings.HasPrefix(m[1], p.chat.dir) {
			t.Fatalf("Ada was given %q: %q, %v", m[1], got, err)
		}
		return true
	})
	drawing := filepath.Join(t.TempDir(), "drawing.svg")
	if err := os.WriteFile(drawing, []byte("<svg/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	say("Ada", "share "+drawing)
	eventually(t, "her file to arrive", func() bool {
		d, _ := p.project.sched.Room.Delta(id, 0, 0)
		for _, rec := range d.Records {
			if rec.Author == ada.ID && rec.Say != nil && len(rec.Say.Files) == 1 {
				got, err := os.ReadFile(rec.Say.Files[0].Path)
				if err != nil || string(got) != "<svg/>" || !strings.HasPrefix(rec.Say.Files[0].Path, p.project.dir) {
					t.Fatalf("the hive has %+v: %q, %v", rec.Say.Files[0], got, err)
				}
				return true
			}
		}
		return false
	})

	// One that is removed stops, and stays an ordinary chat.
	eventually(t, "Ada to rest", func() bool { return p.chat.idle(ada.SessionID) })
	say("Ada", "wait please")
	<-hands.stopped
	callInto(t, ctx, p.project.rpc, "agent.room.members", map[string]any{"room_id": id, "action": "remove", "member": "Ada"}, nil)
	eventually(t, "Ada to stop", func() bool {
		return !p.chat.agent.HasActiveTurn(ada.SessionID) && p.session(t, ada.SessionID).Schedulers.Room == nil
	})
	close(hands.goOn)

	// One whose chat is put away leaves.
	callInto(t, ctx, p.chat.rpc, "agent.session.archive", map[string]any{"session_id": bo.SessionID}, nil)
	eventually(t, "Bo to leave", func() bool { return member("Bo").Left })

	// Without the hive its chat rests, and what Kong started goes with it.
	callInto(t, ctx, p.project.rpc, "agent.room.members", map[string]any{"room_id": id, "action": "invite", "with": []any{map[string]any{"agent": "codex", "computer": p.chat.hostID, "name": "Cy"}}}, nil)
	cy := member("Cy")
	callInto(t, ctx, p.project.rpc, "agent.room.end", map[string]any{"room_id": id}, nil)
	eventually(t, "the hive's chat to rest", func() bool {
		got := p.session(t, lead.ID)
		return got.Schedulers.Room == nil && got.Schedulers.Goal.Status != "active"
	})
	callInto(t, ctx, p.project.rpc, "agent.room.delete", map[string]any{"room_id": id}, nil)
	eventually(t, "Cy's chat to be put away", func() bool {
		_, _, open := p.chat.agent.FindSession(cy.SessionID)
		return !open
	})
	if got, _, ok := p.chat.agent.FindSessionAny(cy.SessionID); !ok || got.ArchivedAt == nil {
		t.Fatalf("Cy's chat: found %v, archived %v", ok, got.ArchivedAt != nil)
	}
	if got := p.session(t, lead.ID); got.ArchivedAt != nil {
		t.Fatal("the person's own chat went with the hive")
	}
	hands.mu.Lock()
	defer hands.mu.Unlock()
	if len(hands.failed) > 0 {
		t.Fatalf("the agents ran into:\n%s", strings.Join(hands.failed, "\n"))
	}
}
