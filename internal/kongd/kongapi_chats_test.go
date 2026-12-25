//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
)

// A chat with full access changes Kong as the user would, and leaves to them
// what is theirs: approvals, keys, and devices.
func TestKongAPIInAChat(t *testing.T) {
	srv, ctx := startKongAPITestServer(t)
	proj, _, err := srv.agent.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	chat, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "Chat", Engine: agentproto.EngineFake, RuntimeMode: agentproto.RuntimeModeFullAccess})
	if err != nil {
		t.Fatal(err)
	}
	call := func(method string, params any) (map[string]any, error) {
		t.Helper()
		args, _ := json.Marshal(map[string]any{"action": "call", "method": method, "params": params})
		return kongAPICallJSON(t, srv, ctx, chat.ID, string(args))
	}

	folder := t.TempDir()
	if _, err := call("agent.project.add", map[string]any{"name": "Shop", "root_path": folder}); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(srv.agent.Index().Projects, func(p agentproto.Project) bool { return p.Name == "Shop" }) {
		t.Error("the project was not added")
	}

	for method, why := range kongAPIUserOnly {
		if _, ok := kongproto.LookupMethod(method); !ok {
			t.Errorf("Kong has no %s any more", method)
		}
		if _, err := call(method, map[string]any{"session_id": chat.ID}); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", method, err)
		}
	}
	found, _ := json.Marshal(kongAPIFind(chat, "respond login delete device add"))
	for method := range kongAPIUserOnly {
		if strings.Contains(string(found), `"`+method+`"`) {
			t.Errorf("find offers %s", method)
		}
	}
	if _, err := call("agent.session.set_selection", map[string]any{"session_id": chat.ID, "Runtime_Mode": "full-access"}); err == nil || !strings.Contains(err.Error(), "session_update") {
		t.Errorf("a mode: %v", err)
	}

	// Settings are read, changed, and written whole. A key in them is refused.
	got, err := call("config.node.get", nil)
	if err != nil {
		t.Fatal(err)
	}
	config := got["result"].(map[string]any)
	if _, err := call("config.node.set", map[string]any{"config": config}); err != nil {
		t.Errorf("settings as they are: %v", err)
	}
	for _, provider := range []map[string]any{{"id": "x", "api_key": "k-1"}, {"id": "x", "API_KEY": "k-1"}, {"id": "x", "clear_api_key": true}} {
		config["ai"] = map[string]any{"providers": []any{provider}}
		if _, err := call("config.node.set", map[string]any{"config": config}); err == nil || !strings.Contains(err.Error(), "only the user saves or removes a key") {
			t.Errorf("%v: %v", provider, err)
		}
	}

	// It goes with the mode.
	if _, _, err := srv.agent.SetSessionSelectionFull(chat.ID, agentproto.SessionSelectionUpdate{RuntimeMode: agentproto.RuntimeModeWorkspaceWrite}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.agent.Gateway().CallTool(ctx, chat.ID, ctrlmcp.ToolKongAPI, json.RawMessage(`{"action":"find"}`)); err == nil {
		t.Error("a chat without full access still has it")
	}
}

// A relay's token is part of the settings that Kong shows, so a chat that
// writes them back does not save a key.
func TestKongAPIKnowsAKeyThatIsSavedAlready(t *testing.T) {
	srv, _ := startKongAPITestServer(t)
	srv.docs.configMu.Lock()
	profile := srv.loadMeshProfileLocked()
	profile.Network.IrohRelays = []kongproto.CustomIrohRelay{{URL: "https://relay.example.test", Token: "relay-1"}}
	err := srv.saveMeshProfileLocked(profile)
	srv.docs.configMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for params, want := range map[string]bool{
		`{"profile":{"network":{"iroh_relays":[{"token":"relay-1"}]}}}`: false,
		`{"profile":{"network":{"iroh_relays":[{"token":"relay-2"}]}}}`: true,
		`{"has_api_key":true,"max_tokens":5,"token":""}`:                false,
		`{"env":{"ANTHROPIC_API_KEY":"x"}}`:                             true,
	} {
		if got := srv.savesAKey(json.RawMessage(params)); got != want {
			t.Errorf("%s = %v, want %v", params, got, want)
		}
	}
}
