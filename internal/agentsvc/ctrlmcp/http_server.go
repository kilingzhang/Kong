//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

const (
	mcpProtocolVersion = "2025-03-26"
	maxMCPRequestBytes = 4 << 20 // 4 MiB
)

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type mcpToolWire struct {
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	InputSchema json.RawMessage    `json:"inputSchema"`
	Annotations *mcpToolAnnotation `json:"annotations,omitempty"`
}

// mcpToolAnnotation tells MCP clients how a tool behaves so they can skip their
// own approval prompt for calls the gateway already checks. Codex only runs an
// MCP tool without asking the user when readOnlyHint is true.
type mcpToolAnnotation struct {
	ReadOnlyHint bool `json:"readOnlyHint"`
}

// promptFreeToolNames reports the registered tools clients may run without
// asking: tools whose declared risk is read, which only inspect state inside
// Kong, and tools marked NoEnginePrompt, which only touch the caller's own
// turn. The gateway already checks both, so a client prompt adds nothing.
func (g *Gateway) promptFreeToolNames() map[string]bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make(map[string]bool, len(g.tools))
	for name, entry := range g.tools {
		if entry != nil && (entry.decl.Risk == agentproto.CapabilityRiskRead || entry.decl.NoEnginePrompt) {
			out[name] = true
		}
	}
	return out
}

type mcpContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type mcpCallToolResult struct {
	Content           []mcpContentBlock `json:"content"`
	StructuredContent json.RawMessage   `json:"structuredContent,omitempty"`
	IsError           bool              `json:"isError"`
}

func (g *Gateway) handleMCP(w http.ResponseWriter, r *http.Request) {
	// Refuse browser Origin headers before touching credentials, matching MCP security rules & t3code.
	if r.Header.Get("Origin") != "" {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusForbidden)
		return
	}

	rawToken, presented := parseBearerToken(r.Header.Get("Authorization"))
	sessionID, tokenHash, ok := g.tokens.Resolve(rawToken)
	if !ok {
		writeUnauthorized(w, presented)
		return
	}

	switch r.Method {
	case http.MethodPost:
		g.handleMCPPost(w, r, sessionID, tokenHash)
	case http.MethodGet:
		g.handleMCPSSE(w, r, sessionID)
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (g *Gateway) handleMCPPost(w http.ResponseWriter, r *http.Request, sessionID string, tokenHash [32]byte) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMCPRequestBytes))
	if err != nil {
		writeJSONRPCError(w, json.RawMessage("null"), -32700, "failed to read request body")
		return
	}
	var req jsonRPCRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSONRPCError(w, json.RawMessage("null"), -32700, "invalid JSON-RPC payload")
		return
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		id := req.ID
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		writeJSONRPCError(w, id, -32600, "invalid JSON-RPC 2.0 request")
		return
	}

	// JSON-RPC notifications omit "id" and receive HTTP 202 Accepted with an empty body.
	if len(req.ID) == 0 {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &initParams)
		proto := strings.TrimSpace(initParams.ProtocolVersion)
		if proto == "" {
			proto = mcpProtocolVersion
		}
		w.Header().Set("Mcp-Session-Id", sessionID)
		writeJSONRPCResult(w, req.ID, map[string]any{
			"protocolVersion": proto,
			"capabilities": map[string]any{
				"tools": map[string]any{
					"listChanged": true,
				},
			},
			"serverInfo": map[string]any{
				"name":    "kong-ctrlmcp",
				"version": "1.0.0",
			},
			"instructions": ServerInstructions,
		})

	case "ping":
		writeJSONRPCResult(w, req.ID, map[string]any{})

	case "tools/list":
		liveSess, ok := g.resolveLiveSession(sessionID)
		if !ok || liveSess == nil {
			writeJSONRPCResult(w, req.ID, map[string]any{"tools": []mcpToolWire{}})
			return
		}
		visible := g.VisibleTools(liveSess)
		directOnly := strings.TrimSpace(r.Header.Get("X-Kong-Direct-Tools")) == "1"
		excludeDirect := strings.TrimSpace(r.Header.Get("X-Kong-Exclude-Direct-Tools")) == "1"
		var directSet map[string]bool
		if directOnly || excludeDirect {
			directNames := DirectToolNames()
			directSet = make(map[string]bool, len(directNames))
			for _, n := range directNames {
				directSet[n] = true
			}
		}
		wireTools := make([]mcpToolWire, 0, len(visible))
		promptFree := g.promptFreeToolNames()
		for _, t := range visible {
			if directOnly && !directSet[t.Name] {
				continue
			}
			if excludeDirect && directSet[t.Name] {
				continue
			}
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			tool := mcpToolWire{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: schema,
			}
			if promptFree[t.Name] {
				tool.Annotations = &mcpToolAnnotation{ReadOnlyHint: true}
			}
			wireTools = append(wireTools, tool)
		}
		writeJSONRPCResult(w, req.ID, map[string]any{"tools": wireTools})

	case "tools/call":
		var callParams struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &callParams); err != nil || strings.TrimSpace(callParams.Name) == "" {
			writeJSONRPCError(w, req.ID, -32602, "tools/call requires non-empty params.name")
			return
		}
		res, err := g.executeToolCall(r.Context(), sessionID, &tokenHash, callParams.Name, callParams.Arguments)
		if err != nil {
			if errors.Is(err, ErrUnauthorized) {
				writeUnauthorized(w, true)
				return
			}
			var gwErr *GatewayError
			if !errors.As(err, &gwErr) {
				gwErr = &GatewayError{
					Code:    "tool_error",
					Message: err.Error(),
					Tool:    callParams.Name,
				}
			}
			errJSON, _ := json.Marshal(gwErr)
			writeJSONRPCResult(w, req.ID, mcpCallToolResult{
				Content:           []mcpContentBlock{{Type: "text", Text: string(errJSON)}},
				StructuredContent: errJSON,
				IsError:           true,
			})
			return
		}
		if len(res) == 0 {
			res = json.RawMessage(`{}`)
		}
		out := mcpCallToolResult{Content: buildMCPCallContent(callParams.Name, res), StructuredContent: res}
		if callParams.Name == ToolBrowser || slices.ContainsFunc(out.Content, func(b mcpContentBlock) bool { return b.Type == "image" }) {
			// Codex gives a model the structured form instead of the blocks,
			// which would turn a picture into text.
			out.StructuredContent = nil
		}
		writeJSONRPCResult(w, req.ID, out)

	default:
		writeJSONRPCError(w, req.ID, -32601, fmt.Sprintf("method %q not found", req.Method))
	}
}

func buildMCPCallContent(toolName string, res json.RawMessage) []mcpContentBlock {
	if toolName == ToolBrowser {
		var page struct {
			Text    string `json:"text"`
			Picture string `json:"picture"`
		}
		if json.Unmarshal(res, &page) == nil && page.Text != "" {
			content := []mcpContentBlock{{Type: "text", Text: page.Text}}
			if page.Picture != "" {
				content = append(content, mcpContentBlock{Type: "image", MimeType: "image/jpeg", Data: page.Picture})
			}
			return content
		}
	}
	if toolName == ToolDeviceScreenshot {
		var shot struct {
			Device     json.RawMessage `json:"device"`
			MimeType   string          `json:"mimeType"`
			Data       string          `json:"data"`
			Width      int             `json:"width"`
			Height     int             `json:"height"`
			Screenshot struct {
				MimeType string `json:"mimeType"`
				Data     string `json:"data"`
				Width    int    `json:"width"`
				Height   int    `json:"height"`
			} `json:"screenshot"`
		}
		if json.Unmarshal(res, &shot) == nil {
			mime, data, w, h := shot.Screenshot.MimeType, shot.Screenshot.Data, shot.Screenshot.Width, shot.Screenshot.Height
			if data == "" || mime == "" {
				mime, data, w, h = shot.MimeType, shot.Data, shot.Width, shot.Height
			}
			if data != "" && mime != "" {
				meta, _ := json.Marshal(map[string]any{
					"device": shot.Device,
					"width":  w,
					"height": h,
				})
				return []mcpContentBlock{
					{Type: "image", MimeType: mime, Data: data},
					{Type: "text", Text: string(meta)},
				}
			}
		}
	}
	if toolName == ToolPreviewHTML {
		var preview struct {
			Available       bool            `json:"available"`
			Note            string          `json:"note,omitempty"`
			Width           int             `json:"width"`
			ContentHeight   int             `json:"contentHeight"`
			CapturedHeight  int             `json:"capturedHeight,omitempty"`
			OverflowX       bool            `json:"overflowX"`
			ConsoleMessages json.RawMessage `json:"consoleMessages"`
			MissingImages   json.RawMessage `json:"missingImages,omitempty"`
			ScreenshotB64   string          `json:"screenshotBase64,omitempty"`
		}
		if json.Unmarshal(res, &preview) == nil {
			meta, _ := json.Marshal(map[string]any{
				"available":       preview.Available,
				"note":            preview.Note,
				"width":           preview.Width,
				"contentHeight":   preview.ContentHeight,
				"capturedHeight":  preview.CapturedHeight,
				"overflowX":       preview.OverflowX,
				"consoleMessages": preview.ConsoleMessages,
				"missingImages":   preview.MissingImages,
			})
			if preview.ScreenshotB64 != "" {
				return []mcpContentBlock{
					{Type: "image", MimeType: "image/png", Data: preview.ScreenshotB64},
					{Type: "text", Text: string(meta)},
				}
			}
			return []mcpContentBlock{{Type: "text", Text: string(meta)}}
		}
	}
	return []mcpContentBlock{{Type: "text", Text: string(res)}}
}

func (g *Gateway) handleMCPSSE(w http.ResponseWriter, r *http.Request, sessionID string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	ch, done, unsub := g.SubscribeNotifications(sessionID)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case payload := <-ch:
			if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func parseBearerToken(header string) (token string, presented bool) {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return "", false
	}
	parts := strings.Fields(trimmed)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", true
	}
	return parts[1], parts[1] != ""
}

func writeUnauthorized(w http.ResponseWriter, presentedToken bool) {
	challenge := "Bearer"
	if presentedToken {
		challenge = `Bearer error="invalid_token"`
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("WWW-Authenticate", challenge)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":   "invalid_mcp_credential",
		"message": "A valid Kong MCP bearer credential is required.",
	})
}

func writeJSONRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

func writeJSONRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &jsonRPCError{
			Code:    code,
			Message: message,
		},
	})
}
