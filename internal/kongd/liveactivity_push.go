//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongd/relay"
	"kong/internal/kongdb"
)

const (
	liveActivityMaxRows         = 5
	liveActivityDebounceWindow  = 800 * time.Millisecond
	liveActivityStaleTTLSeconds = 1800
	liveActivityDismissDelaySec = 8
)

var defaultLiveActivityRetryBackoffs = []time.Duration{
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
	60 * time.Second,
}

type liveActivityDeviceRecord struct {
	DeviceID         string `json:"device_id"`
	ActivityID       string `json:"activity_id,omitempty"`
	PushToken        string `json:"push_token,omitempty"`
	PushToStartToken string `json:"push_to_start_token,omitempty"`
	Environment      string `json:"environment,omitempty"`
	Locale           string `json:"locale,omitempty"`
	RelayURL         string `json:"relay_url,omitempty"`
	RelayToken       string `json:"relay_token,omitempty"`
	ServerID         string `json:"server_id,omitempty"`
	HostLabel        string `json:"host_label,omitempty"`
	MultiHost        bool   `json:"multi_host,omitempty"`
	UpdatedAtUnix    int64  `json:"updated_at_unix"`

	// Ephemeral runtime dirty-check and retry state (not persisted).
	lastContentHash      string
	lastFailedHash       string
	hadActiveOrAttention bool
	ending               bool
	lastHeadline         string
	lastSessionID        string
	lastDeepLink         string
	remoteStartSent      bool
	retryAttempt         int
	nextRetryAt          time.Time
}

type liveActivityPusher struct {
	server        *Server
	client        *http.Client
	nowFn         func() time.Time
	retryBackoffs []time.Duration

	mu            sync.Mutex
	closed        bool
	devices       map[string]*liveActivityDeviceRecord
	lastSnap      agentsvc.IndexSnapshot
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
		if rec.DeviceID == "" || (rec.PushToken == "" && rec.PushToStartToken == "") {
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
		if rec.PushToken == "" && rec.PushToStartToken == "" {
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
	s.RegisterMethod("liveactivity.register", "Register an iOS device's ActivityKit push tokens for remote Live Activity updates.", false, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in LiveActivityRegisterInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if s.liveActivity == nil {
			return map[string]bool{"ok": true}, nil
		}
		if err := s.liveActivity.Register(in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return map[string]bool{"ok": true}, nil
	})

	s.RegisterMethod("liveactivity.unregister", "Clear an ended Live Activity token or remove a device from APNs push updates.", false, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in LiveActivityUnregisterInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if s.liveActivity != nil {
			s.liveActivity.Unregister(in)
		}
		return map[string]bool{"ok": true}, nil
	})

	s.RegisterMethod("liveactivity.status", "Inspect registered Live Activity push devices and APNs relay delivery status.", false, func(ctx context.Context, _ Principal, _ json.RawMessage) (any, *APIError) {
		if s.liveActivity == nil {
			return LiveActivityStatusOutput{}, nil
		}
		return s.liveActivity.Status(), nil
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

func (p *liveActivityPusher) Register(in LiveActivityRegisterInput) error {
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
	if pushTok == "" && startTok == "" {
		return fmt.Errorf("push_token or push_to_start_token is required")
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
			rec.retryAttempt = 0
			rec.nextRetryAt = time.Time{}
			rec.ending = false
		}
		rec.PushToken = pushTok
		rec.ActivityID = strings.TrimSpace(in.ActivityID)
		rec.remoteStartSent = false
	}
	if startTok != "" {
		if rec.PushToStartToken != startTok {
			rec.remoteStartSent = false
			rec.retryAttempt = 0
			rec.nextRetryAt = time.Time{}
		}
		rec.PushToStartToken = startTok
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
	p.saveLocked()
	hasSnap := p.hasSnap
	p.mu.Unlock()

	if !hasSnap && p.server.agent != nil {
		p.NotifyIndex(p.server.agent.Index())
	} else {
		p.scheduleLockedCheck(false)
	}
	return nil
}

func (p *liveActivityPusher) Unregister(in LiveActivityUnregisterInput) {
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
		rec.lastContentHash = ""
		rec.lastFailedHash = ""
		rec.hadActiveOrAttention = false
		rec.ending = false
		rec.retryAttempt = 0
		rec.nextRetryAt = time.Time{}
	}
	if in.ClearStartToken {
		rec.PushToStartToken = ""
		rec.remoteStartSent = false
	}
	if rec.PushToken == "" && rec.PushToStartToken == "" {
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
	return normalizeAPNSRelayEndpoint(DefaultAPNSRelayURL), ""
}

func (p *liveActivityPusher) Status() LiveActivityStatusOutput {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := LiveActivityStatusOutput{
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
func (p *liveActivityPusher) NotifyIndex(snap agentsvc.IndexSnapshot) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.lastSnap = snap
	p.hasSnap = true
	noDevices := len(p.devices) == 0 || p.closed
	p.mu.Unlock()
	if noDevices {
		return
	}
	p.scheduleLockedCheck(false)
}

// NotifySessionEvent reacts only to high-level lifecycle transitions (never
// token-by-token stream deltas) so idle and streaming CPU overhead stay minimal.
func (p *liveActivityPusher) NotifySessionEvent(ev agentsvc.SessionEvent) {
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
		snap := p.server.agent.Index()
		p.mu.Lock()
		p.lastSnap = snap
		p.hasSnap = true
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

func (p *liveActivityPusher) flush() {
	p.mu.Lock()
	if p.closed || len(p.devices) == 0 || !p.hasSnap {
		p.mu.Unlock()
		return
	}
	snap := p.lastSnap
	now := p.nowFn()
	var (
		jobs          []liveActivityDispatchJob
		nextRetryWait time.Duration
	)

	for _, rec := range p.devices {
		relayURL, relayTok := p.resolveRelayLocked(rec)
		if relayURL == "" {
			continue
		}
		state, hasActive := p.computeContentState(snap, rec, now)
		hash := hashContentState(state)

		if !rec.nextRetryAt.IsZero() && now.Before(rec.nextRetryAt) {
			if rec.lastFailedHash == hash {
				wait := rec.nextRetryAt.Sub(now)
				if nextRetryWait == 0 || wait < nextRetryWait {
					nextRetryWait = wait
				}
				continue
			}
			// State changed since the failed attempt; clear backoff and try immediately.
			rec.nextRetryAt = time.Time{}
			rec.retryAttempt = 0
			rec.lastFailedHash = ""
		}

		if !hasActive {
			rec.remoteStartSent = false
			if rec.PushToken != "" && rec.hadActiveOrAttention && !rec.ending {
				if rec.lastContentHash == hash {
					continue
				}
				rec.lastContentHash = hash
				rec.ending = true
				if rec.MultiHost {
					// In multi-host setups, keep the shared Live Activity alive so
					// other hosts with active sessions are not dismissed; push a
					// completed snapshot for this host instead of event="end".
					jobs = append(jobs, liveActivityDispatchJob{
						deviceID:     rec.DeviceID,
						tokenKind:    "update",
						contentHash:  hash,
						isCompletion: true,
						relayURL:     relayURL,
						relayTok:     relayTok,
						req: relay.APNSLiveActivityRequest{
							Token:        rec.PushToken,
							Environment:  rec.Environment,
							Event:        "update",
							Timestamp:    now.Unix(),
							StaleDate:    now.Unix() + liveActivityStaleTTLSeconds,
							Priority:     10,
							ContentState: state,
						},
					})
				} else {
					// Single-host mode: transition cleanly to completed and end the remote Live Activity.
					// Keep PushToken until APNs confirms HTTP 200 (or 410) so transient failures can retry.
					jobs = append(jobs, liveActivityDispatchJob{
						deviceID:     rec.DeviceID,
						tokenKind:    "update",
						contentHash:  hash,
						isCompletion: true,
						relayURL:     relayURL,
						relayTok:     relayTok,
						req: relay.APNSLiveActivityRequest{
							Token:         rec.PushToken,
							Environment:   rec.Environment,
							Event:         "end",
							Timestamp:     now.Unix(),
							DismissalDate: now.Unix() + liveActivityDismissDelaySec,
							Priority:      10,
							ContentState:  state,
						},
					})
				}
			}
			continue
		}

		rec.ending = false
		if rec.PushToken != "" {
			if rec.lastContentHash == hash {
				continue
			}
			rec.lastContentHash = hash
			rec.hadActiveOrAttention = true
			rec.lastHeadline = state.Headline
			rec.lastSessionID = state.SessionID
			rec.lastDeepLink = state.DeepLink
			jobs = append(jobs, liveActivityDispatchJob{
				deviceID:    rec.DeviceID,
				tokenKind:   "update",
				contentHash: hash,
				relayURL:    relayURL,
				relayTok:    relayTok,
				req: relay.APNSLiveActivityRequest{
					Token:        rec.PushToken,
					Environment:  rec.Environment,
					Event:        "update",
					Timestamp:    now.Unix(),
					StaleDate:    now.Unix() + liveActivityStaleTTLSeconds,
					Priority:     10,
					ContentState: state,
				},
			})
			continue
		}

		if rec.PushToStartToken != "" && !rec.remoteStartSent {
			rec.remoteStartSent = true
			rec.lastContentHash = hash
			rec.hadActiveOrAttention = true
			rec.lastHeadline = state.Headline
			rec.lastSessionID = state.SessionID
			rec.lastDeepLink = state.DeepLink
			jobs = append(jobs, liveActivityDispatchJob{
				deviceID:    rec.DeviceID,
				tokenKind:   "start",
				contentHash: hash,
				relayURL:    relayURL,
				relayTok:    relayTok,
				req: relay.APNSLiveActivityRequest{
					Token:          rec.PushToStartToken,
					Environment:    rec.Environment,
					Event:          "start",
					Timestamp:      now.Unix(),
					StaleDate:      now.Unix() + liveActivityStaleTTLSeconds,
					Priority:       10,
					AttributesType: "KongAgentActivityAttributes",
					Attributes:     map[string]string{"label": "Kong"},
					Alert: &relay.APNSLiveActivityAlert{
						Title: state.Headline,
						Body:  state.Subtitle,
					},
					ContentState: state,
				},
			})
		}
	}
	if nextRetryWait > 0 {
		p.scheduleRetryLocked(nextRetryWait)
	}
	ctx := p.pushCtx
	p.mu.Unlock()

	for _, job := range jobs {
		p.dispatchJob(ctx, job)
	}
}

func (p *liveActivityPusher) dispatchJob(ctx context.Context, job liveActivityDispatchJob) {
	body, err := json.Marshal(job.req)
	if err != nil {
		p.handleJobFailure(job, false)
		return
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, job.relayURL, bytes.NewReader(body))
	if err != nil {
		p.handleJobFailure(job, false)
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if job.relayTok != "" {
		httpReq.Header.Set("Authorization", "Bearer "+job.relayTok)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		p.handleJobFailure(job, ctx.Err() == nil)
		p.recordPushOutcome("", err.Error())
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var out relay.APNSLiveActivityResponse
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode == http.StatusOK && out.OK {
		p.handleJobSuccess(job)
		p.recordPushOutcome(out.APNSID, "")
		return
	}
	if resp.StatusCode == http.StatusGone || out.Unregistered {
		p.evictDeadToken(job.deviceID, job.tokenKind, job.req.Token)
	} else {
		retryable := resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode == http.StatusRequestTimeout ||
			resp.StatusCode >= 500
		p.handleJobFailure(job, retryable)
	}
	errMsg := out.Reason
	if errMsg == "" {
		errMsg = fmt.Sprintf("relay_status_%d", resp.StatusCode)
	}
	p.recordPushOutcome("", errMsg)
}

func (p *liveActivityPusher) handleJobSuccess(job liveActivityDispatchJob) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rec := p.devices[job.deviceID]
	if rec == nil {
		return
	}
	rec.retryAttempt = 0
	rec.nextRetryAt = time.Time{}
	rec.lastFailedHash = ""
	if job.isCompletion && rec.ending && rec.lastContentHash == job.contentHash {
		rec.ending = false
		rec.hadActiveOrAttention = false
		if job.req.Event == "end" && rec.PushToken == job.req.Token {
			// Clear ended activity token; keep PushToStartToken for future sessions.
			rec.PushToken = ""
			rec.ActivityID = ""
			p.saveLocked()
		}
	}
}

func (p *liveActivityPusher) handleJobFailure(job liveActivityDispatchJob, retryable bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	rec := p.devices[job.deviceID]
	if rec == nil {
		return
	}
	if rec.lastContentHash == job.contentHash {
		rec.lastContentHash = ""
	}
	if job.tokenKind == "start" && rec.PushToStartToken == job.req.Token {
		rec.remoteStartSent = false
	}
	if job.isCompletion {
		rec.ending = false
	}
	if !retryable {
		rec.retryAttempt = 0
		rec.nextRetryAt = time.Time{}
		rec.lastFailedHash = ""
		return
	}
	backoffs := p.retryBackoffs
	if len(backoffs) == 0 {
		backoffs = defaultLiveActivityRetryBackoffs
	}
	rec.lastFailedHash = job.contentHash
	if rec.retryAttempt >= len(backoffs) {
		// Exhausted bounded retries: drop to 0 background timers until the next
		// real session transition triggers a fresh flush.
		rec.nextRetryAt = time.Time{}
		return
	}
	delay := backoffs[rec.retryAttempt]
	rec.retryAttempt++
	rec.nextRetryAt = p.nowFn().Add(delay)
	p.scheduleRetryLocked(delay)
}

func (p *liveActivityPusher) scheduleRetryLocked(delay time.Duration) {
	if p.closed {
		return
	}
	if delay <= 0 {
		delay = time.Millisecond
	}
	target := p.nowFn().Add(delay)
	if p.retryTimer != nil && !p.retryTimerAt.IsZero() && !target.Before(p.retryTimerAt) {
		return
	}
	if p.retryTimer != nil {
		p.retryTimer.Stop()
	}
	p.retryTimerAt = target
	p.retryTimer = time.AfterFunc(delay, func() {
		p.mu.Lock()
		p.retryTimer = nil
		p.retryTimerAt = time.Time{}
		closed := p.closed
		p.mu.Unlock()
		if !closed {
			p.flush()
		}
	})
}

func (p *liveActivityPusher) recordPushOutcome(_ string, errMsg string) {
	p.mu.Lock()
	p.lastPushAt = p.nowFn().Unix()
	p.lastPushErr = errMsg
	p.mu.Unlock()
}

func (p *liveActivityPusher) evictDeadToken(deviceID, tokenKind, deadToken string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rec := p.devices[deviceID]
	if rec == nil {
		return
	}
	switch tokenKind {
	case "start":
		if rec.PushToStartToken == deadToken {
			rec.PushToStartToken = ""
			rec.remoteStartSent = false
		}
	default:
		if rec.PushToken == deadToken {
			rec.PushToken = ""
			rec.ActivityID = ""
			rec.lastContentHash = ""
			rec.hadActiveOrAttention = false
			rec.ending = false
		}
	}
	rec.retryAttempt = 0
	rec.nextRetryAt = time.Time{}
	rec.lastFailedHash = ""
	if rec.PushToken == "" && rec.PushToStartToken == "" {
		delete(p.devices, deviceID)
	}
	p.saveLocked()
}

func hashContentState(s relay.APNSLiveActivityContentState) string {
	// Exclude UpdatedAtUnix from dirty-check hash so wall-clock ticks don't cause redundant pushes.
	cp := s
	cp.UpdatedAtUnix = 0
	raw, _ := json.Marshal(cp)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type liveActivityStrings struct {
	approvalLong  string
	inputLong     string
	failedLong    string
	running       string
	completed     string
	approvalShort string
	inputShort    string
	failedShort   string
	doneShort     string
	outOfDate     string
	untitled      string
	activeCount   func(n int) string
	needAttention func(n int) string
	othersSuffix  func(n int) string
}

func stringsForLiveActivityLocale(locale string) liveActivityStrings {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "zh") {
		return liveActivityStrings{
			approvalLong:  "等待批准",
			inputLong:     "等待回复",
			failedLong:    "执行失败",
			running:       "正在处理",
			completed:     "已完成",
			approvalShort: "待审批",
			inputShort:    "待回复",
			failedShort:   "失败",
			doneShort:     "完成",
			outOfDate:     "状态已过期",
			untitled:      "未命名会话",
			activeCount:   func(n int) string { return fmt.Sprintf("%d 个活跃会话", n) },
			needAttention: func(n int) string { return fmt.Sprintf("%d 个待处理", n) },
			othersSuffix:  func(n int) string { return fmt.Sprintf("另有 %d 个会话", n) },
		}
	}
	return liveActivityStrings{
		approvalLong:  "Approval needed",
		inputLong:     "Waiting for reply",
		failedLong:    "Turn failed",
		running:       "Working",
		completed:     "Finished",
		approvalShort: "Approval",
		inputShort:    "Reply",
		failedShort:   "Failed",
		doneShort:     "Done",
		outOfDate:     "Out of date",
		untitled:      "Untitled thread",
		activeCount: func(n int) string {
			if n == 1 {
				return "1 active agent"
			}
			return fmt.Sprintf("%d active agents", n)
		},
		needAttention: func(n int) string {
			if n == 1 {
				return "1 needs attention"
			}
			return fmt.Sprintf("%d need attention", n)
		},
		othersSuffix: func(n int) string { return fmt.Sprintf("+%d more", n) },
	}
}

func (p *liveActivityPusher) computeContentState(
	snap agentsvc.IndexSnapshot,
	rec *liveActivityDeviceRecord,
	now time.Time,
) (relay.APNSLiveActivityContentState, bool) {
	str := stringsForLiveActivityLocale(rec.Locale)
	projNames := make(map[string]string, len(snap.Projects))
	for _, pr := range snap.Projects {
		projNames[pr.ID] = strings.TrimSpace(pr.Name)
	}

	type candidate struct {
		sess      agentsvc.Session
		priority  int // 4=approval, 3=input, 2=failed, 1=running
		phase     string
		startedAt int64
	}

	var (
		activeCount    int
		attentionCount int
		cands          []candidate
	)

	for _, sess := range snap.Sessions {
		if sess.ArchivedAt != nil || sess.IsHiddenChild() {
			continue
		}
		hasApproval := sess.PendingApprovalCount > 0
		hasInput := false
		if p.server.agent != nil && (sess.PendingCount > 0 || sess.PendingApprovalCount > 0) {
			for _, req := range p.server.agent.PendingRequests(sess.ID) {
				if req.Kind == "user_input" || req.Kind == "ask_user" {
					hasInput = true
				} else {
					hasApproval = true
				}
			}
		} else if sess.PendingCount > 0 && !hasApproval {
			hasInput = true
		}

		isRunning := sess.Status == "running" || sess.HasActiveWork()
		isFailed := !isRunning && sess.Status == "error"

		if isRunning {
			activeCount++
		}
		if hasApproval || hasInput || isFailed {
			attentionCount++
		}

		var prio int
		var phase string
		switch {
		case hasApproval:
			prio, phase = 4, "waiting_for_approval"
		case hasInput:
			prio, phase = 3, "waiting_for_input"
		case isFailed:
			prio, phase = 2, "failed"
		case isRunning:
			prio, phase = 1, "running"
		default:
			continue
		}

		startSec := int64(0)
		if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			startSec = *sess.TurnStartedAt / 1000
		} else if sess.UpdatedAt > 0 {
			startSec = sess.UpdatedAt / 1000
		}
		cands = append(cands, candidate{sess: sess, priority: prio, phase: phase, startedAt: startSec})
	}

	if len(cands) == 0 {
		headline := rec.lastHeadline
		if headline == "" {
			headline = str.completed
		}
		completedHeader := str.completed
		if rec.MultiHost && rec.HostLabel != "" {
			completedHeader = completedHeader + " · " + rec.HostLabel
		}
		return relay.APNSLiveActivityContentState{
			ActiveCount:    0,
			AttentionCount: 0,
			Phase:          "completed",
			Headline:       headline,
			Subtitle:       str.completed,
			SessionID:      rec.lastSessionID,
			DeepLink:       rec.lastDeepLink,
			UpdatedAtUnix:  now.Unix(),
			HeaderTitle:    completedHeader,
			StaleLabel:     str.outOfDate,
			DoneLabel:      str.doneShort,
			Rows:           []relay.APNSLiveActivityRow{},
		}, false
	}

	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].priority != cands[j].priority {
			return cands[i].priority > cands[j].priority
		}
		if cands[i].sess.UpdatedAt != cands[j].sess.UpdatedAt {
			return cands[i].sess.UpdatedAt > cands[j].sess.UpdatedAt
		}
		return cands[i].sess.ID < cands[j].sess.ID
	})

	shortLabel := func(phase string) string {
		switch phase {
		case "waiting_for_approval":
			return str.approvalShort
		case "waiting_for_input":
			return str.inputShort
		case "failed":
			return str.failedShort
		default:
			return str.running
		}
	}
	longLabel := func(phase string) string {
		switch phase {
		case "waiting_for_approval":
			return str.approvalLong
		case "waiting_for_input":
			return str.inputLong
		case "failed":
			return str.failedLong
		default:
			return str.running
		}
	}

	rowCount := min(len(cands), liveActivityMaxRows)
	rows := make([]relay.APNSLiveActivityRow, 0, rowCount)
	for _, cand := range cands[:rowCount] {
		title := strings.TrimSpace(cand.sess.Title)
		if title == "" {
			title = str.untitled
		}
		deepLinkID := cand.sess.ID
		if rec.ServerID != "" &&
			!strings.EqualFold(rec.ServerID, "local") &&
			!strings.EqualFold(rec.ServerID, "self") &&
			!strings.HasPrefix(deepLinkID, "@") {
			deepLinkID = "@" + rec.ServerID + "/" + deepLinkID
		}
		rows = append(rows, relay.APNSLiveActivityRow{
			SessionID:   cand.sess.ID,
			Title:       title,
			Project:     projNames[cand.sess.ProjectID],
			Phase:       cand.phase,
			StatusLabel: shortLabel(cand.phase),
			DeepLink:    "kong://session/" + url.PathEscape(deepLinkID),
		})
	}

	best := cands[0]
	subtitleParts := []string{longLabel(best.phase)}
	if rows[0].Project != "" {
		subtitleParts = append(subtitleParts, rows[0].Project)
	}
	if other := len(cands) - 1; other > 0 {
		subtitleParts = append(subtitleParts, str.othersSuffix(other))
	}

	attentionLabel := ""
	compactLabel := ""
	if attentionCount > 0 {
		attentionLabel = str.needAttention(attentionCount)
		if attentionCount == 1 {
			compactLabel = shortLabel(best.phase)
		} else {
			compactLabel = strconv.Itoa(attentionCount)
		}
	}

	headerTitle := str.activeCount(len(cands))
	if rec.MultiHost && rec.HostLabel != "" {
		headerTitle = headerTitle + " · " + rec.HostLabel
	}

	return relay.APNSLiveActivityContentState{
		ActiveCount:    activeCount,
		AttentionCount: attentionCount,
		Phase:          best.phase,
		Headline:       rows[0].Title,
		Subtitle:       strings.Join(subtitleParts, " · "),
		SessionID:      best.sess.ID,
		DeepLink:       rows[0].DeepLink,
		StartedAtUnix:  best.startedAt,
		UpdatedAtUnix:  now.Unix(),
		HeaderTitle:    headerTitle,
		AttentionLabel: attentionLabel,
		CompactLabel:   compactLabel,
		StaleLabel:     str.outOfDate,
		DoneLabel:      str.doneShort,
		Rows:           rows,
	}, true
}
