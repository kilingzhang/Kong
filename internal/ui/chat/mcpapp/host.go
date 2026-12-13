// Package mcpapp hosts MCP Apps inside Kong cards: it answers the app's
// JSON-RPC requests, replays the tool call that produced the card, and asks
// the native surface for anything that needs a person.
package mcpapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/mcpapp"
	"kong/internal/genui"
)

const (
	// maxPendingRequests bounds requests awaiting a decision or the provider.
	maxPendingRequests = 16
	// maxDownloadBytes bounds one saved file.
	maxDownloadBytes = 25 << 20
	// maxDownloadName bounds a suggested file name.
	maxDownloadName = 200
)

// App identifies the card the bridge serves.
type App struct {
	SessionID string
	ItemID    string
	Server    string
	Tool      string
	Title     string
	// DisplayMode is the provider's preferred mode for the call.
	DisplayMode   string
	ToolInput     json.RawMessage
	ToolResult    json.RawMessage
	CSP           json.RawMessage
	Permissions   json.RawMessage
	ReadOnly      bool
	PrefersBorder *bool
	// Theme is Kong's own appearance, used when the web view reports the
	// system appearance instead of the app theme.
	Theme string
}

// Client is the backend the bridge asks for server data.
type Client interface {
	CallTool(ctx context.Context, server, tool string, arguments json.RawMessage) (json.RawMessage, error)
	ReadResource(ctx context.Context, server, uri string) (json.RawMessage, error)
	ToolInfo(ctx context.Context, server, name string) (agentproto.McpAppToolInfo, error)
	UpdateModelContext(ctx context.Context, text string) error
}

// Download is one file the app asked to save. Embedded files carry Bytes;
// resource links carry URI and are read before saving.
type Download struct {
	Name     string
	MimeType string
	Bytes    []byte
	URI      string
}

// Surface is the native side of the card: dialogs, links, turns, and files.
type Surface interface {
	// ConfirmToolCall asks before a tool that may change something runs.
	ConfirmToolCall(ctx context.Context, server, tool, title string, arguments json.RawMessage) bool
	OpenLink(ctx context.Context, url string) error
	SendMessage(ctx context.Context, text string) error
	SaveDownloads(ctx context.Context, files []Download) error
	// RequestDisplayMode applies a mode and returns the effective one.
	RequestDisplayMode(ctx context.Context, mode string) string
	// RequestTeardown is called when the app asked to be closed.
	RequestTeardown()
}

// Host bridges one MCP App document to Kong.
type Host struct {
	App         App
	Client      Client
	Surface     Surface
	HostVersion string
	Locale      string
	Platform    string

	mu              sync.Mutex
	initialized     bool
	toolCallSent    bool
	displayMode     string
	appDisplayModes []string
	sentContext     json.RawMessage
	theme           string
	width           float64
	pending         int
}

// refusal is a request failure the app sees as a JSON-RPC error with its own
// message.
type refusal struct{ message string }

func (r refusal) Error() string { return r.message }

func refuse(message string) error { return refusal{message: message} }

// Decline returns the error a Surface reports when the user turned a request
// down, so the app sees the reason instead of a generic failure.
func Decline(message string) error { return refusal{message: message} }

// paramError marks a malformed request, which the protocol answers with
// -32602 rather than a generic failure.
type paramError struct{ message string }

func (p paramError) Error() string { return p.message }

func badParams(message string) error { return paramError{message: message} }

// Handle runs one host event and returns the JSON-RPC frames to deliver to
// the app, in order.
func (h *Host) Handle(ctx context.Context, ev genui.MCPEvent) []json.RawMessage {
	h.mu.Lock()
	if ev.Appearance == "dark" || ev.Appearance == "light" {
		h.theme = ev.Appearance
	}
	if ev.Width > 0 {
		h.width = ev.Width
	}
	if h.displayMode == "" {
		h.displayMode = "inline"
	}
	h.mu.Unlock()

	if ev.Event == "theme" {
		return h.hostContextChanged()
	}
	if len(ev.Message) == 0 {
		return nil
	}
	var frame rpcFrame
	if err := json.Unmarshal(ev.Message, &frame); err != nil || frame.JSONRPC != "2.0" {
		return nil
	}
	if frame.Method == "" {
		// A response to a host request; the schema page owns teardown state.
		return nil
	}
	if frame.HasID() {
		return h.handleRequest(ctx, ev, frame)
	}
	return h.handleNotification(frame)
}

func (h *Host) handleNotification(frame rpcFrame) []json.RawMessage {
	switch frame.Method {
	case "ui/notifications/initialized":
		h.mu.Lock()
		if h.initialized {
			h.mu.Unlock()
			return nil
		}
		h.initialized = true
		h.mu.Unlock()
		out := h.toolCallFrames()
		return append(out, h.hostContextChanged()...)
	case "ui/notifications/request-teardown":
		if h.Surface != nil {
			h.Surface.RequestTeardown()
		}
	}
	return nil
}

// toolCallFrames replays the call that produced the card, once the app is
// ready for notifications.
func (h *Host) toolCallFrames() []json.RawMessage {
	h.mu.Lock()
	if !h.initialized || h.toolCallSent {
		h.mu.Unlock()
		return nil
	}
	h.toolCallSent = true
	h.mu.Unlock()
	args := h.App.ToolInput
	if len(args) == 0 || !isJSONObject(args) {
		args = json.RawMessage(`{}`)
	}
	out := []json.RawMessage{notification("ui/notifications/tool-input", map[string]any{"arguments": args})}
	if len(h.App.ToolResult) > 0 {
		if result := normalizeToolResult(h.App.ToolResult); result != nil {
			out = append(out, notification("ui/notifications/tool-result", result))
		}
	}
	return out
}

func (h *Host) handleRequest(ctx context.Context, ev genui.MCPEvent, frame rpcFrame) []json.RawMessage {
	switch frame.Method {
	case "ui/initialize":
		return []json.RawMessage{h.initialize(frame)}
	case "ping":
		return []json.RawMessage{respond(frame.ID, json.RawMessage(`{}`))}
	case "tools/call":
		return h.run(ctx, frame, ev, h.callTool)
	case "resources/read":
		return h.run(ctx, frame, ev, h.readResource)
	case "ui/open-link":
		return h.run(ctx, frame, ev, h.openLink)
	case "ui/message":
		return h.run(ctx, frame, ev, h.sendMessage)
	case "ui/request-display-mode":
		return h.requestDisplayMode(ctx, frame, ev)
	case "ui/update-model-context":
		return h.run(ctx, frame, ev, h.updateModelContext)
	case "ui/download-file":
		return h.run(ctx, frame, ev, h.downloadFile)
	default:
		return []json.RawMessage{fail(frame.ID, -32601, "Method not found: "+frame.Method)}
	}
}

// run answers one request, bounding concurrent work.
func (h *Host) run(ctx context.Context, frame rpcFrame, ev genui.MCPEvent, fn func(context.Context, rpcFrame, genui.MCPEvent) (json.RawMessage, error)) []json.RawMessage {
	h.mu.Lock()
	if h.pending >= maxPendingRequests {
		h.mu.Unlock()
		return []json.RawMessage{fail(frame.ID, -32000, "Too many requests in flight.")}
	}
	h.pending++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.pending--
		h.mu.Unlock()
	}()
	result, err := fn(ctx, frame, ev)
	if err != nil {
		var bad paramError
		if errors.As(err, &bad) {
			return []json.RawMessage{fail(frame.ID, -32602, bad.message)}
		}
		message := "Request failed."
		var ref refusal
		if errors.As(err, &ref) && strings.TrimSpace(ref.message) != "" {
			message = ref.message
		} else if strings.TrimSpace(err.Error()) != "" {
			message = err.Error()
		}
		return []json.RawMessage{fail(frame.ID, -32000, message)}
	}
	return []json.RawMessage{respond(frame.ID, result)}
}

func (h *Host) initialize(frame rpcFrame) json.RawMessage {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
		AppCapabilities struct {
			AvailableDisplayModes []string `json:"availableDisplayModes"`
		} `json:"appCapabilities"`
	}
	_ = json.Unmarshal(frame.Params, &params)
	h.mu.Lock()
	h.appDisplayModes = sanitizeDisplayModes(params.AppCapabilities.AvailableDisplayModes)
	protocolVersion := mcpapp.ProtocolVersion
	if params.ProtocolVersion == mcpapp.ProtocolVersion {
		protocolVersion = params.ProtocolVersion
	}
	context := h.hostContextLocked()
	h.sentContext = context
	h.mu.Unlock()
	return respond(frame.ID, map[string]any{
		"protocolVersion": protocolVersion,
		"hostInfo":        map[string]any{"name": "kong", "version": h.HostVersion},
		"hostCapabilities": map[string]any{
			"openLinks":          map[string]any{},
			"serverTools":        map[string]any{},
			"serverResources":    map[string]any{},
			"logging":            map[string]any{},
			"message":            map[string]any{"text": map[string]any{}},
			"updateModelContext": map[string]any{"text": map[string]any{}, "structuredContent": map[string]any{}},
			"downloadFile":       map[string]any{},
			"sandbox":            h.sandboxCapabilities(),
		},
		"hostContext": context,
	})
}

func (h *Host) sandboxCapabilities() map[string]any {
	sandbox := map[string]any{}
	if raw := h.App.CSP; len(raw) > 0 {
		if csp := mcpapp.ReadCSP(raw); csp != nil {
			sandbox["csp"] = csp
		}
	}
	if raw := h.App.Permissions; len(raw) > 0 {
		if perms := mcpapp.ReadPermissions(raw); perms != nil {
			sandbox["permissions"] = perms
		}
	}
	return sandbox
}

// hostContextLocked builds the context the app reads at initialize.
func (h *Host) hostContextLocked() json.RawMessage {
	// Kong's own appearance wins: the web view reports the system appearance,
	// which is not the app theme when Kong uses a custom light or dark look.
	theme := h.App.Theme
	if theme != "dark" && theme != "light" {
		theme = h.theme
	}
	if theme != "dark" && theme != "light" {
		theme = "light"
	}
	mode := h.displayMode
	if mode == "" {
		mode = "inline"
	}
	width := h.width
	if width <= 0 {
		width = 640
	}
	context := map[string]any{
		"theme":                 theme,
		"styles":                map[string]any{"variables": map[string]any{}},
		"displayMode":           mode,
		"availableDisplayModes": availableDisplayModes(h.appDisplayModes),
		"containerDimensions":   map[string]any{"width": width, "maxHeight": mcpapp.MaxHeight},
		"platform":              firstNonEmpty(h.Platform, "desktop"),
	}
	if h.Locale != "" {
		context["locale"] = h.Locale
	}
	raw, _ := json.Marshal(context)
	return raw
}

// hostContextChanged reports only the context fields that changed, as the
// spec's host-context-changed notification carries.
func (h *Host) hostContextChanged() []json.RawMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.initialized || len(h.sentContext) == 0 {
		return nil
	}
	next := h.hostContextLocked()
	var before map[string]json.RawMessage
	var after map[string]json.RawMessage
	if json.Unmarshal(h.sentContext, &before) != nil || json.Unmarshal(next, &after) != nil {
		return nil
	}
	changes := map[string]json.RawMessage{}
	for key, value := range after {
		if string(before[key]) != string(value) {
			changes[key] = value
		}
	}
	h.sentContext = next
	if len(changes) == 0 {
		return nil
	}
	return []json.RawMessage{notification("ui/notifications/host-context-changed", changes)}
}

func (h *Host) SetDisplayMode(mode string) {
	if mode != "fullscreen" {
		mode = "inline"
	}
	h.mu.Lock()
	h.displayMode = mode
	h.mu.Unlock()
}

func (h *Host) requestDisplayMode(ctx context.Context, frame rpcFrame, ev genui.MCPEvent) []json.RawMessage {
	var params struct {
		Mode string `json:"mode"`
	}
	_ = json.Unmarshal(frame.Params, &params)
	h.mu.Lock()
	current := h.displayMode
	allowed := params.Mode == "inline" || params.Mode == "fullscreen"
	if allowed && len(h.appDisplayModes) > 0 {
		allowed = containsString(h.appDisplayModes, params.Mode)
	}
	h.mu.Unlock()
	if !allowed || params.Mode == "" || params.Mode == current || !ev.Active || h.Surface == nil {
		return []json.RawMessage{respond(frame.ID, map[string]any{"mode": current})}
	}
	effective := h.Surface.RequestDisplayMode(ctx, params.Mode)
	if effective != "inline" && effective != "fullscreen" {
		effective = current
	}
	h.mu.Lock()
	h.displayMode = effective
	h.mu.Unlock()
	out := []json.RawMessage{respond(frame.ID, map[string]any{"mode": effective})}
	return append(out, h.hostContextChanged()...)
}

func (h *Host) callTool(ctx context.Context, frame rpcFrame, _ genui.MCPEvent) (json.RawMessage, error) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(frame.Params, &params); err != nil {
		return nil, badParams("tools/call needs a tool name and object arguments.")
	}
	name := strings.TrimSpace(params.Name)
	if name == "" || (len(params.Arguments) > 0 && !isJSONObject(params.Arguments)) {
		return nil, badParams("tools/call needs a tool name and object arguments.")
	}
	if len(params.Arguments) == 0 {
		params.Arguments = json.RawMessage(`{}`)
	}
	if h.Client == nil {
		return nil, refuse("This app cannot call tools here.")
	}
	// The catalog decides what the app may run, as the host does; the server
	// checks it again before the call runs.
	info, err := h.Client.ToolInfo(ctx, h.App.Server, name)
	if err != nil {
		return nil, err
	}
	if !info.Callable {
		return nil, refuse("This app cannot call that tool.")
	}
	readOnly := info.ReadOnly
	title := name
	if strings.TrimSpace(info.Title) != "" {
		title = info.Title
	}
	if !readOnly && h.Surface != nil {
		if !h.Surface.ConfirmToolCall(ctx, h.App.Server, name, title, params.Arguments) {
			return nil, refuse("Declined by the user.")
		}
	}
	result, err := h.Client.CallTool(ctx, h.App.Server, name, params.Arguments)
	if err != nil {
		return nil, err
	}
	normalized := normalizeToolResult(result)
	if normalized == nil {
		normalized = json.RawMessage(`{"content":[]}`)
	}
	return normalized, nil
}

func (h *Host) readResource(ctx context.Context, frame rpcFrame, _ genui.MCPEvent) (json.RawMessage, error) {
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(frame.Params, &params); err != nil || strings.TrimSpace(params.URI) == "" {
		return nil, badParams("resources/read needs a uri.")
	}
	return h.Client.ReadResource(ctx, h.App.Server, strings.TrimSpace(params.URI))
}

func (h *Host) openLink(ctx context.Context, frame rpcFrame, ev genui.MCPEvent) (json.RawMessage, error) {
	var params struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(frame.Params, &params); err != nil {
		return nil, badParams("ui/open-link needs a url.")
	}
	url := strings.TrimSpace(params.URL)
	if !strings.HasPrefix(strings.ToLower(url), "https://") {
		return nil, badParams("Only https links can be opened from an app.")
	}
	if !ev.Active {
		return nil, refuse("Links open only from a click in the app.")
	}
	if h.Surface == nil {
		return nil, refuse("Links are not available here.")
	}
	if err := h.Surface.OpenLink(ctx, url); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}

// sendMessage posts a follow-up turn as the user, so like a link it needs a
// click in the app: an app must not speak for the user on its own.
func (h *Host) sendMessage(ctx context.Context, frame rpcFrame, ev genui.MCPEvent) (json.RawMessage, error) {
	var params struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(frame.Params, &params); err != nil {
		return nil, badParams("Only text messages from the user role are supported.")
	}
	texts, ok := readTextBlocks(params.Content)
	if params.Role != "user" || !ok {
		return nil, badParams("Only text messages from the user role are supported.")
	}
	text := strings.TrimSpace(strings.Join(texts, "\n"))
	if text == "" {
		return nil, badParams("ui/message needs non-empty text.")
	}
	if !ev.Active {
		return nil, refuse("Messages are sent only from a click in the app.")
	}
	if h.Surface == nil {
		return nil, refuse("Messages are not available here.")
	}
	if err := h.Surface.SendMessage(ctx, text); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}

func (h *Host) updateModelContext(ctx context.Context, frame rpcFrame, _ genui.MCPEvent) (json.RawMessage, error) {
	var params struct {
		Content           json.RawMessage `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	}
	if err := json.Unmarshal(frame.Params, &params); err != nil {
		return nil, badParams("Model context needs content blocks or an object of structured content.")
	}
	var texts []string
	if len(params.Content) > 0 && string(params.Content) != "null" {
		blocks, ok := readTextBlocks(params.Content)
		if !ok {
			return nil, badParams("Model context supports text blocks only.")
		}
		texts = append(texts, blocks...)
	}
	if len(params.StructuredContent) > 0 && string(params.StructuredContent) != "null" {
		if !isJSONObject(params.StructuredContent) {
			return nil, badParams("Model context needs content blocks or an object of structured content.")
		}
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, params.StructuredContent); err != nil {
			return nil, badParams("Model context needs content blocks or an object of structured content.")
		}
		texts = append(texts, compacted.String())
	}
	text := strings.Join(texts, "\n")
	if len(text) > mcpapp.MaxModelContextBytes {
		return nil, refuse("Model context is too large.")
	}
	if h.Client == nil {
		return nil, refuse("Model context is not available here.")
	}
	if err := h.Client.UpdateModelContext(ctx, text); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}

func (h *Host) downloadFile(ctx context.Context, frame rpcFrame, _ genui.MCPEvent) (json.RawMessage, error) {
	var params struct {
		Contents []json.RawMessage `json:"contents"`
	}
	if err := json.Unmarshal(frame.Params, &params); err != nil || len(params.Contents) == 0 {
		return nil, badParams("ui/download-file needs embedded resources or resource links.")
	}
	files := make([]Download, 0, len(params.Contents))
	for _, raw := range params.Contents {
		file, err := h.readDownload(ctx, raw)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	if h.Surface == nil {
		return nil, refuse("Files cannot be saved here.")
	}
	if err := h.Surface.SaveDownloads(ctx, files); err != nil {
		var ref refusal
		if errors.As(err, &ref) {
			// A declined save is reported in the result, as the protocol asks.
			return json.RawMessage(`{"isError":true}`), nil
		}
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}

func (h *Host) readDownload(ctx context.Context, raw json.RawMessage) (Download, error) {
	var entry struct {
		Type     string `json:"type"`
		Resource *struct {
			URI      string  `json:"uri"`
			Name     string  `json:"name"`
			MimeType string  `json:"mimeType"`
			Text     *string `json:"text"`
			Blob     *string `json:"blob"`
		} `json:"resource"`
		URI      string `json:"uri"`
		Name     string `json:"name"`
		MimeType string `json:"mimeType"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return Download{}, refuse("ui/download-file needs embedded resources or resource links.")
	}
	switch entry.Type {
	case "resource":
		if entry.Resource == nil || strings.TrimSpace(entry.Resource.URI) == "" {
			return Download{}, refuse("ui/download-file needs embedded resources or resource links.")
		}
		var data []byte
		switch {
		case entry.Resource.Text != nil:
			data = []byte(*entry.Resource.Text)
		case entry.Resource.Blob != nil:
			decoded, err := base64.StdEncoding.DecodeString(*entry.Resource.Blob)
			if err != nil {
				return Download{}, refuse("ui/download-file needs embedded resources or resource links.")
			}
			data = decoded
		default:
			return Download{}, refuse("ui/download-file needs embedded resources or resource links.")
		}
		if len(data) > maxDownloadBytes {
			return Download{}, refuse(entry.Resource.Name + " is too large to save.")
		}
		mime := firstNonEmpty(entry.Resource.MimeType, "application/octet-stream")
		return Download{
			Name:     downloadName(entry.Resource.URI, entry.Resource.Name),
			MimeType: mime,
			Bytes:    data,
		}, nil
	case "resource_link":
		if strings.TrimSpace(entry.URI) == "" {
			return Download{}, refuse("ui/download-file needs embedded resources or resource links.")
		}
		content, err := h.Client.ReadResource(ctx, h.App.Server, entry.URI)
		if err != nil {
			return Download{}, err
		}
		data, mime, ok := firstResourceBytes(content)
		if !ok {
			return Download{}, refuse(downloadName(entry.URI, entry.Name) + " has no contents.")
		}
		if len(data) > maxDownloadBytes {
			return Download{}, refuse(downloadName(entry.URI, entry.Name) + " is too large to save.")
		}
		return Download{
			Name:     downloadName(entry.URI, entry.Name),
			MimeType: firstNonEmpty(entry.MimeType, mime, "application/octet-stream"),
			Bytes:    data,
		}, nil
	default:
		return Download{}, refuse("ui/download-file needs embedded resources or resource links.")
	}
}

// rpcFrame is one JSON-RPC frame. ID keeps its exact JSON form so a response
// echoes the id the app sent.
type rpcFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

// HasID reports whether the frame carries a usable request id.
func (f rpcFrame) HasID() bool {
	id := strings.TrimSpace(string(f.ID))
	return id != "" && id != "null"
}

func respond(id json.RawMessage, result any) json.RawMessage {
	rawResult, err := json.Marshal(result)
	if err != nil {
		rawResult = []byte(`{}`)
	}
	return marshalFrame(map[string]any{"jsonrpc": "2.0", "id": id, "result": json.RawMessage(rawResult)})
}

func fail(id json.RawMessage, code int, message string) json.RawMessage {
	return marshalFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": message},
	})
}

func notification(method string, params any) json.RawMessage {
	return marshalFrame(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func marshalFrame(frame map[string]any) json.RawMessage {
	raw, err := json.Marshal(frame)
	if err != nil {
		return json.RawMessage(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"Frame encoding failed."}}`)
	}
	return raw
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}'
}

// readTextBlocks reads an MCP content array (or one block) of text entries.
func readTextBlocks(raw json.RawMessage) ([]string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, false
	}
	blocks := []json.RawMessage{}
	if trimmed[0] == '[' {
		if err := json.Unmarshal(raw, &blocks); err != nil || len(blocks) == 0 {
			return nil, false
		}
	} else {
		blocks = []json.RawMessage{raw}
	}
	texts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		var entry struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(block, &entry); err != nil || entry.Type != "text" {
			return nil, false
		}
		texts = append(texts, entry.Text)
	}
	return texts, true
}

// normalizeToolResult keeps only what the MCP Apps SDK accepts: a content
// array of known blocks, an object of structured content, and an isError
// flag. One unsupported field would make the SDK reject the whole result.
func normalizeToolResult(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var result struct {
		Content           []json.RawMessage `json:"content"`
		StructuredContent json.RawMessage   `json:"structuredContent"`
		IsError           bool              `json:"isError"`
		Meta              json.RawMessage   `json:"_meta"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil
	}
	content := make([]json.RawMessage, 0, len(result.Content))
	for _, block := range result.Content {
		if isMcpContentBlock(block) {
			content = append(content, block)
		}
	}
	normalized := map[string]any{"content": content}
	if isJSONObject(result.StructuredContent) {
		normalized["structuredContent"] = result.StructuredContent
	}
	if result.IsError {
		normalized["isError"] = true
	}
	if isJSONObject(result.Meta) {
		normalized["_meta"] = result.Meta
	}
	out, err := json.Marshal(normalized)
	if err != nil {
		return nil
	}
	return out
}

var contentBlockFields = map[string][]string{
	"text":          {"text"},
	"image":         {"data", "mimeType"},
	"audio":         {"data", "mimeType"},
	"resource_link": {"uri", "name"},
}

func isMcpContentBlock(raw json.RawMessage) bool {
	var block map[string]json.RawMessage
	if json.Unmarshal(raw, &block) != nil {
		return false
	}
	var kind string
	if json.Unmarshal(block["type"], &kind) != nil {
		return false
	}
	if kind == "resource" {
		var resource map[string]json.RawMessage
		if json.Unmarshal(block["resource"], &resource) != nil {
			return false
		}
		var uri string
		if json.Unmarshal(resource["uri"], &uri) != nil || uri == "" {
			return false
		}
		var text, blob string
		return json.Unmarshal(resource["text"], &text) == nil || json.Unmarshal(resource["blob"], &blob) == nil
	}
	fields, ok := contentBlockFields[kind]
	if !ok {
		return false
	}
	for _, field := range fields {
		var value string
		if json.Unmarshal(block[field], &value) != nil {
			return false
		}
	}
	return true
}

// firstResourceBytes reads the first content entry of a resource read.
func firstResourceBytes(raw json.RawMessage) ([]byte, string, bool) {
	var response struct {
		Contents []struct {
			MimeType string  `json:"mimeType"`
			Text     *string `json:"text"`
			Blob     *string `json:"blob"`
		} `json:"contents"`
	}
	if json.Unmarshal(raw, &response) != nil || len(response.Contents) == 0 {
		return nil, "", false
	}
	content := response.Contents[0]
	switch {
	case content.Text != nil:
		return []byte(*content.Text), content.MimeType, true
	case content.Blob != nil:
		decoded, err := base64.StdEncoding.DecodeString(*content.Blob)
		if err != nil {
			return nil, "", false
		}
		return decoded, content.MimeType, true
	default:
		return nil, "", false
	}
}

func downloadName(uri, name string) string {
	raw := strings.TrimSpace(name)
	if raw == "" {
		trimmed := uri
		if idx := strings.IndexAny(trimmed, "?#"); idx >= 0 {
			trimmed = trimmed[:idx]
		}
		parts := strings.Split(trimmed, "/")
		for i := len(parts) - 1; i >= 0; i-- {
			if part := strings.TrimSpace(parts[i]); part != "" {
				raw = part
				break
			}
		}
	}
	if raw == "" {
		raw = "download"
	}
	var b strings.Builder
	for _, char := range raw {
		if char < 32 || strings.ContainsRune(`\/:*?"<>|`, char) {
			b.WriteRune('-')
		} else {
			b.WriteRune(char)
		}
		if b.Len() >= maxDownloadName {
			break
		}
	}
	if b.Len() == 0 {
		return "download"
	}
	return b.String()
}

func sanitizeDisplayModes(modes []string) []string {
	if len(modes) == 0 {
		return nil
	}
	out := make([]string, 0, len(modes))
	for _, mode := range modes {
		if mode == "inline" || mode == "fullscreen" {
			out = append(out, mode)
		}
	}
	sort.Strings(out)
	return out
}

func availableDisplayModes(declared []string) []string {
	host := []string{"inline", "fullscreen"}
	if len(declared) == 0 {
		return host
	}
	out := make([]string, 0, len(host))
	for _, mode := range host {
		if containsString(declared, mode) {
			out = append(out, mode)
		}
	}
	if len(out) == 0 {
		return []string{"inline"}
	}
	return out
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
