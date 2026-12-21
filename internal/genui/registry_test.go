package genui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type cardProbe struct {
	heights  []int
	opened   []string
	followup [][2]string
}

func newTestRegistry(t *testing.T) (*Registry, *Document, *cardProbe) {
	t.Helper()
	doc, err := BuildDocument("<div>hi</div>", DocumentOptions{Title: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	probe := &cardProbe{}
	reg.Add(doc, Handlers{
		Height: func(height int) { probe.heights = append(probe.heights, height) },
		Open:   func(href string) { probe.opened = append(probe.opened, href) },
		FollowUp: func(prompt, title string) {
			probe.followup = append(probe.followup, [2]string{prompt, title})
		},
	})
	return reg, doc, probe
}

func cardRequest(method, id, action, body string) *http.Request {
	target := Scheme + "://card/" + id + "/" + action
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	return req
}

func serveCard(reg *Registry, method, id, action, body string, caller any) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	reg.serve(rec, cardRequest(method, id, action, body), caller)
	return rec
}

func TestRegistryServesShellToItsPage(t *testing.T) {
	reg, doc, _ := newTestRegistry(t)
	if rec := serveCard(reg, http.MethodGet, doc.ID, "shell", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a request of no page: %d", rec.Code)
	}
	rec := serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1")
	if rec.Code != http.StatusOK || rec.Body.String() != doc.Shell {
		t.Fatalf("shell: %d, %d bytes", rec.Code, rec.Body.Len())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec := serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-2"); rec.Code != http.StatusNotFound {
		t.Errorf("the shell of another page: %d", rec.Code)
	}
}

func TestRegistryHeight(t *testing.T) {
	reg, doc, probe := newTestRegistry(t)
	serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1")
	for body, want := range map[string]int{
		`{"height":640}`:   640,
		`{"height":20000}`: maxCardHeight,
		`{"height":-3}`:    0,
	} {
		if rec := serveCard(reg, http.MethodPost, doc.ID, "height", body, "page-1"); rec.Code != http.StatusNoContent {
			t.Fatalf("%s: %d", body, rec.Code)
		}
		if got := probe.heights[len(probe.heights)-1]; got != want {
			t.Errorf("%s reported %d, want %d", body, got, want)
		}
	}
	if rec := serveCard(reg, http.MethodPost, doc.ID, "height", `{"height":1}`, "page-2"); rec.Code != http.StatusNotFound {
		t.Errorf("a post of another page: %d", rec.Code)
	}
	if rec := serveCard(reg, http.MethodPost, doc.ID, "height", `{"height":1}`, nil); rec.Code != http.StatusNotFound {
		t.Errorf("a post of no page: %d", rec.Code)
	}
}

func TestRegistryOpenExternalHTTPSOnly(t *testing.T) {
	reg, doc, probe := newTestRegistry(t)
	serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1")
	if rec := serveCard(reg, http.MethodPost, doc.ID, "open-external", `{"href":"http://example.com"}`, "page-1"); rec.Code != http.StatusBadRequest {
		t.Errorf("http link: %d", rec.Code)
	}
	if len(probe.opened) != 0 {
		t.Fatalf("opened %v", probe.opened)
	}
	if rec := serveCard(reg, http.MethodPost, doc.ID, "open-external", `{"href":"https://example.com/x"}`, "page-1"); rec.Code != http.StatusNoContent {
		t.Errorf("https link: %d", rec.Code)
	}
	if len(probe.opened) != 1 || probe.opened[0] != "https://example.com/x" {
		t.Fatalf("opened %v", probe.opened)
	}
}

func TestRegistryFollowUp(t *testing.T) {
	reg, doc, probe := newTestRegistry(t)
	serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1")
	if rec := serveCard(reg, http.MethodPost, doc.ID, "follow-up", `{"prompt":"  "}`, "page-1"); rec.Code != http.StatusBadRequest {
		t.Errorf("empty prompt: %d", rec.Code)
	}
	if rec := serveCard(reg, http.MethodPost, doc.ID, "follow-up", `{"prompt":"Show Q3","title":"Chart"}`, "page-1"); rec.Code != http.StatusNoContent {
		t.Errorf("prompt: %d", rec.Code)
	}
	if len(probe.followup) != 1 || probe.followup[0] != [2]string{"Show Q3", "Chart"} {
		t.Fatalf("follow-up %v", probe.followup)
	}
}

func TestRegistryBodyLimit(t *testing.T) {
	reg, doc, _ := newTestRegistry(t)
	serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1")
	body := `{"height":` + strings.Repeat("1", maxCardBodyBytes) + `}`
	if rec := serveCard(reg, http.MethodPost, doc.ID, "height", body, "page-1"); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize body: %d", rec.Code)
	}
	if rec := serveCard(reg, http.MethodPost, doc.ID, "height", `not json`, "page-1"); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid body: %d", rec.Code)
	}
}

func TestRegistryUnknownRoutes(t *testing.T) {
	reg, doc, _ := newTestRegistry(t)
	serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1")
	for _, rec := range []*httptest.ResponseRecorder{
		serveCard(reg, http.MethodPost, doc.ID, "shell", "", "page-1"),
		serveCard(reg, http.MethodGet, doc.ID, "height", "", "page-1"),
		serveCard(reg, http.MethodPost, doc.ID, "other", `{}`, "page-1"),
		serveCard(reg, http.MethodGet, doc.ID, "shell/extra", "", "page-1"),
	} {
		if rec.Code != http.StatusNotFound {
			t.Errorf("route answered %d", rec.Code)
		}
	}
}

func TestRegistryRemoveStopsServing(t *testing.T) {
	reg, doc, _ := newTestRegistry(t)
	serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1")
	reg.Remove(doc.ID)
	if rec := serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1"); rec.Code != http.StatusNotFound {
		t.Errorf("a removed card answered %d", rec.Code)
	}
}

func TestRegistryMCPEvent(t *testing.T) {
	doc, err := BuildMcpAppShell(McpAppShellOptions{AppHTML: "<!doctype html><p>x</p>", Title: "App", Proof: "proof-1"})
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	var got MCPEvent
	reg.Add(doc, Handlers{MCP: func(ctx context.Context, ev MCPEvent) []json.RawMessage {
		got = ev
		return []json.RawMessage{json.RawMessage(`{"jsonrpc":"2.0","id":1,"result":{}}`)}
	}})
	serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1")
	body := `{"message":{"jsonrpc":"2.0","id":1,"method":"ping"},"appearance":"dark","active":true,"width":640,"height":320}`
	rec := serveCard(reg, http.MethodPost, doc.ID, "mcp", body, "page-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("mcp: %d %s", rec.Code, rec.Body.String())
	}
	if string(got.Message) != `{"jsonrpc":"2.0","id":1,"method":"ping"}` || got.Appearance != "dark" || !got.Active || got.Height != 320 {
		t.Errorf("event = %+v", got)
	}
	var response MCPResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Messages) != 1 || !strings.Contains(string(response.Messages[0]), `"result"`) {
		t.Errorf("messages = %v", response.Messages)
	}
}

func TestRegistryMCPRejectsOversizeAndMissingHandler(t *testing.T) {
	doc, err := BuildMcpAppShell(McpAppShellOptions{AppHTML: "<!doctype html><p>x</p>", Title: "App", Proof: "proof-1"})
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	reg.Add(doc, Handlers{MCP: func(ctx context.Context, ev MCPEvent) []json.RawMessage { return nil }})
	serveCard(reg, http.MethodGet, doc.ID, "shell", "", "page-1")
	if rec := serveCard(reg, http.MethodPost, doc.ID, "mcp", `{"message":"`+strings.Repeat("a", maxMCPBodyBytes+1)+`"}`, "page-1"); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize body: %d", rec.Code)
	}
	bare, err := BuildMcpAppShell(McpAppShellOptions{AppHTML: "<!doctype html><p>x</p>", Title: "App", Proof: "proof-2"})
	if err != nil {
		t.Fatal(err)
	}
	reg.Add(bare, Handlers{})
	serveCard(reg, http.MethodGet, bare.ID, "shell", "", "page-2")
	if rec := serveCard(reg, http.MethodPost, bare.ID, "mcp", `{}`, "page-2"); rec.Code != http.StatusNotFound {
		t.Errorf("missing handler: %d", rec.Code)
	}
}
