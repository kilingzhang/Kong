//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/mcpapp"
)

func mcpAppTestServer(t *testing.T) (*Server, agentproto.Session) {
	t.Helper()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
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
	return &Server{agent: svc}, sess
}

func TestAgentMcpAppDocumentServesStoredSnapshot(t *testing.T) {
	srv, sess := mcpAppTestServer(t)
	snap := mcpapp.Snapshot{
		Server:        "weather",
		Tool:          "show_forecast",
		ResourceURI:   "ui://weather/forecast",
		Title:         "Forecast",
		DisplayMode:   "inline",
		HTML:          "<!doctype html><p>sunny</p>",
		CSP:           &mcpapp.CSP{ConnectDomains: []string{"https://api.weather.example"}},
		Permissions:   &mcpapp.Permissions{},
		ReadOnly:      true,
	}
	if err := mcpapp.WriteSnapshot(srv.agent.StateDir(), sess.ID, "item-1", snap); err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}
	payload, _ := json.Marshal(agentproto.McpAppDocumentInput{SessionID: sess.ID, ItemID: "item-1"})
	raw, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.mcp_app.document", payload)
	if apiErr != nil {
		t.Fatalf("document: %+v", apiErr)
	}
	var doc agentproto.McpAppDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("document %s: %v", raw, err)
	}
	if doc.Server != "weather" || doc.Tool != "show_forecast" || doc.ResourceURI != "ui://weather/forecast" {
		t.Errorf("doc = %+v", doc)
	}
	if doc.HTML != snap.HTML || !doc.ReadOnly || doc.Title != "Forecast" {
		t.Errorf("doc content = %+v", doc)
	}
	if !strings.Contains(string(doc.CSP), "api.weather.example") {
		t.Errorf("doc CSP = %s", doc.CSP)
	}
}

func TestAgentMcpAppDocumentWithoutSnapshotNeedsLiveSession(t *testing.T) {
	srv, sess := mcpAppTestServer(t)
	payload, _ := json.Marshal(agentproto.McpAppDocumentInput{SessionID: sess.ID, ItemID: "missing"})
	_, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.mcp_app.document", payload)
	if apiErr == nil {
		t.Fatal("missing snapshot resolved without a live session")
	}
	if apiErr.Status != 409 || !strings.Contains(apiErr.Message, "not running") {
		t.Errorf("apiErr = %+v", apiErr)
	}
}

func TestAgentMcpAppLiveCallsRequireSession(t *testing.T) {
	srv, sess := mcpAppTestServer(t)
	call, _ := json.Marshal(agentproto.McpAppCallToolInput{SessionID: sess.ID, ItemID: "item-1", Server: "weather", Tool: "forecast"})
	if _, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.mcp_app.call_tool", call); apiErr == nil || apiErr.Status != 409 {
		t.Errorf("call_tool apiErr = %+v", apiErr)
	}
	read, _ := json.Marshal(agentproto.McpAppReadResourceInput{SessionID: sess.ID, ItemID: "item-1", Server: "weather", URI: "ui://weather/forecast"})
	if _, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.mcp_app.read_resource", read); apiErr == nil || apiErr.Status != 409 {
		t.Errorf("read_resource apiErr = %+v", apiErr)
	}
	info, _ := json.Marshal(agentproto.McpAppToolInfoInput{SessionID: sess.ID, ItemID: "item-1", Server: "weather", Name: "forecast"})
	if _, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.mcp_app.tool_info", info); apiErr == nil || apiErr.Status != 409 {
		t.Errorf("tool_info apiErr = %+v", apiErr)
	}
}

func TestAgentModelContextSet(t *testing.T) {
	srv, sess := mcpAppTestServer(t)
	payload, _ := json.Marshal(agentproto.ModelContextInput{SessionID: sess.ID, Key: "item-1", Text: "the user picked Tuesday"})
	if _, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.model_context.set", payload); apiErr != nil {
		t.Fatalf("set: %+v", apiErr)
	}
	// Empty text clears the note.
	clear, _ := json.Marshal(agentproto.ModelContextInput{SessionID: sess.ID, Key: "item-1"})
	if _, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.model_context.set", clear); apiErr != nil {
		t.Fatalf("clear: %+v", apiErr)
	}
	unknown, _ := json.Marshal(agentproto.ModelContextInput{SessionID: "missing", Key: "item-1", Text: "x"})
	if _, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.model_context.set", unknown); apiErr == nil || apiErr.Status != 404 {
		t.Errorf("missing session apiErr = %+v", apiErr)
	}
	tooLarge, _ := json.Marshal(agentproto.ModelContextInput{SessionID: sess.ID, Key: "item-1", Text: strings.Repeat("x", mcpapp.MaxModelContextBytes+1)})
	if _, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.model_context.set", tooLarge); apiErr == nil || apiErr.Status != 400 {
		t.Errorf("oversized apiErr = %+v", apiErr)
	}
	bad, apiErr := srv.dispatchAgentMcpAppMethod(context.Background(), "agent.model_context.set", json.RawMessage("{"))
	if apiErr == nil || apiErr.Status != 400 {
		t.Errorf("malformed apiErr = %+v (%s)", apiErr, bad)
	}
}
