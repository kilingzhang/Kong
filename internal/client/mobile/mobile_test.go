package mobile

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"sync"
	"testing"
	"time"

	"kong/internal/kongrpc"
	"kong/internal/liveactivity"
	"kong/internal/mobilekeepalive"
	"kong/locales"
)

type fakeKeepAliveBackend struct {
	mu      sync.Mutex
	configs []mobilekeepalive.Config
}

func (f *fakeKeepAliveBackend) Configure(cfg mobilekeepalive.Config) (mobilekeepalive.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configs = append(f.configs, cfg)
	return mobilekeepalive.Status{
		Supported:            true,
		AudioKeepAliveActive: cfg.Enabled && cfg.SilentAudio && cfg.ActiveConnections > 0,
	}, nil
}

func (f *fakeKeepAliveBackend) Status() (mobilekeepalive.Status, error) {
	return mobilekeepalive.Status{Supported: true}, nil
}

func (f *fakeKeepAliveBackend) WatchEvents(ctx context.Context) iter.Seq2[mobilekeepalive.Status, error] {
	return func(yield func(mobilekeepalive.Status, error) bool) {
		<-ctx.Done()
	}
}

func (f *fakeKeepAliveBackend) ExportRecentCapture(_ context.Context, _ string) (string, error) {
	return "", nil
}

func (f *fakeKeepAliveBackend) Close() error { return nil }

type fakeLiveActivityService struct {
	updates   []liveactivity.Snapshot
	ends      int
	updateErr error
}

func (f *fakeLiveActivityService) Supported() bool { return true }
func (f *fakeLiveActivityService) Update(s liveactivity.Snapshot) error {
	f.updates = append(f.updates, s)
	return f.updateErr
}
func (f *fakeLiveActivityService) End() error {
	f.ends++
	return nil
}
func (f *fakeLiveActivityService) WatchPushTokens(ctx context.Context) iter.Seq2[liveactivity.PushTokenEvent, error] {
	return func(yield func(liveactivity.PushTokenEvent, error) bool) {
		<-ctx.Done()
	}
}
func (f *fakeLiveActivityService) Close() error { return nil }

type fakeMobileHost struct {
	stateDir          string
	activeConnections int
	keepAliveEnabled  bool
	tasks             bool
	sessions          []SessionActivityInfo
	knownSessions     map[string]string
	openedSessions    []string
	mesh              MeshSnapshot
	drainCalls        int
	probeCalls        int
}

func (h *fakeMobileHost) IsDesktopPlatform() bool          { return false }
func (h *fakeMobileHost) RuntimeReady() bool               { return false }
func (h *fakeMobileHost) AllowQuit() bool                  { return false }
func (h *fakeMobileHost) ServerGen() uint64                { return 1 }
func (h *fakeMobileHost) AgentStateDir() string            { return h.stateDir }
func (h *fakeMobileHost) CurrentLocale() string            { return "en" }
func (h *fakeMobileHost) Msg() locales.Messages            { return locales.In("en") }
func (h *fakeMobileHost) BackgroundKeepAliveEnabled() bool { return h.keepAliveEnabled }
func (h *fakeMobileHost) RecordDiag(string, string, map[string]any) {
}
func (h *fakeMobileHost) RunUI(fn func())                        { fn() }
func (h *fakeMobileHost) InvalidateAllWindows()                  {}
func (h *fakeMobileHost) OnMobileCaptureEvent(string, time.Time) {}
func (h *fakeMobileHost) MarkVisibleActiveSessionRead()          {}
func (h *fakeMobileHost) ActiveRemoteHostConnectionCount() int   { return h.activeConnections }
func (h *fakeMobileHost) HasTasks() bool                         { return h.tasks }
func (h *fakeMobileHost) ActiveKongdClient() *kongrpc.Client     { return nil }
func (h *fakeMobileHost) TriggerCloudMeshSync()                  {}
func (h *fakeMobileHost) NotifyNetworkPathChanged()              {}
func (h *fakeMobileHost) ProbeMobileIngressIfOffline()           { h.probeCalls++ }
func (h *fakeMobileHost) DrainMobileOutboxForAllConnected()      { h.drainCalls++ }
func (h *fakeMobileHost) ConnectServerAsync()                    {}
func (h *fakeMobileHost) IsLocalMachineNode(string) bool         { return false }
func (h *fakeMobileHost) ServerLabel(serverID string) string     { return serverID }
func (h *fakeMobileHost) LiveActivityMeshSnapshot() MeshSnapshot { return h.mesh }
func (h *fakeMobileHost) HasControlBackendFor(string) bool       { return true }
func (h *fakeMobileHost) ServerClientFor(string) *kongrpc.Client { return nil }
func (h *fakeMobileHost) CallServerNode(context.Context, string, string, any, any) error {
	return nil
}
func (h *fakeMobileHost) LiveActivitySessionsSnapshot() []SessionActivityInfo {
	return h.sessions
}
func (h *fakeMobileHost) ResolveSessionID(rawID string) (string, bool) {
	if resolved, ok := h.knownSessions[rawID]; ok {
		return resolved, true
	}
	return "", false
}
func (h *fakeMobileHost) OpenSessionDeepLink(sessionID string) {
	h.openedSessions = append(h.openedSessions, sessionID)
}

func TestKeepAliveSyncAndWake(t *testing.T) {
	host := &fakeMobileHost{stateDir: t.TempDir(), keepAliveEnabled: true}
	fakeKA := &fakeKeepAliveBackend{}
	ctrl := NewController(host)
	ctrl.KeepAlive.Backend = fakeKA

	ctrl.StartKeepAliveRuntime()
	defer ctrl.StopKeepAliveRuntime()

	if len(fakeKA.configs) != 1 || fakeKA.configs[0].ActiveConnections != 0 {
		t.Fatalf("unexpected initial keepalive config: %+v", fakeKA.configs)
	}
	ctrl.SyncKeepAlive()
	if len(fakeKA.configs) != 1 {
		t.Fatalf("expected dirty check to skip redundant configure, got %d", len(fakeKA.configs))
	}

	host.activeConnections = 1
	ctrl.SyncKeepAlive()
	if len(fakeKA.configs) != 2 || fakeKA.configs[1].ActiveConnections != 1 {
		t.Fatalf("expected active connection sync, got %+v", fakeKA.configs)
	}

	ctrl.OnPowerSuspend()
	if !ctrl.IsInBackground() {
		t.Fatal("expected IsInBackground=true after suspend")
	}
	ctrl.OnPowerResume()
	if ctrl.IsInBackground() || host.drainCalls != 1 {
		t.Fatalf("expected resume wake and drain, bg=%v drains=%d", ctrl.IsInBackground(), host.drainCalls)
	}
}

func TestLiveActivityPriorityDirtyCheckAndDeepLink(t *testing.T) {
	host := &fakeMobileHost{
		stateDir: t.TempDir(),
		sessions: []SessionActivityInfo{
			{ID: "sess-run", Title: "Run", Status: "running", UpdatedAtMs: 100},
			{ID: "sess-app", Title: "**Approve** `now`", Status: "running", PendingApprovals: 1, UpdatedAtMs: 50},
		},
		knownSessions: map[string]string{"sess-app": "sess-app"},
	}
	fakeLA := &fakeLiveActivityService{}
	ctrl := NewController(host)
	ctrl.LiveActivity.Backend = fakeLA

	ctrl.SyncLiveActivity()
	ctrl.SyncLiveActivity()
	if len(fakeLA.updates) != 1 {
		t.Fatalf("expected 1 dirty-checked update, got %d", len(fakeLA.updates))
	}
	if fakeLA.updates[0].Phase != "waiting_for_approval" || fakeLA.updates[0].SessionID != "sess-app" {
		t.Fatalf("unexpected priority snapshot: %+v", fakeLA.updates[0])
	}
	if got, want := fakeLA.updates[0].Headline, "Approve now"; got != want {
		t.Fatalf("headline = %q, want %q", got, want)
	}
	if len(fakeLA.updates[0].Rows) != 2 || fakeLA.updates[0].Rows[0].Title != "Approve now" {
		t.Fatalf("rows = %#v, want cleaned title", fakeLA.updates[0].Rows)
	}

	if !ctrl.HandleSessionDeepLink("kong://session/sess-later") {
		t.Fatal("expected deep link handled/queued")
	}
	if len(host.openedSessions) != 0 {
		t.Fatalf("expected unknown session queued, got %+v", host.openedSessions)
	}
	host.knownSessions["sess-later"] = "sess-later"
	ctrl.FlushPendingSessionDeepLink()
	if len(host.openedSessions) != 1 || host.openedSessions[0] != "sess-later" {
		t.Fatalf("expected queued deep link opened, got %+v", host.openedSessions)
	}
}

func TestLiveActivityTokenSyncAndUnregister(t *testing.T) {
	host := &fakeMobileHost{
		stateDir: t.TempDir(),
		mesh: MeshSnapshot{
			ServerConnected: true,
		},
	}
	ctrl := NewController(host)
	var regs []kongrpc.LiveActivityRegisterInput
	var unregs int
	ctrl.LiveActivity.TestRegisterHook = func(_ string, in kongrpc.LiveActivityRegisterInput) error {
		regs = append(regs, in)
		return nil
	}
	ctrl.LiveActivity.TestUnregisterHook = func(_ string, _ kongrpc.LiveActivityUnregisterInput) error {
		unregs++
		return nil
	}

	ctrl.HandlePushTokenEvent(liveactivity.PushTokenEvent{
		Kind:        "update",
		ActivityID:  "act-1",
		TokenHex:    "deadbeef",
		Environment: "sandbox",
		Active:      true,
	})
	ctrl.SyncLiveActivityTokensToAllServers()
	if len(regs) != 1 || regs[0].ActivityID != "act-1" {
		t.Fatalf("expected 1 dirty-checked token registration, got %+v", regs)
	}

	ctrl.HandlePushTokenEvent(liveactivity.PushTokenEvent{
		Kind:       "update",
		ActivityID: "act-1",
		Active:     false,
	})
	if unregs != 1 {
		t.Fatalf("expected unregister on inactive empty token, got %d", unregs)
	}
}

// Turning alerts off has the computers forget the phone's token. Turning them
// on again hands it back.
func TestAlertTokenFollowsTheSwitch(t *testing.T) {
	ctrl := NewController(&fakeMobileHost{stateDir: t.TempDir(), mesh: MeshSnapshot{ServerConnected: true}})
	var regs []string
	ctrl.LiveActivity.TestRegisterHook = func(_ string, in kongrpc.LiveActivityRegisterInput) error {
		regs = append(regs, fmt.Sprintf("%s off=%v", in.AlertToken, in.AlertsOff))
		return nil
	}
	ctrl.SetAlertsOff(true) // nothing is registered yet, so there is nothing to forget
	ctrl.SetAlertToken("ABCD", true)
	ctrl.SetAlertsOff(false)
	ctrl.SyncLiveActivityTokensToAllServers()
	if want := []string{" off=true", "abcd off=false"}; !slices.Equal(regs, want) {
		t.Fatalf("registrations = %q, want %q", regs, want)
	}
}

func TestWakeProbesOfflineGatewayOnlyForForegroundReasons(t *testing.T) {
	host := &fakeMobileHost{
		stateDir: t.TempDir(),
	}

	NewController(host).OnConnectionWake("did_become_active")
	NewController(host).OnConnectionWake("keepalive_foreground")
	ctrl := NewController(host)
	ctrl.OnConnectionWake("power_resume")
	if host.probeCalls != 3 {
		t.Fatalf("expected 3 offline probes for foreground wake reasons, got %d", host.probeCalls)
	}

	ctrl.OnConnectionWake("network_changed")
	if host.probeCalls != 3 {
		t.Fatalf("expected network_changed not to duplicate foreground wake probe, got %d", host.probeCalls)
	}
}

func TestLiveActivityRetriesFailedUpdate(t *testing.T) {
	host := &fakeMobileHost{
		stateDir: t.TempDir(),
		sessions: []SessionActivityInfo{
			{ID: "sess-run", Title: "Run", Status: "running", UpdatedAtMs: 100},
		},
	}
	fakeLA := &fakeLiveActivityService{updateErr: errors.New("activitykit unavailable")}
	ctrl := NewController(host)
	ctrl.LiveActivity.Backend = fakeLA

	ctrl.SyncLiveActivity()
	if len(fakeLA.updates) != 1 {
		t.Fatalf("expected first update attempt, got %d", len(fakeLA.updates))
	}
	ctrl.SyncLiveActivity()
	if len(fakeLA.updates) != 2 {
		t.Fatalf("failed update was not retried, got %d attempts", len(fakeLA.updates))
	}

	fakeLA.updateErr = nil
	ctrl.SyncLiveActivity()
	if len(fakeLA.updates) != 3 {
		t.Fatalf("expected retry to reach the service, got %d attempts", len(fakeLA.updates))
	}
	ctrl.SyncLiveActivity()
	if len(fakeLA.updates) != 3 {
		t.Fatalf("successful update should be deduped, got %d attempts", len(fakeLA.updates))
	}
}

func TestLiveActivityIgnoresStaleInactiveEventForDifferentActivityID(t *testing.T) {
	host := &fakeMobileHost{
		stateDir: t.TempDir(),
		mesh: MeshSnapshot{
			ServerConnected: true,
		},
	}
	ctrl := NewController(host)
	var regs []kongrpc.LiveActivityRegisterInput
	var unregs []kongrpc.LiveActivityUnregisterInput
	ctrl.LiveActivity.TestRegisterHook = func(_ string, in kongrpc.LiveActivityRegisterInput) error {
		regs = append(regs, in)
		return nil
	}
	ctrl.LiveActivity.TestUnregisterHook = func(_ string, in kongrpc.LiveActivityUnregisterInput) error {
		unregs = append(unregs, in)
		return nil
	}

	ctrl.HandlePushTokenEvent(liveactivity.PushTokenEvent{
		Kind:        "update",
		ActivityID:  "act-new",
		TokenHex:    "deadbeef",
		Environment: "production",
		Active:      true,
	})
	if len(regs) != 1 || regs[0].ActivityID != "act-new" {
		t.Fatalf("expected act-new registration, got %+v", regs)
	}

	// Duplicate cleanup for an older activity must not clear act-new or unregister it.
	ctrl.HandlePushTokenEvent(liveactivity.PushTokenEvent{
		Kind:       "update",
		ActivityID: "act-old",
		Active:     false,
	})
	if len(unregs) != 0 {
		t.Fatalf("expected older duplicate end event not to unregister act-new, got %+v", unregs)
	}
	ctrl.LiveActivity.mu.Lock()
	gotID := ctrl.LiveActivity.lastPushToken.ActivityID
	gotActive := ctrl.LiveActivity.lastPushToken.Active
	ctrl.LiveActivity.mu.Unlock()
	if gotID != "act-new" || !gotActive {
		t.Fatalf("expected lastPushToken kept for act-new, got id=%q active=%v", gotID, gotActive)
	}
}

func TestLiveActivityRefreshesActiveSnapshotAfterStaleWindow(t *testing.T) {
	host := &fakeMobileHost{
		stateDir: t.TempDir(),
		sessions: []SessionActivityInfo{
			{ID: "sess-run", Title: "Long running turn", Status: "running", UpdatedAtMs: 100},
		},
	}
	fakeLA := &fakeLiveActivityService{}
	ctrl := NewController(host)
	ctrl.LiveActivity.Backend = fakeLA

	ctrl.SyncLiveActivity()
	ctrl.SyncLiveActivity()
	if len(fakeLA.updates) != 1 {
		t.Fatalf("expected 1 update after immediate dedup, got %d", len(fakeLA.updates))
	}

	ctrl.LiveActivity.mu.Lock()
	ctrl.LiveActivity.lastSnap.UpdatedAtUnix -= int64(liveActivityStaleRefreshWindow/time.Second) + 60
	ctrl.LiveActivity.mu.Unlock()

	ctrl.SyncLiveActivity()
	if len(fakeLA.updates) != 2 {
		t.Fatalf("expected active snapshot refresh after stale window, got %d updates", len(fakeLA.updates))
	}
}
