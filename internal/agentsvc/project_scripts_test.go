package agentsvc

import (
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreSetProjectScriptsPersistenceAndValidation(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "agent_store.json")
	store, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	repoDir := t.TempDir()
	proj, _, _, err := store.AddProject("Demo", repoDir)
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := store.SetProjectScripts(proj.ID, []agentproto.ProjectScript{{Name: "  ", Command: "echo hi"}}); err == nil {
		t.Fatal("expected error for empty script name")
	}
	if _, _, err := store.SetProjectScripts(proj.ID, []agentproto.ProjectScript{{Name: "Build", Command: "  "}}); err == nil {
		t.Fatal("expected error for empty script command")
	}
	if _, _, err := store.SetProjectScripts("missing-id", []agentproto.ProjectScript{{Name: "Build", Command: "make"}}); err != ErrProjectNotFound {
		t.Fatalf("expected ErrProjectNotFound, got %v", err)
	}

	updated, snap, err := store.SetProjectScripts(proj.ID, []agentproto.ProjectScript{
		{Name: " Dev ", Command: " npm run dev "},
		{ID: "dup", Name: "Test", Command: "go test ./...", Icon: "test"},
		{ID: "dup", Name: "Lint", Command: "go vet ./...", Icon: "invalid-icon"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Scripts) != 3 {
		t.Fatalf("expected 3 scripts, got %d", len(updated.Scripts))
	}
	if updated.Scripts[0].Name != "Dev" || updated.Scripts[0].Command != "npm run dev" || updated.Scripts[0].Icon != "play" || !strings.HasPrefix(updated.Scripts[0].ID, "scr-") {
		t.Fatalf("unexpected normalized first script: %+v", updated.Scripts[0])
	}
	if updated.Scripts[1].Icon != "test" || updated.Scripts[2].Icon != "play" {
		t.Fatalf("unexpected script icons: %+v %+v", updated.Scripts[1], updated.Scripts[2])
	}
	if updated.Scripts[1].ID == updated.Scripts[2].ID {
		t.Fatalf("expected duplicate IDs to be deduplicated, got %q", updated.Scripts[1].ID)
	}
	if len(snap.Projects) != 1 || len(snap.Projects[0].Scripts) != 3 {
		t.Fatalf("snapshot missing scripts: %+v", snap.Projects)
	}

	// Verify mutating returned slice does not affect store state.
	updated.Scripts[0].Name = "Mutated"
	reloaded, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reloaded.FindProject(proj.ID)
	if !ok {
		t.Fatal("missing project after reload")
	}
	if len(got.Scripts) != 3 || got.Scripts[0].Name != "Dev" {
		t.Fatalf("reloaded scripts mismatch: %+v", got.Scripts)
	}
}
