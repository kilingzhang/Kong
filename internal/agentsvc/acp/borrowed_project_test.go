//go:build !ios && !android

package acp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

// OpenCode does not find the project's settings in the folder of another
// computer, so it gets them, and the tool servers they name, from Kong.
func TestOpenCodeGetsWhatABorrowedProjectSetsUp(t *testing.T) {
	project := &agentsvc.BorrowedProject{Engine: agentproto.EngineOpenCode, Setup: kongproto.ProjectSetup{
		Settings: map[string]json.RawMessage{
			"instructions": json.RawMessage(`["RULES.md"]`),
			"permission":   json.RawMessage(`{"bash":{"rm *":"deny","*":"ask"}}`),
		},
		Servers: []kongproto.ProjectServer{
			{Name: "notes"}, {Name: "kong"},
			{Name: "docs", URL: "https://docs.example/mcp", Headers: map[string]string{"X-Key": "k"}},
		},
	}}
	open := func(backend string, own string) (settings, servers string) {
		t.Helper()
		fake := &fakeACPServer{}
		drv := NewDriver(Options{KongExecutable: "/usr/local/bin/kong", TransportFactory: fake.factory})
		defer drv.Close()
		cfg := agentsvc.ProviderSessionConfig{SessionID: "s", ProviderInstanceID: "acp:" + backend, Cwd: "/tmp/work", Project: project, MCPEndpointURL: "http://127.0.0.1:1/mcp"}
		if own != "" {
			cfg.ExtraEnv = map[string]string{openCodeSettingsEnv: own}
		}
		sess, err := drv.OpenSession(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for _, entry := range fake.spawns[0].Env {
			if value, ok := strings.CutPrefix(entry, openCodeSettingsEnv+"="); ok {
				settings = value
			}
		}
		for _, req := range fake.requests {
			if req.Method == "session/new" {
				raw, _ := json.Marshal(req.Params["mcpServers"])
				servers = string(raw)
			}
		}
		return settings, servers
	}

	settings, servers := open(BackendOpenCode, "")
	if settings != `{"instructions":["RULES.md"],"permission":{"bash":{"rm *":"deny","*":"ask"}}}` {
		t.Fatalf("settings = %s", settings)
	}
	if strings.Count(servers, `"name":"notes"`) != 1 || strings.Count(servers, `"name":"kong"`) != 1 {
		t.Fatalf("servers = %s", servers)
	}
	if settings, _ = open(BackendOpenCode, `{"instructions":["mine.md"],"model":"m"}`); settings != `{"instructions":["mine.md"],"model":"m","permission":{"bash":{"rm *":"deny","*":"ask"}}}` {
		t.Fatalf("settings next to the user's own = %s", settings)
	}
	if settings, _ = open(BackendCursor, ""); settings != "" {
		t.Fatalf("Cursor got settings of OpenCode: %s", settings)
	}
}
