//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/aiprovider"
	"kong/internal/kongproto"
)

const (
	auxUserPrompt      = "Fix the login redirect loop"
	auxAssistantReply  = "Fixed the redirect in auth.go"
	auxPlaceholder     = "Placeholder session title"
	auxGatewayTitle    = "Login flow fix"
	auxGatewayNewTitle = "Login flow regression"
	auxSuggestion      = "Run the regression tests"
)

// auxGatewayRequest is one chat completion the test gateway received.
type auxGatewayRequest struct {
	Model     string
	MaxTokens int
	Prompt    string
}

// auxGatewayStub is an OpenAI-compatible chat endpoint that answers title and
// suggestion prompts with fixed text.
type auxGatewayStub struct {
	server *httptest.Server

	mu     sync.Mutex
	served atomic.Int64
	// got lists every chat completion the stub received, in order.
	got []auxGatewayRequest
	// respond replaces the default answer. A status other than 0 is returned
	// with content as the body.
	respond func(prompt string) (content string, status int)
}

func newAuxGatewayStub(t *testing.T) *auxGatewayStub {
	t.Helper()
	stub := &auxGatewayStub{}
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_tokens"`
			Messages  []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(raw, &body) != nil || len(body.Messages) != 1 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		req := auxGatewayRequest{Model: body.Model, MaxTokens: body.MaxTokens, Prompt: body.Messages[0].Content}
		stub.mu.Lock()
		stub.got = append(stub.got, req)
		respond := stub.respond
		stub.mu.Unlock()

		content, status := auxGatewayAnswer(req.Prompt)
		if respond != nil {
			content, status = respond(req.Prompt)
			stub.served.Add(1)
		}
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(content))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": body.Model,
			"choices": []map[string]any{{
				"message": map[string]string{"role": "assistant", "content": content},
			}},
		})
	}))
	t.Cleanup(stub.server.Close)
	return stub
}

func auxGatewayAnswer(prompt string) (string, int) {
	switch {
	case strings.Contains(prompt, "Regenerate the title"):
		return "**" + auxGatewayNewTitle + "**", 0
	case strings.Contains(prompt, "Generate a title"):
		return "Title: \"" + auxGatewayTitle + "\"\n", 0
	case strings.Contains(prompt, "Predict the next message"):
		return "\"" + auxSuggestion + "\"\n(remember to commit)", 0
	}
	return "unexpected prompt", 0
}

func (g *auxGatewayStub) setRespond(respond func(prompt string) (string, int)) {
	g.mu.Lock()
	g.respond = respond
	g.mu.Unlock()
}

func (g *auxGatewayStub) requests() []auxGatewayRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]auxGatewayRequest(nil), g.got...)
}

// servedCount counts the custom answers the stub finished producing.
func (g *auxGatewayStub) servedCount() int64 { return g.served.Load() }

// newAuxGatewayRegistry configures one enabled provider backed by stub.
func newAuxGatewayRegistry(t *testing.T, stub *auxGatewayStub, backgroundModel, defaultModel string) *aiprovider.Registry {
	t.Helper()
	reg := aiprovider.NewRegistry(nil)
	reg.Configure(kongproto.NodeAIConfig{
		DefaultProviderID: "gw",
		Providers: []kongproto.AIProviderConfig{{
			ID:              "gw",
			Name:            "Gateway",
			Protocol:        kongproto.AIProtocolOpenAICompatible,
			Enabled:         true,
			BaseURL:         stub.server.URL,
			DefaultModel:    defaultModel,
			BackgroundModel: backgroundModel,
		}},
	}, map[string]string{"gw": "test-key"}, "")
	return reg
}

type auxDiagRecord struct {
	event  string
	fields map[string]any
}

// auxTestEnv is a Service that records session events, title events, and
// diagnostic records for its assertions.
type auxTestEnv struct {
	svc *Service

	mu     sync.Mutex
	events []agentproto.SessionEvent
	titles []agentproto.TitleEvent
	diags  []auxDiagRecord
}

func newAuxTestEnv(t *testing.T, reg *aiprovider.Registry) *auxTestEnv {
	t.Helper()
	for _, key := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(key, "")
	}
	env := &auxTestEnv{}
	svc, err := New(Options{
		StateDir:    t.TempDir(),
		AIProviders: reg,
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			env.mu.Lock()
			env.events = append(env.events, ev)
			env.mu.Unlock()
		},
		OnTitleEvent: func(ev agentproto.TitleEvent) {
			env.mu.Lock()
			env.titles = append(env.titles, ev)
			env.mu.Unlock()
		},
		Diag: func(_ string, event string, fields map[string]any) {
			env.mu.Lock()
			env.diags = append(env.diags, auxDiagRecord{event: event, fields: fields})
			env.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	env.svc = svc
	t.Cleanup(func() { _ = svc.Close() })
	return env
}

// auxProfile is the execution profile that makes a session run on engine.
func auxProfile(engine string) agentproto.ExecutionProfile {
	switch engine {
	case agentproto.EngineClaude:
		return agentproto.ExecutionProfile{Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:default"}
	case agentproto.EngineAntigravity:
		return agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity"}
	case agentproto.EngineOpenCode:
		return agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:opencode"}
	case agentproto.EnginePi:
		return agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:pi"}
	case agentproto.EngineCursor:
		return agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:cursor"}
	case agentproto.EngineGrok:
		return agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:grok"}
	case agentproto.EngineKimi:
		return agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:kimi"}
	default:
		return agentproto.ExecutionProfile{Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default"}
	}
}

func (e *auxTestEnv) createSession(t *testing.T, engine string) agentproto.Session {
	t.Helper()
	proj, _, err := e.svc.AddProject("AuxProj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	profile := auxProfile(engine)
	sess, _, err := e.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:     proj.ID,
		Engine:        engine,
		UserSelection: &profile,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	return sess
}

// placeholderSession returns a session whose title is still the automatic
// first-prompt placeholder.
func (e *auxTestEnv) placeholderSession(t *testing.T, engine string) agentproto.Session {
	t.Helper()
	sess := e.createSession(t, engine)
	if _, _, err := e.svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Title = auxPlaceholder
		st.TitleAuto = true
	}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	return e.session(t, sess.ID)
}

func (e *auxTestEnv) session(t *testing.T, sessionID string) agentproto.Session {
	t.Helper()
	sess, _, ok := e.svc.store.FindSession(sessionID)
	if !ok {
		t.Fatalf("session %s not found", sessionID)
	}
	return sess
}

func (e *auxTestEnv) titleAttempts(sessionID string) int {
	e.svc.turnRT.runtimeMu.Lock()
	defer e.svc.turnRT.runtimeMu.Unlock()
	return e.svc.turnRT.titleAttempts[sessionID]
}

func (e *auxTestEnv) storedSuggestion(sessionID string) string {
	ps := e.svc.promptSuggestionForSession(sessionID)
	if ps == nil {
		return ""
	}
	return ps.Text
}

func (e *auxTestEnv) inFlightSamples() int {
	e.svc.turnRT.runtimeMu.Lock()
	defer e.svc.turnRT.runtimeMu.Unlock()
	return len(e.svc.turnRT.inFlightSamples)
}

func (e *auxTestEnv) suggestionEvents(sessionID string) []agentproto.SessionEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []agentproto.SessionEvent
	for _, ev := range e.events {
		if ev.Type == "prompt_suggestion" && ev.SessionID == sessionID {
			out = append(out, ev)
		}
	}
	return out
}

func (e *auxTestEnv) titleEvents(sessionID string) []agentproto.TitleEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []agentproto.TitleEvent
	for _, ev := range e.titles {
		if ev.SessionID == sessionID {
			out = append(out, ev)
		}
	}
	return out
}

func (e *auxTestEnv) diagRecords(event string) []auxDiagRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []auxDiagRecord
	for _, rec := range e.diags {
		if rec.event == event {
			out = append(out, rec)
		}
	}
	return out
}

// findDiag returns the first record of event whose string fields match every
// key/value pair in want.
func (e *auxTestEnv) findDiag(event string, want ...string) (auxDiagRecord, bool) {
	for _, rec := range e.diagRecords(event) {
		match := true
		for i := 0; i+1 < len(want); i += 2 {
			if value, _ := rec.fields[want[i]].(string); value != want[i+1] {
				match = false
				break
			}
		}
		if match {
			return rec, true
		}
	}
	return auxDiagRecord{}, false
}

func (e *auxTestEnv) hasDiag(event string, want ...string) bool {
	_, ok := e.findDiag(event, want...)
	return ok
}

func auxWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func auxOutcome() TurnOutcome {
	return TurnOutcome{
		TurnID: "turn-1",
		Status: "completed",
		TurnItems: []agentproto.TurnItem{
			{ID: "turn-1-user", Kind: "user", Text: auxUserPrompt, Status: "completed"},
			{ID: "turn-1-reply", Kind: "assistant", Text: auxAssistantReply, Status: "completed"},
		},
	}
}

// auxSamplingDriver is a Codex driver whose thread sampler is scripted by the
// test.
type auxSamplingDriver struct {
	*crossEngineSteerMockDriver

	mu           sync.Mutex
	prompts      []string
	latestTurn   string
	sampleScript func(ctx context.Context, req ThreadSampleRequest) (ThreadSampleResult, error)
}

func newAuxSamplingDriver() *auxSamplingDriver {
	return &auxSamplingDriver{crossEngineSteerMockDriver: &crossEngineSteerMockDriver{name: agentproto.DriverCodex}}
}

func (d *auxSamplingDriver) SampleThreadText(ctx context.Context, req ThreadSampleRequest) (ThreadSampleResult, error) {
	d.mu.Lock()
	d.prompts = append(d.prompts, req.Prompt)
	script := d.sampleScript
	d.mu.Unlock()
	if script != nil {
		return script(ctx, req)
	}
	if strings.Contains(req.Prompt, "Predict the next message") {
		return ThreadSampleResult{SourceTurnID: req.ExpectedTurnID, Text: "Native suggestion"}, nil
	}
	return ThreadSampleResult{SourceTurnID: req.ExpectedTurnID, Text: "Native title"}, nil
}

func (d *auxSamplingDriver) CancelThreadSample(string) {}

func (d *auxSamplingDriver) LatestCompletedTurnID(context.Context, agentproto.Session, agentproto.Project) (string, error) {
	return d.latestTurn, nil
}

func (d *auxSamplingDriver) samplePrompts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.prompts...)
}

func TestGatewayAuxSourceResolution(t *testing.T) {
	env := newAuxTestEnv(t, nil)
	if _, ok := env.svc.gatewayAuxSource(); ok {
		t.Fatal("a service without AI providers must not report a gateway")
	}

	stub := newAuxGatewayStub(t)
	cases := []struct {
		name            string
		backgroundModel string
		defaultModel    string
		wantModel       string
		wantDedicated   bool
	}{
		{name: "no model"},
		{name: "default model only", defaultModel: " main-model ", wantModel: "main-model"},
		{name: "background model", backgroundModel: " fast-model ", defaultModel: "main-model", wantModel: "fast-model", wantDedicated: true},
		{name: "blank background model", backgroundModel: "   ", defaultModel: "main-model", wantModel: "main-model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env.svc.aiProviders = newAuxGatewayRegistry(t, stub, tc.backgroundModel, tc.defaultModel)
			got, ok := env.svc.gatewayAuxSource()
			if tc.wantModel == "" {
				if ok {
					t.Fatalf("gateway resolved without a model: %+v", got)
				}
				return
			}
			if !ok || got.chat == nil || got.model != tc.wantModel || got.dedicated != tc.wantDedicated {
				t.Fatalf("gateway = %+v, ok = %v; want model %q dedicated %v", got, ok, tc.wantModel, tc.wantDedicated)
			}
		})
	}
}

// auxWantTitlePlan is the title generator an engine gets from a gateway kind:
// "none", "default" (default model only), or "dedicated" (background model).
func auxWantTitlePlan(engine string, messageCount int, gateway string) (titleGenerator, bool) {
	switch gateway {
	case "dedicated":
		return titleGeneratorGateway, true
	case "default":
		switch engine {
		case agentproto.EngineAntigravity:
			if messageCount > 1 {
				return titleGeneratorGateway, true
			}
			return titleGeneratorUpstream, true
		case agentproto.EngineCodex, agentproto.EngineClaude:
			return titleGeneratorNative, true
		}
		return titleGeneratorGateway, true
	}
	switch engine {
	case agentproto.EngineCodex, agentproto.EngineClaude:
		return titleGeneratorNative, false
	case agentproto.EngineAntigravity:
		return titleGeneratorUpstream, false
	}
	return titleGeneratorNone, false
}

func TestAutoTitlePlanChoosesGeneratorPerEngine(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, nil)
	gateways := []struct{ kind, backgroundModel, defaultModel string }{
		{kind: "none"},
		{kind: "default", backgroundModel: "", defaultModel: "main-model"},
		{kind: "dedicated", backgroundModel: "fast-model", defaultModel: "main-model"},
	}
	for _, engine := range []string{
		agentproto.EngineCodex, agentproto.EngineClaude, agentproto.EngineAntigravity,
		agentproto.EngineOpenCode, agentproto.EnginePi, agentproto.EngineCursor,
		agentproto.EngineGrok, agentproto.EngineKimi,
	} {
		t.Run(engine, func(t *testing.T) {
			for _, gateway := range gateways {
				env.svc.aiProviders = nil
				if gateway.kind != "none" {
					env.svc.aiProviders = newAuxGatewayRegistry(t, stub, gateway.backgroundModel, gateway.defaultModel)
				}
				for _, messageCount := range []int{1, 2} {
					sess := agentproto.Session{UserSelection: auxProfile(engine), MessageCount: messageCount}
					plan := env.svc.autoTitlePlan(sess)
					wantKind, wantGateway := auxWantTitlePlan(engine, messageCount, gateway.kind)
					if plan.kind != wantKind || plan.hasGateway() != wantGateway {
						t.Fatalf("%s gateway=%q messages=%d: plan = kind %d gateway %v; want kind %d gateway %v",
							engine, gateway.kind, messageCount, plan.kind, plan.hasGateway(), wantKind, wantGateway)
					}
					if wantGateway && plan.gateway.model != firstNonEmptyString(gateway.backgroundModel, gateway.defaultModel) {
						t.Fatalf("%s gateway=%q: gateway model = %q", engine, gateway.kind, plan.gateway.model)
					}
				}
			}
		})
	}
}

func TestGatewayAuxPromptsCarryModelAndConversation(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "fast-model", "main-model"))
	gw, ok := env.svc.gatewayAuxSource()
	if !ok {
		t.Fatal("gateway not resolved")
	}
	ctx := context.Background()
	conv := []auxMessage{{Role: "USER", Text: auxUserPrompt}, {Role: "ASSISTANT", Text: auxAssistantReply}}

	title, err := gatewaySessionTitle(ctx, SessionTitlePrompt, conv, gw)
	if err != nil || title != auxGatewayTitle {
		t.Fatalf("gatewaySessionTitle = %q, %v; want %q", title, err, auxGatewayTitle)
	}
	suggestion, err := gatewayPromptSuggestion(ctx, conv, gw)
	if err != nil || suggestion != auxSuggestion {
		t.Fatalf("gatewayPromptSuggestion = %q, %v; want %q", suggestion, err, auxSuggestion)
	}

	longReply := strings.Repeat("r", gatewayReplyMaxRunes+300)
	if _, err := gatewayPromptSuggestion(ctx, []auxMessage{
		{Role: "USER", Text: auxUserPrompt},
		{Role: "ASSISTANT", Text: longReply},
	}, gw); err != nil {
		t.Fatalf("gatewayPromptSuggestion with a long reply: %v", err)
	}
	if _, err := gatewayPromptSuggestion(ctx, []auxMessage{{Role: "USER", Text: auxUserPrompt}}, gw); err != nil {
		t.Fatalf("gatewayPromptSuggestion without a reply: %v", err)
	}

	reqs := stub.requests()
	if len(reqs) != 4 {
		t.Fatalf("gateway received %d requests, want 4", len(reqs))
	}
	wantTitlePrompt := SessionTitlePrompt + "\n\nConversation:\nUSER: " + auxUserPrompt + "\nASSISTANT: " + auxAssistantReply + "\n"
	wantSuggestionPrompt := PromptSuggestionPrompt + "\n\nLatest user message:\n" + auxUserPrompt + "\n\nLatest assistant reply:\n" + auxAssistantReply
	for i, req := range reqs {
		if req.Model != "fast-model" || req.MaxTokens != gatewayAuxMaxTokens {
			t.Fatalf("request %d = model %q max_tokens %d; want the background model and %d tokens", i, req.Model, req.MaxTokens, gatewayAuxMaxTokens)
		}
	}
	if reqs[0].Prompt != wantTitlePrompt {
		t.Fatalf("title prompt = %q; want %q", reqs[0].Prompt, wantTitlePrompt)
	}
	if reqs[1].Prompt != wantSuggestionPrompt {
		t.Fatalf("suggestion prompt = %q; want %q", reqs[1].Prompt, wantSuggestionPrompt)
	}
	if want := strings.Repeat("r", gatewayReplyMaxRunes) + "..."; !strings.HasSuffix(reqs[2].Prompt, "\n\nLatest assistant reply:\n"+want) {
		t.Fatalf("long reply was not capped: %d runes", utf8.RuneCountInString(reqs[2].Prompt))
	}
	if !strings.HasSuffix(reqs[3].Prompt, "\n\nLatest assistant reply:\n(none)") {
		t.Fatalf("missing reply was not marked: %q", reqs[3].Prompt)
	}

	if _, err := gatewaySessionTitle(ctx, SessionTitlePrompt, nil, gw); err == nil {
		t.Fatal("titling an empty conversation must fail")
	}
	if _, err := gatewayPromptSuggestion(ctx, []auxMessage{{Role: "ASSISTANT", Text: "only a reply"}}, gw); err == nil {
		t.Fatal("predicting from a conversation without a user message must fail")
	}
}

func TestSanitizePromptSuggestionKeepsOneCleanLine(t *testing.T) {
	cases := []struct{ name, raw, want string }{
		{name: "quoted first line", raw: "\"Run the tests\"\n(remember to commit)", want: "Run the tests"},
		{name: "skips blank lines", raw: "\n\n  Run the tests  \n\nmore text", want: "Run the tests"},
		{name: "collapses whitespace", raw: "Run   the\ttests", want: "Run the tests"},
		{name: "curly quotes", raw: "“Run the tests”", want: "Run the tests"},
		{name: "empty", raw: "  \n\n", want: ""},
	}
	for _, tc := range cases {
		if got := sanitizePromptSuggestion(tc.raw); got != tc.want {
			t.Errorf("%s: sanitizePromptSuggestion(%q) = %q, want %q", tc.name, tc.raw, got, tc.want)
		}
	}
	long := sanitizePromptSuggestion(strings.Repeat("字", promptSuggestionMaxRunes+50))
	// A capped text ends with the three-rune cut marker.
	if utf8.RuneCountInString(long) > promptSuggestionMaxRunes+3 || !strings.HasPrefix(long, "字字") {
		t.Fatalf("a long suggestion was not capped: %d runes", utf8.RuneCountInString(long))
	}
}

func TestAuxConversationHelpers(t *testing.T) {
	t.Run("trim keeps the session start and the latest exchange", func(t *testing.T) {
		conv := make([]auxMessage, 6)
		for i := range conv {
			conv[i] = auxMessage{Role: "USER", Text: strings.Repeat("x", gatewayMessageMaxRunes)}
		}
		got := trimAuxConversation(conv)
		if len(got) != 3 {
			t.Fatalf("kept %d messages, want 3: %+v", len(got), got)
		}
		if got[0].Text != conv[0].Text || got[1].Text != conv[4].Text || got[2].Text != conv[5].Text {
			t.Fatalf("kept the wrong messages: %+v", got)
		}
	})

	t.Run("trim never drops the latest user message", func(t *testing.T) {
		// The session start and the capped final reply exceed the budget on
		// their own, so the latest question must survive although nothing else
		// can be dropped.
		conv := []auxMessage{
			{Role: "USER", Text: strings.Repeat("问", 500)},
			{Role: "ASSISTANT", Text: strings.Repeat("答", 300)},
			{Role: "USER", Text: "再补一个回归测试"},
			{Role: "ASSISTANT", Text: strings.Repeat("复", gatewayMessageMaxRunes)},
		}
		got := trimAuxConversation(conv)
		if len(got) != 3 || got[0].Text != conv[0].Text || got[1].Text != conv[2].Text || got[2].Text != conv[3].Text {
			t.Fatalf("kept the wrong messages: %+v", got)
		}
		if user, reply := lastAuxExchange(got); user != conv[2].Text || reply != conv[3].Text {
			t.Fatalf("latest exchange = %q, %q, want the last question and reply", user, reply)
		}
	})

	t.Run("every message is capped", func(t *testing.T) {
		got := trimAuxConversation([]auxMessage{{Role: "USER", Text: strings.Repeat("y", gatewayMessageMaxRunes+10)}})
		if utf8.RuneCountInString(got[0].Text) != gatewayMessageMaxRunes+3 {
			t.Fatalf("message length = %d runes", utf8.RuneCountInString(got[0].Text))
		}
	})

	t.Run("from stored turns", func(t *testing.T) {
		turns := []agentproto.HydrateTurn{
			{TurnID: "t1", Items: []agentproto.TurnItem{
				{Kind: "assistant", Text: "Working on it"},
				{Kind: "user", Text: "  Fix   the login "},
				{Kind: "assistant", Text: "Fixed it"},
			}},
			{TurnID: "t2", Items: []agentproto.TurnItem{
				{Kind: "user", Text: "   "},
				{Kind: "tool", Text: "tool output"},
			}},
		}
		want := []auxMessage{{Role: "USER", Text: "Fix the login"}, {Role: "ASSISTANT", Text: "Fixed it"}}
		got := auxConversationFromTurns(agentproto.Session{}, turns)
		if len(got) != len(want) {
			t.Fatalf("conversation = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("conversation[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	env := newAuxTestEnv(t, nil)

	t.Run("from a settled turn with the placeholder start", func(t *testing.T) {
		sess := agentproto.Session{
			ID:            "sess-aux-settled",
			UserSelection: auxProfile(agentproto.EngineCodex),
			Title:         auxPlaceholder,
			TitleAuto:     true,
		}
		env.svc.recordLastTurnUserPrompt(sess.ID, "turn-2", "And add a regression test", false, sess)
		got := env.svc.auxConversationFromSettledTurn(sess, TurnOutcome{TurnID: "turn-2", AssistantItemText: "Added the test"})
		want := []auxMessage{
			{Role: "USER", Text: auxPlaceholder},
			{Role: "ASSISTANT", Text: "(earlier reply omitted)"},
			{Role: "USER", Text: "And add a regression test"},
			{Role: "ASSISTANT", Text: "Added the test"},
		}
		if len(got) != len(want) {
			t.Fatalf("conversation = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("conversation[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("from the session's only turn", func(t *testing.T) {
		sess := agentproto.Session{
			ID:            "sess-aux-first",
			UserSelection: auxProfile(agentproto.EngineCodex),
			Title:         auxPlaceholder,
			TitleAuto:     true,
		}
		outcome := auxOutcome()
		outcome.TurnItems[0].Text = auxPlaceholder
		got := env.svc.auxConversationFromSettledTurn(sess, outcome)
		want := []auxMessage{{Role: "USER", Text: auxPlaceholder}, {Role: "ASSISTANT", Text: auxAssistantReply}}
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("conversation = %+v, want %+v", got, want)
		}
	})
}

func TestLastAuxExchange(t *testing.T) {
	conv := []auxMessage{
		{Role: "USER", Text: "first"},
		{Role: "ASSISTANT", Text: "first reply"},
		{Role: "USER", Text: "second"},
	}
	if user, reply := lastAuxExchange(conv); user != "second" || reply != "first reply" {
		t.Fatalf("lastAuxExchange = %q, %q", user, reply)
	}
	if user, reply := lastAuxExchange(nil); user != "" || reply != "" {
		t.Fatalf("lastAuxExchange of an empty conversation = %q, %q", user, reply)
	}
}

// A real turn on an engine without its own title or suggestion generator is
// titled and predicted by the gateway.
func TestGatewayTitlesAndSuggestsForOpenCodeSession(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "fast-model", "main-model"))
	env.svc.RegisterDriver(&fakeUnifiedDriver{driverName: agentproto.DriverACP})
	env.svc.SetPromptSuggestionsEnabled(true)
	sess := env.createSession(t, agentproto.EngineOpenCode)

	_, turnID, err := env.svc.StartTurnWithOptions(context.Background(), sess.ID, auxUserPrompt, agentproto.TurnOptions{
		Engine: agentproto.EngineOpenCode,
		Model:  "opencode-default",
	})
	if err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	waitForSessionIdle(t, env.svc, sess.ID)

	auxWaitFor(t, "the gateway title", func() bool { return env.session(t, sess.ID).Title == auxGatewayTitle })
	auxWaitFor(t, "the gateway suggestion", func() bool {
		events := env.suggestionEvents(sess.ID)
		return len(events) == 1 && events[0].Text == auxSuggestion && events[0].TurnID == turnID
	})

	got := env.session(t, sess.ID)
	if got.TitleAuto || got.TitlePending {
		t.Fatalf("title state after the gateway title: auto=%v pending=%v", got.TitleAuto, got.TitlePending)
	}
	reqs := stub.requests()
	if len(reqs) != 2 {
		t.Fatalf("gateway received %d requests, want a title and a suggestion: %+v", len(reqs), reqs)
	}
	// The title and the suggestion run at the same time, so either request can
	// arrive first.
	titlePrompt, suggestionPrompt := reqs[0].Prompt, reqs[1].Prompt
	if strings.HasPrefix(suggestionPrompt, SessionTitlePrompt) {
		titlePrompt, suggestionPrompt = suggestionPrompt, titlePrompt
	}
	// The fake driver replies "Reviewed the attached image and report."
	if !strings.HasPrefix(titlePrompt, SessionTitlePrompt) || !strings.Contains(titlePrompt, "USER: "+auxUserPrompt) ||
		!strings.Contains(titlePrompt, "ASSISTANT: Reviewed the attached image and report.") {
		t.Fatalf("title prompt does not carry the stored conversation: %q", titlePrompt)
	}
	if !strings.HasPrefix(suggestionPrompt, PromptSuggestionPrompt) || !strings.Contains(suggestionPrompt, "Latest user message:\n"+auxUserPrompt) {
		t.Fatalf("suggestion prompt does not carry the latest exchange: %q", suggestionPrompt)
	}
	for i, req := range reqs {
		if req.Model != "fast-model" {
			t.Fatalf("request %d used model %q, want the background model", i, req.Model)
		}
	}

	// A regeneration the user asks for goes to the gateway as well and is
	// reported back.
	if _, _, err := env.svc.RegenerateSessionTitle(context.Background(), sess.ID); err != nil {
		t.Fatalf("RegenerateSessionTitle: %v", err)
	}
	auxWaitFor(t, "the regenerated title", func() bool { return env.session(t, sess.ID).Title == auxGatewayNewTitle })
	auxWaitFor(t, "the title updated event", func() bool {
		for _, ev := range env.titleEvents(sess.ID) {
			if ev.Status == agentproto.TitleStatusUpdated {
				return true
			}
		}
		return false
	})
	reqs = stub.requests()
	if len(reqs) != 3 || !strings.Contains(reqs[2].Prompt, "Regenerate the title") || !strings.Contains(reqs[2].Prompt, auxGatewayTitle) {
		t.Fatalf("regeneration request = %+v", reqs)
	}
}

// A dedicated background model makes the gateway the only generator, so the
// Codex thread sampler is not used at all.
func TestDedicatedBackgroundModelSkipsCodexNativeSamplers(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "fast-model", "main-model"))
	drv := newAuxSamplingDriver()
	env.svc.RegisterDriver(drv)
	env.svc.SetPromptSuggestionsEnabled(true)
	sess := env.placeholderSession(t, agentproto.EngineCodex)
	outcome := auxOutcome()

	nativeTitle := env.svc.maybeGenerateSessionTitle(sess, "thr-codex", outcome.TurnID, outcome, false)
	if nativeTitle {
		t.Fatal("a dedicated background model must not start the native title sample")
	}
	env.svc.maybeSamplePromptSuggestion(sess, "thr-codex", outcome.TurnID, outcome, nativeTitle, false)

	auxWaitFor(t, "the gateway title", func() bool { return env.session(t, sess.ID).Title == auxGatewayTitle })
	auxWaitFor(t, "the gateway suggestion", func() bool { return env.storedSuggestion(sess.ID) == auxSuggestion })
	if got := drv.samplePrompts(); len(got) != 0 {
		t.Fatalf("the native sampler ran %d time(s): %+v", len(got), got)
	}
	reqs := stub.requests()
	if len(reqs) != 2 {
		t.Fatalf("gateway received %d requests, want 2", len(reqs))
	}
	for i, req := range reqs {
		if req.Model != "fast-model" {
			t.Fatalf("request %d used model %q, want the background model", i, req.Model)
		}
	}
}

func TestCodexNativeTitleFailureFallsBackToGateway(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "", "main-model"))
	drv := newAuxSamplingDriver()
	drv.sampleScript = func(context.Context, ThreadSampleRequest) (ThreadSampleResult, error) {
		return ThreadSampleResult{}, errors.New("sample source must be idle")
	}
	env.svc.RegisterDriver(drv)
	sess := env.placeholderSession(t, agentproto.EngineCodex)
	outcome := auxOutcome()

	if !env.svc.maybeGenerateSessionTitle(sess, "thr-codex", outcome.TurnID, outcome, false) {
		t.Fatal("the native title sample did not start")
	}
	auxWaitFor(t, "the gateway title", func() bool { return env.session(t, sess.ID).Title == auxGatewayTitle })
	auxWaitFor(t, "the title record", func() bool {
		return env.hasDiag("session.title_sample", "source", string(auxSourceGateway), "status", agentproto.TitleStatusUpdated)
	})
	reqs := stub.requests()
	if len(reqs) != 1 || reqs[0].Model != "main-model" || !strings.Contains(reqs[0].Prompt, "ASSISTANT: "+auxAssistantReply) {
		t.Fatalf("fallback requests = %+v", reqs)
	}
}

func TestCodexNativeTitleSuccessNeedsNoGateway(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "", "main-model"))
	env.svc.RegisterDriver(newAuxSamplingDriver())
	sess := env.placeholderSession(t, agentproto.EngineCodex)
	outcome := auxOutcome()

	if !env.svc.maybeGenerateSessionTitle(sess, "thr-codex", outcome.TurnID, outcome, false) {
		t.Fatal("the native title sample did not start")
	}
	auxWaitFor(t, "the native title", func() bool { return env.session(t, sess.ID).Title == "Native title" })
	if reqs := stub.requests(); len(reqs) != 0 {
		t.Fatalf("the gateway was asked after a native success: %+v", reqs)
	}
}

// The thread sampler rejects a busy thread, so a turn that hands off to a
// queued turn leaves the title to the turn that settles last.
func TestQueuedTurnDefersCodexTitleSample(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "", "main-model"))
	drv := newAuxSamplingDriver()
	env.svc.RegisterDriver(drv)
	sess := env.placeholderSession(t, agentproto.EngineCodex)
	outcome := auxOutcome()

	if env.svc.maybeGenerateSessionTitle(sess, "thr-codex", outcome.TurnID, outcome, true) {
		t.Fatal("a queued turn must not start the native title sample")
	}
	if got := drv.samplePrompts(); len(got) != 0 {
		t.Fatalf("the native sampler ran for a queued turn: %+v", got)
	}
	if env.titleAttempts(sess.ID) != 0 || len(stub.requests()) != 0 {
		t.Fatalf("a queued turn spent attempts=%d gateway requests=%d", env.titleAttempts(sess.ID), len(stub.requests()))
	}

	// The turn that settles without a queued successor samples normally.
	if !env.svc.maybeGenerateSessionTitle(env.session(t, sess.ID), "thr-codex", "turn-2", outcome, false) {
		t.Fatal("the settled turn did not start the native title sample")
	}
	auxWaitFor(t, "the native title", func() bool { return env.session(t, sess.ID).Title == "Native title" })
}

// Only a generator's own failure counts against the title attempts. A sample
// a newer turn interrupts gets its attempt back, so that turn retries.
func TestInterruptedTitleSampleRefundsAttempt(t *testing.T) {
	cases := []struct {
		name        string
		newerTurn   bool
		wantAttempt int
	}{
		{name: "newer turn started", newerTurn: true, wantAttempt: 0},
		{name: "no newer turn", newerTurn: false, wantAttempt: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newAuxTestEnv(t, nil)
			release := make(chan struct{})
			drv := newAuxSamplingDriver()
			drv.sampleScript = func(ctx context.Context, _ ThreadSampleRequest) (ThreadSampleResult, error) {
				select {
				case <-release:
					return ThreadSampleResult{}, errors.New("sample source must be idle")
				case <-ctx.Done():
					return ThreadSampleResult{}, ctx.Err()
				}
			}
			env.svc.RegisterDriver(drv)
			sess := env.placeholderSession(t, agentproto.EngineCodex)
			outcome := auxOutcome()
			if !env.svc.maybeGenerateSessionTitle(sess, "thr-codex", outcome.TurnID, outcome, false) {
				t.Fatal("the native title sample did not start")
			}
			if tc.newerTurn {
				env.svc.markTurnSlotActive(sess.ID)
				env.svc.releaseTurnSlot(sess.ID)
			}
			close(release)

			auxWaitFor(t, "the failed title record", func() bool {
				return env.hasDiag("session.title_sample", "source", string(auxSourceNative), "status", agentproto.TitleStatusFailed)
			})
			if got := env.titleAttempts(sess.ID); got != tc.wantAttempt {
				t.Fatalf("title attempts = %d, want %d", got, tc.wantAttempt)
			}
			got := env.session(t, sess.ID)
			if got.Title != auxPlaceholder || !got.TitleAuto || got.TitlePending {
				t.Fatalf("session after a failed title: title=%q auto=%v pending=%v", got.Title, got.TitleAuto, got.TitlePending)
			}
		})
	}
}

// Codex serves one sample per thread. While the title sample holds the
// thread, the suggestion is predicted on the gateway instead of being dropped.
func TestCodexSuggestionMovesToGatewayWhileNativeTitleRuns(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "", "main-model"))
	release := make(chan struct{})
	drv := newAuxSamplingDriver()
	drv.sampleScript = func(ctx context.Context, req ThreadSampleRequest) (ThreadSampleResult, error) {
		if strings.Contains(req.Prompt, "Predict the next message") {
			return ThreadSampleResult{SourceTurnID: req.ExpectedTurnID, Text: "Native suggestion"}, nil
		}
		select {
		case <-release:
			return ThreadSampleResult{SourceTurnID: req.ExpectedTurnID, Text: "Native title"}, nil
		case <-ctx.Done():
			return ThreadSampleResult{}, ctx.Err()
		}
	}
	env.svc.RegisterDriver(drv)
	env.svc.SetPromptSuggestionsEnabled(true)
	sess := env.placeholderSession(t, agentproto.EngineCodex)
	outcome := auxOutcome()

	nativeTitle := env.svc.maybeGenerateSessionTitle(sess, "thr-codex", outcome.TurnID, outcome, false)
	if !nativeTitle {
		t.Fatal("the native title sample did not start")
	}
	env.svc.maybeSamplePromptSuggestion(sess, "thr-codex", outcome.TurnID, outcome, nativeTitle, false)

	auxWaitFor(t, "the gateway suggestion", func() bool { return env.storedSuggestion(sess.ID) == auxSuggestion })
	close(release)
	auxWaitFor(t, "the native title", func() bool { return env.session(t, sess.ID).Title == "Native title" })

	prompts := drv.samplePrompts()
	if len(prompts) != 1 || strings.Contains(prompts[0], "Predict the next message") {
		t.Fatalf("native samples = %d, want only the title: %+v", len(prompts), prompts)
	}
	reqs := stub.requests()
	if len(reqs) != 1 || !strings.Contains(reqs[0].Prompt, "Predict the next message") {
		t.Fatalf("gateway requests = %+v, want one suggestion", reqs)
	}
}

// A failed or stale native suggestion is retried on the gateway. An empty
// answer is the model's own result and is kept.
func TestCodexSuggestionNativeFailureUsesGateway(t *testing.T) {
	cases := []struct {
		name       string
		result     ThreadSampleResult
		err        error
		wantSource auxSource
		wantStatus string
	}{
		{name: "sample error", err: errors.New("sample source must be idle"), wantSource: auxSourceGateway, wantStatus: "stored"},
		{name: "answer for another turn", result: ThreadSampleResult{SourceTurnID: "turn-0", Text: "Stale"}, wantSource: auxSourceGateway, wantStatus: "stored"},
		{name: "empty answer", result: ThreadSampleResult{SourceTurnID: "turn-1"}, wantSource: auxSourceNative, wantStatus: "empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newAuxGatewayStub(t)
			env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "", "main-model"))
			drv := newAuxSamplingDriver()
			result, err := tc.result, tc.err
			drv.sampleScript = func(context.Context, ThreadSampleRequest) (ThreadSampleResult, error) { return result, err }
			env.svc.RegisterDriver(drv)
			env.svc.SetPromptSuggestionsEnabled(true)
			sess := env.placeholderSession(t, agentproto.EngineCodex)
			outcome := auxOutcome()

			env.svc.maybeSamplePromptSuggestion(sess, "thr-codex", outcome.TurnID, outcome, false, false)

			if tc.wantSource == auxSourceNative {
				auxWaitFor(t, "the empty suggestion record", func() bool {
					return env.hasDiag("session.suggestion_sample", "source", string(auxSourceNative), "status", "empty")
				})
				if got := env.storedSuggestion(sess.ID); got != "" {
					t.Fatalf("an empty answer was stored as %q", got)
				}
				if reqs := stub.requests(); len(reqs) != 0 {
					t.Fatalf("an empty answer was retried on the gateway: %+v", reqs)
				}
				return
			}
			auxWaitFor(t, "the gateway suggestion record", func() bool {
				return env.hasDiag("session.suggestion_sample", "source", string(auxSourceGateway), "status", tc.wantStatus)
			})
			if got := env.storedSuggestion(sess.ID); got != auxSuggestion {
				t.Fatalf("stored suggestion = %q, want %q", got, auxSuggestion)
			}
		})
	}
}

// A native sample that fails after a newer turn started is not retried. The
// retry would cancel the sample that turn runs once it settles.
func TestStaleCodexSuggestionIsNotRetriedOnGateway(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "", "main-model"))
	release := make(chan struct{})
	drv := newAuxSamplingDriver()
	drv.sampleScript = func(ctx context.Context, _ ThreadSampleRequest) (ThreadSampleResult, error) {
		select {
		case <-release:
			return ThreadSampleResult{}, errors.New("sample source must be idle")
		case <-ctx.Done():
			return ThreadSampleResult{}, ctx.Err()
		}
	}
	env.svc.RegisterDriver(drv)
	env.svc.SetPromptSuggestionsEnabled(true)
	sess := env.placeholderSession(t, agentproto.EngineCodex)
	outcome := auxOutcome()

	env.svc.maybeSamplePromptSuggestion(sess, "thr-codex", outcome.TurnID, outcome, false, false)
	// The user sends the next message while the native sample is still running.
	env.svc.markTurnSlotActive(sess.ID)
	close(release)

	auxWaitFor(t, "the failed suggestion record", func() bool {
		return env.hasDiag("session.suggestion_sample", "source", string(auxSourceNative), "status", "failed")
	})
	// A retry would start right after that record. Watch for it briefly.
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if inFlight, reqs := env.inFlightSamples(), len(stub.requests()); inFlight != 0 || reqs != 0 {
			t.Fatalf("the stale turn was retried: in flight=%d gateway requests=%d", inFlight, reqs)
		}
		time.Sleep(5 * time.Millisecond)
	}
	env.svc.releaseTurnSlot(sess.ID)
}

func TestClaudeTitleFallsBackToGatewayWhenCLIFails(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "", "main-model"))
	// No Claude driver is registered, so the CLI title generation fails.
	sess := env.placeholderSession(t, agentproto.EngineClaude)
	outcome := auxOutcome()

	env.svc.maybeGenerateSessionTitle(sess, "thr-claude", outcome.TurnID, outcome, false)

	auxWaitFor(t, "the gateway title", func() bool { return env.session(t, sess.ID).Title == auxGatewayTitle })
	auxWaitFor(t, "the title record", func() bool {
		return env.hasDiag("session.title_sample", "source", string(auxSourceGateway), "status", agentproto.TitleStatusUpdated)
	})
	reqs := stub.requests()
	if len(reqs) != 1 || reqs[0].Model != "main-model" {
		t.Fatalf("fallback requests = %+v", reqs)
	}
}

// A regeneration the user asked for on Codex keeps the native sample first
// and is still delivered when that sample fails.
func TestManualCodexTitleFallsBackToGatewayWhenNativeSampleFails(t *testing.T) {
	stub := newAuxGatewayStub(t)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "", "main-model"))
	drv := newAuxSamplingDriver()
	drv.latestTurn = "turn-1"
	drv.sampleScript = func(context.Context, ThreadSampleRequest) (ThreadSampleResult, error) {
		return ThreadSampleResult{}, context.DeadlineExceeded
	}
	env.svc.RegisterDriver(drv)
	sess := env.createSession(t, agentproto.EngineCodex)
	const previousTitle = "Old manual name"
	if _, _, err := env.svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Title = previousTitle
		st.TitleAuto = false
		st.SetActiveNativeThreadID("thr-codex")
	}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	sess = env.session(t, sess.ID)
	// The gateway fallback reads the conversation the service still holds for
	// the session's latest turn.
	env.svc.recordLastTurnUserPrompt(sess.ID, "turn-1", auxUserPrompt, false, sess)

	if _, _, err := env.svc.RegenerateSessionTitle(context.Background(), sess.ID); err != nil {
		t.Fatalf("RegenerateSessionTitle: %v", err)
	}
	auxWaitFor(t, "the regenerated title", func() bool { return env.session(t, sess.ID).Title == auxGatewayNewTitle })
	auxWaitFor(t, "the title updated event", func() bool {
		for _, ev := range env.titleEvents(sess.ID) {
			if ev.Status == agentproto.TitleStatusUpdated {
				return true
			}
		}
		return false
	})
	if got := drv.samplePrompts(); len(got) != 1 {
		t.Fatalf("native samples = %d, want the title sample first: %+v", len(got), got)
	}
	reqs := stub.requests()
	if len(reqs) != 1 || !strings.Contains(reqs[0].Prompt, "Regenerate the title") || !strings.Contains(reqs[0].Prompt, previousTitle) {
		t.Fatalf("regeneration requests = %+v", reqs)
	}
}

// A suggestion the engine delivered itself is kept: it replaces a sample
// still running for the same turn and stops a new one from starting.
func TestDriverPromptSuggestionIsKept(t *testing.T) {
	stub := newAuxGatewayStub(t)
	gate := make(chan struct{})
	stub.setRespond(func(prompt string) (string, int) {
		if strings.Contains(prompt, "Predict the next message") {
			<-gate
		}
		return auxGatewayAnswer(prompt)
	})
	var gateOnce sync.Once
	openGate := func() { gateOnce.Do(func() { close(gate) }) }
	// Release the gate before the stub's server shuts down.
	t.Cleanup(openGate)
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "fast-model", "main-model"))
	env.svc.SetPromptSuggestionsEnabled(true)
	sess := env.placeholderSession(t, agentproto.EngineOpenCode)
	outcome := auxOutcome()

	// A sample is still running when the engine delivers its own suggestion.
	env.svc.maybeSamplePromptSuggestion(sess, "", outcome.TurnID, outcome, false, false)
	auxWaitFor(t, "the gateway suggestion request", func() bool { return len(stub.requests()) == 1 })
	if !env.svc.recordDriverPromptSuggestion(sess.ID, outcome.TurnID, "Run it again") {
		t.Fatal("the driver's suggestion was not shown for an idle session")
	}
	inFlight := env.inFlightSamples()
	if inFlight != 0 {
		t.Fatalf("%d sample(s) still run behind the driver's suggestion", inFlight)
	}
	// The cancelled request only ends once the gate opens. Its answer must
	// not replace the driver's suggestion.
	openGate()
	auxWaitFor(t, "the cancelled request to finish", func() bool { return stub.servedCount() == 1 })
	if got := env.storedSuggestion(sess.ID); got != "Run it again" {
		t.Fatalf("stored suggestion = %q, want the driver's text", got)
	}

	// A suggestion the engine delivers after a sample landed replaces it.
	outcome.TurnID = "turn-2"
	env.svc.maybeSamplePromptSuggestion(env.session(t, sess.ID), "", outcome.TurnID, outcome, false, false)
	auxWaitFor(t, "the gateway suggestion", func() bool { return env.storedSuggestion(sess.ID) == auxSuggestion })
	env.svc.recordDriverPromptSuggestion(sess.ID, outcome.TurnID, "Run it again")
	if got := env.storedSuggestion(sess.ID); got != "Run it again" {
		t.Fatalf("stored suggestion = %q, want the driver's text", got)
	}

	// A turn the engine already answered is never sampled again.
	env.svc.maybeSamplePromptSuggestion(env.session(t, sess.ID), "", outcome.TurnID, outcome, false, true)
	if reqs := stub.requests(); len(reqs) != 2 {
		t.Fatalf("a driver suggestion was sampled again: %+v", reqs)
	}
	inFlight = env.inFlightSamples()
	if inFlight != 0 {
		t.Fatalf("%d suggestion sample(s) started behind a driver suggestion", inFlight)
	}
}

// Without an AI provider every engine keeps its previous behavior.
func TestNoGatewayLeavesTitlesAndSuggestionsToEngines(t *testing.T) {
	env := newAuxTestEnv(t, nil)
	env.svc.SetPromptSuggestionsEnabled(true)
	sess := env.placeholderSession(t, agentproto.EngineOpenCode)
	outcome := auxOutcome()

	if env.svc.maybeGenerateSessionTitle(sess, "", outcome.TurnID, outcome, false) {
		t.Fatal("OpenCode has no title generator without a gateway")
	}
	if got := env.titleAttempts(sess.ID); got != 0 {
		t.Fatalf("title attempts = %d without a generator", got)
	}
	env.svc.maybeSamplePromptSuggestion(sess, "", outcome.TurnID, outcome, false, false)
	inFlight := env.inFlightSamples()
	if inFlight != 0 || env.storedSuggestion(sess.ID) != "" {
		t.Fatalf("a suggestion sample ran without a gateway: in flight=%d stored=%q", inFlight, env.storedSuggestion(sess.ID))
	}
}

func TestGatewayTitleFailureKeepsPlaceholderAndLogsNoText(t *testing.T) {
	stub := newAuxGatewayStub(t)
	stub.setRespond(func(string) (string, int) { return "upstream unavailable", http.StatusBadGateway })
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "fast-model", "main-model"))
	sess := env.placeholderSession(t, agentproto.EngineOpenCode)
	outcome := auxOutcome()
	const privateText = "sk-user-private-marker"
	outcome.TurnItems[0].Text = privateText

	env.svc.maybeGenerateSessionTitle(sess, "", outcome.TurnID, outcome, false)

	auxWaitFor(t, "the failed title record", func() bool {
		return env.hasDiag("session.title_sample", "source", string(auxSourceGateway), "status", agentproto.TitleStatusFailed)
	})
	got := env.session(t, sess.ID)
	if got.Title != auxPlaceholder || !got.TitleAuto || got.TitlePending {
		t.Fatalf("session after a failed gateway title: title=%q auto=%v pending=%v", got.Title, got.TitleAuto, got.TitlePending)
	}
	rec, ok := env.findDiag("session.title_sample", "status", agentproto.TitleStatusFailed)
	if !ok {
		t.Fatal("failed title record not found")
	}
	errText, _ := rec.fields["error"].(string)
	if !strings.Contains(errText, "HTTP 502") || !strings.Contains(errText, "upstream unavailable") {
		t.Fatalf("failure record does not explain the error: %+v", rec.fields)
	}
	for key, value := range rec.fields {
		if text, _ := value.(string); strings.Contains(text, privateText) {
			t.Fatalf("diagnostic field %q carries conversation text", key)
		}
	}
}

func TestManualRenameWinsOverRunningGatewayTitle(t *testing.T) {
	stub := newAuxGatewayStub(t)
	hold := make(chan struct{})
	stub.setRespond(func(prompt string) (string, int) {
		if strings.Contains(prompt, "Generate a title") {
			<-hold
		}
		return auxGatewayAnswer(prompt)
	})
	// Release the held request before the stub's server shuts down.
	var holdOnce sync.Once
	t.Cleanup(func() { holdOnce.Do(func() { close(hold) }) })
	env := newAuxTestEnv(t, newAuxGatewayRegistry(t, stub, "fast-model", "main-model"))
	sess := env.placeholderSession(t, agentproto.EngineOpenCode)
	outcome := auxOutcome()

	env.svc.maybeGenerateSessionTitle(sess, "", outcome.TurnID, outcome, false)
	auxWaitFor(t, "the gateway title request", func() bool { return len(stub.requests()) == 1 })
	if !env.session(t, sess.ID).TitlePending {
		t.Fatal("the title was not marked pending while the gateway runs")
	}
	if _, _, err := env.svc.RenameSession(context.Background(), sess.ID, "My own name"); err != nil {
		t.Fatalf("RenameSession: %v", err)
	}

	auxWaitFor(t, "the superseded title record", func() bool {
		return env.hasDiag("session.title_sample", "status", "superseded")
	})
	got := env.session(t, sess.ID)
	if got.Title != "My own name" || got.TitleAuto || got.TitlePending {
		t.Fatalf("session after a manual rename: title=%q auto=%v pending=%v", got.Title, got.TitleAuto, got.TitlePending)
	}
}
