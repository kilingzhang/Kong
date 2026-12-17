package mobile

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/kongrpc"
	"kong/internal/liveactivity"
	"kong/locales"
)

// LiveActivityMaxRows caps how many active sessions appear in a single Live Activity snapshot.
const LiveActivityMaxRows = 5

const liveActivityStaleRefreshWindow = 15 * time.Minute

// LiveActivityState stores ActivityKit backend handles, snapshots, APNs tokens,
// and deep-link routing state.
type LiveActivityState struct {
	mu                     sync.Mutex
	initOnce               sync.Once
	started                bool
	Backend                liveactivity.Service
	watchCancel            context.CancelFunc
	activeOff              func()
	lastSnap               liveactivity.Snapshot
	hasLastSnap            bool
	hadActiveOrAttention   bool
	deviceID               string
	lastPushToken          liveactivity.PushTokenEvent
	lastStartToken         liveactivity.PushTokenEvent
	alertToken             string // the app's own push token, for the alerts of bots
	alertsOff              bool
	syncedByServer         map[string]string
	unsupportedClients     map[string]*kongrpc.Client
	TestRegisterHook       func(serverID string, in kongrpc.LiveActivityRegisterInput) error
	TestUnregisterHook     func(serverID string, in kongrpc.LiveActivityUnregisterInput) error
	pendingSessionDeepLink string
	syncCh                 chan struct{}
	pendingSvc             liveactivity.Service
	pendingSnap            *liveactivity.Snapshot
}

// EnsureLiveActivityBackend lazily opens the native ActivityKit service.
func (c *Controller) EnsureLiveActivityBackend() liveactivity.Service {
	if c == nil {
		return nil
	}
	c.LiveActivity.mu.Lock()
	b := c.LiveActivity.Backend
	c.LiveActivity.mu.Unlock()
	if b != nil {
		return b
	}
	c.LiveActivity.initOnce.Do(func() {
		svc, err := liveactivity.NewService()
		c.LiveActivity.mu.Lock()
		defer c.LiveActivity.mu.Unlock()
		if c.LiveActivity.Backend != nil {
			if svc != nil {
				_ = svc.Close()
			}
			return
		}
		if err != nil {
			if !errors.Is(err, errors.ErrUnsupported) && c.host != nil {
				c.host.RecordDiag("mobile", "live_activity_init_error", map[string]any{"error": err.Error()})
			}
			return
		}
		c.LiveActivity.Backend = svc
	})
	c.LiveActivity.mu.Lock()
	defer c.LiveActivity.mu.Unlock()
	return c.LiveActivity.Backend
}

// LocaleTag returns the APNs Live Activity language tag matching app locale.
func (c *Controller) LocaleTag() string {
	if c == nil || c.host == nil {
		return "en"
	}
	lang := strings.ToLower(strings.TrimSpace(c.host.CurrentLocale()))
	if strings.HasPrefix(lang, "zh") {
		return "zh-Hans"
	}
	return "en"
}

// StartLiveActivityRuntime starts watching push tokens and syncing snapshots on mobile.
func (c *Controller) StartLiveActivityRuntime() {
	if c == nil || c.host == nil {
		return
	}
	c.LiveActivity.mu.Lock()
	if c.LiveActivity.started {
		c.LiveActivity.mu.Unlock()
		return
	}
	c.LiveActivity.started = true
	c.LiveActivity.mu.Unlock()

	svc := c.EnsureLiveActivityBackend()
	if svc == nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	var activeOff func()
	if c.host.RuntimeReady() {
		activeOff = mygo.App.OnDidBecomeActive(func() {
			c.RefreshLiveActivityOnForeground()
		})
	}
	c.LiveActivity.mu.Lock()
	c.LiveActivity.watchCancel = cancel
	c.LiveActivity.activeOff = activeOff
	c.LiveActivity.mu.Unlock()

	go func() {
		_ = c.liveActivityDeviceID()
	}()
	go func() {
		for ev, err := range svc.WatchPushTokens(ctx) {
			if err != nil {
				return
			}
			c.HandlePushTokenEvent(ev)
		}
	}()

	c.SyncLiveActivity()
}

// RefreshLiveActivityOnForeground forces a fresh ActivityKit snapshot and token sync.
func (c *Controller) RefreshLiveActivityOnForeground() {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	c.LiveActivity.mu.Lock()
	c.LiveActivity.hasLastSnap = false
	c.LiveActivity.mu.Unlock()
	c.SyncLiveActivity()
	c.SyncLiveActivityTokensToAllServers()
}

// HandlePushTokenEvent records incoming APNs push or push-to-start token updates.
func (c *Controller) HandlePushTokenEvent(ev liveactivity.PushTokenEvent) {
	if c == nil || c.host == nil {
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

	c.LiveActivity.mu.Lock()
	if kind == "start" {
		c.LiveActivity.lastStartToken = ev
	} else {
		if !ev.Active && ev.TokenHex == "" {
			curID := strings.TrimSpace(c.LiveActivity.lastPushToken.ActivityID)
			evID := strings.TrimSpace(ev.ActivityID)
			if curID != "" && evID != "" && curID != evID {
				// Ending an older duplicate activity must not clear the newer active activity's token.
				c.LiveActivity.mu.Unlock()
				return
			}
		}
		c.LiveActivity.lastPushToken = ev
	}
	c.LiveActivity.mu.Unlock()

	c.host.RecordDiag("mobile", "live_activity_push_token", map[string]any{
		"kind":        ev.Kind,
		"activity_id": ev.ActivityID,
		"environment": ev.Environment,
		"active":      ev.Active,
		"has_token":   ev.TokenHex != "",
	})
	if kind != "start" && !ev.Active && ev.TokenHex == "" {
		c.unregisterLiveActivityOnAllServers(ev.ActivityID)
		return
	}
	c.SyncLiveActivityTokensToAllServers()
}

// SetAlertToken hands the app's own push token to the computers, so their bots
// can alert this device. off has them forget it instead.
func (c *Controller) SetAlertToken(token string, off bool) {
	c.LiveActivity.mu.Lock()
	c.LiveActivity.alertToken, c.LiveActivity.alertsOff = strings.ToLower(strings.TrimSpace(token)), off
	c.LiveActivity.mu.Unlock()
	c.SyncLiveActivityTokensToAllServers()
}

// SetAlertsOff stops or resumes the alerts of bots on this device.
func (c *Controller) SetAlertsOff(off bool) {
	c.LiveActivity.mu.Lock()
	token := c.LiveActivity.alertToken
	c.LiveActivity.mu.Unlock()
	c.SetAlertToken(token, off)
}

// StopLiveActivityRuntime cancels token watchers and ends active Live Activities.
func (c *Controller) StopLiveActivityRuntime() {
	if c == nil {
		return
	}
	c.LiveActivity.mu.Lock()
	cancel := c.LiveActivity.watchCancel
	c.LiveActivity.watchCancel = nil
	activeOff := c.LiveActivity.activeOff
	c.LiveActivity.activeOff = nil
	c.LiveActivity.started = false
	syncCh := c.LiveActivity.syncCh
	c.LiveActivity.syncCh = nil
	c.LiveActivity.pendingSvc = nil
	c.LiveActivity.pendingSnap = nil
	svc := c.LiveActivity.Backend
	c.LiveActivity.mu.Unlock()

	if syncCh != nil {
		close(syncCh)
	}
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

type activityCandidate struct {
	info      SessionActivityInfo
	priority  int // 4=approval, 3=input, 2=failed, 1=running
	phase     string
	startedAt int64
}

func (c *Controller) computeLiveActivitySnapshot(now time.Time) liveactivity.Snapshot {
	tx := c.host.Msg()
	activeCount := 0
	attentionCount := 0
	var cands []activityCandidate

	for _, info := range c.host.LiveActivitySessionsSnapshot() {
		hasApproval := info.PendingApprovals > 0
		hasInput := info.PendingUserInputs > 0
		pendingReqs := info.PendingApprovals + info.PendingUserInputs
		isRunning := info.Status == "running" || info.HasActiveWork
		isFailed := !isRunning && !info.SettledAtPresent && info.HasUnread && info.Status == "error"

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
		if info.TurnStartedAtMs > 0 {
			startSec = info.TurnStartedAtMs / 1000
		} else if info.UpdatedAtMs > 0 {
			startSec = info.UpdatedAtMs / 1000
		}
		cands = append(cands, activityCandidate{info: info, priority: prio, phase: phase, startedAt: startSec})
	}

	if len(cands) == 0 {
		return c.completedOrIdleSnapshot(tx, now)
	}

	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].priority != cands[j].priority {
			return cands[i].priority > cands[j].priority
		}
		if cands[i].info.UpdatedAtMs != cands[j].info.UpdatedAtMs {
			return cands[i].info.UpdatedAtMs > cands[j].info.UpdatedAtMs
		}
		return cands[i].info.ID < cands[j].info.ID
	})

	rowCount := min(len(cands), LiveActivityMaxRows)
	rows := make([]liveactivity.ActivityRow, 0, rowCount)
	for _, cand := range cands[:rowCount] {
		rowTitle := strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(cand.info.Title), 0))
		if rowTitle == "" {
			rowTitle = tx.AgentUntitledSession()
		}
		rows = append(rows, liveactivity.ActivityRow{
			SessionID:   cand.info.ID,
			Title:       rowTitle,
			Project:     strings.TrimSpace(cand.info.ProjectName),
			Phase:       cand.phase,
			StatusLabel: liveActivityPhaseShortLabel(tx, cand.phase),
			DeepLink:    "kong://session/" + url.PathEscape(cand.info.ID),
		})
	}

	best := cands[0]
	subtitleParts := []string{liveActivityPhaseStatusLabel(tx, best.phase)}
	if rows[0].Project != "" {
		subtitleParts = append(subtitleParts, rows[0].Project)
	}
	if otherCount := len(cands) - 1; otherCount > 0 {
		subtitleParts = append(subtitleParts, tx.MobileLiveActivityOthersSuffix(strconv.Itoa(otherCount)))
	}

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
		Headline:       rows[0].Title,
		Subtitle:       strings.Join(subtitleParts, " · "),
		SessionID:      best.info.ID,
		DeepLink:       rows[0].DeepLink,
		StartedAtUnix:  best.startedAt,
		UpdatedAtUnix:  now.Unix(),
		HeaderTitle:    tx.MobileLiveActivityActiveCount(len(cands)),
		AttentionLabel: attentionLabel,
		CompactLabel:   compactLabel,
		StaleLabel:     tx.MobileLiveActivityOutOfDate(),
		DoneLabel:      tx.MobileLiveActivityDoneShort(),
		Rows:           rows,
	}
}

func (c *Controller) completedOrIdleSnapshot(tx locales.Messages, now time.Time) liveactivity.Snapshot {
	c.LiveActivity.mu.Lock()
	hadPrev := c.LiveActivity.hadActiveOrAttention
	prevSnap := c.LiveActivity.lastSnap
	c.LiveActivity.mu.Unlock()
	if hadPrev && prevSnap.SessionID != "" && prevSnap.Phase != "failed" {
		headline := strings.TrimSpace(agentproto.CleanSubagentResultPreview(prevSnap.Headline, 0))
		if headline == "" {
			headline = tx.MobileLiveActivityCompleted()
		}
		return liveactivity.Snapshot{
			ActiveCount:    0,
			AttentionCount: 0,
			Phase:          "completed",
			Headline:       headline,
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

// SyncLiveActivity pushes dirty-checked Live Activity snapshots to ActivityKit.
func (c *Controller) SyncLiveActivity() {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	c.LiveActivity.mu.Lock()
	svc := c.LiveActivity.Backend
	c.LiveActivity.mu.Unlock()
	if svc == nil {
		if c.host.IsDesktopPlatform() || !c.host.RuntimeReady() {
			return
		}
		svc = c.EnsureLiveActivityBackend()
		if svc == nil {
			return
		}
	}

	snap := c.computeLiveActivitySnapshot(time.Now())

	c.LiveActivity.mu.Lock()
	staleRefreshDue := c.LiveActivity.hasLastSnap &&
		snap.Phase != "idle" &&
		snap.Phase != "completed" &&
		snap.UpdatedAtUnix-c.LiveActivity.lastSnap.UpdatedAtUnix >= int64(liveActivityStaleRefreshWindow/time.Second)
	if c.LiveActivity.hasLastSnap && liveActivitySnapshotVisibleEqual(c.LiveActivity.lastSnap, snap) && !staleRefreshDue {
		c.LiveActivity.mu.Unlock()
		return
	}
	c.LiveActivity.lastSnap = snap
	c.LiveActivity.hasLastSnap = true
	c.LiveActivity.hadActiveOrAttention = snap.ActiveCount > 0 || snap.AttentionCount > 0
	c.LiveActivity.mu.Unlock()

	if !c.host.RuntimeReady() {
		if snap.Phase == "idle" {
			if err := svc.End(); err != nil {
				c.forgetLiveActivitySnap(snap)
			}
			return
		}
		if err := svc.Update(snap); err != nil {
			c.forgetLiveActivitySnap(snap)
		}
		return
	}

	c.LiveActivity.mu.Lock()
	cp := snap
	c.LiveActivity.pendingSvc = svc
	c.LiveActivity.pendingSnap = &cp
	if c.LiveActivity.syncCh == nil {
		ch := make(chan struct{}, 1)
		c.LiveActivity.syncCh = ch
		go c.runLiveActivitySyncWorker(ch)
	}
	ch := c.LiveActivity.syncCh
	c.LiveActivity.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (c *Controller) runLiveActivitySyncWorker(ch chan struct{}) {
	for range ch {
		c.LiveActivity.mu.Lock()
		svc := c.LiveActivity.pendingSvc
		snap := c.LiveActivity.pendingSnap
		c.LiveActivity.pendingSvc = nil
		c.LiveActivity.pendingSnap = nil
		c.LiveActivity.mu.Unlock()
		if svc == nil || snap == nil {
			continue
		}
		if snap.Phase == "idle" {
			if err := svc.End(); err != nil {
				c.forgetLiveActivitySnap(*snap)
			}
			continue
		}
		if err := svc.Update(*snap); err != nil {
			c.forgetLiveActivitySnap(*snap)
		}
	}
}

// forgetLiveActivitySnap clears the dedup snapshot after a failed ActivityKit
// update, so the next sync retries instead of treating the content as sent.
func (c *Controller) forgetLiveActivitySnap(snap liveactivity.Snapshot) {
	c.LiveActivity.mu.Lock()
	if c.LiveActivity.hasLastSnap && liveActivitySnapshotVisibleEqual(c.LiveActivity.lastSnap, snap) {
		c.LiveActivity.hasLastSnap = false
	}
	c.LiveActivity.mu.Unlock()
}

// ParseSessionDeepLink extracts a session ID from kong://session/<id> or kong://thread/<id>.
func ParseSessionDeepLink(rawURL string) (string, bool) {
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

// HandleSessionDeepLink opens a deep-linked session or queues it until index load.
func (c *Controller) HandleSessionDeepLink(rawURL string) bool {
	if c == nil || c.host == nil {
		return false
	}
	sessID, ok := ParseSessionDeepLink(rawURL)
	if !ok {
		return false
	}
	if resolved, exists := c.host.ResolveSessionID(sessID); exists {
		c.LiveActivity.mu.Lock()
		c.LiveActivity.pendingSessionDeepLink = ""
		c.LiveActivity.mu.Unlock()
		c.host.OpenSessionDeepLink(resolved)
		return true
	}
	c.LiveActivity.mu.Lock()
	c.LiveActivity.pendingSessionDeepLink = sessID
	c.LiveActivity.mu.Unlock()
	return true
}

// FlushPendingSessionDeepLink dispatches any queued deep link once its session loads.
func (c *Controller) FlushPendingSessionDeepLink() {
	if c == nil || c.host == nil {
		return
	}
	c.LiveActivity.mu.Lock()
	pending := c.LiveActivity.pendingSessionDeepLink
	c.LiveActivity.mu.Unlock()
	if pending == "" {
		return
	}
	resolved, exists := c.host.ResolveSessionID(pending)
	if !exists {
		return
	}
	c.LiveActivity.mu.Lock()
	c.LiveActivity.pendingSessionDeepLink = ""
	c.LiveActivity.mu.Unlock()
	c.host.OpenSessionDeepLink(resolved)
}
