//go:build !ios && !android

package apphub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

// errSignIn marks a failure only the user can fix, by signing in.
var errSignIn = errors.New("the app wants the user to sign in")

// conn is the connection to one account of an app. It opens with the first
// call and closes when nobody used it for a while.
type conn struct {
	hub *Hub
	key connKey

	mu      sync.Mutex
	session *mcp.ClientSession
	opening *attempt    // the connection being made, if any
	closes  int         // counts close, so an attempt begun before it is dropped
	tools   []*mcp.Tool // nil until listed
	callers []string    // the sessions of running calls, newest last
	idle    *time.Timer
}

// attempt is a connection being made. Everyone who needs it waits for the same one.
type attempt struct {
	done    chan struct{}
	session *mcp.ClientSession
	err     error
}

func (h *Hub) conn(key connKey) (*conn, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errors.New("Kong is closing")
	}
	c := h.conns[key]
	if c == nil {
		c = &conn{hub: h, key: key}
		h.conns[key] = c
	}
	return c, nil
}

func (c *conn) close() {
	c.mu.Lock()
	s := c.session
	c.session, c.tools, c.opening = nil, nil, nil
	c.closes++
	if c.idle != nil {
		c.idle.Stop()
	}
	c.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

// enter counts a caller in, and leave counts it out and starts the idle clock.
func (c *conn) enter(sessionID string) (leave func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.callers = append(c.callers, sessionID)
	if c.idle != nil {
		c.idle.Stop()
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if i := slices.Index(c.callers, sessionID); i >= 0 {
			c.callers = slices.Delete(c.callers, i, i+1)
		}
		if len(c.callers) == 0 {
			c.idle = time.AfterFunc(idleAfter, func() {
				c.mu.Lock()
				busy := len(c.callers) > 0
				c.mu.Unlock()
				if !busy {
					c.close()
				}
			})
		}
	}
}

// open returns the live session, connecting first when there is none. The
// attempt goes on when the caller stops waiting, so a program that has to
// download itself gets there.
func (c *conn) open(ctx context.Context) (*mcp.ClientSession, error) {
	c.mu.Lock()
	if s := c.session; s != nil {
		c.mu.Unlock()
		return s, nil
	}
	a := c.opening
	if a == nil {
		a = &attempt{done: make(chan struct{})}
		c.opening = a
		closes := c.closes
		go func() {
			defer close(a.done)
			a.session, a.err = c.connect(c.hub.ctx)
			c.mu.Lock()
			dropped := c.closes != closes
			if !dropped {
				c.session, c.opening = a.session, nil
			}
			c.mu.Unlock()
			if dropped {
				if a.session != nil {
					_ = a.session.Close()
				}
				a.session, a.err = nil, mcp.ErrConnectionClosed
				return
			}
			c.hub.noteConnect(c.key, a.err)
		}()
	}
	c.mu.Unlock()
	select {
	case <-a.done:
		return a.session, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *conn) connect(ctx context.Context) (*mcp.ClientSession, error) {
	var s *mcp.ClientSession
	h := c.hub
	h.mu.Lock()
	r, _, err := h.findLocked(c.key.app, c.key.account)
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	app, headers := r.view(), slices.Clone(r.Headers)
	var si signIn
	if saved := r.SignIns[c.key.account]; saved != nil {
		si = *saved
	}
	h.mu.Unlock()

	client := mcp.NewClient(&mcp.Implementation{Name: "kong", Title: "Kong", Version: h.opts.Version}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}, URL: &mcp.URLElicitationCapabilities{}}},
		ElicitationHandler: func(ctx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return c.ask(ctx, app.Name, req.Params)
		},
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
			c.mu.Lock()
			c.tools = nil
			c.mu.Unlock()
		},
	})
	if app.Type == agentproto.BotAppCommand {
		s, err = c.openCommand(ctx, client, app)
	} else {
		s, err = c.openRemote(ctx, client, app, headers, si)
	}
	if err != nil {
		return nil, err
	}
	go func() {
		// A connection the app ended is made again by the next call.
		_ = s.Wait()
		c.mu.Lock()
		if c.session == s {
			c.session, c.tools = nil, nil
		}
		c.mu.Unlock()
	}()
	return s, nil
}

func (c *conn) openCommand(ctx context.Context, client *mcp.Client, app agentproto.BotApp) (*mcp.ClientSession, error) {
	// The program lives as long as the connection, not as long as this call.
	cmd, err := c.hub.opts.Command(c.hub.ctx, app.Command, app.Args)
	if err != nil {
		return nil, err
	}
	var said tail
	cmd.Stderr = &said
	ctx, cancel := context.WithTimeout(ctx, connectCommandTimeout)
	defer cancel()
	s, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		if last := said.lastLine(); last != "" {
			return nil, fmt.Errorf("%s did not start: %s", app.Name, last)
		}
		return nil, fmt.Errorf("%s did not start: %w", app.Name, err)
	}
	return s, nil
}

func (c *conn) openRemote(ctx context.Context, client *mcp.Client, app agentproto.BotApp, headers []agentproto.BotAppHeader, si signIn) (*mcp.ClientSession, error) {
	h := c.hub
	rt := &appTransport{base: h.opts.Client.Transport, headers: headers, token: si.Token}
	if si.OAuth != nil {
		rt.source = h.keptSource(c.key, *si.OAuth)
	}
	hc := &http.Client{Transport: rt}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	s, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: app.URL, HTTPClient: hc, MaxRetries: 2}, nil)
	if err != nil && !rt.wantsSignIn() && ctx.Err() == nil {
		if status := rt.lastStatus(); status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusBadRequest {
			// An older server that only speaks SSE.
			if old, oldErr := client.Connect(ctx, &mcp.SSEClientTransport{Endpoint: app.URL, HTTPClient: hc}, nil); oldErr == nil {
				return old, nil
			}
		}
	}
	if rt.wantsSignIn() {
		return nil, errSignIn
	}
	if err != nil {
		return nil, fmt.Errorf("%s does not answer: %w", app.Name, err)
	}
	return s, nil
}

// use runs fn on the live session, and keeps the account's state up to date.
func (h *Hub) use(ctx context.Context, sessionID, appID, accountID string, fn func(context.Context, *conn, *mcp.ClientSession) error) error {
	h.mu.Lock()
	r, acc, err := h.findLocked(appID, accountID)
	var name string
	signedOut := false
	if err == nil {
		name = r.App.Name
		needs := r.App.Auth == agentproto.BotAppAuthAuto || r.App.Auth == agentproto.BotAppAuthClientID || r.App.Auth == agentproto.BotAppAuthToken
		signedOut = needs && r.SignIns[acc.ID] == nil
	}
	h.mu.Unlock()
	if err != nil {
		return err
	}
	key := connKey{appID, acc.ID}
	needsSignIn := &agentproto.BotAppNeedsSignInError{AppID: appID, AccountID: acc.ID, Name: name}
	if signedOut {
		return needsSignIn
	}
	c, err := h.conn(key)
	if err != nil {
		return err
	}
	leave := c.enter(sessionID)
	defer leave()
	s, err := c.open(ctx)
	if err == nil {
		err = fn(ctx, c, s)
		if errors.Is(err, mcp.ErrConnectionClosed) && ctx.Err() == nil {
			// The app dropped an idle connection. One new one is fair.
			c.close()
			if s, err = c.open(ctx); err == nil {
				err = fn(ctx, c, s)
			}
		}
	}
	if signInFailed(err) {
		c.close()
		h.setAccount(key, agentproto.BotAppNeedsAuth, "")
		return needsSignIn
	}
	return err
}

func signInFailed(err error) bool {
	var refused *oauth2.RetrieveError
	return errors.Is(err, errSignIn) || errors.As(err, &refused)
}

// noteConnect keeps how an attempt to connect ended as the account's state.
func (h *Hub) noteConnect(key connKey, err error) {
	switch {
	case err == nil:
		h.setAccount(key, agentproto.BotAppReady, "")
	case signInFailed(err):
		h.setAccount(key, agentproto.BotAppNeedsAuth, "")
	case h.ctx.Err() == nil:
		h.setAccount(key, agentproto.BotAppFailed, agentproto.TruncateRunes(err.Error(), 300))
	}
}

// Tools lists an account's tools, connecting when needed. An empty account means the first that works.
func (h *Hub) Tools(ctx context.Context, appID, accountID string) ([]agentproto.BotAppTool, error) {
	tools, err := h.tools(ctx, appID, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]agentproto.BotAppTool, 0, len(tools))
	for _, t := range tools {
		out = append(out, agentproto.BotAppTool{Name: t.Name, Title: toolTitle(t), Description: t.Description, ReadOnly: t.Annotations != nil && t.Annotations.ReadOnlyHint, InputSchema: t.InputSchema})
	}
	return out, nil
}

func (h *Hub) tools(ctx context.Context, appID, accountID string) ([]*mcp.Tool, error) {
	var tools []*mcp.Tool
	err := h.use(ctx, "", appID, accountID, func(ctx context.Context, c *conn, s *mcp.ClientSession) error {
		c.mu.Lock()
		tools = c.tools
		c.mu.Unlock()
		if tools != nil {
			return nil
		}
		tools = []*mcp.Tool{}
		for t, err := range s.Tools(ctx, nil) {
			if err != nil {
				return err
			}
			if !onlyForItsCard(t) {
				tools = append(tools, t)
			}
		}
		c.mu.Lock()
		if c.session == s {
			c.tools = tools
		}
		c.mu.Unlock()
		return nil
	})
	return tools, err
}

func toolTitle(t *mcp.Tool) string {
	if t.Title == "" && t.Annotations != nil {
		return t.Annotations.Title
	}
	return t.Title
}

// onlyForItsCard reports a tool meant for an app's own card, not for a model.
func onlyForItsCard(t *mcp.Tool) bool {
	ui, _ := t.Meta["ui"].(map[string]any)
	seen, ok := ui["visibility"].([]any)
	return ok && !slices.Contains(seen, any("model"))
}

// ToolInfo is what Auto Review and drafts need to know about a tool.
type ToolInfo struct {
	App   agentproto.BotApp
	Title string
	// Reads is set when the tool only reads, as far as its word counts: the
	// server is one of Kong's own list.
	Reads bool
	// SaysReads is that word, whoever gives it.
	SaysReads bool
	// Draft is set for a tool that sends mail or a message.
	Draft *Draft
}

// Tool describes a tool of an app, and fails for one it does not have.
func (h *Hub) Tool(ctx context.Context, appID, accountID, name string) (ToolInfo, error) {
	app, err := h.get(appID)
	if err != nil {
		return ToolInfo{}, err
	}
	tools, err := h.tools(ctx, appID, accountID)
	if err != nil {
		return ToolInfo{}, err
	}
	i := slices.IndexFunc(tools, func(t *mcp.Tool) bool { return t.Name == name })
	if i < 0 {
		return ToolInfo{}, &agentproto.BotInvalidError{Field: "tool", Reason: app.Name + " has no tool of this name. List them with the apps tool, action tools"}
	}
	info := ToolInfo{App: app, Title: toolTitle(tools[i]), SaysReads: tools[i].Annotations != nil && tools[i].Annotations.ReadOnlyHint}
	if e, ok := curated(app.CatalogID); ok {
		info.Reads = info.SaysReads
		if d, ok := e.drafts[name]; ok {
			info.Draft = &d
		}
	}
	return info, nil
}

// Call runs a tool for a session.
func (h *Hub) Call(ctx context.Context, sessionID, appID, accountID, tool string, args map[string]any) (Result, error) {
	var res *mcp.CallToolResult
	err := h.use(ctx, sessionID, appID, accountID, func(ctx context.Context, _ *conn, s *mcp.ClientSession) (err error) {
		res, err = s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		return err
	})
	if err != nil {
		return Result{}, err
	}
	return h.result(res)
}

// Question is what an app asks the user in the middle of a call.
type Question struct {
	Message string
	URL     string // a page to open instead of a form
	Schema  any    // the form's fields, as a JSON schema
}

// Answer is what the user said: accept with the form's values, decline, or cancel.
type Answer struct {
	Action string
	Values map[string]any
}

func (c *conn) ask(ctx context.Context, app string, p *mcp.ElicitParams) (*mcp.ElicitResult, error) {
	c.mu.Lock()
	session := ""
	if n := len(c.callers); n > 0 {
		// The protocol does not say which call asks. With several at once the newest is the best guess.
		session = c.callers[n-1]
	}
	c.mu.Unlock()
	if session == "" || c.hub.opts.Ask == nil {
		return &mcp.ElicitResult{Action: "decline"}, nil
	}
	a, err := c.hub.opts.Ask(ctx, session, app, Question{Message: p.Message, URL: p.URL, Schema: p.RequestedSchema})
	if err != nil {
		return &mcp.ElicitResult{Action: "cancel"}, nil
	}
	return &mcp.ElicitResult{Action: a.Action, Content: a.Values}, nil
}

// appTransport adds an app's headers and token to each request, and notes a refusal.
type appTransport struct {
	base    http.RoundTripper
	headers []agentproto.BotAppHeader
	token   string
	source  oauth2.TokenSource

	mu     sync.Mutex
	status int
}

func (t *appTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for _, hd := range t.headers {
		req.Header.Set(hd.Name, hd.Value)
	}
	switch {
	case t.source != nil:
		tok, err := t.source.Token()
		if err != nil {
			return nil, err
		}
		tok.SetAuthHeader(req)
	case t.token != "":
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	refused := resp.StatusCode == http.StatusUnauthorized ||
		(resp.StatusCode == http.StatusForbidden && strings.Contains(resp.Header.Get("WWW-Authenticate"), "insufficient_scope"))
	t.mu.Lock()
	t.status = resp.StatusCode
	if refused {
		t.status = http.StatusUnauthorized
	}
	t.mu.Unlock()
	if refused {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		return nil, errSignIn
	}
	return resp, nil
}

func (t *appTransport) lastStatus() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

func (t *appTransport) wantsSignIn() bool { return t.lastStatus() == http.StatusUnauthorized }

// tail keeps the end of what a program says on its error output.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if n := len(t.buf) - 4096; n > 0 {
		t.buf = slices.Delete(t.buf, 0, n)
	}
	return len(p), nil
}

func (t *tail) lastLine() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.buf)), "\n")
	return agentproto.TruncateRunes(strings.TrimSpace(lines[len(lines)-1]), 300)
}
