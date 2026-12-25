//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/fake"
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

// TestBotRoomMembersAreTheBotsWork: a Bot's room_open through the gateway
// starts every member as the Bot's work, in the Bot's permission mode and the
// project it names, and the Bot's chat stays out of the room
// (docs/specs/hive.md 7.6).
func TestBotRoomMembersAreTheBotsWork(t *testing.T) {
	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, _ agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "PASS", "")
	})
	srv, projID, _ := newTestSchedulingServer(t, codexDrv, nil, nil)
	ctx := context.Background()
	name := "Helper"
	prof := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.5", "", "")
	bot, err := srv.agent.UpsertBot(ctx, agentproto.BotUpsertInput{Name: &name, Profile: &prof})
	if err != nil {
		t.Fatal(err)
	}
	gw := srv.sched.Gateway
	chat, _, ok := srv.agent.FindSession(bot.ChatSessionID)
	if !ok {
		t.Fatal("the bot has no chat")
	}
	var tools []string
	for _, d := range gw.VisibleTools(&chat) {
		if strings.HasPrefix(d.Name, "room_") {
			tools = append(tools, d.Name)
		}
	}
	slices.Sort(tools)
	if want := []string{ctrlmcp.ToolRoomOpen, ctrlmcp.ToolRoomRead, ctrlmcp.ToolRoomSay}; !slices.Equal(tools, want) {
		t.Fatalf("a bot's chat sees %v, want %v", tools, want)
	}

	raw, err := gw.CallTool(ctx, chat.ID, ctrlmcp.ToolRoomOpen, json.RawMessage(`{"title":"Fix login","goal":"Stop the login timeout","project_id":"`+projID+`","with":[{"agent":"codex"},{"agent":"codex","name":"Bo"}]}`))
	if err != nil {
		t.Fatalf("room_open: %v", err)
	}
	var out struct {
		RoomID string `json:"room_id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.RoomID == "" {
		t.Fatalf("room_open gave %s", raw)
	}
	room, _ := srv.sched.Room.Room(out.RoomID)
	if room.Bot != bot.ID || room.ProjectID != projID || len(room.Members) != 2 {
		t.Fatalf("room %+v", room)
	}
	if chat, _, _ = srv.agent.FindSession(chat.ID); chat.Schedulers.Room != nil {
		t.Fatal("the bot's chat joined the room")
	}
	for _, mem := range room.Members {
		sess, _, ok := srv.agent.FindSession(mem.SessionID)
		if !ok || sess.BotID != bot.ID || sess.IsBotChat() || sess.ProjectID != projID ||
			sess.RuntimeMode != chat.RuntimeMode || sess.Lineage.Kind != agentproto.LineageKindRoomMember {
			t.Fatalf("member %s is not the bot's work: %+v", mem.Name, sess)
		}
	}
	if _, err := gw.CallTool(ctx, chat.ID, ctrlmcp.ToolRoomRead, json.RawMessage(`{"room":"`+out.RoomID+`"}`)); err != nil {
		t.Fatalf("room_read for the bot: %v", err)
	}
}

// TestMembersRunOnlyWhatTheComputerHas: a member on an agent this computer
// does not have is refused with what it has, and leaves no session behind;
// without an agent it is the opener's own. Have another agent check, with
// Kong picking, stays with what runs here too (docs/specs/hive.md 4.1, 5).
func TestMembersRunOnlyWhatTheComputerHas(t *testing.T) {
	done := func(_ context.Context, ps *scriptedMockSession, _ agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "PASS", "")
	}
	srv, projID, _ := newTestSchedulingServer(t, newScriptedMockDriver(agentproto.DriverCodex, done), nil, nil)
	ctx := context.Background()
	// Only Codex runs on this computer, whatever the machine running the test
	// has.
	antigravity := &accountDriver{installedDriver: &installedDriver{recordingDriver: &recordingDriver{
		name: agentproto.EngineAntigravity, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: srv.agent}),
	}}}
	srv.agent.RegisterDriver(antigravity)
	for _, eng := range agentproto.ExternalCLIDrivers {
		if _, err := srv.agent.ProviderBinaryConfigure(ctx, eng, agentproto.ProviderBinaryConfig{Mode: "custom", CustomBinaryPath: "/usr/bin/false"}); err != nil {
			t.Fatal(err)
		}
	}
	newLead := func() agentproto.Session {
		t.Helper()
		sess, _, err := srv.agent.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
			ProjectID: projID, Title: "Login check", Engine: agentproto.EngineCodex, Model: "gpt-5.5", ReasoningEffort: "high",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	lead := newLead()
	before := len(srv.agent.Index().Sessions)
	open := func(with string) (json.RawMessage, error) {
		return srv.sched.Gateway.CallTool(ctx, lead.ID, ctrlmcp.ToolRoomOpen, json.RawMessage(`{"title":"Check it","goal":"Check the login","with":`+with+`}`))
	}
	if _, err := open(`[{"agent":"codex"},{"agent":"claude"}]`); err == nil || !strings.Contains(err.Error(), "claude is not installed") || !strings.Contains(err.Error(), "codex") {
		t.Fatalf("an agent that is not here gives %v", err)
	}
	if got := len(srv.agent.Index().Sessions); got != before {
		t.Fatalf("a refused room left %d sessions behind", got-before)
	}
	raw, err := open(`[{}]`)
	if err != nil {
		t.Fatalf("room_open: %v", err)
	}
	id := regexp.MustCompile(`room-[0-9]+-[0-9]+`).FindString(string(raw))
	room, ok := srv.sched.Room.Room(id)
	if !ok || len(room.Members) != 2 {
		t.Fatalf("room %s: %+v", raw, room)
	}
	mem, _, _ := srv.agent.FindSession(room.Members[1].SessionID)
	if sel := mem.EffectiveUserSelection(); agentproto.EngineForProfile(sel) != agentproto.EngineCodex || sel.Model != "gpt-5.5" || sel.Effort != "high" {
		t.Fatalf("a member with no agent named is not like the opener: %+v", sel)
	}

	checksOn := func(sess agentproto.Session) string {
		t.Helper()
		checker, err := srv.agent.CheckReply(ctx, sess.ID, nil)
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		return agentproto.EngineForProfile(checker.EffectiveUserSelection())
	}
	if got := checksOn(lead); got != agentproto.EngineCodex {
		t.Fatalf("the check runs on %s, which does not run here", got)
	}
	antigravity.installed = true
	if got := checksOn(newLead()); got != agentproto.EngineCodex {
		t.Fatalf("the check runs on %s, which is signed out", got)
	}
	antigravity.signedIn = true
	if got := checksOn(newLead()); got != agentproto.EngineAntigravity {
		t.Fatalf("the check runs on %s, not the other signed-in agent", got)
	}
}

// TestSessionTargetsListTheAgentsOfEachComputer: an agent that opens a room
// can see what each computer has before it names a member.
func TestSessionTargetsListTheAgentsOfEachComputer(t *testing.T) {
	srv, _, _ := newTestSchedulingServer(t, newScriptedMockDriver(agentproto.DriverCodex, nil), nil, nil)
	raw, err := srv.handleSessionTargetsCapability(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Targets []sessionTargetInfo `json:"targets"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Targets) != 1 {
		t.Fatalf("targets %s: %v", raw, err)
	}
	var agents []string
	for _, a := range out.Targets[0].Agents {
		agents = append(agents, a.Agent)
	}
	if !slices.Contains(agents, agentproto.EngineCodex) {
		t.Fatalf("this computer lists no Codex: %s", raw)
	}
	// Every server carries the simulated agent; nobody is offered it.
	if _, ok := srv.agent.DriverForEngine(agentproto.EngineFake); !ok || slices.Contains(agents, agentproto.EngineFake) {
		t.Fatalf("the simulated agent is here (%v) and the list is %v", ok, agents)
	}
}

func TestDeletingARoomArchivesOnlyWhatKongStarted(t *testing.T) {
	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, _ agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "PASS", "")
	})
	srv, projID, _ := newTestSchedulingServer(t, codexDrv, nil, nil)
	ctx := context.Background()
	lead, _, err := srv.agent.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID: projID, Title: "Login check", Engine: agentproto.EngineCodex, Model: "gpt-5.5",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := srv.sched.Gateway.CallTool(ctx, lead.ID, ctrlmcp.ToolRoomOpen, json.RawMessage(`{"title":"Check it","goal":"Check the login","with":[{"agent":"codex"},{"agent":"codex"}]}`))
	if err != nil {
		t.Fatalf("room_open: %v", err)
	}
	id := regexp.MustCompile(`room-[0-9]+-[0-9]+`).FindString(string(raw))
	room, ok := srv.sched.Room.Room(id)
	if !ok || len(room.Members) != 3 {
		t.Fatalf("room %s: %+v", raw, room)
	}
	if _, apiErr := srv.dispatchAgentRoomMethod(ctx, "agent.room.delete", json.RawMessage(`{"room_id":"`+id+`"}`)); apiErr != nil {
		t.Fatalf("delete: %v", apiErr)
	}
	if _, ok := srv.sched.Room.Room(id); ok {
		t.Fatal("the room still shows")
	}
	for _, mem := range room.Members {
		sess, _, ok := srv.agent.FindSessionAny(mem.SessionID)
		if !ok {
			t.Fatalf("%s's session is gone", mem.Name)
		}
		archived := sess.ArchivedAt != nil
		if want := mem.SessionID != lead.ID; archived != want {
			t.Fatalf("%s (lead %v): archived %v", mem.Name, mem.SessionID == lead.ID, archived)
		}
		if sess.Schedulers.Room != nil {
			t.Fatalf("%s's session still names the room", mem.Name)
		}
	}
}

// TestAHiveOpenedToKeepGoingRunsUnderAGoal is docs/specs/hive.md 4.11
// through the daemon: the lead's first turn carries the goal and the room,
// it cannot call the goal done while the hive has work, and ending the hive
// pauses the goal.
func TestAHiveOpenedToKeepGoingRunsUnderAGoal(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		mu.Lock()
		seen[req.SessionID] += strings.Join(append(append([]string{req.Prompt}, req.AppendContext...), req.UserTurnContext...), "\n")
		mu.Unlock()
		ps.CompleteTurn(turnID, "completed", "PASS", "")
	})
	srv, projID, _ := newTestSchedulingServer(t, codexDrv, nil, nil)
	ctx := context.Background()
	lead, _, err := srv.agent.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID: projID, Title: "Login bug", Engine: agentproto.EngineCodex, Model: "gpt-5.5",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Room agentproto.Room `json:"room"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.room.open", map[string]any{
		"project_id": projID, "session_id": lead.ID, "goal": "Stop the login timeout --max-turns 6",
		"with": []map[string]any{{"agent": "codex"}}, "keep_going": true,
	}, &out); apiErr != nil {
		t.Fatalf("agent.room.open: %v", apiErr)
	}
	sess, _, _ := srv.agent.FindSession(lead.ID)
	g := sess.Schedulers.Goal
	if g == nil || g.Objective != "Stop the login timeout" || g.MaxTurns != 6 {
		t.Fatalf("lead goal %+v", g)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := seen[lead.ID]
		mu.Unlock()
		if strings.Contains(got, "goal_contract") && strings.Contains(got, "You are the opener") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lead's first turn lacks the goal or the room:\n%s", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := srv.sched.Room.AddTasks(ctx, out.Room.ID, "m1", []agentproto.RoomTaskAdd{{Title: "Find it", ChangesNothing: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.sched.Gateway.CallTool(ctx, lead.ID, ctrlmcp.ToolGoalComplete, json.RawMessage(`{"summary":"s","evidence":"e"}`)); err == nil || !strings.Contains(err.Error(), "hive still has work") {
		t.Fatalf("goal_complete with work left: %v", err)
	}
	if apiErr := callRPCJSON(t, srv, "agent.room.end", map[string]any{"room_id": out.Room.ID}, nil); apiErr != nil {
		t.Fatalf("agent.room.end: %v", apiErr)
	}
	sess, _, _ = srv.agent.FindSession(lead.ID)
	if sess.Schedulers.Goal == nil || sess.Schedulers.Goal.Status != "paused" {
		t.Fatalf("after ending the hive the goal is %+v", sess.Schedulers.Goal)
	}
}
