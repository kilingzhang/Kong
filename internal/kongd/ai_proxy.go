//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

const (
	maxAIProxyBodyBytes    = 16 << 20
	aiProxyStreamChunkSize = 32 << 10
)

type aiProxySessionEntry struct {
	sessionID string
	token     string
	cfg       kongproto.AIProxyConfig
}

type aiProxyTarget struct {
	baseURL  string
	protocol string
	apiKey   string
}

// aiProxyModule runs the loopback session inference proxy on the workspace host
// and handles incoming `ai.proxy.stream` requests forwarded from mesh peers.
type aiProxyModule struct {
	srv        *Server
	httpClient *http.Client

	mu             sync.Mutex
	listener       net.Listener
	httpSrv        *http.Server
	port           int
	closed         bool
	byToken        map[string]*aiProxySessionEntry
	tokenBySession map[string]string
}

func newAIProxyModule(srv *Server) *aiProxyModule {
	return &aiProxyModule{
		srv:            srv,
		httpClient:     &http.Client{},
		byToken:        make(map[string]*aiProxySessionEntry),
		tokenBySession: make(map[string]string),
	}
}

func (m *aiProxyModule) Name() string { return "ai_proxy" }

func (m *aiProxyModule) Register(srv *Server) error {
	m.srv = srv
	m.mu.Lock()
	m.closed = false
	m.mu.Unlock()
	srv.RegisterMethod("ai.proxy.stream", m.handleJSONRPCFallback)
	return nil
}

func (m *aiProxyModule) Close() error {
	m.mu.Lock()
	m.closed = true
	httpSrv := m.httpSrv
	ln := m.listener
	m.httpSrv = nil
	m.listener = nil
	m.port = 0
	clear(m.byToken)
	clear(m.tokenBySession)
	m.mu.Unlock()
	if httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
	}
	if ln != nil {
		_ = ln.Close()
	}
	return nil
}

// ensureListeningLocked lazily opens `127.0.0.1:0` so sessions with AIProxy get
// a stable local HTTP endpoint without binding sockets when unused.
func (m *aiProxyModule) ensureListeningLocked() (int, error) {
	if m.closed {
		return 0, fmt.Errorf("ai proxy module stopped")
	}
	if m.listener != nil && m.port > 0 {
		return m.port, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("listen ai proxy: %w", err)
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		_ = ln.Close()
		return 0, fmt.Errorf("unexpected ai proxy listener addr %v", ln.Addr())
	}
	httpSrv := &http.Server{
		Handler:           http.HandlerFunc(m.serveLoopbackHTTP),
		ReadHeaderTimeout: 10 * time.Second,
	}
	m.listener = ln
	m.httpSrv = httpSrv
	m.port = addr.Port
	go func() {
		_ = httpSrv.Serve(ln)
	}()
	return m.port, nil
}

// RegisterSession issues a session-scoped Bearer token for cfg and returns the
// loopback inference environment overrides for the local agent process.
func (m *aiProxyModule) RegisterSession(sessionID string, cfg kongproto.AIProxyConfig) (map[string]string, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, fmt.Errorf("session_id is required")
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("generate ai proxy token: %w", err)
	}
	tok := "kong-aiproxy-" + hex.EncodeToString(raw[:])

	cp := cfg
	cp.ServerID = strings.TrimSpace(cp.ServerID)
	cp.ProviderID = strings.TrimSpace(cp.ProviderID)
	cp.Protocol = strings.TrimSpace(cp.Protocol)
	cp.Model = strings.TrimSpace(cp.Model)

	m.mu.Lock()
	defer m.mu.Unlock()
	port, err := m.ensureListeningLocked()
	if err != nil {
		return nil, err
	}
	if prevTok, ok := m.tokenBySession[sid]; ok && prevTok != "" {
		if prevEnt, exists := m.byToken[prevTok]; exists && prevEnt != nil && prevEnt.cfg == cp {
			return aiProxyEnvForToken(port, prevTok, cp.Model), nil
		}
		delete(m.byToken, prevTok)
	}

	m.tokenBySession[sid] = tok
	m.byToken[tok] = &aiProxySessionEntry{
		sessionID: sid,
		token:     tok,
		cfg:       cp,
	}

	return aiProxyEnvForToken(port, tok, cp.Model), nil
}

func aiProxyEnvForToken(port int, tok, model string) map[string]string {
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	env := map[string]string{
		"ANTHROPIC_BASE_URL":     baseURL,
		"ANTHROPIC_API_KEY":      tok,
		"ANTHROPIC_AUTH_TOKEN":   tok,
		"OPENAI_BASE_URL":        baseURL + "/v1",
		"OPENAI_API_KEY":         tok,
		"KONG_AI_PROXY_BASE_URL": baseURL,
		"KONG_AI_PROXY_TOKEN":    tok,
	}
	if strings.TrimSpace(model) != "" {
		env["KONG_AI_PROXY_MODEL"] = strings.TrimSpace(model)
	}
	return env
}

func (s *Server) resolveAIProxySessionExtraEnv(_ context.Context, sess agentproto.Session, profile agentproto.ExecutionProfile) (map[string]string, error) {
	if s == nil || s.transports.aiProxy == nil || profile.AIProxy == nil {
		return nil, nil
	}
	return s.transports.aiProxy.RegisterSession(sess.ID, *profile.AIProxy)
}

// UnregisterSession invalidates any loopback proxy token held by sessionID.
func (m *aiProxyModule) UnregisterSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	m.mu.Lock()
	if tok, ok := m.tokenBySession[sid]; ok {
		delete(m.byToken, tok)
		delete(m.tokenBySession, sid)
	}
	m.mu.Unlock()
}

func (m *aiProxyModule) lookupToken(tok string) (*aiProxySessionEntry, bool) {
	clean := strings.TrimSpace(tok)
	if clean == "" {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ent, ok := m.byToken[clean]
	if !ok || subtle.ConstantTimeCompare([]byte(ent.token), []byte(clean)) != 1 {
		return nil, false
	}
	cp := *ent
	return &cp, true
}

func extractLoopbackAIProxyToken(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if key := strings.TrimSpace(r.Header.Get("x-api-key")); key != "" {
		return key
	}
	return ""
}

func (m *aiProxyModule) serveLoopbackHTTP(w http.ResponseWriter, r *http.Request) {
	tok := extractLoopbackAIProxyToken(r)
	ent, ok := m.lookupToken(tok)
	if !ok {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeRefused, http.StatusUnauthorized, "invalid ai proxy session token"))
		return
	}
	reqPath, err := normalizeAIProxyRequestPath(r.URL.RequestURI())
	if err != nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, err.Error()))
		return
	}
	method := strings.ToUpper(strings.TrimSpace(r.Method))
	if method != http.MethodPost && method != http.MethodGet {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusMethodNotAllowed, "unsupported method"))
		return
	}

	var body []byte
	if r.Body != nil {
		limited := io.LimitReader(r.Body, maxAIProxyBodyBytes+1)
		rawBody, readErr := io.ReadAll(limited)
		if readErr != nil {
			writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, readErr.Error()))
			return
		}
		if len(rawBody) > maxAIProxyBodyBytes {
			writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeTooLarge, http.StatusRequestEntityTooLarge, "request body exceeds limit"))
			return
		}
		body = rawBody
	}

	headers := make(map[string]string)
	for k, vals := range r.Header {
		if len(vals) == 0 || isStrippedAIProxyHeader(k) {
			continue
		}
		headers[k] = vals[0]
	}

	in := kongproto.AIProxyStreamInput{
		ProviderID: ent.cfg.ProviderID,
		Protocol:   ent.cfg.Protocol,
		Model:      ent.cfg.Model,
		Method:     method,
		Path:       reqPath,
		Headers:    headers,
		Body:       body,
	}

	targetID := strings.TrimSpace(ent.cfg.ServerID)
	if m.srv == nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, http.StatusServiceUnavailable, "server unavailable"))
		return
	}
	if targetID == "" || m.srv.IsLocalNodeID(targetID) {
		if err := m.execAIProxyStream(r.Context(), w, kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "internal"}, in); err != nil {
			panic(http.ErrAbortHandler)
		}
		return
	}
	if m.srv.transports.peerHub == nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, http.StatusBadGateway, "peer hub unavailable"))
		return
	}
	cli, found := m.srv.transports.peerHub.PeerClient(targetID)
	if !found || cli == nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, http.StatusBadGateway, "target model device is offline"))
		return
	}

	rawPayload, err := json.Marshal(in)
	if err != nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, err.Error()))
		return
	}
	reply, fErr := cli.Forward(r.Context(), "ai.proxy.stream", rawPayload, "", false)
	if fErr != nil {
		apiErr, isAPI := kongproto.AsAPIError(fErr)
		if !isAPI {
			apiErr = kongproto.ErrLinkLost(fErr.Error())
		}
		writeAPIError(w, apiErr)
		return
	}
	defer reply.Body.Close()

	for k, vals := range reply.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(reply.Status)
	if _, err := io.Copy(flushWriter{w}, reply.Body); err != nil {
		// The agent must see that the reply broke off, so it asks again.
		panic(http.ErrAbortHandler)
	}
}

func (m *aiProxyModule) handleJSONRPCFallback(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !isYourDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "AI proxy streaming is only for your devices.")
	}
	var in kongproto.AIProxyStreamInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	rec := newBufferedHTTPResponseRecorder()
	if err := m.execAIProxyStream(ctx, rec, p, in); err != nil {
		return nil, kongproto.ErrLinkLost("the model's reply broke off: " + err.Error())
	}
	if rec.status >= 400 {
		var apiErr kongproto.APIError
		if json.Unmarshal(rec.buf.Bytes(), &apiErr) == nil && apiErr.Code != "" {
			if apiErr.Status == 0 {
				apiErr.Status = rec.status
			}
			return nil, &apiErr
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, rec.status, strings.TrimSpace(rec.buf.String()))
	}
	var parsed any
	if json.Unmarshal(rec.buf.Bytes(), &parsed) == nil {
		return parsed, nil
	}
	return map[string]any{
		"status":       rec.status,
		"content_type": rec.header.Get("Content-Type"),
		"body":         rec.buf.String(),
	}, nil
}

func (s *Server) handleAIProxyStreamRPC(ctx context.Context, w http.ResponseWriter, p kongproto.Principal, payload json.RawMessage) {
	if !isYourDevice(p) {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "AI proxy streaming is only for your devices."))
		return
	}
	var in kongproto.AIProxyStreamInput
	if err := json.Unmarshal(payload, &in); err != nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error()))
		return
	}
	mod := s.transports.aiProxy
	if mod == nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "ai proxy unavailable"))
		return
	}
	if err := mod.execAIProxyStream(ctx, w, p, in); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// execAIProxyStream passes a request on to the model and its reply back to w.
// It returns an error when a reply that had started broke off: the caller then
// ends its own reply as broken, never as complete.
func (m *aiProxyModule) execAIProxyStream(ctx context.Context, w http.ResponseWriter, p kongproto.Principal, in kongproto.AIProxyStreamInput) error {
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = http.MethodPost
	}
	if method != http.MethodPost && method != http.MethodGet {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "method must be GET or POST"))
		return nil
	}
	normPath, err := normalizeAIProxyRequestPath(in.Path)
	if err != nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error()))
		return nil
	}
	target, apiErr := m.resolveAIProxyTarget(p, in)
	if apiErr != nil {
		writeAPIError(w, apiErr)
		return nil
	}

	upstreamURL, err := buildAIProxyUpstreamURL(target.baseURL, normPath)
	if err != nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error()))
		return nil
	}

	var bodyReader io.Reader
	if method != http.MethodGet && len(in.Body) > 0 {
		bodyReader = bytes.NewReader(in.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, upstreamURL, bodyReader)
	if err != nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error()))
		return nil
	}
	for k, v := range in.Headers {
		if isStrippedAIProxyHeader(k) {
			continue
		}
		req.Header.Set(k, v)
	}
	if req.Header.Get("Content-Type") == "" && method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}

	isAnthropic := strings.EqualFold(target.protocol, "anthropic") || strings.HasPrefix(normPath, "/v1/messages")
	if isAnthropic {
		if req.Header.Get("anthropic-version") == "" {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		if target.apiKey != "" {
			req.Header.Set("x-api-key", target.apiKey)
		}
	} else if target.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+target.apiKey)
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		writeAPIError(w, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, http.StatusBadGateway, err.Error()))
		return nil
	}
	defer resp.Body.Close()

	if ct := strings.TrimSpace(resp.Header.Get("Content-Type")); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if cc := strings.TrimSpace(resp.Header.Get("Cache-Control")); cc != "" {
		w.Header().Set("Cache-Control", cc)
	}
	w.WriteHeader(resp.StatusCode)

	fl, canFlush := w.(http.Flusher)
	buf := make([]byte, aiProxyStreamChunkSize)
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return wErr
			}
			if canFlush {
				fl.Flush()
			}
		}
		if rErr == io.EOF {
			return nil
		}
		if rErr != nil {
			return rErr
		}
	}
}

func (m *aiProxyModule) resolveAIProxyTarget(p kongproto.Principal, in kongproto.AIProxyStreamInput) (aiProxyTarget, *kongproto.APIError) {
	pid := strings.TrimSpace(in.ProviderID)
	localCaller := isPrincipalLocal(p)

	if portStr, ok := strings.CutPrefix(pid, "local:"); ok {
		port, err := strconv.Atoi(strings.TrimSpace(portStr))
		if err != nil || port <= 0 || port > 65535 {
			return aiProxyTarget{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid local model port")
		}
		if m.srv != nil && m.srv.isOwnListeningPort(port) {
			return aiProxyTarget{}, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "cannot proxy AI traffic to Kong's own listening port")
		}
		return aiProxyTarget{
			baseURL:  fmt.Sprintf("http://127.0.0.1:%d", port),
			protocol: firstNonEmptyString(in.Protocol, kongproto.AIProtocolOpenAICompatible),
		}, nil
	}

	if m.srv == nil {
		return aiProxyTarget{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "server unavailable")
	}
	aiCfg := m.srv.RedactedNodeConfig().AI
	lookupRef := pid
	if lookupRef == "" {
		lookupRef = kongproto.TranslationProviderDefault
	}
	prov, found := kongproto.ResolveAIProvider(aiCfg, lookupRef)
	if !found && strings.TrimSpace(in.Protocol) != "" {
		for _, candidate := range aiCfg.Providers {
			if strings.EqualFold(strings.TrimSpace(candidate.Protocol), strings.TrimSpace(in.Protocol)) && candidate.Enabled {
				prov = candidate
				found = true
				break
			}
		}
	}
	if !found {
		return aiProxyTarget{}, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("ai provider %q not configured", firstNonEmptyString(pid, "default")))
	}
	if !prov.Enabled {
		return aiProxyTarget{}, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, fmt.Sprintf("ai provider %q is disabled", prov.ID))
	}
	if !localCaller && !prov.AllowMeshBorrow {
		return aiProxyTarget{}, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, fmt.Sprintf("ai provider %q is not shared for mesh borrow", prov.ID))
	}
	base := strings.TrimSpace(prov.BaseURL)
	if base == "" {
		return aiProxyTarget{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, fmt.Sprintf("ai provider %q has empty base_url", prov.ID))
	}
	return aiProxyTarget{
		baseURL:  base,
		protocol: firstNonEmptyString(in.Protocol, prov.Protocol),
		apiKey:   m.srv.AIProviderAPIKey(prov.ID),
	}, nil
}

func normalizeAIProxyRequestPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("path is required")
	}
	if strings.Contains(trimmed, "://") {
		return "", fmt.Errorf("full URL is not allowed in ai proxy path")
	}
	u, err := url.ParseRequestURI(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid path %q: %w", trimmed, err)
	}
	p := u.Path
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("path must start with '/'")
	}
	for strings.HasPrefix(p, "/v1/v1/") || p == "/v1/v1" {
		p = strings.TrimPrefix(p, "/v1")
	}
	if strings.Contains(p, "..") {
		return "", fmt.Errorf("path traversal is not allowed")
	}
	allowed := p == "/v1/messages" ||
		p == "/v1/messages/count_tokens" ||
		p == "/v1/chat/completions" ||
		p == "/v1/responses" ||
		p == "/v1/completions" ||
		p == "/v1/embeddings" ||
		p == "/v1/models" ||
		strings.HasPrefix(p, "/v1/models/")
	if !allowed {
		return "", fmt.Errorf("path %q is outside the ai proxy allowlist", p)
	}
	if u.RawQuery != "" {
		return p + "?" + u.RawQuery, nil
	}
	return p, nil
}

func buildAIProxyUpstreamURL(baseURL, normPath string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return "", fmt.Errorf("empty base URL")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid upstream base URL %q", baseURL)
	}
	pathOnly, rawQuery, hasQuery := strings.Cut(normPath, "?")
	basePath := strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(basePath, "/v1") && strings.HasPrefix(pathOnly, "/v1/") {
		pathOnly = strings.TrimPrefix(pathOnly, "/v1")
	} else if strings.HasSuffix(basePath, "/v1") && pathOnly == "/v1" {
		pathOnly = ""
	}
	u.Path = basePath + pathOnly
	if hasQuery {
		u.RawQuery = rawQuery
	}
	return u.String(), nil
}

func isStrippedAIProxyHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "host", "connection", "content-length", "authorization", "x-api-key", "cookie",
		"proxy-authorization", "proxy-connection", "te", "trailer", "transfer-encoding", "upgrade",
		"x-kong-client", "x-kong-forwarded", "x-kong-loopback-ticket":
		return true
	default:
		return false
	}
}

type bufferedHTTPResponseRecorder struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func newBufferedHTTPResponseRecorder() *bufferedHTTPResponseRecorder {
	return &bufferedHTTPResponseRecorder{
		header: make(http.Header),
		status: http.StatusOK,
	}
}

func (r *bufferedHTTPResponseRecorder) Header() http.Header         { return r.header }
func (r *bufferedHTTPResponseRecorder) WriteHeader(code int)        { r.status = code }
func (r *bufferedHTTPResponseRecorder) Write(p []byte) (int, error) { return r.buf.Write(p) }
