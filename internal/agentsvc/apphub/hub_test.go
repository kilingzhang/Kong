package apphub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/sealedfile"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// service is an app with its sign-in server: one registered client, one code,
// and access tokens that can be made to expire.
type service struct {
	*httptest.Server
	mu       sync.Mutex
	open     bool // answers without a sign-in
	access   string
	refresh  string
	issued   int
	register int
	lastAuth url.Values
}

func newService(t *testing.T, handler http.Handler) *service {
	t.Helper()
	s := &service{}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, map[string]any{"resource": s.URL + "/mcp", "authorization_servers": []string{s.URL}, "scopes_supported": []string{"read", "write"}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, map[string]any{
			"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize", "token_endpoint": s.URL + "/token", "registration_endpoint": s.URL + "/register",
			"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
		})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.mu.Lock()
		s.register++
		s.mu.Unlock()
		in["client_id"] = "client-1"
		reply(w, 201, in)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		s.mu.Lock()
		defer s.mu.Unlock()
		good := r.Form.Get("client_id") == "client-1"
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			good = good && r.Form.Get("code") == "code-1" && r.Form.Get("code_verifier") != ""
		case "refresh_token":
			good = good && r.Form.Get("refresh_token") == s.refresh
		}
		if !good {
			reply(w, 400, map[string]any{"error": "invalid_grant"})
			return
		}
		s.issued++
		s.access, s.refresh = fmt.Sprintf("access-%d", s.issued), fmt.Sprintf("refresh-%d", s.issued)
		reply(w, 200, map[string]any{"access_token": s.access, "refresh_token": s.refresh, "token_type": "Bearer", "expires_in": 1})
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		ok := s.open || (s.access != "" && r.Header.Get("Authorization") == "Bearer "+s.access)
		s.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+s.URL+`/.well-known/oauth-protected-resource"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// visit is the user's browser: it opens the page and returns what comes back.
func (s *service) visit(t *testing.T, in agentproto.BotAppSignIn) agentproto.BotAppSignInResult {
	t.Helper()
	u, err := url.Parse(in.URL)
	if err != nil || !strings.HasPrefix(in.URL, s.URL+"/authorize?") {
		t.Fatalf("sign-in page = %q %v", in.URL, err)
	}
	s.lastAuth = u.Query()
	return agentproto.BotAppSignInResult{ID: in.ID, Code: "code-1", State: s.lastAuth.Get("state")}
}

func testServer() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "notes", Version: "1"}, nil)
	obj := map[string]any{"type": "object"}
	srv.AddTool(&mcp.Tool{Name: "list_notes", Description: "Lists notes.", InputSchema: obj, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, Title: "List notes"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "milk"}, &mcp.ImageContent{Data: []byte("png"), MIMEType: "image/png"}}}, nil
		})
	srv.AddTool(&mcp.Tool{Name: "write_note", InputSchema: obj},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			res, err := req.Session.Elicit(ctx, &mcp.ElicitParams{Mode: "form", Message: "Which list?", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"list": map[string]any{"type": "string"}}}})
			if err != nil {
				return nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("%s %v %s", res.Action, res.Content["list"], req.Params.Arguments)}}}, nil
		})
	srv.AddTool(&mcp.Tool{Name: "card_only", InputSchema: obj, Meta: mcp.Meta{"ui": map[string]any{"visibility": []any{"app"}}}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return nil, nil })
	srv.AddTool(&mcp.Tool{Name: "long", InputSchema: obj}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Repeat("长", maxResultRunes+1)}}}, nil
	})
	return srv
}

func newTestHub(t *testing.T, dir string) *Hub {
	t.Helper()
	h := New(Options{
		File:     sealedfile.Open(filepath.Join(dir, "bots", "apps.sealed"), sealedfile.NewKeys(dir)),
		FilesDir: func() (string, error) { return dir, nil },
		Command: func(ctx context.Context, name string, args []string) (*exec.Cmd, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Env = append(os.Environ(), "APPHUB_TEST_SERVER=1")
			return cmd, nil
		},
		Ask: func(_ context.Context, session, app string, q Question) (Answer, error) {
			return Answer{Action: "accept", Values: map[string]any{"list": session + "/" + app + "/" + q.Message}}, nil
		},
		Version: "1",
	})
	t.Cleanup(h.Close)
	return h
}

// TestMain also serves as the program of a command app.
func TestMain(m *testing.M) {
	if os.Getenv("APPHUB_TEST_SERVER") != "" {
		_ = testServer().Run(context.Background(), &mcp.StdioTransport{})
		return
	}
	os.Exit(m.Run())
}

const back = "http://127.0.0.1:33418/callback"

func TestSignInToAnApp(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	srv := testServer()
	s := newService(t, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	h := newTestHub(t, dir)
	a, err := h.Add(ctx, agentproto.BotAppAddInput{Name: "Notes", Type: agentproto.BotAppRemote, URL: s.URL + "/mcp"})
	if err != nil || a.State() != agentproto.BotAppNeedsAuth {
		t.Fatalf("added = %+v %v", a, err)
	}
	var needs *agentproto.BotAppNeedsSignInError
	if _, err := h.Call(ctx, "s1", a.ID, "", "list_notes", nil); !errors.As(err, &needs) || needs.AppID != a.ID {
		t.Fatalf("a call without a sign-in: %v", err)
	}
	if _, err := h.StartSignIn(ctx, agentproto.BotAppSignInInput{AppID: a.ID, RedirectURL: "https://evil.example/callback"}); err == nil {
		t.Fatal("the code may go to another computer")
	}

	in, err := h.StartSignIn(ctx, agentproto.BotAppSignInInput{AppID: a.ID, RedirectURL: back})
	if err != nil {
		t.Fatal(err)
	}
	res := s.visit(t, in)
	if s.lastAuth.Get("redirect_uri") != back || s.lastAuth.Get("code_challenge") == "" || s.lastAuth.Get("client_id") != "client-1" {
		t.Fatalf("sign-in page = %v", s.lastAuth)
	}
	if a, err = h.FinishSignIn(ctx, res); err != nil || a.State() != agentproto.BotAppReady {
		t.Fatalf("after the sign-in: %+v %v", a, err)
	}
	if _, err := h.FinishSignIn(ctx, res); err == nil {
		t.Fatal("a sign-in finished twice")
	}

	tools, err := h.Tools(ctx, a.ID, "")
	if err != nil || len(tools) != 3 || tools[0].Name != "list_notes" || tools[0].Title != "List notes" || !tools[0].ReadOnly {
		t.Fatalf("tools = %+v %v", tools, err)
	}
	if info, err := h.Tool(ctx, a.ID, "", "list_notes"); err != nil || info.Reads {
		t.Fatalf("an unknown server's word counts: %+v %v", info, err)
	}
	if _, err := h.Tool(ctx, a.ID, "", "nope"); err == nil {
		t.Fatal("a tool it does not have")
	}
	out, err := h.Call(ctx, "s1", a.ID, "", "list_notes", nil)
	if err != nil || out.Text != "milk" || len(out.Files) != 1 || filepath.Ext(out.Files[0]) != ".png" {
		t.Fatalf("result = %+v %v", out, err)
	}
	if out, err = h.Call(ctx, "s1", a.ID, "", "write_note", map[string]any{"text": "eggs"}); err != nil || out.Text != `accept s1/Notes/Which list? {"text":"eggs"}` {
		t.Fatalf("with a question = %+v %v", out, err)
	}
	if out, err = h.Call(ctx, "s1", a.ID, "", "long", nil); err != nil || len(out.Files) != 1 || !strings.Contains(out.Text, "Cut here") {
		t.Fatalf("long text = %d files %v", len(out.Files), err)
	}

	// Another start of Kong renews the sign-in by itself, with the newest refresh token.
	h.Close()
	h = newTestHub(t, dir)
	if out, err = h.Call(ctx, "s1", a.ID, "", "list_notes", nil); err != nil || out.Text != "milk" {
		t.Fatalf("after a restart: %+v %v", out, err)
	}
	s.mu.Lock()
	issued, registered := s.issued, s.register
	s.refresh = "taken back"
	s.access = "taken back"
	s.mu.Unlock()
	if issued < 2 || registered != 1 {
		t.Fatalf("tokens issued %d, clients %d", issued, registered)
	}
	if _, err := h.Call(ctx, "s1", a.ID, "", "list_notes", nil); !errors.As(err, &needs) {
		t.Fatalf("a sign-in taken back: %v", err)
	}
	if apps, _ := h.List(); apps[0].State() != agentproto.BotAppNeedsAuth {
		t.Fatalf("state = %+v", apps)
	}
	if err := h.Remove(a.ID); err != nil {
		t.Fatal(err)
	}
	if apps, _ := h.List(); len(apps) != 0 {
		t.Fatalf("after removing = %+v", apps)
	}
}

func TestSignInRefused(t *testing.T) {
	ctx := t.Context()
	s := newService(t, http.NotFoundHandler())
	h := newTestHub(t, t.TempDir())
	a, err := h.Add(ctx, agentproto.BotAppAddInput{Name: "Notes", Type: agentproto.BotAppRemote, URL: s.URL + "/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := h.StartSignIn(ctx, agentproto.BotAppSignInInput{AppID: a.ID, RedirectURL: back})
	if err != nil {
		t.Fatal(err)
	}
	// Starting over replaces the page that was open.
	in, err := h.StartSignIn(ctx, agentproto.BotAppSignInInput{AppID: a.ID, RedirectURL: back})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.FinishSignIn(ctx, s.visit(t, first)); err == nil {
		t.Fatal("the first page still counts")
	}
	forged := s.visit(t, in)
	forged.State = "forged"
	if _, err := h.FinishSignIn(ctx, forged); err == nil {
		t.Fatal("a forged answer counts")
	}
	if in, err = h.StartSignIn(ctx, agentproto.BotAppSignInInput{AppID: a.ID, RedirectURL: back}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.FinishSignIn(ctx, agentproto.BotAppSignInResult{ID: in.ID, Error: "access_denied"}); err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("the user said no: %v", err)
	}
	if _, err := h.StartSignIn(ctx, agentproto.BotAppSignInInput{AppID: a.ID, Token: "wrong"}); err == nil {
		t.Fatal("a wrong token counts")
	}
	if apps, _ := h.List(); apps[0].State() != agentproto.BotAppNeedsAuth {
		t.Fatalf("state = %+v", apps)
	}
	if _, err := h.Add(ctx, agentproto.BotAppAddInput{CatalogID: "gmail"}); err == nil {
		t.Fatal("Gmail works in the browser, and was added")
	}
	// Slack was connected before it left the list. Its messages still wait.
	h.mu.Lock()
	h.apps = append(h.apps, &record{SignIns: map[string]*signIn{}, App: agentproto.BotApp{ID: "app_slack", CatalogID: "slack", Name: "Slack", Type: agentproto.BotAppRemote, URL: a.URL,
		Auth: agentproto.BotAppAuthClientID, Accounts: []agentproto.BotAppAccount{{ID: "acc_1", State: agentproto.BotAppNeedsAuth}}}})
	h.mu.Unlock()
	if e, ok := curated("slack"); !ok || e.drafts["slack_send_message"].Kind != DraftMessage {
		t.Fatalf("Slack = %+v", e)
	}
	apps, _ := h.List()
	var invalid *agentproto.BotInvalidError
	if _, err := h.StartSignIn(ctx, agentproto.BotAppSignInInput{AppID: apps[1].ID, RedirectURL: back}); !errors.As(err, &invalid) || invalid.Field != "client_id" {
		t.Fatalf("Slack without a client ID: %v", err)
	}
}

func TestOpenAppsAndCommands(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	srv := testServer()
	s := newService(t, mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	s.open = true
	h := newTestHub(t, dir)
	a, err := h.Add(ctx, agentproto.BotAppAddInput{Name: "Old", Type: agentproto.BotAppRemote, URL: s.URL + "/mcp"})
	if err != nil || a.State() != agentproto.BotAppReady {
		t.Fatalf("an older server = %+v %v", a, err)
	}
	if out, err := h.Call(ctx, "s1", a.ID, "", "list_notes", nil); err != nil || out.Text != "milk" {
		t.Fatalf("result = %+v %v", out, err)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := h.Add(ctx, agentproto.BotAppAddInput{Name: "Local", Type: agentproto.BotAppCommand, Command: self})
	if err != nil || cmd.State() != agentproto.BotAppReady {
		t.Fatalf("a command = %+v %v", cmd, err)
	}
	if out, err := h.Call(ctx, "s1", cmd.ID, "", "list_notes", nil); err != nil || out.Text != "milk" {
		t.Fatalf("result = %+v %v", out, err)
	}
	broken, err := h.Add(ctx, agentproto.BotAppAddInput{Name: "Broken", Type: agentproto.BotAppCommand, Command: "/bin/sh", Args: []string{"-c", "echo no such module >&2; exit 1"}})
	if err != nil || broken.State() != agentproto.BotAppFailed || !strings.Contains(broken.Accounts[0].Error, "no such module") {
		t.Fatalf("a command that fails = %+v %v", broken, err)
	}
	for name, in := range map[string]agentproto.BotAppAddInput{
		"taken":    {Name: "local", Type: agentproto.BotAppCommand, Command: self},
		"http":     {Name: "a", Type: agentproto.BotAppRemote, URL: "http://example.com/mcp"},
		"password": {Name: "a", Type: agentproto.BotAppRemote, URL: "https://me:pw@example.com/mcp"},
		"header":   {Name: "a", Type: agentproto.BotAppRemote, URL: "https://example.com/mcp", Headers: []agentproto.BotAppHeader{{Name: "X", Value: "a\r\nY: b"}}},
	} {
		if _, err := h.Add(ctx, in); err == nil {
			t.Errorf("%s was added", name)
		}
	}
	if a, err = h.SaveAccount(agentproto.BotAppAccountInput{AppID: a.ID, Label: " work "}); err != nil || len(a.Accounts) != 2 || a.Accounts[1].Label != "work" {
		t.Fatalf("a second account = %+v %v", a, err)
	}
	if a, err = h.RemoveAccount(a.ID, a.Accounts[0].ID); err != nil || len(a.Accounts) != 1 {
		t.Fatalf("an account less = %+v %v", a, err)
	}
	if a, err = h.RemoveAccount(a.ID, a.Accounts[0].ID); err != nil || len(a.Accounts) != 1 || a.State() != agentproto.BotAppNeedsAuth {
		t.Fatalf("the last account stays, signed out = %+v %v", a, err)
	}
}

func TestSearch(t *testing.T) {
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0.1/servers" || r.URL.Query().Get("version") != "latest" {
			t.Errorf("asked %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"servers":[
			{"server":{"name":"app.linear/linear","title":"Linear","remotes":[{"type":"streamable-http","url":"https://mcp.linear.app/mcp/"}]}},
			{"server":{"name":"com.example/linear-tools","description":"More","remotes":[{"type":"streamable-http","url":"https://example.com/mcp"}]}},
			{"server":{"name":"com.example/key","remotes":[{"type":"streamable-http","url":"https://example.com/key","headers":[{"name":"Authorization"}]}]}},
			{"server":{"name":"com.example/local","packages":[{}]}}]}`))
	}))
	defer reg.Close()
	h := newTestHub(t, t.TempDir())
	h.opts.RegistryURL = reg.URL
	got, err := h.Search(t.Context(), " linear ")
	if err != nil || len(got) != 2 {
		t.Fatalf("found = %+v %v", got, err)
	}
	if got[0].ID != "linear" || !got[0].Official {
		t.Fatalf("Kong's own entry comes first: %+v", got[0])
	}
	if e := got[1]; e.Name != "linear-tools" || e.Publisher != "example.com" || e.Official {
		t.Fatalf("a registry entry = %+v", e)
	}
	reg.Close()
	if got, err = h.Search(t.Context(), "linear"); err == nil || len(got) != 1 {
		t.Fatalf("without the registry = %+v %v", got, err)
	}
}

func TestCatalog(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range catalog {
		if seen[e.ID] || seen[e.Name] || e.Description == "" || strings.HasPrefix(e.URL, "https://") == (e.Auth == agentproto.BotAppAuthBrowser) || e.Auth == "" {
			t.Errorf("entry %+v", e.BotAppEntry)
		}
		if e.Auth == agentproto.BotAppAuthClientID || e.Auth == agentproto.BotAppAuthToken {
			t.Errorf("%s asks the user for a key", e.ID)
		}
		seen[e.ID], seen[e.Name] = true, true
	}
	for _, e := range connectedBefore {
		if seen[e.ID] {
			t.Errorf("%s is in the list too", e.ID)
		}
	}
	if u := offlineURL("https://accounts.google.com/o/oauth2/v2/auth?a=1"); !strings.Contains(u, "access_type=offline") || !strings.Contains(u, "a=1") {
		t.Errorf("Google sign-in page = %s", u)
	}
}
