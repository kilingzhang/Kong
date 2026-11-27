package relay

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	defaultAPNSBundleID         = "app.kong"
	defaultAPNSProdBaseURL      = "https://api.push.apple.com"
	defaultAPNSSandboxBaseURL   = "https://api.sandbox.push.apple.com"
	apnsJWTCacheTTL             = 45 * time.Minute
	apnsMaxPayloadBytes         = 4096
	apnsMaxRequestBytes         = 16 << 10
	apnsMaxRows                 = 5
	apnsIPRateLimitPerMin       = 60
	apnsTokenRateLimitPerMin    = 30
	apnsUpdateExpirationSeconds = 300
	apnsEndExpirationSeconds    = 60
)

// APNSConfig configures the stateless APNs Live Activity push relay.
// The .p8 private key stays exclusively on the relay server and is never shipped to clients.
type APNSConfig struct {
	KeyID          string
	TeamID         string
	BundleID       string
	PrivateKeyPEM  []byte
	AllowSandbox   bool
	AuthToken      string // Optional Bearer token; empty allows rate-limited public relay for App Store clients.
	ProdBaseURL    string // Optional override for testing.
	SandboxBaseURL string // Optional override for testing.
	HTTPClient     *http.Client
	Logger         *log.Logger
	Now            func() time.Time
}

// APNSLiveActivityRow mirrors KongAgentActivityAttributes.ActivityRow.
type APNSLiveActivityRow struct {
	SessionID   string `json:"sessionID"`
	Title       string `json:"title"`
	Project     string `json:"project"`
	Phase       string `json:"phase"`
	StatusLabel string `json:"statusLabel"`
	DeepLink    string `json:"deepLink"`
}

// APNSLiveActivityContentState mirrors KongAgentActivityAttributes.ContentState verbatim.
type APNSLiveActivityContentState struct {
	ActiveCount    int                   `json:"activeCount"`
	AttentionCount int                   `json:"attentionCount"`
	Phase          string                `json:"phase"`
	Headline       string                `json:"headline"`
	Subtitle       string                `json:"subtitle"`
	SessionID      string                `json:"sessionID"`
	DeepLink       string                `json:"deepLink"`
	StartedAtUnix  int64                 `json:"startedAtUnix"`
	UpdatedAtUnix  int64                 `json:"updatedAtUnix"`
	HeaderTitle    string                `json:"headerTitle"`
	AttentionLabel string                `json:"attentionLabel"`
	CompactLabel   string                `json:"compactLabel"`
	StaleLabel     string                `json:"staleLabel"`
	DoneLabel      string                `json:"doneLabel"`
	Rows           []APNSLiveActivityRow `json:"rows"`
}

// APNSLiveActivityAlert carries the optional alert shown when remotely starting a Live Activity.
type APNSLiveActivityAlert struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// APNSLiveActivityRequest is the shared wire request accepted by both the Go relay
// (`kong relay serve`) and the Cloudflare Worker relay at POST /v1/apns/live-activity.
type APNSLiveActivityRequest struct {
	Token          string                       `json:"token"`
	Environment    string                       `json:"environment,omitempty"` // "production" (default) or "sandbox"
	Event          string                       `json:"event"`                 // "start", "update", or "end"
	Timestamp      int64                        `json:"timestamp,omitempty"`
	StaleDate      int64                        `json:"staleDate,omitempty"`
	DismissalDate  int64                        `json:"dismissalDate,omitempty"`
	Priority       int                          `json:"priority,omitempty"` // 10 (default) or 5
	AttributesType string                       `json:"attributesType,omitempty"`
	Attributes     map[string]string            `json:"attributes,omitempty"`
	Alert          *APNSLiveActivityAlert       `json:"alert,omitempty"`
	ContentState   APNSLiveActivityContentState `json:"contentState"`
}

// APNSLiveActivityResponse is the shared response returned by both relay implementations.
type APNSLiveActivityResponse struct {
	OK           bool   `json:"ok"`
	APNSID       string `json:"apnsId,omitempty"`
	APNSStatus   int    `json:"apnsStatus,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Unregistered bool   `json:"unregistered,omitempty"`
}

type slidingWindowLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string][]time.Time
}

func newSlidingWindowLimiter(limit int, window time.Duration) *slidingWindowLimiter {
	return &slidingWindowLimiter{
		limit:   limit,
		window:  window,
		entries: make(map[string][]time.Time),
	}
}

func (l *slidingWindowLimiter) Allow(key string, now time.Time) bool {
	if key == "" || l.limit <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	times := l.entries[key]
	kept := times[:0]
	for _, ts := range times {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= l.limit {
		l.entries[key] = kept
		return false
	}
	l.entries[key] = append(kept, now)
	// Bound map size passively without any background timer goroutine.
	if len(l.entries) > 4096 {
		for k, v := range l.entries {
			if len(v) == 0 || !v[len(v)-1].After(cutoff) {
				delete(l.entries, k)
			}
		}
	}
	return true
}

// APNSRelay is a stateless HTTP/2 APNs Live Activity forwarder.
type APNSRelay struct {
	keyID          string
	teamID         string
	bundleID       string
	topic          string
	privateKey     *ecdsa.PrivateKey
	allowSandbox   bool
	authToken      string
	prodBaseURL    string
	sandboxBaseURL string
	client         *http.Client
	logger         *log.Logger
	nowFn          func() time.Time

	jwtMu     sync.Mutex
	cachedJWT string
	jwtAt     time.Time

	ipLimiter    *slidingWindowLimiter
	tokenLimiter *slidingWindowLimiter
}

// NewAPNSRelay validates the Apple .p8 P-256 signing key and creates a stateless APNs Live Activity relay.
func NewAPNSRelay(cfg APNSConfig) (*APNSRelay, error) {
	keyID := strings.TrimSpace(cfg.KeyID)
	teamID := strings.TrimSpace(cfg.TeamID)
	if keyID == "" {
		return nil, errors.New("apns key_id is required")
	}
	if teamID == "" {
		return nil, errors.New("apns team_id is required")
	}
	priv, err := parseAPNSP8PrivateKey(cfg.PrivateKeyPEM)
	if err != nil {
		return nil, err
	}
	bundleID := strings.TrimSpace(cfg.BundleID)
	if bundleID == "" {
		bundleID = defaultAPNSBundleID
	}
	prodBase := strings.TrimRight(strings.TrimSpace(cfg.ProdBaseURL), "/")
	if prodBase == "" {
		prodBase = defaultAPNSProdBaseURL
	}
	sandboxBase := strings.TrimRight(strings.TrimSpace(cfg.SandboxBaseURL), "/")
	if sandboxBase == "" {
		sandboxBase = defaultAPNSSandboxBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.ForceAttemptHTTP2 = true
		client = &http.Client{
			Transport: tr,
			Timeout:   15 * time.Second,
		}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &APNSRelay{
		keyID:          keyID,
		teamID:         teamID,
		bundleID:       bundleID,
		topic:          bundleID + ".push-type.liveactivity",
		privateKey:     priv,
		allowSandbox:   cfg.AllowSandbox,
		authToken:      strings.TrimSpace(cfg.AuthToken),
		prodBaseURL:    prodBase,
		sandboxBaseURL: sandboxBase,
		client:         client,
		logger:         logger,
		nowFn:          nowFn,
		ipLimiter:      newSlidingWindowLimiter(apnsIPRateLimitPerMin, time.Minute),
		tokenLimiter:   newSlidingWindowLimiter(apnsTokenRateLimitPerMin, time.Minute),
	}, nil
}

func parseAPNSP8PrivateKey(pemBytes []byte) (*ecdsa.PrivateKey, error) {
	if len(bytes.TrimSpace(pemBytes)) == 0 {
		return nil, errors.New("apns private key PEM is required")
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("apns private key is not valid PEM")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		ec, ok := k.(*ecdsa.PrivateKey)
		if !ok || ec.Curve != elliptic.P256() {
			return nil, errors.New("apns private key must be an ECDSA P-256 key")
		}
		return ec, nil
	}
	if ec, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		if ec.Curve != elliptic.P256() {
			return nil, errors.New("apns private key must be an ECDSA P-256 key")
		}
		return ec, nil
	}
	return nil, errors.New("unable to parse apns private key (expected PKCS#8 .p8 ECDSA P-256)")
}

func (a *APNSRelay) providerJWT(now time.Time) (string, error) {
	a.jwtMu.Lock()
	defer a.jwtMu.Unlock()
	if a.cachedJWT != "" && now.Sub(a.jwtAt) < apnsJWTCacheTTL {
		return a.cachedJWT, nil
	}
	hdrJSON, _ := json.Marshal(struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}{Alg: "ES256", Kid: a.keyID})
	claimsJSON, _ := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}{Iss: a.teamID, Iat: now.Unix()})
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sum := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, a.privateKey, sum[:])
	if err != nil {
		return "", err
	}
	var sig [64]byte
	r.FillBytes(sig[0:32])
	s.FillBytes(sig[32:64])
	jwt := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig[:])
	a.cachedJWT = jwt
	a.jwtAt = now
	return jwt, nil
}

func (a *APNSRelay) authorize(r *http.Request) bool {
	if a.authToken == "" {
		return true
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	return subtle.ConstantTimeCompare([]byte(got), []byte(a.authToken)) == 1
}

// ServeHTTP handles POST /v1/apns/live-activity requests.
func (a *APNSRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPNSJSON(w, http.StatusMethodNotAllowed, APNSLiveActivityResponse{OK: false, Reason: "method_not_allowed"})
		return
	}
	if !a.authorize(r) {
		writeAPNSJSON(w, http.StatusUnauthorized, APNSLiveActivityResponse{OK: false, Reason: "unauthorized"})
		return
	}
	now := a.nowFn()
	if !a.ipLimiter.Allow(clientIPKey(r), now) {
		writeAPNSJSON(w, http.StatusTooManyRequests, APNSLiveActivityResponse{OK: false, Reason: "rate_limited_ip"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, apnsMaxRequestBytes)
	var req APNSLiveActivityRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeAPNSJSON(w, http.StatusBadRequest, APNSLiveActivityResponse{OK: false, Reason: "invalid_json"})
		return
	}

	tokenHex, env, apnsBody, priority, expiration, err := a.buildAndValidateAPNSPayload(&req, now)
	if err != nil {
		writeAPNSJSON(w, http.StatusBadRequest, APNSLiveActivityResponse{OK: false, Reason: err.Error()})
		return
	}
	if !a.tokenLimiter.Allow(tokenHex, now) {
		writeAPNSJSON(w, http.StatusTooManyRequests, APNSLiveActivityResponse{OK: false, Reason: "rate_limited_token"})
		return
	}

	resp, statusCode := a.forwardWithExpiration(r.Context(), tokenHex, env, apnsBody, priority, expiration, now)
	writeAPNSJSON(w, statusCode, resp)
}

func (a *APNSRelay) buildAndValidateAPNSPayload(req *APNSLiveActivityRequest, now time.Time) (string, string, []byte, int, int64, error) {
	token := strings.ToLower(strings.TrimSpace(req.Token))
	if !isValidHexToken(token) {
		return "", "", nil, 0, 0, errors.New("invalid_token")
	}
	env := strings.ToLower(strings.TrimSpace(req.Environment))
	if env == "" {
		env = "production"
	}
	switch env {
	case "production":
	case "sandbox":
		if !a.allowSandbox {
			return "", "", nil, 0, 0, errors.New("sandbox_disabled")
		}
	default:
		return "", "", nil, 0, 0, errors.New("invalid_environment")
	}

	event := strings.ToLower(strings.TrimSpace(req.Event))
	switch event {
	case "start", "update", "end":
	default:
		return "", "", nil, 0, 0, errors.New("invalid_event")
	}

	state, err := sanitizeAPNSContentState(req.ContentState)
	if err != nil {
		return "", "", nil, 0, 0, err
	}

	ts := req.Timestamp
	if ts <= 0 {
		ts = now.Unix()
	}
	aps := map[string]any{
		"timestamp":     ts,
		"event":         event,
		"content-state": state,
	}
	if event != "end" && req.StaleDate > 0 {
		aps["stale-date"] = req.StaleDate
	}
	if event == "end" && req.DismissalDate > 0 {
		aps["dismissal-date"] = req.DismissalDate
	}
	if event == "start" {
		attrType := strings.TrimSpace(req.AttributesType)
		if attrType == "" {
			attrType = "KongAgentActivityAttributes"
		}
		if attrType != "KongAgentActivityAttributes" {
			return "", "", nil, 0, 0, errors.New("unsupported_attributes_type")
		}
		label := "Kong"
		if req.Attributes != nil && strings.TrimSpace(req.Attributes["label"]) != "" {
			label = truncateRunes(strings.TrimSpace(req.Attributes["label"]), 32)
		}
		aps["attributes-type"] = attrType
		aps["attributes"] = map[string]string{"label": label}
		if req.Alert != nil && (strings.TrimSpace(req.Alert.Title) != "" || strings.TrimSpace(req.Alert.Body) != "") {
			aps["alert"] = map[string]string{
				"title": truncateRunes(strings.TrimSpace(req.Alert.Title), 96),
				"body":  truncateRunes(strings.TrimSpace(req.Alert.Body), 180),
			}
		}
	}

	body, err := json.Marshal(map[string]any{"aps": aps})
	if err != nil {
		return "", "", nil, 0, 0, errors.New("marshal_failed")
	}
	if len(body) > apnsMaxPayloadBytes {
		return "", "", nil, 0, 0, errors.New("payload_too_large")
	}

	priority := 10
	if req.Priority == 5 {
		priority = 5
	}
	// Use a bounded store-and-forward expiration window instead of 0 so APNs does
	// not drop updates when the iPhone is briefly asleep or switching networks.
	// ActivityKit uses aps.timestamp to ignore out-of-order stale payloads.
	expiration := ts + apnsUpdateExpirationSeconds
	if event == "end" {
		expiration = ts + apnsEndExpirationSeconds
	} else if req.StaleDate > ts && req.StaleDate < expiration {
		expiration = req.StaleDate
	}
	return token, env, body, priority, expiration, nil
}

// Forward signs a fresh/cached ES256 provider JWT and delivers the Live Activity payload to Apple APNs.
func (a *APNSRelay) Forward(ctx context.Context, tokenHex, env string, body []byte, priority int, now time.Time) (APNSLiveActivityResponse, int) {
	return a.forwardWithExpiration(ctx, tokenHex, env, body, priority, now.Unix()+apnsUpdateExpirationSeconds, now)
}

func (a *APNSRelay) forwardWithExpiration(ctx context.Context, tokenHex, env string, body []byte, priority int, expiration int64, now time.Time) (APNSLiveActivityResponse, int) {
	jwt, err := a.providerJWT(now)
	if err != nil {
		a.logger.Printf("apns relay jwt error: %v", err)
		return APNSLiveActivityResponse{OK: false, Reason: "jwt_sign_failed"}, http.StatusInternalServerError
	}
	baseURL := a.prodBaseURL
	if env == "sandbox" {
		baseURL = a.sandboxBaseURL
	}
	endpoint := baseURL + "/3/device/" + tokenHex
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return APNSLiveActivityResponse{OK: false, Reason: "request_build_failed"}, http.StatusInternalServerError
	}
	if expiration < 0 {
		expiration = 0
	}
	httpReq.Header.Set("authorization", "bearer "+jwt)
	httpReq.Header.Set("apns-push-type", "liveactivity")
	httpReq.Header.Set("apns-topic", a.topic)
	httpReq.Header.Set("apns-priority", fmt.Sprintf("%d", priority))
	httpReq.Header.Set("apns-expiration", fmt.Sprintf("%d", expiration))
	httpReq.Header.Set("content-type", "application/json")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		a.logger.Printf("apns upstream error: %v", err)
		return APNSLiveActivityResponse{OK: false, Reason: "apns_upstream_unreachable"}, http.StatusBadGateway
	}
	defer resp.Body.Close()

	apnsID := strings.TrimSpace(resp.Header.Get("apns-id"))
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusOK {
		return APNSLiveActivityResponse{
			OK:         true,
			APNSID:     apnsID,
			APNSStatus: resp.StatusCode,
		}, http.StatusOK
	}

	var appleErr struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(rawResp, &appleErr)
	reason := strings.TrimSpace(appleErr.Reason)
	if reason == "" {
		reason = fmt.Sprintf("apns_status_%d", resp.StatusCode)
	}
	unregistered := resp.StatusCode == http.StatusGone ||
		reason == "Unregistered" ||
		reason == "BadDeviceToken" ||
		reason == "DeviceTokenNotForTopic"
	outStatus := http.StatusBadGateway
	if unregistered {
		outStatus = http.StatusGone
	} else if resp.StatusCode == http.StatusTooManyRequests {
		outStatus = http.StatusTooManyRequests
	} else if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		outStatus = http.StatusBadRequest
	}
	return APNSLiveActivityResponse{
		OK:           false,
		APNSID:       apnsID,
		APNSStatus:   resp.StatusCode,
		Reason:       reason,
		Unregistered: unregistered,
	}, outStatus
}

func sanitizeAPNSContentState(in APNSLiveActivityContentState) (APNSLiveActivityContentState, error) {
	if !isAllowedAPNSPhase(in.Phase) {
		return APNSLiveActivityContentState{}, errors.New("invalid_phase")
	}
	if !isAllowedKongDeepLink(in.DeepLink) {
		return APNSLiveActivityContentState{}, errors.New("invalid_deep_link")
	}
	out := APNSLiveActivityContentState{
		ActiveCount:    max(0, in.ActiveCount),
		AttentionCount: max(0, in.AttentionCount),
		Phase:          in.Phase,
		Headline:       truncateRunes(strings.TrimSpace(in.Headline), 120),
		Subtitle:       truncateRunes(strings.TrimSpace(in.Subtitle), 160),
		SessionID:      truncateRunes(strings.TrimSpace(in.SessionID), 128),
		DeepLink:       strings.TrimSpace(in.DeepLink),
		StartedAtUnix:  max(int64(0), in.StartedAtUnix),
		UpdatedAtUnix:  max(int64(0), in.UpdatedAtUnix),
		HeaderTitle:    truncateRunes(strings.TrimSpace(in.HeaderTitle), 64),
		AttentionLabel: truncateRunes(strings.TrimSpace(in.AttentionLabel), 48),
		CompactLabel:   truncateRunes(strings.TrimSpace(in.CompactLabel), 32),
		StaleLabel:     truncateRunes(strings.TrimSpace(in.StaleLabel), 48),
		DoneLabel:      truncateRunes(strings.TrimSpace(in.DoneLabel), 32),
		Rows:           make([]APNSLiveActivityRow, 0, min(len(in.Rows), apnsMaxRows)),
	}
	for i, row := range in.Rows {
		if i >= apnsMaxRows {
			break
		}
		if !isAllowedAPNSPhase(row.Phase) {
			return APNSLiveActivityContentState{}, errors.New("invalid_row_phase")
		}
		if !isAllowedKongDeepLink(row.DeepLink) {
			return APNSLiveActivityContentState{}, errors.New("invalid_row_deep_link")
		}
		out.Rows = append(out.Rows, APNSLiveActivityRow{
			SessionID:   truncateRunes(strings.TrimSpace(row.SessionID), 128),
			Title:       truncateRunes(strings.TrimSpace(row.Title), 96),
			Project:     truncateRunes(strings.TrimSpace(row.Project), 48),
			Phase:       row.Phase,
			StatusLabel: truncateRunes(strings.TrimSpace(row.StatusLabel), 32),
			DeepLink:    strings.TrimSpace(row.DeepLink),
		})
	}
	return out, nil
}

func isAllowedAPNSPhase(phase string) bool {
	switch phase {
	case "waiting_for_approval", "waiting_for_input", "failed", "running", "completed", "idle":
		return true
	default:
		return false
	}
}

func isAllowedKongDeepLink(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	if len(s) > 256 || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	return strings.HasPrefix(s, "kong://session/") || strings.HasPrefix(s, "kong://thread/")
}

func isValidHexToken(tok string) bool {
	if len(tok) < 64 || len(tok) > 512 || len(tok)%2 != 0 {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen-1]) + "…"
}

func clientIPKey(r *http.Request) string {
	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		return cf
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if first, _, _ := strings.Cut(xff, ","); strings.TrimSpace(first) != "" {
			return strings.TrimSpace(first)
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func writeAPNSJSON(w http.ResponseWriter, status int, v APNSLiveActivityResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
