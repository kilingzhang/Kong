//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/mcpapp"
)

// mcpAppCaptureTimeout bounds a resource read so a hanging server cannot stall
// the item or a card view.
const mcpAppCaptureTimeout = 4 * time.Second

var (
	errMcpAppSessionStopped = agentsvc.ErrMcpAppSessionStopped
	errMcpAppNotApp         = agentsvc.ErrMcpAppNotApp
)

// McpAppDocument implements agentsvc.McpAppHost. Stored snapshots answer even
// after the session stops; otherwise the document is read once and stored.
func (s *Session) McpAppDocument(ctx context.Context, in agentproto.McpAppDocumentInput) (agentproto.McpAppDocument, error) {
	stateDir := s.mcpAppStateDir()
	itemID := strings.TrimSpace(in.ItemID)
	if stateDir == "" || itemID == "" {
		return agentproto.McpAppDocument{}, errMcpAppNotApp
	}
	if snap, ok := mcpapp.ReadSnapshot(stateDir, s.sessionID, itemID); ok {
		return mcpAppDocumentFromSnapshot(snap), nil
	}
	uri := strings.TrimSpace(in.ResourceURI)
	server := strings.TrimSpace(in.Server)
	if !mcpapp.ValidResourceURI(uri) || server == "" {
		return agentproto.McpAppDocument{}, errMcpAppNotApp
	}
	client, threadID, err := s.mcpAppClient()
	if err != nil {
		return agentproto.McpAppDocument{}, err
	}
	snap, err := readMcpAppSnapshot(ctx, client, threadID, server, strings.TrimSpace(in.EnvironmentID), uri)
	if err != nil {
		return agentproto.McpAppDocument{}, err
	}
	_ = mcpapp.WriteSnapshot(stateDir, s.sessionID, itemID, snap)
	return mcpAppDocumentFromSnapshot(snap), nil
}

// McpAppCallTool implements agentsvc.McpAppHost. Server-side checks mirror T3
// Code: the tool must belong to the card's own server and declare itself
// callable by apps through `_meta.ui.visibility`.
func (s *Session) McpAppCallTool(ctx context.Context, in agentproto.McpAppCallToolInput) (json.RawMessage, error) {
	snap, err := s.mcpAppSnapshot(in.ItemID, in.Server)
	if err != nil {
		return nil, err
	}
	client, threadID, err := s.mcpAppClient()
	if err != nil {
		return nil, err
	}
	toolName := strings.TrimSpace(in.Tool)
	if toolName == "" {
		return nil, errors.New("tool name is required")
	}
	envID := firstNonEmpty(in.EnvironmentID, snap.EnvironmentID)
	tool, err := findMcpTool(ctx, client, threadID, envID, snap.Server, toolName)
	if err != nil {
		return nil, err
	}
	if tool == nil || !mcpapp.ToolCallableByApp(rawMcpJSON(tool.Meta)) {
		return nil, fmt.Errorf("tool %q cannot be called by apps", toolName)
	}
	params := protocol.McpServerToolCallParams{
		Server:    snap.Server,
		ThreadID:  threadID,
		Tool:      toolName,
		Arguments: json.RawMessage(in.Arguments),
	}
	if params.Arguments == nil {
		params.Arguments = json.RawMessage(`{}`)
	}
	if envID != "" {
		params.EnvironmentID = &envID
	}
	callCtx, cancel := context.WithTimeout(ctx, mcpAppCaptureTimeout)
	defer cancel()
	resp, err := client.Mcp.ToolCall(callCtx, params)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// McpAppReadResource implements agentsvc.McpAppHost.
func (s *Session) McpAppReadResource(ctx context.Context, in agentproto.McpAppReadResourceInput) (json.RawMessage, error) {
	snap, err := s.mcpAppSnapshot(in.ItemID, in.Server)
	if err != nil {
		return nil, err
	}
	client, threadID, err := s.mcpAppClient()
	if err != nil {
		return nil, err
	}
	uri := strings.TrimSpace(in.URI)
	if uri == "" {
		return nil, errors.New("resource uri is required")
	}
	envID := firstNonEmpty(in.EnvironmentID, snap.EnvironmentID)
	params := protocol.McpResourceReadParams{Server: snap.Server, URI: uri}
	if threadID != "" {
		params.ThreadID = &threadID
	}
	if envID != "" {
		params.EnvironmentID = &envID
	}
	readCtx, cancel := context.WithTimeout(ctx, mcpAppCaptureTimeout)
	defer cancel()
	resp, err := client.Mcp.ResourceRead(readCtx, params)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// McpAppToolInfo implements agentsvc.McpAppHost.
func (s *Session) McpAppToolInfo(ctx context.Context, in agentproto.McpAppToolInfoInput) (agentproto.McpAppToolInfo, error) {
	snap, err := s.mcpAppSnapshot(in.ItemID, in.Server)
	if err != nil {
		return agentproto.McpAppToolInfo{}, err
	}
	client, threadID, err := s.mcpAppClient()
	if err != nil {
		return agentproto.McpAppToolInfo{}, err
	}
	tool, err := findMcpTool(ctx, client, threadID, snap.EnvironmentID, snap.Server, strings.TrimSpace(in.Name))
	if err != nil {
		return agentproto.McpAppToolInfo{}, err
	}
	if tool == nil {
		return agentproto.McpAppToolInfo{}, nil
	}
	info := agentproto.McpAppToolInfo{
		Callable: mcpapp.ToolCallableByApp(rawMcpJSON(tool.Meta)),
		ReadOnly: mcpToolReadOnly(tool),
	}
	if tool.Title != nil {
		info.Title = *tool.Title
	}
	raw, err := json.Marshal(tool)
	if err == nil {
		info.Tool = raw
	}
	return info, nil
}

// mcpAppSnapshot resolves the stored card a request refers to. Requiring a
// snapshot keeps a card confined to the tool call it was rendered from.
func (s *Session) mcpAppSnapshot(itemID, server string) (mcpapp.Snapshot, error) {
	stateDir := s.mcpAppStateDir()
	itemID = strings.TrimSpace(itemID)
	if stateDir == "" || itemID == "" {
		return mcpapp.Snapshot{}, errMcpAppNotApp
	}
	snap, ok := mcpapp.ReadSnapshot(stateDir, s.sessionID, itemID)
	if !ok {
		return mcpapp.Snapshot{}, errMcpAppNotApp
	}
	if want := strings.TrimSpace(server); want != "" && snap.Server != want {
		return mcpapp.Snapshot{}, errMcpAppNotApp
	}
	return snap, nil
}

func (s *Session) mcpAppStateDir() string {
	if s == nil || s.driver == nil || s.driver.svc == nil {
		return ""
	}
	return s.driver.svc.StateDir()
}

func (s *Session) mcpAppClient() (*protocol.Client, string, error) {
	if s == nil || s.driver == nil {
		return nil, "", errMcpAppSessionStopped
	}
	proc, _, ok := s.driver.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return nil, "", errMcpAppSessionStopped
	}
	return proc.Client, s.NativeThreadID(), nil
}

// captureMcpAppSnapshot stores the document of a just-completed tool item so
// cards still render after the session stops.
func (d *Driver) captureMcpAppSnapshot(sessionID, threadID string, raw protocol.ThreadItem) {
	it, ok := raw.(*protocol.McpToolCallThreadItem)
	if !ok || it == nil || it.ID == "" || it.Result == nil || it.Error != nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	if d == nil || d.svc == nil {
		return
	}
	stateDir := d.svc.StateDir()
	uri := codexMcpAppResourceURI(it)
	if stateDir == "" || uri == "" {
		return
	}
	if _, exists := mcpapp.ReadSnapshot(stateDir, sessionID, it.ID); exists {
		return
	}
	proc, _, ok := d.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), mcpAppCaptureTimeout)
	defer cancel()
	snap, err := readMcpAppSnapshot(ctx, proc.Client, threadID, it.Server, derefStr(it.EnvironmentID), uri)
	if err != nil {
		d.svc.DiagEvent("agent", "mcp_app.capture_failed", map[string]any{
			"session_id":   sessionID,
			"item_id":      it.ID,
			"server":       it.Server,
			"resource_uri": uri,
			"error":        err.Error(),
		})
		return
	}
	snap.Tool = it.Tool
	snap.ToolInput = marshalMcpAppValue(it.Arguments, maxMcpAppArgumentsBytes)
	snap.ToolResult = marshalMcpAppResult(it, maxMcpAppResultBytes)
	snap.EnvironmentID = derefStr(it.EnvironmentID)
	if it.ReadOnlyHint != nil {
		snap.ReadOnly = *it.ReadOnlyHint
	}
	if it.McpAppUI != nil {
		snap.DisplayMode = string(it.McpAppUI.PreferredModelDisplayMode)
	}
	if err := mcpapp.WriteSnapshot(stateDir, sessionID, it.ID, snap); err != nil {
		d.svc.DiagEvent("agent", "mcp_app.capture_write_failed", map[string]any{
			"session_id": sessionID,
			"item_id":    it.ID,
			"error":      err.Error(),
		})
	}
}

// mcpAppSnapshotStored reports whether the card document was stored.
func (d *Driver) mcpAppSnapshotStored(sessionID, itemID string) bool {
	if d == nil || d.svc == nil || strings.TrimSpace(itemID) == "" {
		return false
	}
	stateDir := d.svc.StateDir()
	if stateDir == "" {
		return false
	}
	_, ok := mcpapp.ReadSnapshot(stateDir, sessionID, itemID)
	return ok
}

// readMcpAppSnapshot reads the app document from the provider, keeping only
// what the card host may enforce.
func readMcpAppSnapshot(ctx context.Context, client *protocol.Client, threadID, server, envID, uri string) (mcpapp.Snapshot, error) {
	if client == nil {
		return mcpapp.Snapshot{}, errMcpAppSessionStopped
	}
	params := protocol.McpResourceReadParams{Server: server, URI: uri}
	if strings.TrimSpace(threadID) != "" {
		params.ThreadID = &threadID
	}
	if strings.TrimSpace(envID) != "" {
		params.EnvironmentID = &envID
	}
	resp, err := client.Mcp.ResourceRead(ctx, params)
	if err != nil {
		return mcpapp.Snapshot{}, err
	}
	contents := make([]mcpapp.ResourceContent, 0, len(resp.Contents))
	for _, content := range resp.Contents {
		rc := mcpapp.ResourceContent{URI: content.URI, Meta: content.Meta}
		if content.MimeType != nil {
			rc.MimeType = *content.MimeType
		}
		rc.Text = content.Text
		rc.Blob = content.Blob
		contents = append(contents, rc)
	}
	html, ui, err := mcpapp.ReadDocument(contents, uri)
	if err != nil {
		return mcpapp.Snapshot{}, err
	}
	snap := mcpapp.Snapshot{Server: server, ResourceURI: uri, EnvironmentID: strings.TrimSpace(envID), HTML: html}
	if ui != nil {
		snap.CSP = ui.CSP
		snap.Permissions = ui.Permissions
		snap.PrefersBorder = ui.PrefersBorder
	}
	return snap, nil
}

func mcpAppDocumentFromSnapshot(snap mcpapp.Snapshot) agentproto.McpAppDocument {
	return agentsvc.McpAppDocumentFromSnapshot(snap)
}

// findMcpTool looks up one tool of a server through the provider's catalog.
func findMcpTool(ctx context.Context, client *protocol.Client, threadID, envID, server, name string) (*protocol.Tool, error) {
	if name == "" {
		return nil, errors.New("tool name is required")
	}
	params := protocol.ListMcpServerStatusParams{ServerName: &server}
	if strings.TrimSpace(threadID) != "" {
		params.ThreadID = &threadID
	}
	if strings.TrimSpace(envID) != "" {
		params.EnvironmentID = &envID
	}
	lookupCtx, cancel := context.WithTimeout(ctx, mcpAppCaptureTimeout)
	defer cancel()
	resp, err := client.Mcp.ListServerStatus(lookupCtx, params)
	if err != nil {
		return nil, err
	}
	for _, status := range resp.Data {
		if status.Name != server {
			continue
		}
		if tool, ok := status.Tools[name]; ok {
			cp := tool
			return &cp, nil
		}
		return nil, nil
	}
	return nil, nil
}

func mcpToolReadOnly(tool *protocol.Tool) bool {
	if tool == nil {
		return false
	}
	raw := rawMcpJSON(tool.Annotations)
	if len(raw) == 0 {
		return false
	}
	var annotations struct {
		ReadOnlyHint *bool `json:"readOnlyHint"`
	}
	if err := json.Unmarshal(raw, &annotations); err != nil || annotations.ReadOnlyHint == nil {
		return false
	}
	return *annotations.ReadOnlyHint
}

func rawMcpJSON(v interface{}) json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
