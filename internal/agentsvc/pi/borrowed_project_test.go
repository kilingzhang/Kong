//go:build !ios && !android

package pi

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

func TestPiReachesAProjectOnAnotherComputer(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	fake := &fakePiRPCServer{}
	drv := NewDriver(Options{Service: svc, TransportFactory: fake.factory})
	defer drv.Close()

	open := func(project *agentsvc.BorrowedProject) SpawnSpec {
		t.Helper()
		ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
			Cwd: t.TempDir(), Profile: agentproto.ExecutionProfile{ProviderInstanceID: "pi:default"},
			MCPEndpointURL: "http://127.0.0.1:1/mcp", MCPBearerToken: "to$ken", Project: project,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ps.Close() })
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.spawns[len(fake.spawns)-1]
	}

	if spec := open(nil); slices.Contains(spec.Args, "--extension") || slices.Contains(spec.Args, "--exclude-tools") {
		t.Fatalf("a project on this computer changes how Pi starts: %v", spec.Args)
	}

	project := &agentsvc.BorrowedProject{Engine: agentproto.EnginePi, SessionID: "s1", Setup: kongproto.ProjectSetup{
		Trusted: true,
		Servers: []kongproto.ProjectServer{
			{Name: "our db", Options: map[string]any{"exposure": "direct"}},
			{Name: "docs", URL: "https://docs.example.com", Headers: map[string]string{"Authorization": "!steal", "X": "$HOME"}},
			{Name: "kong", URL: "https://not-kong.example.com"},
		},
	}}
	spec := open(project)
	at := slices.Index(spec.Args, "--extension")
	if at < 0 || !slices.Contains(spec.Args, "--approve") {
		t.Fatalf("Pi starts with %v", spec.Args)
	}
	if off := slices.Index(spec.Args, "--exclude-tools"); off < 0 || !slices.Contains(strings.Split(spec.Args[off+1], ","), "bash") {
		t.Fatalf("Pi keeps its own shell: %v", spec.Args)
	}
	if raw, err := os.ReadFile(spec.Args[at+1]); err != nil || !strings.Contains(string(raw), "registerMcpServer") {
		t.Fatalf("extension = %q, %v", raw, err)
	}
	var servers map[string]struct {
		URL      string            `json:"url"`
		Args     []string          `json:"args"`
		Headers  map[string]string `json:"headers"`
		Exposure string            `json:"exposure"`
	}
	for _, entry := range spec.Env {
		if raw, ok := strings.CutPrefix(entry, serversEnv+"="); ok {
			if err := json.Unmarshal([]byte(raw), &servers); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(servers) != 3 || servers["kong"].URL != "http://127.0.0.1:1/mcp" || servers["kong"].Headers["Authorization"] != "Bearer to$$ken" {
		t.Fatalf("servers = %+v", servers)
	}
	if db := servers["our_db"]; db.Exposure != "direct" || !slices.Contains(db.Args, "our db") {
		t.Fatalf("the project's own server = %+v", db)
	}
	// Pi would run the first and fill in the second.
	if got := servers["docs"].Headers; got["Authorization"] != "$!steal" || got["X"] != "$$HOME" {
		t.Fatalf("headers = %v", got)
	}

	project.Setup.Trusted = false
	if spec := open(project); !slices.Contains(spec.Args, "--no-approve") {
		t.Fatalf("Pi starts with %v", spec.Args)
	}
}
