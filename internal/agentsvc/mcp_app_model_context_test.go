package agentsvc

import (
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/mcpapp"
)

func mcpAppTestService(t *testing.T) (*Service, agentproto.Session) {
	t.Helper()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("MCP app fixture", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "MCP app fixture",
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-3-pro",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	return svc, sess
}

func TestMcpAppModelContextNotes(t *testing.T) {
	svc, sess := mcpAppTestService(t)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc.now = func() time.Time { return base.Add(2 * time.Second) }
	if err := svc.SetMcpAppModelContext(sess.ID, "item-b", "weather", "forecast", "second note"); err != nil {
		t.Fatal(err)
	}
	svc.now = func() time.Time { return base.Add(time.Second) }
	if err := svc.SetMcpAppModelContext(sess.ID, "item-a", `wea"ther`, "forecast", `first <note> & "quoted"`); err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(svc.mcpAppModelContextNotes(sess.ID), "\n")
	for _, want := range []string{
		`<mcp_app_context item_id="item-a" server="wea&quot;ther" tool="forecast">`,
		`first <note> & "quoted"`,
		`<mcp_app_context item_id="item-b" server="weather" tool="forecast">`,
		"second note",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes miss %q:\n%s", want, notes)
		}
	}
	if strings.Index(notes, "item-a") > strings.Index(notes, "item-b") {
		t.Errorf("notes are not ordered by update time: %s", notes)
	}
	// The same card replaces its note rather than adding another.
	if err := svc.SetMcpAppModelContext(sess.ID, "item-a", "weather", "forecast", "updated"); err != nil {
		t.Fatal(err)
	}
	notes = strings.Join(svc.mcpAppModelContextNotes(sess.ID), "\n")
	if strings.Contains(notes, "first") || !strings.Contains(notes, "updated") {
		t.Errorf("note was not replaced:\n%s", notes)
	}
	if got := len(svc.mcpAppModelContextNotes(sess.ID)); got != 2 {
		t.Errorf("note count = %d, want 2", got)
	}
	// An empty text clears the note.
	if err := svc.SetMcpAppModelContext(sess.ID, "item-a", "", "", ""); err != nil {
		t.Fatal(err)
	}
	notes = strings.Join(svc.mcpAppModelContextNotes(sess.ID), "\n")
	if strings.Contains(notes, "item-a") {
		t.Errorf("cleared note is still present: %s", notes)
	}
	if notes := svc.mcpAppModelContextNotes("another-session"); len(notes) != 0 {
		t.Errorf("notes of another session = %q", notes)
	}
}

func TestMcpAppModelContextLimits(t *testing.T) {
	svc, sess := mcpAppTestService(t)
	tooLarge := strings.Repeat("x", mcpapp.MaxModelContextBytes+1)
	if err := svc.SetMcpAppModelContext(sess.ID, "item-a", "weather", "forecast", tooLarge); err == nil {
		t.Fatal("oversized note was accepted")
	}
	if err := svc.SetMcpAppModelContext("missing-session", "item-a", "weather", "forecast", "x"); err == nil {
		t.Fatal("note of a missing session was accepted")
	}
	if err := svc.SetMcpAppModelContext(sess.ID, "", "", "", "x"); err == nil {
		t.Fatal("note without an item was accepted")
	}
	if notes := svc.mcpAppModelContextNotes(sess.ID); len(notes) != 0 {
		t.Fatalf("rejected notes were stored: %q", notes)
	}
	svc.ClearMcpAppModelContext(sess.ID)
}
