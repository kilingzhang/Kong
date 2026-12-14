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

func kongAPITestBot(t *testing.T, srv *Server, ctx context.Context, name string, main bool) agentproto.BotView {
	t.Helper()
	view, err := srv.agent.UpsertBot(ctx, agentproto.BotUpsertInput{
		Name:        name,
		Main:        main,
		Profile:     agentproto.NewUserSelectionProfile(agentproto.EngineFake, "", "", ""),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		DecidesFor:  agentproto.BotDecidesOwnWork,
		QuietHours:  agentproto.DefaultBotQuietHours(),
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("UpsertBot %s: %v", name, err)
	}
	return view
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

// TestKongAPIOnlyForTheAssistant checks that kong_api belongs to the
// assistant's own chat: not an extra bot, and not an ordinary session.
func TestKongAPIOnlyForTheAssistant(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	assistant := kongAPITestBot(t, srv, ctx, "Assistant", true)
	extra := kongAPITestBot(t, srv, ctx, "Scout", false)

	for _, tc := range []struct {
		name string
		sid  string
		want bool
	}{
		{"assistant chat", assistant.ChatSessionID, true},
		{"extra bot chat", extra.ChatSessionID, false},
	} {
		sess, _, ok := srv.agent.FindSessionAny(tc.sid)
		if !ok {
			t.Fatalf("%s: no session %q", tc.name, tc.sid)
		}
		if got := srv.agent.IsAssistantChat(&sess); got != tc.want {
			t.Errorf("%s: IsAssistantChat = %v, want %v", tc.name, got, tc.want)
		}
	}
	if srv.agent.IsAssistantChat(nil) || srv.agent.IsAssistantChat(&agentproto.Session{ID: "plain"}) {
		t.Error("only a bot chat can be the assistant's")
	}
	if _, err := kongAPICallJSON(t, srv, ctx, extra.ChatSessionID, `{"action":"find","query":"bot"}`); err == nil || !strings.Contains(err.Error(), "only for the user's assistant") {
		t.Fatalf("an extra bot reached kong_api: %v", err)
	}
}

// TestKongAPIFindDescribeAndCall walks the assistant through finding an
// operation, reading its parameters, and running it: looking never asks,
// and a change nobody asked for in this turn waits for the user's OK.
func TestKongAPIFindDescribeAndCall(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	assistant := kongAPITestBot(t, srv, ctx, "Assistant", true)
	sid := assistant.ChatSessionID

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
	if reqs := srv.agent.PendingRequests(sid); len(reqs) != 0 {
		t.Fatalf("looking asked the user: %+v", reqs)
	}

	// A change outside a turn the user directs waits for the user.
	create := `{"action":"call","method":"agent.bots.upsert","why":"Make a bot that watches CI","params":{"name":"CI Watcher","enabled":true,"runtime_mode":"full-access","decides_for":"own_work","profile":{"engine":"fake"}}}`
	decide := func(action string) (map[string]any, error) {
		type result struct {
			out map[string]any
			err error
		}
		done := make(chan result, 1)
		go func() {
			out, err := kongAPICallJSON(t, srv, ctx, sid, create)
			done <- result{out, err}
		}()
		var req agentproto.PendingRequest
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if reqs := srv.agent.PendingRequests(sid); len(reqs) == 1 {
				req = reqs[0]
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if req.ID == "" {
			t.Fatal("a change nobody asked for did not ask the user")
		}
		if req.ToolName != ctrlmcp.ToolKongAPI || req.Reason != "Make a bot that watches CI" || !strings.Contains(req.ToolArguments, `"method":"agent.bots.upsert"`) {
			t.Fatalf("confirmation = %+v", req)
		}
		if err := srv.agent.RespondRequest(ctx, sid, req.ID, agentproto.RequestDecision{Action: action}); err != nil {
			t.Fatalf("respond %s: %v", action, err)
		}
		select {
		case r := <-done:
			return r.out, r.err
		case <-time.After(5 * time.Second):
			t.Fatal("the call did not finish after the user answered")
		}
		return nil, nil
	}
	if _, err := decide("decline"); err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("declined change = %v", err)
	}
	if len(srv.agent.ListBots().Bots) != 1 {
		t.Fatalf("a declined change made a bot: %+v", srv.agent.ListBots().Bots)
	}
	out, err := decide("accept")
	if err != nil || out["changes"] != true {
		t.Fatalf("accepted change = %v, %v", out, err)
	}
	bots := srv.agent.ListBots().Bots
	if len(bots) != 2 || bots[1].Name != "CI Watcher" || bots[1].Main {
		t.Fatalf("bots after the assistant made one = %+v", bots)
	}

	if _, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"agent.bots.list","host":"nowhere"}`); err == nil {
		t.Fatal("a call to an unknown computer should fail")
	}
}

// TestKongAPILimits checks what kong_api keeps from the assistant: probes
// that send a saved key somewhere count as changes, wiring and stopping Kong
// are refused, and a runtime mode below full access allows looking only.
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
	assistant := kongAPITestBot(t, srv, ctx, "Assistant", true)
	sid := assistant.ChatSessionID
	for _, method := range []string{"workspace.capability", "server.stop"} {
		if _, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"`+method+`"}`); err == nil || !strings.Contains(err.Error(), "wiring") {
			t.Errorf("call %s = %v, want it refused", method, err)
		}
	}

	in, _ := srv.agent.BotUpsertBase(assistant.ID)
	in.RuntimeMode = agentproto.RuntimeModeReadOnly
	if _, err := srv.agent.UpsertBot(ctx, in); err != nil {
		t.Fatalf("lowering the runtime mode: %v", err)
	}
	if _, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"agent.bots.list"}`); err != nil {
		t.Fatalf("looking at read-only: %v", err)
	}
	if _, err := kongAPICallJSON(t, srv, ctx, sid, `{"action":"call","method":"agent.bots.upsert","params":{"name":"Scout"}}`); err == nil || !strings.Contains(err.Error(), "full access") {
		t.Fatalf("a change at read-only = %v, want it refused", err)
	}
	if reqs := srv.agent.PendingRequests(sid); len(reqs) != 0 {
		t.Fatalf("a refused change asked the user: %+v", reqs)
	}
}

// TestBotUpdateKeepsFieldsLeftOut checks that agent.bots.upsert with an id
// changes only the fields it names, so renaming a bot keeps it paused or
// running, its quiet hours, and its project.
func TestBotUpdateKeepsFieldsLeftOut(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	scout := kongAPITestBot(t, srv, ctx, "Scout", false)
	in, _ := srv.agent.BotUpsertBase(scout.ID)
	in.Enabled = false
	in.QuietHours = agentproto.BotQuietHours{Enabled: true, Start: "21:00", End: "07:30"}
	in.Role = "Watches CI"
	if _, err := srv.agent.UpsertBot(ctx, in); err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	before, _ := srv.agent.Bot(scout.ID)
	if _, apiErr := srv.dispatchBotMethod(ctx, "agent.bots.upsert", json.RawMessage(`{"id":"`+scout.ID+`","name":"CI Guard"}`)); apiErr != nil {
		t.Fatalf("rename: %v", apiErr)
	}
	after, _ := srv.agent.Bot(scout.ID)
	if after.Name != "CI Guard" || after.Enabled || after.QuietHours != before.QuietHours || after.Role != "Watches CI" ||
		after.ProjectID != before.ProjectID || after.RuntimeMode != before.RuntimeMode || after.Profile.ProviderInstanceID != before.Profile.ProviderInstanceID {
		t.Fatalf("after a rename: %+v, want only the name changed from %+v", after, before)
	}
	// A field it names does change, the rest of a nested one stays.
	if _, apiErr := srv.dispatchBotMethod(ctx, "agent.bots.upsert", json.RawMessage(`{"id":"`+scout.ID+`","enabled":true,"quiet_hours":{"start":"23:00"}}`)); apiErr != nil {
		t.Fatalf("update: %v", apiErr)
	}
	after, _ = srv.agent.Bot(scout.ID)
	if !after.Enabled || after.QuietHours != (agentproto.BotQuietHours{Enabled: true, Start: "23:00", End: "07:30"}) {
		t.Fatalf("after enabling: %+v", after)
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
