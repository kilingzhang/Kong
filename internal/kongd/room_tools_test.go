//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
)

// TestRoomToolsAndCommandsGiveTheSameResults is the other half of Group 3's
// check (docs/specs/hive.md 10): an agent's room tools and `kong room` reach
// the same handlers, Kong starts the members it is asked for as room_member
// sessions, and the person's calls drive the same room.
func TestRoomToolsAndCommandsGiveTheSameResults(t *testing.T) {
	var seenMu sync.Mutex
	seen := map[string]string{} // what each session was given in its turns
	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		seenMu.Lock()
		seen[req.SessionID] += req.Prompt + "\n" + strings.Join(req.UserTurnContext, "\n")
		seenMu.Unlock()
		ps.CompleteTurn(turnID, "completed", "PASS", "")
	})
	srv, projID, _ := newTestSchedulingServer(t, codexDrv, nil, nil)
	ctx := context.Background()
	gw := srv.sched.Gateway

	lead, _, err := srv.agent.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID: projID, Title: "Login bug", Engine: agentproto.EngineCodex, Model: "gpt-5.5",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	visible := func(id string) []string {
		sess, _, _ := srv.agent.FindSession(id)
		var names []string
		for _, d := range gw.VisibleTools(&sess) {
			if strings.HasPrefix(d.Name, "room_") {
				names = append(names, d.Name)
			}
		}
		slices.Sort(names)
		return names
	}
	if got := visible(lead.ID); !slices.Equal(got, []string{ctrlmcp.ToolRoomOpen}) {
		t.Fatalf("a chat outside rooms sees %v", got)
	}

	if _, err := gw.CallTool(ctx, lead.ID, ctrlmcp.ToolRoomOpen, json.RawMessage(`{"title":"Fix login","goal":"Stop the login timeout","with":[{"agent":"codex","model":"gpt-5.5-mini"}]}`)); err != nil {
		t.Fatalf("room_open: %v", err)
	}
	lead, _, _ = srv.agent.FindSession(lead.ID)
	if lead.Schedulers.Room == nil || lead.Schedulers.Room.MemberID != "m1" {
		t.Fatalf("the caller is not the opener: %+v", lead.Schedulers.Room)
	}
	roomID := lead.Schedulers.Room.RoomID
	room, _ := srv.sched.Room.Room(roomID)
	if len(room.Members) != 2 {
		t.Fatalf("members %+v", room.Members)
	}
	member, _, ok := srv.agent.FindSession(room.Members[1].SessionID)
	if !ok {
		t.Fatal("the member's session was not started")
	}
	if member.Lineage.Kind != agentproto.LineageKindRoomMember || member.Lineage.SpawnedBySessionID != lead.ID ||
		member.ProjectID != projID || member.RuntimeMode != lead.RuntimeMode ||
		member.EffectiveUserSelection().Model != "gpt-5.5-mini" || member.Title != room.Members[1].Name+" · Fix login" {
		t.Fatalf("member session %+v", member)
	}
	wantTools := []string{ctrlmcp.ToolRoomInvite, ctrlmcp.ToolRoomRead, ctrlmcp.ToolRoomSay, ctrlmcp.ToolRoomTask}
	for _, id := range []string{lead.ID, member.ID} {
		if got := visible(id); !slices.Equal(got, wantTools) {
			t.Fatalf("%s sees %v in the room", id, got)
		}
	}

	viaCLI := func(sessionID, action, args string) (json.RawMessage, error) {
		res, err := gw.InvokeCapability(ctx, agentproto.CapabilityInvokeRequest{Domain: "room", Action: action, SessionID: sessionID, Args: json.RawMessage(args)})
		return res.Result, err
	}
	// Paused, nobody is woken, so both ways read the same room.
	if apiErr := callRPCJSON(t, srv, "agent.room.pause", map[string]any{"room_id": roomID, "why": "comparing"}, nil); apiErr != nil {
		t.Fatalf("agent.room.pause: %v", apiErr)
	}
	if _, err := viaCLI(lead.ID, "task", `{"action":"add","tasks":[{"title":"Find the timeout","details":"Read the auth logs","changes_nothing":true}]}`); err != nil {
		t.Fatalf("kong room task add: %v", err)
	}
	for _, args := range []string{`{}`, `{"task":"t1"}`, `{"seq":1}`} {
		tool, err := gw.CallTool(ctx, member.ID, ctrlmcp.ToolRoomRead, json.RawMessage(args))
		if err != nil {
			t.Fatalf("room_read %s: %v", args, err)
		}
		cli, err := viaCLI(member.ID, "read", args)
		if err != nil {
			t.Fatalf("kong room read %s: %v", args, err)
		}
		if string(tool) != string(cli) {
			t.Fatalf("room_read %s gives\n%s\nkong room read gives\n%s", args, tool, cli)
		}
	}
	if _, err := viaCLI(lead.ID, "open", `{"title":"Again","goal":"x","with":[{}]}`); err == nil {
		t.Fatal("kong room open let a member open a second room")
	}

	var listed struct {
		Rooms []agentproto.Room `json:"rooms"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.room.list", map[string]any{"project_id": projID}, &listed); apiErr != nil || len(listed.Rooms) != 1 || listed.Rooms[0].ID != roomID {
		t.Fatalf("agent.room.list: %+v %v", listed, apiErr)
	}

	if got := codexDrv.TurnRecords(); len(got) != 0 {
		t.Fatalf("a paused room woke %d members", len(got))
	}

	// The person speaks to everybody: the room goes on, and both members
	// wake with the message in their turn.
	if apiErr := callRPCJSON(t, srv, "agent.room.say", map[string]any{"room_id": roomID, "text": "Please start with the logs"}, nil); apiErr != nil {
		t.Fatalf("agent.room.say: %v", apiErr)
	}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		seenMu.Lock()
		for id, text := range seen {
			t.Logf("%s was given:\n%s", id, text)
		}
		seenMu.Unlock()
		d, _ := srv.sched.Room.Delta(roomID, 0, 0)
		for _, r := range d.Records {
			b, _ := json.Marshal(r)
			t.Logf("record %s", b)
		}
	})
	waitForCondition(t, 10*time.Second, "both members read the person's message in a room turn", func() bool {
		seenMu.Lock()
		defer seenMu.Unlock()
		for _, id := range []string{lead.ID, member.ID} {
			if !strings.Contains(seen[id], "<kong_room>") || !strings.Contains(seen[id], "Please start with the logs") {
				return false
			}
		}
		return true
	})

	var delta agentproto.RoomDelta
	if apiErr := callRPCJSON(t, srv, "agent.room.delta", map[string]any{"room_id": roomID, "after_seq": 0}, &delta); apiErr != nil {
		t.Fatalf("agent.room.delta: %v", apiErr)
	}
	if delta.More || delta.Room == nil || int64(len(delta.Records)) != delta.Room.LastSeq {
		t.Fatalf("delta %+v", delta)
	}
	if apiErr := callRPCJSON(t, srv, "agent.room.task", map[string]any{"room_id": roomID, "action": "assign", "task": "t9", "member": "m2"}, nil); apiErr == nil {
		t.Fatal("assigning a task that is not there went through")
	}
	if apiErr := callRPCJSON(t, srv, "agent.room.end", map[string]any{"room_id": roomID}, nil); apiErr != nil {
		t.Fatalf("agent.room.end: %v", apiErr)
	}
	// After the end both are ordinary chats again (docs/specs/hive.md 7.3).
	for _, id := range []string{lead.ID, member.ID} {
		if got := visible(id); !slices.Equal(got, []string{ctrlmcp.ToolRoomOpen}) {
			t.Fatalf("after the end, %s sees %v", id, got)
		}
	}
}
