package kongd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/fake"
)

// These tests cover session tools on chats of another computer
// (docs/specs/chat-home.md 7).

// local makes a chat on the project's computer, in its own project.
func (p *chatHomePair) local(t *testing.T, title, mode string) agentproto.Session {
	t.Helper()
	sess, _, err := p.project.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: p.projectID, Title: title, Engine: agentproto.EngineFake, RuntimeMode: mode,
	})
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

// call uses a tool as the agent of a chat on hs does.
func (hs *homeServer) call(t *testing.T, ctx context.Context, sessionID, tool string, args map[string]any) (map[string]any, error) {
	t.Helper()
	sess, _, ok := hs.agent.FindSession(sessionID)
	if !ok {
		t.Fatalf("session %s is gone", sessionID)
	}
	if _, _, err := hs.sched.Gateway.AttachSession(&sess); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(args)
	out, err := hs.sched.Gateway.CallTool(ctx, sessionID, tool, raw)
	var got map[string]any
	if err == nil {
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%s = %s: %v", tool, out, err)
		}
	}
	return got, err
}

// holds waits until hs has other's chat in its lists.
func (hs *homeServer) holds(t *testing.T, sessionID string) {
	t.Helper()
	eventually(t, "the other computer's chat in the lists", func() bool {
		for _, c := range hs.transports.peerHub.sessionComputers() {
			for _, s := range c.Sessions {
				if s.ID == sessionID {
					return true
				}
			}
		}
		return false
	})
}

// history is what a chat says, as its own computer has it.
func (hs *homeServer) history(t *testing.T, ctx context.Context, sessionID string) string {
	t.Helper()
	raw, err := hs.agent.HandleSessionReadMCP(ctx, "", json.RawMessage(`{"session_id":"`+sessionID+`","view":"activity"}`))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (hs *homeServer) idle(sessionID string) bool {
	sess, _, ok := hs.agent.FindSession(sessionID)
	return ok && sess.Status == "idle" && !hs.agent.HasActiveTurn(sessionID)
}

func TestAgentsMessageAndAskChatsOnOtherComputers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	asker := p.local(t, "Asker", agentproto.RuntimeModeWorkspaceWrite)
	answerer := p.create(t, ctx, nil) // on the other computer
	p.project.holds(t, answerer.ID)

	if out, err := p.project.call(t, ctx, asker.ID, ctrlmcp.ToolSessionSend, map[string]any{"session_id": answerer.ID, "prompt": "just so you know"}); err != nil || out["computer"] == "" {
		t.Fatalf("session_send = %v, %v", out, err)
	}
	eventually(t, "the message to be read", func() bool {
		return p.chat.idle(answerer.ID) && strings.Contains(p.chat.history(t, ctx, answerer.ID), "just so you know")
	})

	// The answer comes back to the asker, though its computer restarted since.
	if _, err := p.project.call(t, ctx, asker.ID, ctrlmcp.ToolSessionSend, map[string]any{"session_id": answerer.ID, "prompt": "is the build green?", "wake_when_done": true}); err != nil {
		t.Fatal(err)
	}
	p.project.stop()
	eventually(t, "the question to be answered", func() bool {
		return p.chat.idle(answerer.ID) && strings.Contains(p.chat.history(t, ctx, answerer.ID), "is the build green?")
	})
	p.project = startHomeServer(t, ctx, p.project.dir, p.project.mounts)
	p.linkUp(t, ctx)
	eventually(t, "the answer to come back", func() bool {
		return p.project.idle(asker.ID) && strings.Contains(p.project.history(t, ctx, asker.ID), "Chat answered")
	})
	if n := strings.Count(p.project.history(t, ctx, asker.ID), "Chat answered"); n != 1 {
		t.Fatalf("the answer came %d times", n)
	}

	// A read-only chat may look but not write, on any computer.
	reader := p.local(t, "Reader", agentproto.RuntimeModeReadOnly)
	if _, err := p.project.call(t, ctx, reader.ID, ctrlmcp.ToolSessionSend, map[string]any{"session_id": answerer.ID, "prompt": "do it"}); err == nil {
		t.Fatal("a read-only chat sent a message to another computer")
	}
	if out, err := p.project.call(t, ctx, reader.ID, ctrlmcp.ToolSessionRead, map[string]any{"session_id": answerer.ID, "view": "summary"}); err != nil || out["title"] != "Chat" {
		t.Fatalf("session_read = %v, %v", out, err)
	}

	p.chat.stop()
	eventually(t, "the other computer to be gone", func() bool { return !p.project.sees(p.chat) })
	if _, err := p.project.call(t, ctx, asker.ID, ctrlmcp.ToolSessionRead, map[string]any{"session_id": answerer.ID}); err == nil || !strings.Contains(err.Error(), "which is offline") {
		t.Fatalf("reading a chat on a computer that is off: %v", err)
	}
}

func TestAnAgentStartsChatsOnOtherComputers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	asker := p.local(t, "Asker", agentproto.RuntimeModeWorkspaceWrite)

	out, err := p.project.call(t, ctx, asker.ID, ctrlmcp.ToolSessionStart, map[string]any{
		"title": "Helper", "prompt": "look at main.txt", "server_id": p.chat.hostID, "wake_when_done": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := out["session_id"].(string)
	helper, proj, ok := p.chat.agent.FindSession(id)
	if !ok || helper.ProjectHost != p.project.hostID || proj.OwnRoot() != p.repo {
		t.Fatalf("started = %v, session %+v", out, helper)
	}
	if lin := helper.Lineage; lin.SpawnedBySessionID != asker.ID || lin.SpawnedByDevice != p.project.hostID {
		t.Fatalf("lineage = %+v, want the asker on its computer", lin)
	}
	if helper.RuntimeMode != asker.RuntimeMode || helper.EffectiveEngine() != agentproto.EngineFake {
		t.Fatalf("the new chat runs %s in %s, want what the asker has", helper.EffectiveEngine(), helper.RuntimeMode)
	}
	eventually(t, "the answer to come back", func() bool {
		return p.project.idle(asker.ID) && strings.Contains(p.project.history(t, ctx, asker.ID), "Helper answered")
	})

	// A looser mode than its own is refused, also elsewhere.
	if _, err := p.project.call(t, ctx, asker.ID, ctrlmcp.ToolSessionStart, map[string]any{
		"title": "Loose", "prompt": "x", "server_id": p.chat.hostID, "runtime_mode": agentproto.RuntimeModeFullAccess,
	}); err == nil {
		t.Fatal("a chat started one with a looser mode on another computer")
	}

	// The helper starts one of its own. It stays with it, in the same project,
	// and the list of either names both.
	out, err = p.chat.call(t, ctx, helper.ID, ctrlmcp.ToolSessionStart, map[string]any{"title": "Sub", "prompt": "more"})
	if err != nil {
		t.Fatal(err)
	}
	sub, _, ok := p.chat.agent.FindSession(out["session_id"].(string))
	if !ok || sub.ProjectHost != p.project.hostID {
		t.Fatalf("a chat started from a borrowed one = %+v", sub)
	}
	p.project.holds(t, sub.ID)
	list, err := p.project.call(t, ctx, asker.ID, ctrlmcp.ToolSessionList, map[string]any{"linked_to": "self"})
	if err != nil || list["total"] != float64(3) {
		t.Fatalf("the family of the asker = %v, %v", list, err)
	}

	// From there, a project of the other computer is worked on over there.
	other := t.TempDir()
	var added struct {
		Project agentproto.Project `json:"project"`
	}
	callInto(t, ctx, p.project.rpc, "agent.project.add", map[string]any{"name": "Other", "root_path": other}, &added)
	eventually(t, "the other project in the lists", func() bool {
		out, err = p.chat.call(t, ctx, helper.ID, ctrlmcp.ToolSessionStart, map[string]any{"title": "There", "prompt": "hi", "project_id": added.Project.ID})
		return err == nil
	})
	there, _, ok := p.project.agent.FindSession(out["session_id"].(string))
	if !ok || there.ProjectID != added.Project.ID || there.ProjectHost != "" {
		t.Fatalf("a chat in another computer's project = %v, %+v", out, there)
	}

	// A copy stays where its chat is.
	if _, err := p.project.call(t, ctx, asker.ID, ctrlmcp.ToolSessionStart, map[string]any{
		"title": "Copy", "prompt": "x", "context": "fork", "server_id": p.chat.hostID,
	}); err == nil || !strings.Contains(err.Error(), "fresh") {
		t.Fatalf("a copy on another computer: %v", err)
	}
}

// modelDriver is an installed agent with models of its own.
type modelDriver struct {
	*installedDriver
	models []agentproto.ModelOption
}

func (d *modelDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return d.models, nil
}

// The agent of a chat elsewhere sends for help to the computer that has the
// project, from an agent which only that one has. The helper works in the
// project itself: its files never go through the computer of the chat that
// asked, and it runs what it was asked to run.
func TestAChatElsewhereGetsHelpWhereTheProjectIs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	codex := &recordingDriver{name: agentproto.EngineCodex, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: p.project.agent})}
	p.project.agent.RegisterDriver(&modelDriver{&installedDriver{recordingDriver: codex, installed: true}, []agentproto.ModelOption{{Model: "gpt-maker", IsDefault: true}}})
	asker := p.create(t, ctx, nil)
	p.send(t, ctx, asker.ID, "first")
	p.project.holds(t, asker.ID)

	start := func(more map[string]any) (map[string]any, error) {
		args := map[string]any{"title": "Maker", "prompt": "make the statue", "server_id": p.project.hostID, "wake_when_done": true}
		for k, v := range more {
			args[k] = v
		}
		return p.chat.call(t, ctx, asker.ID, ctrlmcp.ToolSessionStart, args)
	}
	for want, more := range map[string]map[string]any{
		`with agent "codex"`:          {"model": "gpt-maker"},
		"painter is not installed on": {"agent": "painter"},
	} {
		if out, err := start(more); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v gives %v, %v, want %q", more, out, err, want)
		}
	}

	out, err := start(map[string]any{"agent": "codex", "model": "gpt-maker"})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := out["session_id"].(string)
	helper, proj, ok := p.project.agent.FindSession(id)
	if !ok || helper.ProjectHost != "" || helper.ProjectID != p.projectID || proj.RootPath != p.repo {
		t.Fatalf("the helper works in %+v, session %+v", proj, helper)
	}
	if sel := helper.EffectiveUserSelection(); helper.EffectiveEngine() != agentproto.EngineCodex || sel.Model != "gpt-maker" {
		t.Fatalf("the helper runs %+v", sel)
	}
	if p.project.transports.wsfsMounts.clientForSession(id) != nil {
		t.Fatal("the project's computer mounted its own project")
	}
	eventually(t, "the answer to come back", func() bool {
		return p.chat.idle(asker.ID) && strings.Contains(p.chat.history(t, ctx, asker.ID), "Maker answered")
	})
	codex.mu.Lock()
	defer codex.mu.Unlock()
	if len(codex.cwds) == 0 || codex.cwds[0] != p.repo {
		t.Fatalf("the agent started in %v, want the project's own folder", codex.cwds)
	}
}

func TestAgentsChangeAndDeleteChatsOnOtherComputers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	caller := p.local(t, "Caller", agentproto.RuntimeModeWorkspaceWrite)
	here := p.local(t, "Here", agentproto.RuntimeModeWorkspaceWrite)
	there := p.create(t, ctx, map[string]any{"runtime_mode": agentproto.RuntimeModeReadOnly})
	p.project.holds(t, there.ID)

	if _, err := p.project.call(t, ctx, caller.ID, ctrlmcp.ToolSessionUpdate, map[string]any{"session_id": there.ID, "title": "Renamed"}); err != nil {
		t.Fatal(err)
	}
	if got := p.session(t, there.ID); got.Title != "Renamed" {
		t.Fatalf("title = %q", got.Title)
	}

	// The user is asked once, in the caller's chat, before anything happens on
	// either computer.
	answer := func(action string, do func() error) error {
		done := make(chan error, 1)
		go func() { done <- do() }()
		var ask agentproto.PendingRequest
		eventually(t, "the question in the caller's chat", func() bool {
			for _, req := range p.project.agent.PendingRequests(caller.ID) {
				ask = req
				return true
			}
			return false
		})
		if waiting := p.chat.agent.PendingRequests(there.ID); len(waiting) != 0 {
			t.Fatalf("the other computer asks too: %+v", waiting)
		}
		if err := p.project.agent.RespondRequest(ctx, caller.ID, ask.ID, agentproto.RequestDecision{Action: action}); err != nil {
			t.Fatal(err)
		}
		return <-done
	}
	raise := func() error {
		_, err := p.project.call(t, ctx, caller.ID, ctrlmcp.ToolSessionUpdate, map[string]any{"session_id": there.ID, "runtime_mode": agentproto.RuntimeModeWorkspaceWrite})
		return err
	}
	if err := answer("decline", raise); err == nil || p.session(t, there.ID).RuntimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("declined, but the mode is %s (%v)", p.session(t, there.ID).RuntimeMode, err)
	}
	if err := answer("accept", raise); err != nil || p.session(t, there.ID).RuntimeMode != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("accepted, but the mode is %s (%v)", p.session(t, there.ID).RuntimeMode, err)
	}

	// Without the user's word the other computer refuses.
	if _, err := p.chat.runSessionTool(ctx, agentproto.SessionToolInput{
		Tool: ctrlmcp.ToolSessionDelete, Args: json.RawMessage(`{"session_ids":["` + there.ID + `"]}`),
		Caller: agentproto.SessionCaller{Device: p.project.hostID, Session: agentproto.CallerRecord(caller)},
	}); err == nil {
		t.Fatal("a chat was deleted without asking")
	}

	if err := answer("accept", func() error {
		out, err := p.project.call(t, ctx, caller.ID, ctrlmcp.ToolSessionDelete, map[string]any{"session_ids": []string{here.ID, there.ID}})
		if err == nil && out["count"] != float64(2) {
			t.Errorf("session_delete = %v", out)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := p.chat.agent.FindSessionAny(there.ID); ok {
		t.Fatal("the chat on the other computer is still there")
	}
	if _, _, ok := p.project.agent.FindSessionAny(here.ID); ok {
		t.Fatal("the chat here is still there")
	}
}

func TestALeadSettlesWhatItsChatElsewhereWaitsFor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	lead := p.local(t, "Lead", agentproto.RuntimeModeFullAccess)
	out, err := p.project.call(t, ctx, lead.ID, ctrlmcp.ToolSessionStart, map[string]any{"title": "Helper", "prompt": "look", "server_id": p.chat.hostID})
	if err != nil {
		t.Fatal(err)
	}
	helper, _ := out["session_id"].(string)
	p.project.holds(t, helper)
	eventually(t, "the helper to rest", func() bool { return p.chat.idle(helper) })

	heard := make(chan any, 1)
	go func() {
		resp, _ := p.chat.agent.WaitPendingRequest(ctx, agentproto.PendingRequest{
			ID: "req-far", SessionID: helper, Kind: agentproto.PendingRequestCommandExecution, Command: "make release",
		}, "", func(d agentproto.RequestDecision) (any, string, error) { return d.Action, "accepted", nil })
		heard <- resp
	}()
	eventually(t, "the lead to be told", func() bool {
		return strings.Contains(p.project.history(t, ctx, lead.ID), "make release")
	})
	if _, err := p.project.call(t, ctx, lead.ID, ctrlmcp.ToolSessionSend, map[string]any{
		"session_id": helper, "action": "answer", "request_id": "req-far", "decision": "allow",
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-heard:
		if got != "accept" {
			t.Fatalf("the helper heard %v", got)
		}
	case <-ctx.Done():
		t.Fatal("the helper still waits")
	}
}
