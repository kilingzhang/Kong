package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/liveactivity"
	"kong/locales"
)

const mobileLiveActivityMaxRows = 5

type mobileLiveActivityState struct {
	mu                     sync.Mutex
	initOnce               sync.Once
	started                bool
	backend                liveactivity.Service
	watchCancel            context.CancelFunc
	activeOff              func()
	lastSnap               liveactivity.Snapshot
	hasLastSnap            bool
	hadActiveOrAttention   bool
	deviceID               string
	lastPushToken          liveactivity.PushTokenEvent
	lastStartToken         liveactivity.PushTokenEvent
	syncedByServer         map[string]string        // serverID -> last synced signature
	unsupportedClients     map[string]*kongd.Client // serverID -> client that returned 404 method_not_found
	onPushToken            func(liveactivity.PushTokenEvent)
	testRegisterHook       func(serverID string, in kongd.LiveActivityRegisterInput) error
	testUnregisterHook     func(serverID string, in kongd.LiveActivityUnregisterInput) error
	pendingSessionDeepLink string
}

func (a *app) ensureMobileLiveActivityBackend() liveactivity.Service {
	if a == nil {
		return nil
	}
	a.mobileLiveActivity.mu.Lock()
	b := a.mobileLiveActivity.backend
	a.mobileLiveActivity.mu.Unlock()
	if b != nil {
		return b
	}
	a.mobileLiveActivity.initOnce.Do(func() {
		svc, err := liveactivity.NewService()
		a.mobileLiveActivity.mu.Lock()
		defer a.mobileLiveActivity.mu.Unlock()
		if a.mobileLiveActivity.backend != nil {
			if svc != nil {
				_ = svc.Close()
			}
			return
		}
		if err != nil {
			if !errors.Is(err, errors.ErrUnsupported) {
				a.recordDiag("mobile", "live_activity_init_error", map[string]any{"error": err.Error()})
			}
			return
		}
		a.mobileLiveActivity.backend = svc
	})
	a.mobileLiveActivity.mu.Lock()
	defer a.mobileLiveActivity.mu.Unlock()
	return a.mobileLiveActivity.backend
}

func (a *app) mobileLiveActivityDeviceID() string {
	a.mobileLiveActivity.mu.Lock()
	if a.mobileLiveActivity.deviceID != "" {
		id := a.mobileLiveActivity.deviceID
		a.mobileLiveActivity.mu.Unlock()
		return id
	}
	a.mobileLiveActivity.mu.Unlock()

	path := filepath.Join(a.agentStateDir(), "mobile-liveactivity-device-id")
	var id string
	if raw, err := os.ReadFile(path); err == nil {
		id = strings.TrimSpace(string(raw))
	}
	if id == "" {
		var buf [16]byte
		_, _ = rand.Read(buf[:])
		id = "ios-" + hex.EncodeToString(buf[:])
		if dir := filepath.Dir(path); dir != "" {
			_ = os.MkdirAll(dir, 0o700)
			_ = os.WriteFile(path, []byte(id+"\n"), 0o600)
		}
	}

	a.mobileLiveActivity.mu.Lock()
	if a.mobileLiveActivity.deviceID == "" {
		a.mobileLiveActivity.deviceID = id
	} else {
		id = a.mobileLiveActivity.deviceID
	}
	a.mobileLiveActivity.mu.Unlock()
	return id
}

func (a *app) mobileLiveActivityLocaleTag() string {
	if a == nil {
		return "en"
	}
	lang := strings.ToLower(strings.TrimSpace(a.prefs.Interface.Language))
	if strings.HasPrefix(lang, "zh") {
		return "zh-Hans"
	}
	return "en"
}

func (a *app) startMobileLiveActivityRuntime() {
	if a == nil {
		return
	}
	a.mobileLiveActivity.mu.Lock()
	if a.mobileLiveActivity.started {
		a.mobileLiveActivity.mu.Unlock()
		return
	}
	a.mobileLiveActivity.started = true
	a.mobileLiveActivity.mu.Unlock()

	svc := a.ensureMobileLiveActivityBackend()
	if svc == nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	var activeOff func()
	if a.runtimeReady {
		activeOff = mygo.App.OnDidBecomeActive(func() {
			a.refreshMobileLiveActivityOnForeground()
		})
	}
	a.mobileLiveActivity.mu.Lock()
	a.mobileLiveActivity.watchCancel = cancel
	a.mobileLiveActivity.activeOff = activeOff
	a.mobileLiveActivity.mu.Unlock()

	go func() {
		for ev, err := range svc.WatchPushTokens(ctx) {
			if err != nil {
				return
			}
			a.handleMobileLiveActivityPushTokenEvent(ev)
		}
	}()

	a.syncMobileLiveActivity()
}

// refreshMobileLiveActivityOnForeground forces a fresh merged ActivityKit
// snapshot whenever the mobile app returns to foreground, reconciling any
// single-host APNs push delivered while suspended and refreshing staleDate.
func (a *app) refreshMobileLiveActivityOnForeground() {
	if a == nil || a.allowQuit {
		return
	}
	a.mobileLiveActivity.mu.Lock()
	a.mobileLiveActivity.hasLastSnap = false
	a.mobileLiveActivity.mu.Unlock()
	a.syncMobileLiveActivity()
	a.syncLiveActivityTokensToAllServers()
}

func (a *app) handleMobileLiveActivityPushTokenEvent(ev liveactivity.PushTokenEvent) {
	if a == nil {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(ev.Kind))
	if kind == "" {
		kind = "update"
	}
	ev.Kind = kind
	env := strings.ToLower(strings.TrimSpace(ev.Environment))
	if env == "" {
		env = "production"
	}
	ev.Environment = env

	a.mobileLiveActivity.mu.Lock()
	if kind == "start" {
		a.mobileLiveActivity.lastStartToken = ev
	} else {
		a.mobileLiveActivity.lastPushToken = ev
	}
	cb := a.mobileLiveActivity.onPushToken
	a.mobileLiveActivity.mu.Unlock()

	a.recordDiag("mobile", "live_activity_push_token", map[string]any{
		"kind":        ev.Kind,
		"activity_id": ev.ActivityID,
		"environment": ev.Environment,
		"active":      ev.Active,
		"has_token":   ev.TokenHex != "",
	})
	if cb != nil {
		cb(ev)
	}
	if kind != "start" && !ev.Active && ev.TokenHex == "" {
		a.unregisterLiveActivityOnAllServers(ev.ActivityID)
		return
	}
	a.syncLiveActivityTokensToAllServers()
}

func (a *app) liveActivityHasIngressGateway() bool {
	if a == nil || a.isDesktopPlatform() {
		return false
	}
	a.gw.mu.RLock()
	for _, st := range a.gw.nodes {
		if st != nil && st.Summary.IsIngress && (st.Summary.Online || st.connected) {
			a.gw.mu.RUnlock()
			return true
		}
	}
	gw := a.gw.client
	a.gw.mu.RUnlock()
	if a.isInlineTestGateway() {
		return false
	}
	return a.server.connected || (gw != nil && gw.Connected())
}

// liveActivityTargetServers returns every connected remote Kong Server that
// should receive iOS Live Activity APNs tokens. On mobile, this includes both
// the active ingress gateway (`localServerID`) and any online mesh peers behind
// it; on desktop, the local machine is always excluded.
func (a *app) liveActivityTargetServers(hasHook bool) []string {
	if a == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var targets []string
	add := func(sid string) {
		norm := normalizeServerID(sid)
		if norm == "" || a.isLocalMachineNode(norm) {
			return
		}
		if _, dup := seen[norm]; dup {
			return
		}
		seen[norm] = struct{}{}
		targets = append(targets, norm)
	}
	if a.liveActivityHasIngressGateway() {
		add(localServerID)
	}
	a.gw.mu.RLock()
	gwConnected := a.gw.client != nil || a.server.connected
	for sid, st := range a.gw.nodes {
		if st == nil || st.Summary.IsIngress {
			continue
		}
		if st.connected && (st.client != nil || hasHook || gwConnected) {
			add(sid)
		}
	}
	a.gw.mu.RUnlock()
	sort.Strings(targets)
	return targets
}

func (a *app) mobileLiveActivityIsMultiHost() bool {
	if a == nil {
		return false
	}
	seen := make(map[string]struct{})
	var ingressHostID string
	if a.liveActivityHasIngressGateway() {
		if gw := a.gateway(); gw != nil {
			ingressHostID = strings.ToLower(strings.TrimSpace(gw.HostID()))
		}
		if ingressHostID == "" {
			ingressHostID = strings.ToLower(strings.TrimSpace(a.server.status.HostID))
		}
		if ingressHostID != "" {
			seen[ingressHostID] = struct{}{}
		} else {
			seen[localServerID] = struct{}{}
		}
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	for _, h := range a.gw.hosts {
		if h.Disabled {
			continue
		}
		if hid := strings.ToLower(strings.TrimSpace(h.HostID)); hid != "" && hid == ingressHostID {
			continue
		}
		if sid := normalizeServerID(h.ID); sid != "" && sid != localServerID {
			key := sid
			if hid := strings.ToLower(strings.TrimSpace(h.HostID)); hid != "" {
				key = hid
			}
			seen[key] = struct{}{}
		}
	}
	for sid, st := range a.gw.nodes {
		if st != nil && !st.Summary.IsIngress && st.connected && sid != "" && sid != localServerID {
			key := sid
			if hid := strings.ToLower(strings.TrimSpace(st.Summary.HostID)); hid != "" {
				key = hid
			}
			seen[key] = struct{}{}
		}
	}
	return len(seen) > 1
}

func (a *app) buildLiveActivityRegisterInputForServer(serverID string, multiHost bool) (kongd.LiveActivityRegisterInput, string, bool) {
	a.mobileLiveActivity.mu.Lock()
	upd := a.mobileLiveActivity.lastPushToken
	start := a.mobileLiveActivity.lastStartToken
	a.mobileLiveActivity.mu.Unlock()

	pushTok := ""
	actID := ""
	if upd.Active && strings.TrimSpace(upd.TokenHex) != "" {
		pushTok = strings.ToLower(strings.TrimSpace(upd.TokenHex))
		actID = strings.TrimSpace(upd.ActivityID)
	}
	startTok := ""
	if start.Active && strings.TrimSpace(start.TokenHex) != "" {
		startTok = strings.ToLower(strings.TrimSpace(start.TokenHex))
	}
	if pushTok == "" && startTok == "" {
		return kongd.LiveActivityRegisterInput{}, "", false
	}
	env := upd.Environment
	if env == "" {
		env = start.Environment
	}
	if env == "" {
		env = "production"
	}
	locale := a.mobileLiveActivityLocaleTag()
	relayURL := strings.TrimSpace(os.Getenv("KONG_APNS_RELAY_URL"))
	if relayURL == "" {
		relayURL = strings.TrimSpace(kongd.DefaultAPNSRelayURL)
	}
	relayTok := strings.TrimSpace(os.Getenv("KONG_APNS_RELAY_TOKEN"))
	sid := normalizeServerID(serverID)
	hostLabel := strings.TrimSpace(a.serverLabel(sid))
	targetHostID := ""
	if sid == localServerID {
		targetHostID = strings.TrimSpace(a.server.status.HostID)
		if targetHostID == "" {
			if gw := a.gateway(); gw != nil {
				targetHostID = strings.TrimSpace(gw.HostID())
			}
		}
		if targetHostID == "" {
			a.gw.mu.RLock()
			targetHostID = strings.TrimSpace(a.gw.activeGatewayID)
			a.gw.mu.RUnlock()
		}
	} else {
		a.gw.mu.RLock()
		if st := a.gw.nodes[sid]; st != nil {
			targetHostID = firstNonEmptyString(st.Summary.HostID, st.record.HostID)
		}
		a.gw.mu.RUnlock()
	}
	// Ingress sessions are unqualified on the client, so leave ServerID empty
	// for the ingress gateway to keep APNs deep links unqualified (`kong://session/<id>`).
	wireServerID := sid
	if wireServerID == localServerID {
		wireServerID = ""
	}
	in := kongd.LiveActivityRegisterInput{
		DeviceID:         a.mobileLiveActivityDeviceID(),
		ActivityID:       actID,
		PushToken:        pushTok,
		PushToStartToken: startTok,
		Environment:      env,
		Locale:           locale,
		RelayURL:         relayURL,
		RelayToken:       relayTok,
		ServerID:         wireServerID,
		HostLabel:        hostLabel,
		MultiHost:        multiHost,
	}
	sig := strings.Join([]string{
		targetHostID,
		in.DeviceID,
		in.ActivityID,
		in.PushToken,
		in.PushToStartToken,
		in.Environment,
		in.Locale,
		in.RelayURL,
		in.ServerID,
		in.HostLabel,
		strconv.FormatBool(in.MultiHost),
	}, "|")
	return in, sig, true
}

func (a *app) resetLiveActivitySyncState() {
	if a == nil {
		return
	}
	a.mobileLiveActivity.mu.Lock()
	a.mobileLiveActivity.syncedByServer = make(map[string]string)
	a.mobileLiveActivity.unsupportedClients = make(map[string]*kongd.Client)
	a.mobileLiveActivity.mu.Unlock()
}

func (a *app) syncLiveActivityTokensToAllServers() {
	if a == nil || a.allowQuit {
		return
	}
	a.mobileLiveActivity.mu.Lock()
	hasHook := a.mobileLiveActivity.testRegisterHook != nil
	a.mobileLiveActivity.mu.Unlock()

	for _, sid := range a.liveActivityTargetServers(hasHook) {
		a.syncLiveActivityTokensToServer(sid)
	}
}

// syncLiveActivityTokensToServer pushes the device's ActivityKit push-to-start
// and active activity push tokens to a connected remote kongd host over Kong's
// single active gateway (including the mobile ingress gateway and online peers).
func (a *app) syncLiveActivityTokensToServer(serverID string) {
	if a == nil || a.allowQuit {
		return
	}
	sid := normalizeServerID(serverID)
	if a.isLocalMachineNode(sid) {
		return
	}
	in, sig, ok := a.buildLiveActivityRegisterInputForServer(sid, a.mobileLiveActivityIsMultiHost())
	if !ok {
		return
	}

	a.mobileLiveActivity.mu.Lock()
	if a.mobileLiveActivity.syncedByServer == nil {
		a.mobileLiveActivity.syncedByServer = make(map[string]string)
	}
	if a.mobileLiveActivity.syncedByServer[sid] == sig {
		a.mobileLiveActivity.mu.Unlock()
		return
	}
	hook := a.mobileLiveActivity.testRegisterHook
	a.mobileLiveActivity.syncedByServer[sid] = sig
	a.mobileLiveActivity.mu.Unlock()

	if hook != nil {
		if err := hook(sid, in); err != nil {
			a.mobileLiveActivity.mu.Lock()
			if a.mobileLiveActivity.syncedByServer[sid] == sig {
				delete(a.mobileLiveActivity.syncedByServer, sid)
			}
			a.mobileLiveActivity.mu.Unlock()
		}
		return
	}

	if !a.hasControlBackendFor(sid) {
		a.mobileLiveActivity.mu.Lock()
		if a.mobileLiveActivity.syncedByServer[sid] == sig {
			delete(a.mobileLiveActivity.syncedByServer, sid)
		}
		a.mobileLiveActivity.mu.Unlock()
		return
	}
	cl := a.activeKongdClient()
	if cl == nil {
		cl = a.serverClientFor(sid)
	}
	a.mobileLiveActivity.mu.Lock()
	if cl != nil && a.mobileLiveActivity.unsupportedClients[sid] == cl {
		a.mobileLiveActivity.mu.Unlock()
		return
	}
	a.mobileLiveActivity.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, sid, "liveactivity.register", in, nil)
		if err != nil {
			isUnsupported := strings.Contains(err.Error(), kongd.ErrCodeMethodNotFound) || strings.Contains(err.Error(), "(404)")
			a.mobileLiveActivity.mu.Lock()
			if isUnsupported && cl != nil {
				if a.mobileLiveActivity.unsupportedClients == nil {
					a.mobileLiveActivity.unsupportedClients = make(map[string]*kongd.Client)
				}
				a.mobileLiveActivity.unsupportedClients[sid] = cl
			} else if a.mobileLiveActivity.syncedByServer[sid] == sig {
				delete(a.mobileLiveActivity.syncedByServer, sid)
			}
			a.mobileLiveActivity.mu.Unlock()
			if !isUnsupported {
				a.recordDiag("mobile", "live_activity_register_error", map[string]any{
					"server_id": sid,
					"error":     truncateDiagError(err.Error(), 160),
				})
			}
		}
	}()
}

func (a *app) unregisterLiveActivityOnAllServers(activityID string) {
	if a == nil {
		return
	}
	in := kongd.LiveActivityUnregisterInput{
		DeviceID:   a.mobileLiveActivityDeviceID(),
		ActivityID: strings.TrimSpace(activityID),
	}
	a.mobileLiveActivity.mu.Lock()
	a.mobileLiveActivity.syncedByServer = make(map[string]string)
	hook := a.mobileLiveActivity.testUnregisterHook
	a.mobileLiveActivity.mu.Unlock()

	targets := a.liveActivityTargetServers(hook != nil)

	for _, sid := range targets {
		if hook != nil {
			_ = hook(sid, in)
			continue
		}
		targetSID := sid
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			_, _ = a.callServerNode(ctx, targetSID, "liveactivity.unregister", in, nil)
		}()
	}
}

func (a *app) stopMobileLiveActivityRuntime() {
	if a == nil {
		return
	}
	a.mobileLiveActivity.mu.Lock()
	cancel := a.mobileLiveActivity.watchCancel
	a.mobileLiveActivity.watchCancel = nil
	activeOff := a.mobileLiveActivity.activeOff
	a.mobileLiveActivity.activeOff = nil
	a.mobileLiveActivity.started = false
	svc := a.mobileLiveActivity.backend
	a.mobileLiveActivity.mu.Unlock()

	if activeOff != nil {
		activeOff()
	}
	if cancel != nil {
		cancel()
	}
	if svc != nil {
		_ = svc.End()
		_ = svc.Close()
	}
}

func liveActivitySnapshotVisibleEqual(a, b liveactivity.Snapshot) bool {
	if a.ActiveCount != b.ActiveCount ||
		a.AttentionCount != b.AttentionCount ||
		a.Phase != b.Phase ||
		a.Headline != b.Headline ||
		a.Subtitle != b.Subtitle ||
		a.SessionID != b.SessionID ||
		a.DeepLink != b.DeepLink ||
		a.HeaderTitle != b.HeaderTitle ||
		a.AttentionLabel != b.AttentionLabel ||
		a.CompactLabel != b.CompactLabel ||
		a.StaleLabel != b.StaleLabel ||
		a.DoneLabel != b.DoneLabel ||
		len(a.Rows) != len(b.Rows) {
		return false
	}
	for i := range a.Rows {
		if a.Rows[i] != b.Rows[i] {
			return false
		}
	}
	return true
}

func liveActivityPhaseStatusLabel(tx locales.Messages, phase string) string {
	switch phase {
	case "waiting_for_approval":
		return tx.MobileLiveActivityApprovalNeeded()
	case "waiting_for_input":
		return tx.MobileLiveActivityInputNeeded()
	case "failed":
		return tx.MobileLiveActivityTurnFailed()
	default:
		return tx.MobileLiveActivityRunning()
	}
}

func liveActivityPhaseShortLabel(tx locales.Messages, phase string) string {
	switch phase {
	case "waiting_for_approval":
		return tx.MobileLiveActivityApprovalShort()
	case "waiting_for_input":
		return tx.MobileLiveActivityInputShort()
	case "failed":
		return tx.MobileLiveActivityFailedShort()
	case "completed":
		return tx.MobileLiveActivityDoneShort()
	default:
		return tx.MobileLiveActivityRunning()
	}
}

func (a *app) computeMobileLiveActivitySnapshot(now time.Time) liveactivity.Snapshot {
	tx := a.msg()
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

	for _, sess := range a.agent.index.Sessions {
		if sess.ArchivedAt != nil || sess.IsHiddenChild() {
			continue
		}
		sv := a.agent.sessions[sess.ID]
		pendingReqs := 0
		hasApproval := false
		hasInput := false
		if sv != nil && len(sv.pendingRequests) > 0 {
			pendingReqs = len(sv.pendingRequests)
			for _, req := range sv.pendingRequests {
				if req.Kind == "user_input" || req.Kind == "ask_user" {
					hasInput = true
				} else {
					hasApproval = true
				}
			}
		} else if cnt := a.sidebarSessionPendingCount(sess); cnt > 0 {
			pendingReqs = cnt
			hasApproval = true
		}

		isRunning := sess.Status == "running" || (sv != nil && sv.status == "running") || sess.HasActiveWork()
		isFailed := !isRunning && (sess.Status == "error" || (sv != nil && sv.status == "error"))

		if isRunning {
			activeCount++
		}
		if pendingReqs > 0 || isFailed {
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
		a.mobileLiveActivity.mu.Lock()
		hadPrev := a.mobileLiveActivity.hadActiveOrAttention
		prevSnap := a.mobileLiveActivity.lastSnap
		a.mobileLiveActivity.mu.Unlock()
		if hadPrev && prevSnap.SessionID != "" {
			return liveactivity.Snapshot{
				ActiveCount:    0,
				AttentionCount: 0,
				Phase:          "completed",
				Headline:       prevSnap.Headline,
				Subtitle:       tx.MobileLiveActivityCompleted(),
				SessionID:      prevSnap.SessionID,
				DeepLink:       prevSnap.DeepLink,
				UpdatedAtUnix:  now.Unix(),
				HeaderTitle:    tx.MobileLiveActivityCompleted(),
				StaleLabel:     tx.MobileLiveActivityOutOfDate(),
				DoneLabel:      tx.MobileLiveActivityDoneShort(),
			}
		}
		return liveactivity.Snapshot{Phase: "idle", UpdatedAtUnix: now.Unix()}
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

	rowCount := min(len(cands), mobileLiveActivityMaxRows)
	rows := make([]liveactivity.ActivityRow, 0, rowCount)
	for _, cand := range cands[:rowCount] {
		rowTitle := strings.TrimSpace(agentSessionTitleText(cand.sess.Title))
		if rowTitle == "" {
			rowTitle = tx.AgentUntitledSession()
		}
		projName := ""
		if proj, ok := a.agentFindProject(cand.sess.ProjectID); ok {
			projName = strings.TrimSpace(proj.Name)
		}
		rows = append(rows, liveactivity.ActivityRow{
			SessionID:   cand.sess.ID,
			Title:       rowTitle,
			Project:     projName,
			Phase:       cand.phase,
			StatusLabel: liveActivityPhaseShortLabel(tx, cand.phase),
			DeepLink:    "kong://session/" + url.PathEscape(cand.sess.ID),
		})
	}

	best := cands[0]
	title := rows[0].Title
	statusText := liveActivityPhaseStatusLabel(tx, best.phase)

	subtitleParts := []string{statusText}
	if rows[0].Project != "" {
		subtitleParts = append(subtitleParts, rows[0].Project)
	}
	otherCount := len(cands) - 1
	if otherCount > 0 {
		subtitleParts = append(subtitleParts, tx.MobileLiveActivityOthersSuffix(strconv.Itoa(otherCount)))
	}

	headerTitle := tx.MobileLiveActivityActiveCount(len(cands))
	attentionLabel := ""
	compactLabel := ""
	if attentionCount > 0 {
		attentionLabel = tx.MobileLiveActivityNeedAttention(attentionCount)
		if attentionCount == 1 {
			compactLabel = liveActivityPhaseShortLabel(tx, best.phase)
		} else {
			compactLabel = strconv.Itoa(attentionCount)
		}
	}

	return liveactivity.Snapshot{
		ActiveCount:    activeCount,
		AttentionCount: attentionCount,
		Phase:          best.phase,
		Headline:       title,
		Subtitle:       strings.Join(subtitleParts, " · "),
		SessionID:      best.sess.ID,
		DeepLink:       rows[0].DeepLink,
		StartedAtUnix:  best.startedAt,
		UpdatedAtUnix:  now.Unix(),
		HeaderTitle:    headerTitle,
		AttentionLabel: attentionLabel,
		CompactLabel:   compactLabel,
		StaleLabel:     tx.MobileLiveActivityOutOfDate(),
		DoneLabel:      tx.MobileLiveActivityDoneShort(),
		Rows:           rows,
	}
}

// syncMobileLiveActivity pushes dirty-checked Live Activity snapshots to
// ActivityKit on iOS without polling timers or redundant IPC calls.
func (a *app) syncMobileLiveActivity() {
	if a == nil || a.allowQuit {
		return
	}
	a.mobileLiveActivity.mu.Lock()
	svc := a.mobileLiveActivity.backend
	a.mobileLiveActivity.mu.Unlock()
	if svc == nil {
		if a.isDesktopPlatform() || !a.runtimeReady {
			return
		}
		svc = a.ensureMobileLiveActivityBackend()
		if svc == nil {
			return
		}
	}

	snap := a.computeMobileLiveActivitySnapshot(time.Now())

	a.mobileLiveActivity.mu.Lock()
	if a.mobileLiveActivity.hasLastSnap && liveActivitySnapshotVisibleEqual(a.mobileLiveActivity.lastSnap, snap) {
		a.mobileLiveActivity.mu.Unlock()
		return
	}
	a.mobileLiveActivity.lastSnap = snap
	a.mobileLiveActivity.hasLastSnap = true
	a.mobileLiveActivity.hadActiveOrAttention = snap.ActiveCount > 0 || snap.AttentionCount > 0
	a.mobileLiveActivity.mu.Unlock()

	if snap.Phase == "idle" {
		_ = svc.End()
		return
	}
	_ = svc.Update(snap)
}

// parseSessionDeepLink extracts a session ID from kong://session/<id> or kong://thread/<id>.
func parseSessionDeepLink(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "kong") {
		return "", false
	}
	host := strings.ToLower(strings.TrimSpace(u.Host))
	if host != "session" && host != "thread" {
		return "", false
	}
	rawID := strings.TrimPrefix(u.EscapedPath(), "/")
	if rawID == "" {
		rawID = u.Query().Get("id")
	}
	if rawID == "" {
		return "", false
	}
	if decoded, err := url.PathUnescape(rawID); err == nil && strings.TrimSpace(decoded) != "" {
		return strings.TrimSpace(decoded), true
	}
	return strings.TrimSpace(rawID), true
}

func (a *app) resolveMobileLiveActivitySessionID(rawID string) (string, bool) {
	if rawID == "" {
		return "", false
	}
	if _, exists := a.agentFindSession(rawID); exists {
		return rawID, true
	}
	if !strings.HasPrefix(rawID, "@") {
		suffix := "/" + rawID
		for _, s := range a.agent.index.Sessions {
			if strings.HasSuffix(s.ID, suffix) {
				return s.ID, true
			}
		}
	}
	return "", false
}

func (a *app) handleSessionDeepLink(rawURL string) bool {
	if a == nil {
		return false
	}
	sessID, ok := parseSessionDeepLink(rawURL)
	if !ok {
		return false
	}
	if resolved, exists := a.resolveMobileLiveActivitySessionID(sessID); exists {
		a.mobileLiveActivity.mu.Lock()
		a.mobileLiveActivity.pendingSessionDeepLink = ""
		a.mobileLiveActivity.mu.Unlock()
		a.enterPhoneThreadView()
		a.bindActivePaneToSession(resolved)
		a.invalidateAllWindows()
		return true
	}
	a.mobileLiveActivity.mu.Lock()
	a.mobileLiveActivity.pendingSessionDeepLink = sessID
	a.mobileLiveActivity.mu.Unlock()
	return true
}

func (a *app) flushPendingSessionDeepLink() {
	if a == nil {
		return
	}
	a.mobileLiveActivity.mu.Lock()
	pending := a.mobileLiveActivity.pendingSessionDeepLink
	a.mobileLiveActivity.mu.Unlock()
	if pending == "" {
		return
	}
	resolved, exists := a.resolveMobileLiveActivitySessionID(pending)
	if !exists {
		return
	}
	a.mobileLiveActivity.mu.Lock()
	a.mobileLiveActivity.pendingSessionDeepLink = ""
	a.mobileLiveActivity.mu.Unlock()
	a.enterPhoneThreadView()
	a.bindActivePaneToSession(resolved)
	a.invalidateAllWindows()
}
