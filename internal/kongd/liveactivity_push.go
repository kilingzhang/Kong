//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/relay"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	liveActivityMaxRows           = 5
	liveActivityDebounceWindow    = 800 * time.Millisecond
	liveActivityStaleTTLSeconds   = 1800
	liveActivityStaleRefreshSec   = 900
	liveActivityRemoteStartTTLSec = 8 * 3600
	liveActivityDismissDelaySec   = 8
)

var defaultLiveActivityRetryBackoffs = []time.Duration{
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
	60 * time.Second,
}

type liveActivityDeviceRecord struct {
	DeviceID              string `json:"device_id"`
	ActivityID            string `json:"activity_id,omitempty"`
	PushToken             string `json:"push_token,omitempty"`
	PushToStartToken      string `json:"push_to_start_token,omitempty"`
	AlertToken            string `json:"alert_token,omitempty"`
	Environment           string `json:"environment,omitempty"`
	Locale                string `json:"locale,omitempty"`
	RelayURL              string `json:"relay_url,omitempty"`
	RelayToken            string `json:"relay_token,omitempty"`
	ServerID              string `json:"server_id,omitempty"`
	HostLabel             string `json:"host_label,omitempty"`
	MultiHost             bool   `json:"multi_host,omitempty"`
	UpdatedAtUnix         int64  `json:"updated_at_unix"`
	RemoteStartSentAtUnix int64  `json:"remote_start_sent_at_unix,omitempty"`

	// Ephemeral runtime dirty-check and retry state (not persisted).
	lastContentHash      string
	lastFailedHash       string
	lastUpdatePushUnix   int64
	hadActiveOrAttention bool
	ending               bool
	lastHeadline         string
	lastSessionID        string
	lastDeepLink         string
	lastPhase            string
	retryAttempt         int
	nextRetryAt          time.Time
}

// hasToken reports whether anything can still be pushed to the device.
func (rec *liveActivityDeviceRecord) hasToken() bool {
	return rec.PushToken != "" || rec.PushToStartToken != "" || rec.AlertToken != ""
}

type liveActivityPusher struct {
	server        *Server
	client        *http.Client
	nowFn         func() time.Time
	retryBackoffs []time.Duration

	mu            sync.Mutex
	closed        bool
	devices       map[string]*liveActivityDeviceRecord
	lastSnap      agentproto.IndexSnapshot
	hasSnap       bool
	debounceTimer *time.Timer
	retryTimer    *time.Timer
	retryTimerAt  time.Time
	pushCtx       context.Context
	pushCancel    context.CancelFunc
	lastPushAt    int64
	lastPushErr   string
}

func newLiveActivityPusher(s *Server) *liveActivityPusher {
	ctx, cancel := context.WithCancel(context.Background())
	p := &liveActivityPusher{
		server:        s,
		client:        &http.Client{Timeout: 12 * time.Second},
		nowFn:         time.Now,
		retryBackoffs: defaultLiveActivityRetryBackoffs,
		devices:       make(map[string]*liveActivityDeviceRecord),
		pushCtx:       ctx,
		pushCancel:    cancel,
	}
	p.loadLocked()
	return p
}

func (p *liveActivityPusher) openDB() (*kongdb.DB, bool) {
	if p == nil || p.server == nil {
		return nil, false
	}
	if p.server.db != nil {
		return p.server.db.Clone(), true
	}
	if strings.TrimSpace(p.server.cfg.StateDir) == "" {
		return nil, false
	}
	db, err := kongdb.OpenStateDir(p.server.cfg.StateDir)
	if err != nil {
		return nil, false
	}
	return db, true
}

func (p *liveActivityPusher) loadLocked() {
	db, ok := p.openDB()
	if !ok {
		return
	}
	defer func() { _ = db.Close() }()
	rows, err := db.ListLiveActivityDevices()
	if err != nil {
		return
	}
	for _, r := range rows {
		var rec liveActivityDeviceRecord
		if json.Unmarshal([]byte(r.DataJSON), &rec) != nil {
			continue
		}
		if strings.TrimSpace(rec.DeviceID) == "" {
			rec.DeviceID = strings.TrimSpace(r.DeviceID)
		}
		if rec.DeviceID == "" || !rec.hasToken() {
			continue
		}
		cp := rec
		p.devices[cp.DeviceID] = &cp
	}
}

func (p *liveActivityPusher) saveLocked() {
	db, ok := p.openDB()
	if !ok {
		return
	}
	defer func() { _ = db.Close() }()
	rows := make([]kongdb.LiveActivityDeviceRow, 0, len(p.devices))
	nowMs := p.nowFn().UnixMilli()
	for _, rec := range p.devices {
		if !rec.hasToken() {
			continue
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			continue
		}
		updMs := rec.UpdatedAtUnix * 1000
		if updMs <= 0 {
			updMs = nowMs
		}
		rows = append(rows, kongdb.LiveActivityDeviceRow{
			DeviceID:    rec.DeviceID,
			DataJSON:    string(raw),
			UpdatedAtMs: updMs,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].DeviceID < rows[j].DeviceID })
	_ = db.ReplaceLiveActivityDevices(rows)
}

func (p *liveActivityPusher) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	if p.debounceTimer != nil {
		p.debounceTimer.Stop()
		p.debounceTimer = nil
	}
	if p.retryTimer != nil {
		p.retryTimer.Stop()
		p.retryTimer = nil
		p.retryTimerAt = time.Time{}
	}
	cancel := p.pushCancel
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Server) registerLiveActivityMethods() {
	s.RegisterMethod("liveactivity.register", func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongrpc.LiveActivityRegisterInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if s.transports.liveActivity == nil {
			return map[string]bool{"ok": true}, nil
		}
		if err := s.transports.liveActivity.Register(in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return map[string]bool{"ok": true}, nil
	})

	s.RegisterMethod("liveactivity.unregister", func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongrpc.LiveActivityUnregisterInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if s.transports.liveActivity != nil {
			s.transports.liveActivity.Unregister(in)
		}
		return map[string]bool{"ok": true}, nil
	})

	s.RegisterMethod("liveactivity.status", func(ctx context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if s.transports.liveActivity == nil {
			return kongrpc.LiveActivityStatusOutput{}, nil
		}
		return s.transports.liveActivity.Status(), nil
	})
}

func normalizeLiveActivityHexToken(raw string) (string, error) {
	tok := strings.ToLower(strings.TrimSpace(raw))
	if tok == "" {
		return "", nil
	}
	if len(tok) < 64 || len(tok) > 512 || len(tok)%2 != 0 {
		return "", fmt.Errorf("invalid push token length")
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", fmt.Errorf("push token must be hex")
		}
	}
	return tok, nil
}

func normalizeAPNSRelayEndpoint(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return ""
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/apns/live-activity"
	}
	return u.String()
}

func (p *liveActivityPusher) Register(in kongrpc.LiveActivityRegisterInput) error {
	deviceID := strings.TrimSpace(in.DeviceID)
	if deviceID == "" || len(deviceID) > 128 {
		return fmt.Errorf("device_id is required")
	}
	pushTok, err := normalizeLiveActivityHexToken(in.PushToken)
	if err != nil {
		return fmt.Errorf("push_token: %w", err)
	}
	startTok, err := normalizeLiveActivityHexToken(in.PushToStartToken)
	if err != nil {
		return fmt.Errorf("push_to_start_token: %w", err)
	}
	alertTok, err := normalizeLiveActivityHexToken(in.AlertToken)
	if err != nil {
		return fmt.Errorf("alert_token: %w", err)
	}
	if pushTok == "" && startTok == "" && alertTok == "" && !in.AlertsOff {
		return fmt.Errorf("push_token, push_to_start_token, or alert_token is required")
	}
	env := strings.ToLower(strings.TrimSpace(in.Environment))
	if env == "" {
		env = "production"
	}
	if env != "production" && env != "sandbox" {
		return fmt.Errorf("environment must be production or sandbox")
	}
	relayURL := normalizeAPNSRelayEndpoint(in.RelayURL)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	rec := p.devices[deviceID]
	if rec == nil {
		rec = &liveActivityDeviceRecord{DeviceID: deviceID}
		p.devices[deviceID] = rec
	}
	if pushTok != "" {
		if rec.PushToken != pushTok {
			rec.lastContentHash = ""
			rec.lastFailedHash = ""
			rec.lastUpdatePushUnix = 0
			rec.retryAttempt = 0
			rec.nextRetryAt = time.Time{}
			rec.ending = false
		}
		rec.PushToken = pushTok
		rec.ActivityID = strings.TrimSpace(in.ActivityID)
		rec.RemoteStartSentAtUnix = 0
	}
	if startTok != "" {
		if rec.PushToStartToken != startTok {
			rec.RemoteStartSentAtUnix = 0
			rec.retryAttempt = 0
			rec.nextRetryAt = time.Time{}
		}
		rec.PushToStartToken = startTok
	}
	if alertTok != "" || in.AlertsOff {
		rec.AlertToken = alertTok
	}
	rec.Environment = env
	if loc := strings.TrimSpace(in.Locale); loc != "" {
		if rec.Locale != loc {
			rec.lastContentHash = ""
		}
		rec.Locale = loc
	}
	if relayURL != "" {
		rec.RelayURL = relayURL
	}
	if tok := strings.TrimSpace(in.RelayToken); tok != "" {
		rec.RelayToken = tok
	}
	if srvID := strings.TrimSpace(in.ServerID); srvID != "" {
		if rec.ServerID != srvID {
			rec.lastContentHash = ""
		}
		rec.ServerID = srvID
	}
	if lbl := strings.TrimSpace(in.HostLabel); lbl != "" {
		if rec.HostLabel != lbl {
			rec.lastContentHash = ""
		}
		rec.HostLabel = lbl
	}
	if rec.MultiHost != in.MultiHost {
		rec.MultiHost = in.MultiHost
		rec.lastContentHash = ""
	}
	rec.UpdatedAtUnix = p.nowFn().Unix()
	if !rec.hasToken() {
		delete(p.devices, deviceID)
	}
	p.saveLocked()
	hasSnap := p.hasSnap
	p.mu.Unlock()

	if !hasSnap && p.server.agent != nil {
		p.NotifyIndex(p.server.agent.ActiveIndex())
	} else {
		p.scheduleLockedCheck(false)
	}
	return nil
}

func (p *liveActivityPusher) Unregister(in kongrpc.LiveActivityUnregisterInput) {
	deviceID := strings.TrimSpace(in.DeviceID)
	if deviceID == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	rec := p.devices[deviceID]
	if rec == nil {
		return
	}
	actID := strings.TrimSpace(in.ActivityID)
	if actID == "" || rec.ActivityID == "" || rec.ActivityID == actID {
		rec.PushToken = ""
		rec.ActivityID = ""
		rec.RemoteStartSentAtUnix = 0
		rec.lastUpdatePushUnix = 0
		rec.lastContentHash = ""
		rec.lastFailedHash = ""
		rec.hadActiveOrAttention = false
		rec.lastPhase = ""
		rec.ending = false
		rec.retryAttempt = 0
		rec.nextRetryAt = time.Time{}
	}
	if in.ClearStartToken {
		rec.PushToStartToken = ""
		rec.RemoteStartSentAtUnix = 0
	}
	if !rec.hasToken() {
		delete(p.devices, deviceID)
	}
	p.saveLocked()
}

func (p *liveActivityPusher) resolveRelayLocked(rec *liveActivityDeviceRecord) (string, string) {
	if envURL := normalizeAPNSRelayEndpoint(os.Getenv("KONG_APNS_RELAY_URL")); envURL != "" {
		return envURL, strings.TrimSpace(os.Getenv("KONG_APNS_RELAY_TOKEN"))
	}
	p.server.mu.Lock()
	srvURL := normalizeAPNSRelayEndpoint(p.server.settings.APNSRelayURL)
	srvTok := strings.TrimSpace(p.server.settings.APNSRelayToken)
	p.server.mu.Unlock()
	if srvURL != "" {
		return srvURL, srvTok
	}
	if rec != nil && rec.RelayURL != "" {
		return rec.RelayURL, rec.RelayToken
	}
	return normalizeAPNSRelayEndpoint(kongrpc.DefaultAPNSRelayURL), ""
}

func (p *liveActivityPusher) Status() kongrpc.LiveActivityStatusOutput {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := kongrpc.LiveActivityStatusOutput{
		RegisteredDevices: len(p.devices),
		LastPushAtUnix:    p.lastPushAt,
		LastPushError:     p.lastPushErr,
	}
	var sampleRec *liveActivityDeviceRecord
	for _, rec := range p.devices {
		if sampleRec == nil {
			sampleRec = rec
		}
		if rec.PushToken != "" {
			out.ActiveActivityTokens++
		}
		if rec.PushToStartToken != "" {
			out.StartTokens++
		}
	}
	relayURL, _ := p.resolveRelayLocked(sampleRec)
	out.RelayURL = relayURL
	out.RelayConfigured = relayURL != ""
	return out
}

// NotifyIndex updates the cached agent index snapshot and schedules an
// event-driven push check (0 work when no devices are registered).
func (p *liveActivityPusher) NotifyIndex(snap agentproto.IndexSnapshot) {
	if p == nil {
		return
	}
	p.mu.Lock()
	accepted := p.rememberIndexLocked(snap)
	noDevices := len(p.devices) == 0 || p.closed
	p.mu.Unlock()
	if accepted && !noDevices {
		p.scheduleLockedCheck(false)
	}
}

func (p *liveActivityPusher) rememberIndexLocked(snap agentproto.IndexSnapshot) bool {
	if snap.Revision > 0 && snap.Revision < p.lastSnap.Revision {
		return false
	}
	p.lastSnap = agentproto.IndexSnapshot{Revision: snap.Revision, Projects: snap.Projects, Sessions: snap.Sessions}
	p.hasSnap = true
	return true
}

// NotifySessionEvent reacts only to high-level lifecycle transitions (never
// token-by-token stream deltas) so idle and streaming CPU overhead stay minimal.
func (p *liveActivityPusher) NotifySessionEvent(ev agentproto.SessionEvent) {
	if p == nil {
		return
	}
	immediate := false
	switch ev.Type {
	case "request_opened", "request_created", "request_resolved", "turn_completed", "turn_failed", "turn_interrupted":
		immediate = true
	case "turn_started", "session_status_changed":
		immediate = false
	default:
		return
	}
	p.mu.Lock()
	noDevices := len(p.devices) == 0 || p.closed
	p.mu.Unlock()
	if noDevices {
		return
	}
	if p.server.agent != nil {
		snap := p.server.agent.ActiveIndex()
		p.mu.Lock()
		p.rememberIndexLocked(snap)
		p.mu.Unlock()
	}
	p.scheduleLockedCheck(immediate)
}

func (p *liveActivityPusher) scheduleLockedCheck(immediate bool) {
	p.mu.Lock()
	if p.closed || len(p.devices) == 0 {
		p.mu.Unlock()
		return
	}
	if immediate {
		if p.debounceTimer != nil {
			p.debounceTimer.Stop()
			p.debounceTimer = nil
		}
		p.mu.Unlock()
		go p.flush()
		return
	}
	if p.debounceTimer != nil {
		p.mu.Unlock()
		return
	}
	p.debounceTimer = time.AfterFunc(liveActivityDebounceWindow, func() {
		p.mu.Lock()
		p.debounceTimer = nil
		closed := p.closed
		p.mu.Unlock()
		if !closed {
			p.flush()
		}
	})
	p.mu.Unlock()
}

type liveActivityDispatchJob struct {
	deviceID     string
	tokenKind    string // "update" | "start"
	contentHash  string
	isCompletion bool
	relayURL     string
	relayTok     string
	req          relay.APNSLiveActivityRequest
}
