//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

func startKongAPITestServer(t *testing.T) (*Server, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:       stateDir,
		SocketPath:     filepath.Join(stateDir, "kong.sock"),
		DisableMCPHTTP: true,
	})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := NewServer(resolved, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runErr := make(chan error, 1)
	go func() { runErr <- srv.Run(ctx) }()
	t.Cleanup(func() {
		srv.Shutdown()
		<-runErr
		cancel()
	})
	for i := 0; i < 80; i++ {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	return srv, ctx
}

func kongAPITestBot(t *testing.T, srv *Server, ctx context.Context, name string, primary bool) agentproto.BotView {
	t.Helper()
	p := agentproto.NewUserSelectionProfile(agentproto.EngineFake, "", "", "")
	view, err := srv.agent.UpsertBot(ctx, agentproto.BotUpsertInput{Name: &name, Primary: primary, Profile: &p})
	if err != nil {
		t.Fatalf("UpsertBot %s: %v", name, err)
	}
	return view
}

// kongAPITestHelper starts a helper of a bot, which is where a bot has kong_api.
func kongAPITestHelper(t *testing.T, srv *Server, bot agentproto.BotView) string {
	t.Helper()
	chat, _, ok := srv.agent.FindSession(bot.ChatSessionID)
	if !ok {
		t.Fatal("the bot has no chat")
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: chat.ProjectID, Title: "Helper", Engine: agentproto.EngineFake, RuntimeMode: chat.RuntimeMode,
		BotID: bot.ID, Helper: &agentproto.BotHelper{Task: "Do it.", Answer: agentproto.BotHelperAnswerUser, ForUser: true},
		Lineage: &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: chat.ID, WakeParentSessionID: chat.ID},
	})
	if err != nil {
		t.Fatalf("helper: %v", err)
	}
	return sess.ID
}

func kongAPICallJSON(t *testing.T, srv *Server, ctx context.Context, sessionID, args string) (map[string]any, error) {
	t.Helper()
	raw, err := srv.handleKongAPI(ctx, srv.agent, sessionID, json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out, nil
}

// TestWhoHasKongAPI checks that kong_api belongs to the bots' helpers and to
// the user's chats with full access, not to a bot's chat, which only talks.
func TestWhoHasKongAPI(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	primary := kongAPITestBot(t, srv, ctx, "Assistant", true)
	other := kongAPITestBot(t, srv, ctx, "Scout", false)
	proj, _, err := srv.agent.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "Work", BotID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	chat := func(mode string) string {
		sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "Chat", Engine: agentproto.EngineFake, RuntimeMode: mode})
		if err != nil {
			t.Fatal(err)
		}
		return sess.ID
	}
	for _, tc := range []struct {
		name string
		sid  string
		want bool
	}{
		{"the primary bot's chat", primary.ChatSessionID, false},
		{"a helper of the primary bot", kongAPITestHelper(t, srv, primary), true},
		{"a helper of another bot", kongAPITestHelper(t, srv, other), true},
		{"a session of a bot that is no helper", work.ID, false},
		{"a chat with full access", chat(agentproto.RuntimeModeFullAccess), true},
		{"a chat in auto mode", chat(agentproto.RuntimeModeAuto), false},
		{"a chat that only reads", chat(agentproto.RuntimeModeReadOnly), false},
	} {
		_, err := kongAPICallJSON(t, srv, ctx, tc.sid, `{"action":"find","query":"bot"}`)
		if (err == nil) != tc.want {
			t.Errorf("%s reached kong_api: %v, want %v", tc.name, err == nil, tc.want)
		}
	}
}

// TestKongAPIFindDescribeAndCall walks a bot through finding an operation,
// reading its parameters, and running it.
func TestKongAPIFindDescribeAndCall(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	primary := kongAPITestBot(t, srv, ctx, "Assistant", true)
	sid := kongAPITestHelper(t, srv, primary)

	found, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"find","query":"create bot"}`)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if !strings.Contains(mustJSON(t, found), `"method":"agent.bots.upsert"`) {
		t.Fatalf("find bot did not offer agent.bots.upsert: %v", found)
	}
	areas, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"find"}`)
	if err != nil || !strings.Contains(mustJSON(t, areas), "agent.bots: ") || strings.Contains(mustJSON(t, areas), "wsfs.") {
		t.Fatalf("find without a query = %v, %v; want areas without wiring", areas, err)
	}

	desc, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"describe","method":"agent.bots.upsert"}`)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	params, _ := desc["params"].(map[string]any)
	props, _ := params["properties"].(map[string]any)
	if desc["changes"] != true || props["name"] == nil || props["profile"] == nil {
		t.Fatalf("describe agent.bots.upsert = %v", desc)
	}
	for _, method := range []string{"wsfs.read", "client.perform", "agent.nope"} {
		if _, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"describe","method":"`+method+`"}`); err == nil {
			t.Errorf("describe %s should fail", method)
		}
	}

	// Looking runs at once, with no one asked.
	list, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"agent.bots.list"}`)
	if err != nil || list["changes"] != false || !strings.Contains(mustJSON(t, list), `"name":"Assistant"`) {
		t.Fatalf("call agent.bots.list = %v, %v", list, err)
	}
	out, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"agent.bots.upsert","why":"Make a bot that watches CI","params":{"name":"CI Watcher","label":"Watches CI","profile":{"engine":"fake"}}}`)
	if err != nil || out["changes"] != true {
		t.Fatalf("making a bot = %v, %v", out, err)
	}
	bots := srv.agent.ListBots().Bots
	if len(bots) != 2 || bots[1].Name != "CI Watcher" || bots[1].Primary {
		t.Fatalf("bots after the primary bot made one = %+v", bots)
	}

	if _, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"agent.bots.list","host":"nowhere"}`); err == nil {
		t.Fatal("a call to an unknown computer should fail")
	}
}

// TestKongAPILimits checks what kong_api keeps from a bot: probes that send a
// saved key somewhere count as changes; wiring, stopping Kong, accepting an
// offer are refused; and no bot answers or writes as
// the user in a bot's session.
func TestKongAPILimits(t *testing.T) {
	for method, want := range map[string]bool{
		"ai.provider.test": true, "ai.provider.models": true, "ai.systemone.test": true,
		"plugin.translation.test": true, "agent.bots.list": false, "agent.bots.upsert": true,
	} {
		if got := kongproto.MethodChanges(method); got != want {
			t.Errorf("MethodChanges(%s) = %v, want %v", method, got, want)
		}
	}
	srv, ctx := startKongAPITestServer(t)
	primary := kongAPITestBot(t, srv, ctx, "Assistant", true)
	sid := kongAPITestHelper(t, srv, primary)
	for _, method := range []string{"workspace.capability", "server.stop", "agent.bots.offers.answer", "agent.bots.drafts.answer", "agent.bots.computer.access",
		"agent.bots.screens.take", "agent.bots.screens.input",
		"agent.apps.sign_in.start", "agent.bots.secrets.save", "agent.bots.secrets.remove"} {
		if _, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"`+method+`"}`); err == nil || !strings.Contains(err.Error(), "wiring") {
			t.Errorf("call %s = %v, want it refused", method, err)
		}
	}

	for value, refused := range map[string]bool{"true": true, "false": false} {
		_, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"agent.bots.upsert","params":{"id":"`+primary.ID+`","Drafts_Off":`+value+`}}`)
		if got := err != nil && strings.Contains(err.Error(), "only the user"); got != refused {
			t.Errorf("drafts_off %s = %v, refused should be %v", value, err, refused)
		}
	}
	// A yes ahead to what a Workflow cannot undo is the user's too.
	for _, method := range []string{"agent.scheduled_tasks.upsert", "agent.bots.routines.save"} {
		for value, refused := range map[string]bool{`"Flow":{"template":"builtin:small-fix","ALLOWED":["merge"]}`: true, `"flow":{"template":"builtin:small-fix","allowed":[]}`: false, `"flow":null`: false} {
			_, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"`+method+`","params":{`+value+`}}`)
			if got := err != nil && strings.Contains(err.Error(), "only the user says yes ahead"); got != refused {
				t.Errorf("%s with %s = %v, refused should be %v", method, value, err, refused)
			}
		}
	}

	proj, _, err := srv.agent.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own, _, err := srv.agent.CreateSession(proj.ID, "The user's own", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, args string
		refused    bool
	}{
		{"its own chat", `"params":{"session_id":"` + sid + `","request_id":"r"}`, true},
		{"its own chat, spelled another way", `"params":{"sessionId":"` + sid + `","request_id":"r"}`, true},
		{"an unknown session", `"params":{"session_id":"sess_gone","request_id":"r"}`, true},
		{"another computer", `"host":"studio","params":{"session_id":"` + own.ID + `","request_id":"r"}`, true},
		{"the user's own session", `"params":{"session_id":"` + own.ID + `","request_id":"r"}`, false},
	} {
		for method := range kongAPIForUser {
			_, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"`+method+`",`+tc.args+`}`)
			if got := err != nil && strings.Contains(err.Error(), "only the user"); got != tc.refused {
				t.Errorf("%s in %s = %v, refused should be %v", method, tc.name, err, tc.refused)
			}
		}
	}
}

// TestToolCheckWiring checks that a bot's call of a Kong tool is looked at
// before the tool runs: on a computer the user wants to be asked about, a
// command becomes a card.
func TestToolCheckWiring(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	bot := kongAPITestBot(t, srv, ctx, "Assistant", true)
	sid := kongAPITestHelper(t, srv, bot)
	if _, err := srv.agent.SetBotComputerAccess(agentproto.BotsAsk); err != nil {
		t.Fatal(err)
	}
	gw := srv.agent.Gateway()
	if _, err := gw.CallTool(ctx, sid, ctrlmcp.ToolKongAPI, json.RawMessage(`{"action":"call","method":"agent.bots.list"}`)); err != nil || len(srv.agent.PendingRequests(sid)) != 0 {
		t.Fatalf("looking = %v, with %d cards", err, len(srv.agent.PendingRequests(sid)))
	}
	start := func(why string) error {
		_, err := gw.CallTool(ctx, sid, ctrlmcp.ToolServiceStart, json.RawMessage(`{"name":"web","command":["npm","start"],"reason":"`+why+`"}`))
		return err
	}
	if err := start("You need it"); err == nil || !strings.Contains(err.Error(), "needs the user's OK") {
		t.Fatalf("the bot was told %v", err)
	}
	// A helper's card stands in the bot's chat, where the user is.
	chat := bot.ChatSessionID
	reqs := srv.agent.PendingRequests(chat)
	if len(reqs) != 1 {
		t.Fatalf("%d cards in the chat, %d in the helper's session", len(reqs), len(srv.agent.PendingRequests(sid)))
	}
	req := reqs[0]
	if req.Card == nil || req.Card.Computer == nil || req.ToolName != ctrlmcp.ToolServiceStart {
		t.Fatalf("card = %+v", req)
	}
	if err := srv.agent.RespondRequest(ctx, chat, req.ID, agentproto.RequestDecision{Action: "decline"}); err != nil {
		t.Fatal(err)
	}
	if err := start("They will want it"); err == nil || !strings.Contains(err.Error(), "The user said no") {
		t.Fatalf("the bot was told %v", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestFindBotComputer checks how a bot's words for a computer become the one
// its card names.
func TestFindBotComputer(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	for _, host := range []string{"", "local", srv.hostID} {
		if c, err := srv.findBotComputer(host); err != nil || !c.Here || c.Name == "" {
			t.Errorf("%q = %+v, %v", host, c, err)
		}
	}
	if c, err := srv.findBotComputer("no-such-computer"); err == nil {
		t.Errorf("an unknown computer = %+v", c)
	}
	if _, err := srv.botAccessElsewhere(ctx, "no-such-computer", ""); err == nil {
		t.Error("an unknown computer lets bots in")
	}
}

// TestBotKeepsItsMode: a bot changes no bot's mode, and what it makes is no
// freer than itself.
func TestBotKeepsItsMode(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	bot := kongAPITestBot(t, srv, ctx, "Assistant", true)
	mode := agentproto.RuntimeModeWorkspaceWrite
	if _, err := srv.agent.UpsertBot(ctx, agentproto.BotUpsertInput{ID: bot.ID, RuntimeMode: &mode}); err != nil {
		t.Fatal(err)
	}
	sid := kongAPITestHelper(t, srv, bot)
	for _, c := range []struct{ method, params string }{
		{"agent.bots.upsert", `{"id":"` + bot.ID + `","runtime_mode":"full-access"}`},
		{"agent.bots.upsert", `{"id":"` + bot.ID + `","Runtime_Mode":"read-only"}`},
		{"agent.bots.upsert", `{"name":"Free","runtime_mode":"full-access"}`},
		{"agent.session.set_selection", `{"session_id":"` + sid + `","runtime_mode":"read-only"}`},
		{"agent.session.create", `{"project_id":"p","runtime_mode":"full-access"}`},
	} {
		if _, err := keepBotMode(srv.agent, sid, c.method, json.RawMessage(c.params)); err == nil {
			t.Errorf("%s %s was let through", c.method, c.params)
		}
	}
	for _, c := range []struct{ method, params string }{
		{"agent.bots.upsert", `{"name":"Helper"}`},
		{"agent.session.create", `{"project_id":"p"}`},
	} {
		got, err := keepBotMode(srv.agent, sid, c.method, json.RawMessage(c.params))
		if err != nil || !strings.Contains(string(got), `"runtime_mode":"workspace-write"`) {
			t.Errorf("%s = %s, %v", c.method, got, err)
		}
	}
	full := agentproto.RuntimeModeFullAccess
	other := kongAPITestBot(t, srv, ctx, "Other", false)
	if _, err := srv.agent.UpsertBot(ctx, agentproto.BotUpsertInput{ID: other.ID, RuntimeMode: &full}); err != nil {
		t.Fatal(err)
	}
	if _, err := keepBotMode(srv.agent, sid, "agent.bots.duplicate", json.RawMessage(`{"id":"`+other.ID+`","name":"Copy"}`)); err == nil {
		t.Error("a bot copied one that may do more than itself")
	}
}
