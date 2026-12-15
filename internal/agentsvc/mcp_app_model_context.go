//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/mcpapp"
)

// McpAppHost is implemented by provider sessions that can open, run, and read
// MCP App cards. Sessions without it render MCP tool calls as plain rows.
type McpAppHost interface {
	// McpAppDocument returns the card document, storing a snapshot when none
	// exists yet.
	McpAppDocument(ctx context.Context, in agentproto.McpAppDocumentInput) (agentproto.McpAppDocument, error)
	// McpAppCallTool runs one tool on the card's own MCP server.
	McpAppCallTool(ctx context.Context, in agentproto.McpAppCallToolInput) (json.RawMessage, error)
	// McpAppReadResource reads one resource from the card's own MCP server.
	McpAppReadResource(ctx context.Context, in agentproto.McpAppReadResourceInput) (json.RawMessage, error)
	// McpAppToolInfo reports one tool definition of the card's own server, so
	// the app sees the same descriptor the host does.
	McpAppToolInfo(ctx context.Context, in agentproto.McpAppToolInfoInput) (agentproto.McpAppToolInfo, error)
}

type mcpAppModelContextEntry struct {
	itemID  string
	server  string
	tool    string
	text    string
	updated time.Time
}

type mcpAppModelContextState struct {
	mu      sync.Mutex
	entries map[string]map[string]mcpAppModelContextEntry
}

var (
	// ErrMcpAppModelContextTooLarge reports a card note past the size limit.
	ErrMcpAppModelContextTooLarge = errors.New("mcp app model context exceeds the size limit")
	// ErrMcpAppSessionStopped reports that a card asked for live server access
	// while its provider session is not running.
	ErrMcpAppSessionStopped = errors.New("the session is not running, so the app cannot reach its server")
	// ErrMcpAppNotApp reports a request that does not name a stored app card.
	ErrMcpAppNotApp = errors.New("this tool call has no MCP App card")
)

// SetMcpAppModelContext stores what one card tells the agent on later turns.
// Empty text removes the card's note. Notes survive until the card clears
// them, the session starts a fresh context, or the session is deleted.
func (s *Service) SetMcpAppModelContext(sessionID, itemID, server, tool, text string) error {
	sessionID = strings.TrimSpace(sessionID)
	itemID = strings.TrimSpace(itemID)
	if sessionID == "" || itemID == "" {
		return errors.New("session id and item id are required")
	}
	if _, _, ok := s.store.FindSession(sessionID); !ok {
		return ErrSessionNotFound
	}
	text = strings.TrimSpace(text)
	if len(text) > mcpapp.MaxModelContextBytes {
		return ErrMcpAppModelContextTooLarge
	}
	s.turnRT.mcpAppContext.mu.Lock()
	defer s.turnRT.mcpAppContext.mu.Unlock()
	if text == "" {
		if byItem := s.turnRT.mcpAppContext.entries[sessionID]; byItem != nil {
			delete(byItem, itemID)
			if len(byItem) == 0 {
				delete(s.turnRT.mcpAppContext.entries, sessionID)
			}
		}
		return nil
	}
	if s.turnRT.mcpAppContext.entries == nil {
		s.turnRT.mcpAppContext.entries = make(map[string]map[string]mcpAppModelContextEntry)
	}
	byItem := s.turnRT.mcpAppContext.entries[sessionID]
	if byItem == nil {
		byItem = make(map[string]mcpAppModelContextEntry)
		s.turnRT.mcpAppContext.entries[sessionID] = byItem
	}
	byItem[itemID] = mcpAppModelContextEntry{
		itemID:  itemID,
		server:  strings.TrimSpace(server),
		tool:    strings.TrimSpace(tool),
		text:    text,
		updated: s.currentTime(),
	}
	return nil
}

// mcpAppModelContextNotes returns the notes as hidden user-turn context.
func (s *Service) mcpAppModelContextNotes(sessionID string) []string {
	s.turnRT.mcpAppContext.mu.Lock()
	byItem := s.turnRT.mcpAppContext.entries[strings.TrimSpace(sessionID)]
	entries := make([]mcpAppModelContextEntry, 0, len(byItem))
	for _, entry := range byItem {
		entries = append(entries, entry)
	}
	s.turnRT.mcpAppContext.mu.Unlock()
	if len(entries) == 0 {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].updated.Equal(entries[j].updated) {
			return entries[i].updated.Before(entries[j].updated)
		}
		return entries[i].itemID < entries[j].itemID
	})
	notes := make([]string, 0, len(entries))
	for _, entry := range entries {
		var b strings.Builder
		b.WriteString("<mcp_app_context item_id=\"")
		b.WriteString(escapeMcpAppAttribute(entry.itemID))
		b.WriteString("\" server=\"")
		b.WriteString(escapeMcpAppAttribute(entry.server))
		b.WriteString("\" tool=\"")
		b.WriteString(escapeMcpAppAttribute(entry.tool))
		b.WriteString("\">\n")
		b.WriteString(entry.text)
		b.WriteString("\n</mcp_app_context>")
		notes = append(notes, b.String())
	}
	return notes
}

// ClearMcpAppModelContext drops every note for a session.
func (s *Service) ClearMcpAppModelContext(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	s.turnRT.mcpAppContext.mu.Lock()
	delete(s.turnRT.mcpAppContext.entries, sessionID)
	s.turnRT.mcpAppContext.mu.Unlock()
}

func escapeMcpAppAttribute(value string) string {
	if !strings.ContainsAny(value, `&<>"`) {
		return value
	}
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(value)
}

// McpAppDocumentFromSnapshot renders a stored snapshot as the wire document.
func McpAppDocumentFromSnapshot(snap mcpapp.Snapshot) agentproto.McpAppDocument {
	doc := agentproto.McpAppDocument{
		Server:        snap.Server,
		Tool:          snap.Tool,
		ResourceURI:   snap.ResourceURI,
		Title:         snap.Title,
		DisplayMode:   snap.DisplayMode,
		HTML:          snap.HTML,
		PrefersBorder: snap.PrefersBorder,
		ToolInput:     snap.ToolInput,
		ToolResult:    snap.ToolResult,
		ReadOnly:      snap.ReadOnly,
	}
	if snap.CSP != nil {
		if raw, err := json.Marshal(snap.CSP); err == nil {
			doc.CSP = raw
		}
	}
	if snap.Permissions != nil {
		if raw, err := json.Marshal(snap.Permissions); err == nil {
			doc.Permissions = raw
		}
	}
	return doc
}
