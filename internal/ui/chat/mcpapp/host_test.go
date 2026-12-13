package mcpapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/mcpapp"
	"kong/internal/genui"
)

type fakeClient struct {
	tools      map[string]agentproto.McpAppToolInfo
	calls      []string
	arguments  json.RawMessage
	lastModel  string
	resources  map[string]json.RawMessage
	callResult json.RawMessage
}

func (f *fakeClient) CallTool(_ context.Context, server, tool string, arguments json.RawMessage) (json.RawMessage, error) {
	f.calls = append(f.calls, server+"."+tool)
	f.arguments = arguments
	return f.callResult, nil
}

func (f *fakeClient) ReadResource(_ context.Context, server, uri string) (json.RawMessage, error) {
	if raw, ok := f.resources[uri]; ok {
		return raw, nil
	}
	return json.RawMessage(`{"contents":[]}`), nil
}

func (f *fakeClient) ToolInfo(_ context.Context, server, name string) (agentproto.McpAppToolInfo, error) {
	return f.tools[name], nil
}

func (f *fakeClient) UpdateModelContext(_ context.Context, text string) error {
	f.lastModel = text
	return nil
}

type fakeSurface struct {
	confirmed     bool
	confirmCalls  int
	opened        string
	sent          string
	saved         []Download
	displayMode   string
	teardownCalls int
}

func (f *fakeSurface) ConfirmToolCall(context.Context, string, string, string, json.RawMessage) bool {
	f.confirmCalls++
	return f.confirmed
}

func (f *fakeSurface) OpenLink(_ context.Context, url string) error {
	f.opened = url
	return nil
}

func (f *fakeSurface) SendMessage(_ context.Context, text string) error {
	f.sent = text
	return nil
}

func (f *fakeSurface) SaveDownloads(_ context.Context, files []Download) error {
	f.saved = append(f.saved, files...)
	return nil
}

func (f *fakeSurface) RequestDisplayMode(_ context.Context, mode string) string {
	f.displayMode = mode
	return mode
}

func (f *fakeSurface) RequestTeardown() { f.teardownCalls++ }

func newTestHost() (*Host, *fakeClient, *fakeSurface) {
	client := &fakeClient{
		tools: map[string]agentproto.McpAppToolInfo{
			"forecast": {Callable: true, ReadOnly: true, Title: "Forecast"},
			"order":    {Callable: true, ReadOnly: false, Title: "Place order"},
			"secret":   {Callable: false, ReadOnly: false, Title: "Secret"},
		},
		resources:  map[string]json.RawMessage{"ui://weather/extra": json.RawMessage(`{"contents":[{"uri":"ui://weather/extra","text":"extra"}]}`)},
		callResult: json.RawMessage(`{"content":[{"type":"text","text":"sunny"},{"type":"image","data":"","mimeType":"image/png"},{"type":"weird"}],"structuredContent":{"temp":21},"isError":false,"_meta":null}`),
	}
	surface := &fakeSurface{confirmed: true}
	host := &Host{
		App: App{
			SessionID:  "s1",
			ItemID:     "i1",
			Server:     "weather",
			Tool:       "forecast",
			Title:      "Weather",
			ToolInput:  json.RawMessage(`{"city":"Shanghai"}`),
			ToolResult: json.RawMessage(`{"content":[{"type":"text","text":"sunny"},{"type":"resource","resource":{"uri":"ui://x","text":"hi"}},{"type":"bad"}],"structuredContent":{"temp":21},"_meta":{"note":"x"}}`),
		},
		Client:      client,
		Surface:     surface,
		HostVersion: "1.2.3",
		Platform:    "desktop",
	}
	return host, client, surface
}

func call(t *testing.T, host *Host, message string) []map[string]any {
	t.Helper()
	out := host.Handle(context.Background(), genui.MCPEvent{Message: json.RawMessage(message), Appearance: "dark", Active: true, Width: 640})
	frames := make([]map[string]any, 0, len(out))
	for _, raw := range out {
		var frame map[string]any
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatalf("frame %s is not JSON: %v", raw, err)
		}
		frames = append(frames, frame)
	}
	return frames
}

func TestInitializeThenToolCallReplay(t *testing.T) {
	host, _, _ := newTestHost()
	frames := call(t, host, `{"jsonrpc":"2.0","id":1,"method":"ui/initialize","params":{"protocolVersion":"`+mcpapp.ProtocolVersion+`","appCapabilities":{"availableDisplayModes":["inline","fullscreen"]}}}`)
	if len(frames) != 1 {
		t.Fatalf("expected one initialize response, got %d", len(frames))
	}
	result := frames[0]["result"].(map[string]any)
	if result["protocolVersion"] != mcpapp.ProtocolVersion {
		t.Fatalf("unexpected protocol version: %v", result["protocolVersion"])
	}
	context := result["hostContext"].(map[string]any)
	if context["theme"] != "dark" || context["displayMode"] != "inline" || context["platform"] != "desktop" {
		t.Fatalf("unexpected host context: %v", context)
	}
	if modes := context["availableDisplayModes"].([]any); len(modes) != 2 {
		t.Fatalf("expected both display modes, got %v", modes)
	}
	capabilities := result["hostCapabilities"].(map[string]any)
	for _, key := range []string{"openLinks", "serverTools", "serverResources", "logging", "message", "updateModelContext", "downloadFile", "sandbox"} {
		if _, ok := capabilities[key]; !ok {
			t.Fatalf("missing host capability %q: %v", key, capabilities)
		}
	}

	frames = call(t, host, `{"jsonrpc":"2.0","method":"ui/notifications/initialized"}`)
	if len(frames) != 2 {
		t.Fatalf("expected tool input and tool result, got %d frames", len(frames))
	}
	if frames[0]["method"] != "ui/notifications/tool-input" {
		t.Fatalf("expected tool-input first, got %v", frames[0])
	}
	input := frames[0]["params"].(map[string]any)["arguments"].(map[string]any)
	if input["city"] != "Shanghai" {
		t.Fatalf("unexpected tool input: %v", input)
	}
	if frames[1]["method"] != "ui/notifications/tool-result" {
		t.Fatalf("expected tool-result second, got %v", frames[1])
	}
	content := frames[1]["params"].(map[string]any)["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("expected unsupported blocks dropped, got %v", content)
	}
	if _, ok := frames[1]["params"].(map[string]any)["_meta"]; !ok {
		t.Fatalf("expected object _meta preserved, got %v", frames[1]["params"])
	}

	// A second initialized notification has nothing left to replay.
	if frames := call(t, host, `{"jsonrpc":"2.0","method":"ui/notifications/initialized"}`); len(frames) != 0 {
		t.Fatalf("expected no frames on repeat, got %v", frames)
	}
}

func TestToolsCallApprovalPolicy(t *testing.T) {
	host, client, surface := newTestHost()
	call(t, host, `{"jsonrpc":"2.0","id":1,"method":"ui/initialize","params":{"protocolVersion":"`+mcpapp.ProtocolVersion+`"}}`)
	call(t, host, `{"jsonrpc":"2.0","method":"ui/notifications/initialized"}`)

	frames := call(t, host, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"forecast","arguments":{"city":"Shanghai"}}}`)
	if surface.confirmCalls != 0 {
		t.Fatalf("read-only tools must not confirm, got %d", surface.confirmCalls)
	}
	if len(client.calls) != 1 || client.calls[0] != "weather.forecast" {
		t.Fatalf("expected a server call, got %v", client.calls)
	}
	result := frames[0]["result"].(map[string]any)
	if len(result["content"].([]any)) != 2 {
		t.Fatalf("expected unsupported content dropped, got %v", result["content"])
	}
	if _, ok := result["structuredContent"].(map[string]any); !ok {
		t.Fatalf("expected structured content, got %v", result)
	}

	frames = call(t, host, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"order","arguments":{}}}`)
	if surface.confirmCalls != 1 {
		t.Fatalf("non-read-only tools must confirm, got %d", surface.confirmCalls)
	}
	if len(frames) != 1 || frames[0]["result"] == nil {
		t.Fatalf("expected the confirmed call to run, got %v", frames)
	}

	surface.confirmed = false
	frames = call(t, host, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"order","arguments":{}}}`)
	errObj := frames[0]["error"].(map[string]any)
	if !strings.Contains(errObj["message"].(string), "Declined") {
		t.Fatalf("expected a decline error, got %v", frames[0])
	}

	frames = call(t, host, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"","arguments":{}}}`)
	if code := frames[0]["error"].(map[string]any)["code"].(float64); code != -32602 {
		t.Fatalf("expected -32602, got %v", frames[0])
	}

	before := len(client.calls)
	frames = call(t, host, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"secret","arguments":{}}}`)
	if errObj := frames[0]["error"].(map[string]any); !strings.Contains(errObj["message"].(string), "cannot call") {
		t.Fatalf("expected a not-callable refusal, got %v", frames[0])
	}
	if len(client.calls) != before || surface.confirmCalls != 2 {
		t.Fatalf("a not-callable tool ran or confirmed: calls %v, confirms %d", client.calls, surface.confirmCalls)
	}
}

func TestOpenLinkAndMessages(t *testing.T) {
	host, _, surface := newTestHost()
	call(t, host, `{"jsonrpc":"2.0","id":1,"method":"ui/initialize","params":{"protocolVersion":"`+mcpapp.ProtocolVersion+`"}}`)
	call(t, host, `{"jsonrpc":"2.0","method":"ui/notifications/initialized"}`)

	frames := call(t, host, `{"jsonrpc":"2.0","id":2,"method":"ui/open-link","params":{"url":"http://example.com"}}`)
	if frames[0]["error"] == nil {
		t.Fatalf("expected http links refused, got %v", frames[0])
	}
	frames = call(t, host, `{"jsonrpc":"2.0","id":3,"method":"ui/open-link","params":{"url":"https://example.com/a"}}`)
	if frames[0]["result"] == nil || surface.opened != "https://example.com/a" {
		t.Fatalf("expected the link to open, got %v / %q", frames[0], surface.opened)
	}
	inactive := host.Handle(context.Background(), genui.MCPEvent{
		Message:    json.RawMessage(`{"jsonrpc":"2.0","id":4,"method":"ui/open-link","params":{"url":"https://example.com/b"}}`),
		Appearance: "dark",
		Active:     false,
	})
	var frame map[string]any
	_ = json.Unmarshal(inactive[0], &frame)
	if frame["error"] == nil {
		t.Fatalf("expected links without activation refused, got %v", frame)
	}

	frames = call(t, host, `{"jsonrpc":"2.0","id":5,"method":"ui/message","params":{"role":"user","content":[{"type":"text","text":"first"},{"type":"text","text":"second"}]}}`)
	if frames[0]["result"] == nil || surface.sent != "first\nsecond" {
		t.Fatalf("expected a joined user message, got %v / %q", frames[0], surface.sent)
	}
	surface.sent = ""
	unprompted := host.Handle(context.Background(), genui.MCPEvent{
		Message:    json.RawMessage(`{"jsonrpc":"2.0","id":8,"method":"ui/message","params":{"role":"user","content":[{"type":"text","text":"run this for me"}]}}`),
		Appearance: "dark",
		Active:     false,
	})
	frame = nil
	_ = json.Unmarshal(unprompted[0], &frame)
	if frame["error"] == nil || surface.sent != "" {
		t.Fatalf("expected a message without activation refused, got %v / %q", frame, surface.sent)
	}
	frames = call(t, host, `{"jsonrpc":"2.0","id":6,"method":"ui/message","params":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`)
	if frames[0]["error"] == nil {
		t.Fatalf("expected non-user roles refused, got %v", frames[0])
	}
	frames = call(t, host, `{"jsonrpc":"2.0","id":7,"method":"ui/message","params":{"role":"user","content":[{"type":"image","data":"x","mimeType":"image/png"}]}}`)
	if frames[0]["error"] == nil {
		t.Fatalf("expected non-text blocks refused, got %v", frames[0])
	}
}

func TestUpdateModelContext(t *testing.T) {
	host, client, _ := newTestHost()
	call(t, host, `{"jsonrpc":"2.0","id":1,"method":"ui/initialize","params":{"protocolVersion":"`+mcpapp.ProtocolVersion+`"}}`)
	call(t, host, `{"jsonrpc":"2.0","method":"ui/notifications/initialized"}`)

	frames := call(t, host, `{"jsonrpc":"2.0","id":2,"method":"ui/update-model-context","params":{"content":[{"type":"text","text":"city is Shanghai"}],"structuredContent":{"unit":"c"}}}`)
	if frames[0]["result"] == nil {
		t.Fatalf("expected model context accepted, got %v", frames[0])
	}
	if !strings.Contains(client.lastModel, "city is Shanghai") || !strings.Contains(client.lastModel, `{"unit":"c"}`) {
		t.Fatalf("unexpected model context %q", client.lastModel)
	}

	big := strings.Repeat("x", mcpapp.MaxModelContextBytes+1)
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "ui/update-model-context",
		"params":  map[string]any{"content": []map[string]any{{"type": "text", "text": big}}},
	})
	frames = call(t, host, string(payload))
	if frames[0]["error"] == nil {
		t.Fatalf("expected oversized context refused, got %v", frames[0])
	}

	frames = call(t, host, `{"jsonrpc":"2.0","id":4,"method":"ui/update-model-context","params":{}}`)
	if frames[0]["result"] == nil || client.lastModel != "" {
		t.Fatalf("expected an empty context to clear the note, got %v / %q", frames[0], client.lastModel)
	}
}

func TestDisplayModeAndDownloads(t *testing.T) {
	host, _, surface := newTestHost()
	call(t, host, `{"jsonrpc":"2.0","id":1,"method":"ui/initialize","params":{"protocolVersion":"`+mcpapp.ProtocolVersion+`","appCapabilities":{"availableDisplayModes":["inline","fullscreen"]}}}`)
	call(t, host, `{"jsonrpc":"2.0","method":"ui/notifications/initialized"}`)

	frames := call(t, host, `{"jsonrpc":"2.0","id":2,"method":"ui/request-display-mode","params":{"mode":"fullscreen"}}`)
	if frames[0]["result"].(map[string]any)["mode"] != "fullscreen" || surface.displayMode != "fullscreen" {
		t.Fatalf("expected fullscreen granted, got %v / %q", frames[0], surface.displayMode)
	}
	if len(frames) != 2 || frames[1]["method"] != "ui/notifications/host-context-changed" {
		t.Fatalf("expected a host-context-changed after the switch, got %v", frames)
	}
	frames = call(t, host, `{"jsonrpc":"2.0","id":3,"method":"ui/request-display-mode","params":{"mode":"pip"}}`)
	if frames[0]["result"].(map[string]any)["mode"] != "fullscreen" {
		t.Fatalf("unsupported modes keep the current one, got %v", frames[0])
	}

	blob := base64.StdEncoding.EncodeToString([]byte("hello"))
	frames = call(t, host, `{"jsonrpc":"2.0","id":4,"method":"ui/download-file","params":{"contents":[{"type":"resource","resource":{"uri":"ui://weather/report.txt","name":"report.txt","mimeType":"text/plain","blob":"`+blob+`"}}]}}`)
	if frames[0]["result"] == nil {
		t.Fatalf("expected download accepted, got %v", frames[0])
	}
	if len(surface.saved) != 1 || string(surface.saved[0].Bytes) != "hello" || surface.saved[0].Name != "report.txt" {
		t.Fatalf("unexpected saved files: %+v", surface.saved)
	}
	if surface.saved[0].MimeType != "text/plain" {
		t.Fatalf("unexpected mime type: %q", surface.saved[0].MimeType)
	}

	frames = call(t, host, `{"jsonrpc":"2.0","id":5,"method":"ui/download-file","params":{"contents":[{"type":"resource_link","uri":"ui://weather/extra","name":"extra.txt"}]}}`)
	if frames[0]["result"] == nil || len(surface.saved) != 2 || string(surface.saved[1].Bytes) != "extra" {
		t.Fatalf("expected a resource link read before saving, got %v / %+v", frames[0], surface.saved)
	}
}

func TestUnknownMethodAndTeardown(t *testing.T) {
	host, _, surface := newTestHost()
	call(t, host, `{"jsonrpc":"2.0","id":1,"method":"ui/initialize","params":{"protocolVersion":"`+mcpapp.ProtocolVersion+`"}}`)
	call(t, host, `{"jsonrpc":"2.0","method":"ui/notifications/initialized"}`)

	frames := call(t, host, `{"jsonrpc":"2.0","id":2,"method":"ui/unknown"}`)
	if code := frames[0]["error"].(map[string]any)["code"].(float64); code != -32601 {
		t.Fatalf("expected -32601, got %v", frames[0])
	}
	call(t, host, `{"jsonrpc":"2.0","method":"ui/notifications/request-teardown"}`)
	if surface.teardownCalls != 1 {
		t.Fatalf("expected teardown request forwarded, got %d", surface.teardownCalls)
	}
	frames = call(t, host, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if frames[0]["result"] == nil {
		t.Fatalf("expected ping answered, got %v", frames[0])
	}
}

func TestAppThemeWinsOverReportedAppearance(t *testing.T) {
	host, _, _ := newTestHost()
	host.App.Theme = "dark"
	// The web view reports the system appearance, which stays light while
	// Kong itself uses a custom dark theme.
	out := host.Handle(context.Background(), genui.MCPEvent{
		Message:    json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"ui/initialize","params":{"protocolVersion":"` + mcpapp.ProtocolVersion + `"}}`),
		Appearance: "light",
		Width:      640,
	})
	if len(out) != 1 {
		t.Fatalf("expected one initialize response, got %d", len(out))
	}
	var frame map[string]any
	if err := json.Unmarshal(out[0], &frame); err != nil {
		t.Fatalf("frame is not JSON: %v", err)
	}
	hostContext := frame["result"].(map[string]any)["hostContext"].(map[string]any)
	if hostContext["theme"] != "dark" {
		t.Fatalf("expected Kong's dark theme, got %v", hostContext["theme"])
	}
	// A later system appearance report must not pull the app back to light.
	if out := host.Handle(context.Background(), genui.MCPEvent{Event: "theme", Appearance: "light"}); len(out) != 0 {
		t.Fatalf("expected no theme change, got %v", out)
	}
}

func TestThemeChangeReportsHostContext(t *testing.T) {
	host, _, _ := newTestHost()
	call(t, host, `{"jsonrpc":"2.0","id":1,"method":"ui/initialize","params":{"protocolVersion":"`+mcpapp.ProtocolVersion+`"}}`)
	call(t, host, `{"jsonrpc":"2.0","method":"ui/notifications/initialized"}`)
	out := host.Handle(context.Background(), genui.MCPEvent{Event: "theme", Appearance: "light"})
	if len(out) != 1 {
		t.Fatalf("expected one host-context-changed, got %d", len(out))
	}
	var frame map[string]any
	_ = json.Unmarshal(out[0], &frame)
	if frame["method"] != "ui/notifications/host-context-changed" {
		t.Fatalf("unexpected frame: %v", frame)
	}
	params := frame["params"].(map[string]any)
	if params["theme"] != "light" {
		t.Fatalf("expected theme reported, got %v", params)
	}
	if len(params) != 1 {
		t.Fatalf("expected only changed fields, got %v", params)
	}
}
