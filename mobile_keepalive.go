package main

import (
	"context"
	"errors"
	"iter"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/kongd"
	"kong/internal/mobilekeepalive"
)

type mobileKeepAliveBackend interface {
	Configure(cfg mobilekeepalive.Config) (mobilekeepalive.Status, error)
	Status() (mobilekeepalive.Status, error)
	WatchEvents(ctx context.Context) iter.Seq2[mobilekeepalive.Status, error]
	ExportRecentCapture(ctx context.Context, kind string) (string, error)
	Close() error
}

type mobileKeepAliveState struct {
	mu              sync.Mutex
	initOnce        sync.Once
	backend         mobileKeepAliveBackend
	started         bool
	inBackground    bool
	configured      bool
	lastConfig      mobilekeepalive.Config
	lastStatus      mobilekeepalive.Status
	watchCancel     context.CancelFunc
	suspendOff      func()
	resumeOff       func()
	netOff          func()
	lastWakeAt      time.Time
	healthChecking  map[string]bool
	configCh        chan mobilekeepalive.Config
	configDone      chan struct{}
	probeTimeout    time.Duration // test hook; defaults to mobileResumeProbeTimeout
	fastResumeDelay time.Duration // test hook; defaults to remoteHostFastResumeDelay
}

const (
	mobileResumeProbeTimeout  = 2500 * time.Millisecond
	mobileWakeDebounceWindow  = 500 * time.Millisecond
	remoteHostFastResumeDelay = 250 * time.Millisecond
)

func (a *app) ensureMobileKeepAliveBackend() mobileKeepAliveBackend {
	a.mobileKeepAlive.mu.Lock()
	b := a.mobileKeepAlive.backend
	a.mobileKeepAlive.mu.Unlock()
	if b != nil {
		return b
	}
	a.mobileKeepAlive.initOnce.Do(func() {
		svc, err := mobilekeepalive.NewService()
		a.mobileKeepAlive.mu.Lock()
		defer a.mobileKeepAlive.mu.Unlock()
		if a.mobileKeepAlive.backend != nil {
			return
		}
		if err != nil {
			if !errors.Is(err, errors.ErrUnsupported) {
				a.mobileKeepAlive.lastStatus.LastError = err.Error()
			}
			return
		}
		a.mobileKeepAlive.backend = svc
	})
	a.mobileKeepAlive.mu.Lock()
	defer a.mobileKeepAlive.mu.Unlock()
	return a.mobileKeepAlive.backend
}

func (a *app) mobileKeepAliveSnapshot() mobilekeepalive.Status {
	a.mobileKeepAlive.mu.Lock()
	defer a.mobileKeepAlive.mu.Unlock()
	return a.mobileKeepAlive.lastStatus
}

// startDesktopWakeRecovery registers OS power resume and network-change hooks
// on desktop (macOS) so waking from sleep on the same interface immediately
// verifies and fast-resumes stale remote sockets instead of waiting for passive
// keepalive timeouts.
func (a *app) startDesktopWakeRecovery() {
	if a == nil || !a.isDesktopPlatform() || !a.runtimeReady {
		return
	}
	a.mobileKeepAlive.mu.Lock()
	if a.mobileKeepAlive.started {
		a.mobileKeepAlive.mu.Unlock()
		return
	}
	a.mobileKeepAlive.started = true
	if a.mobileKeepAlive.healthChecking == nil {
		a.mobileKeepAlive.healthChecking = make(map[string]bool)
	}
	a.mobileKeepAlive.mu.Unlock()

	resumeOff := mygo.Power.OnResume(func() {
		a.onMobileConnectionWake("power_resume")
	})
	netOff := mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
		if !st.Online {
			return
		}
		a.onMobileConnectionWake("network_changed")
	})

	a.mobileKeepAlive.mu.Lock()
	if a.mobileKeepAlive.started {
		a.mobileKeepAlive.resumeOff = resumeOff
		a.mobileKeepAlive.netOff = netOff
		a.mobileKeepAlive.mu.Unlock()
	} else {
		a.mobileKeepAlive.mu.Unlock()
		resumeOff()
		netOff()
	}
}

// startMobileKeepAliveRuntime wires OS background execution assertions, silent
// audio keep-alive (on iOS), Power suspend/resume hooks, and OS network change
// callbacks so mobile connections survive backgrounding and recover instantly.
func (a *app) startMobileKeepAliveRuntime() {
	if a == nil || a.isDesktopPlatform() {
		return
	}
	a.mobileKeepAlive.mu.Lock()
	if a.mobileKeepAlive.started {
		a.mobileKeepAlive.mu.Unlock()
		a.syncMobileKeepAlive()
		return
	}
	a.mobileKeepAlive.started = true
	if a.mobileKeepAlive.healthChecking == nil {
		a.mobileKeepAlive.healthChecking = make(map[string]bool)
	}
	cfgCh := make(chan mobilekeepalive.Config, 1)
	cfgDone := make(chan struct{})
	a.mobileKeepAlive.configCh = cfgCh
	a.mobileKeepAlive.configDone = cfgDone
	a.mobileKeepAlive.mu.Unlock()

	svc := a.ensureMobileKeepAliveBackend()
	if svc != nil {
		go a.runMobileKeepAliveConfigWorker(svc, cfgCh, cfgDone)

		watchCtx, cancel := context.WithCancel(context.Background())
		a.mobileKeepAlive.mu.Lock()
		if a.mobileKeepAlive.started {
			a.mobileKeepAlive.watchCancel = cancel
		} else {
			a.mobileKeepAlive.mu.Unlock()
			cancel()
			return
		}
		a.mobileKeepAlive.mu.Unlock()

		go func() {
			for st, err := range svc.WatchEvents(watchCtx) {
				if watchCtx.Err() != nil || err != nil {
					return
				}
				a.handleMobileKeepAliveStatus(st)
			}
		}()
	} else {
		close(cfgDone)
	}

	if a.runtimeReady {
		suspendOff := mygo.Power.OnSuspend(func() {
			a.onMobilePowerSuspend()
		})
		resumeOff := mygo.Power.OnResume(func() {
			a.onMobilePowerResume()
		})
		netOff := mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
			a.onMobileNetworkChanged(st)
		})
		a.mobileKeepAlive.mu.Lock()
		if a.mobileKeepAlive.started {
			a.mobileKeepAlive.suspendOff = suspendOff
			a.mobileKeepAlive.resumeOff = resumeOff
			a.mobileKeepAlive.netOff = netOff
			a.mobileKeepAlive.mu.Unlock()
		} else {
			a.mobileKeepAlive.mu.Unlock()
			suspendOff()
			resumeOff()
			netOff()
			return
		}
	}

	a.syncMobileKeepAlive()
}

func (a *app) runMobileKeepAliveConfigWorker(svc mobileKeepAliveBackend, ch <-chan mobilekeepalive.Config, done chan<- struct{}) {
	defer close(done)
	for cfg := range ch {
		st, err := svc.Configure(cfg)
		if err != nil {
			continue
		}
		a.mobileKeepAlive.mu.Lock()
		a.mobileKeepAlive.lastStatus = st
		a.mobileKeepAlive.mu.Unlock()
	}
}

func (a *app) stopMobileKeepAliveRuntime() {
	if a == nil {
		return
	}
	a.mobileKeepAlive.mu.Lock()
	wasStarted := a.mobileKeepAlive.started
	a.mobileKeepAlive.started = false
	a.mobileKeepAlive.configured = false
	watchCancel := a.mobileKeepAlive.watchCancel
	a.mobileKeepAlive.watchCancel = nil
	suspendOff := a.mobileKeepAlive.suspendOff
	a.mobileKeepAlive.suspendOff = nil
	resumeOff := a.mobileKeepAlive.resumeOff
	a.mobileKeepAlive.resumeOff = nil
	netOff := a.mobileKeepAlive.netOff
	a.mobileKeepAlive.netOff = nil
	cfgCh := a.mobileKeepAlive.configCh
	a.mobileKeepAlive.configCh = nil
	cfgDone := a.mobileKeepAlive.configDone
	a.mobileKeepAlive.configDone = nil
	svc := a.mobileKeepAlive.backend
	a.mobileKeepAlive.mu.Unlock()

	if !wasStarted && svc == nil {
		return
	}
	if suspendOff != nil {
		suspendOff()
	}
	if resumeOff != nil {
		resumeOff()
	}
	if netOff != nil {
		netOff()
	}
	if watchCancel != nil {
		watchCancel()
	}
	if cfgCh != nil {
		close(cfgCh)
		if cfgDone != nil {
			<-cfgDone
		}
	}
	if svc != nil {
		_, _ = svc.Configure(mobilekeepalive.Config{})
		_ = svc.Close()
	}
}

func (a *app) handleMobileKeepAliveStatus(st mobilekeepalive.Status) {
	switch st.LastEvent {
	case "user_screenshot", "screen_recording_started", "screen_recording_stopped":
		a.recordDiag("mobile", "capture_event", map[string]any{"event": st.LastEvent})
		a.runHubUIUpdate(func() {
			a.onMobileCaptureEvent(st.LastEvent, time.Now())
		})
		return
	}

	a.mobileKeepAlive.mu.Lock()
	prev := a.mobileKeepAlive.lastStatus
	a.mobileKeepAlive.lastStatus = st
	a.mobileKeepAlive.inBackground = st.InBackground
	a.mobileKeepAlive.mu.Unlock()

	if prev.LastEvent != st.LastEvent || prev.AudioKeepAliveActive != st.AudioKeepAliveActive || prev.LastError != st.LastError {
		a.recordDiag("mobile", "keepalive_event", map[string]any{
			"event":        st.LastEvent,
			"in_bg":        st.InBackground,
			"audio_active": st.AudioKeepAliveActive,
			"bg_task":      st.BackgroundTaskActive,
			"remaining_s":  st.BackgroundRemainingSecs,
			"error":        st.LastError,
		})
		a.runHubUIUpdate(func() {
			a.invalidateAllWindows()
		})
	}

	switch st.LastEvent {
	case "foreground", "audio_resumed":
		a.onMobileConnectionWake("keepalive_" + st.LastEvent)
	}
}

func (a *app) onMobilePowerSuspend() {
	if a == nil || a.allowQuit {
		return
	}
	a.mobileKeepAlive.mu.Lock()
	a.mobileKeepAlive.inBackground = true
	a.mobileKeepAlive.mu.Unlock()
	a.syncMobileKeepAlive()
	a.recordDiag("mobile", "background_entered", map[string]any{
		"keepalive_enabled":  a.prefs.Network.BackgroundKeepAlive,
		"active_connections": a.activeRemoteHostConnectionCount(),
	})
}

func (a *app) onMobilePowerResume() {
	if a == nil || a.allowQuit {
		return
	}
	a.mobileKeepAlive.mu.Lock()
	a.mobileKeepAlive.inBackground = false
	a.mobileKeepAlive.mu.Unlock()
	a.syncMobileKeepAlive()
	a.onMobileConnectionWake("power_resume")
}

func (a *app) onMobileNetworkChanged(st mygo.NetworkStatus) {
	if a == nil || a.allowQuit {
		return
	}
	a.recordDiag("mobile", "network_changed", map[string]any{
		"online":  st.Online,
		"metered": st.Metered,
	})
	if st.Online {
		a.onMobileConnectionWake("network_changed")
	}
}

// activeRemoteHostConnectionCount returns how many remote hosts are currently
// connected, connecting, or awaiting automatic reconnect. When zero, iOS
// background audio keep-alive stays disarmed so idle battery drain is zero.
func (a *app) activeRemoteHostConnectionCount() int {
	if a == nil {
		return 0
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	count := 0
	for _, st := range a.hub.conns {
		if st == nil || st.stopRequested || st.record.Disabled {
			continue
		}
		if len(dialableEndpointsForHost(st.record)) == 0 {
			continue
		}
		if st.connected || st.connecting || st.retryAttempt > 0 {
			count++
		}
	}
	return count
}

// syncMobileKeepAlive pushes the desired keep-alive policy to the native mobile
// service whenever connection count or user preferences change (dirty-checked).
func (a *app) syncMobileKeepAlive() {
	if a == nil || a.isDesktopPlatform() {
		return
	}
	enabled := !a.allowQuit && a.prefs.Network.BackgroundKeepAlive
	activeConns := 0
	if enabled {
		activeConns = a.activeRemoteHostConnectionCount()
	}
	want := mobilekeepalive.Config{
		Enabled:           enabled,
		SilentAudio:       enabled,
		ActiveConnections: activeConns,
	}

	a.mobileKeepAlive.mu.Lock()
	if !a.mobileKeepAlive.started {
		a.mobileKeepAlive.mu.Unlock()
		return
	}
	if a.mobileKeepAlive.configured && a.mobileKeepAlive.lastConfig == want {
		a.mobileKeepAlive.mu.Unlock()
		return
	}
	a.mobileKeepAlive.configured = true
	a.mobileKeepAlive.lastConfig = want
	cfgCh := a.mobileKeepAlive.configCh
	svc := a.mobileKeepAlive.backend
	a.mobileKeepAlive.mu.Unlock()

	if svc == nil {
		return
	}
	if !a.runtimeReady {
		// Synchronous path in headless unit tests for deterministic assertions.
		if st, err := svc.Configure(want); err == nil {
			a.mobileKeepAlive.mu.Lock()
			a.mobileKeepAlive.lastStatus = st
			a.mobileKeepAlive.mu.Unlock()
		}
		return
	}
	if cfgCh == nil {
		return
	}
	// Replace any older pending config in the 1-slot channel so the native
	// service always converges to the latest state without blocking UI callers.
	select {
	case cfgCh <- want:
	default:
		select {
		case <-cfgCh:
		default:
		}
		select {
		case cfgCh <- want:
		default:
		}
	}
}

// onMobileConnectionWake verifies every remote connection immediately on
// foreground resume or network transition so silent OS-sleep / NAT drops never
// linger as zombie "connected" sockets, and wakes disconnected hosts out of
// exponential backoff immediately.
func (a *app) onMobileConnectionWake(reason string) {
	if a == nil || a.allowQuit {
		return
	}
	now := time.Now()
	a.mobileKeepAlive.mu.Lock()
	if reason != "network_changed" && !a.mobileKeepAlive.lastWakeAt.IsZero() && now.Sub(a.mobileKeepAlive.lastWakeAt) < mobileWakeDebounceWindow {
		a.mobileKeepAlive.mu.Unlock()
		return
	}
	a.mobileKeepAlive.lastWakeAt = now
	a.mobileKeepAlive.mu.Unlock()

	a.verifyAndRecoverRemoteHosts(reason)
	a.notifyNetworkPathChanged()
	a.drainMobileOutboxForAllConnected()
}

// verifyAndRecoverRemoteHosts actively pings every remote host that believes it
// is connected (catching dead half-open sockets after background sleep or NAT
// expiry) and immediately wakes disconnected hosts out of retry backoff.
func (a *app) verifyAndRecoverRemoteHosts(reason string) {
	if a == nil || a.allowQuit {
		return
	}
	type liveTarget struct {
		sid    string
		gen    uint64
		client *kongd.Client
	}
	var live []liveTarget
	var toDial []string

	a.hub.mu.Lock()
	for sid, st := range a.hub.conns {
		if st == nil || st.stopRequested || st.record.Disabled {
			continue
		}
		if st.connected && st.client != nil {
			live = append(live, liveTarget{sid: sid, gen: st.gen, client: st.client})
			continue
		}
		if !st.connecting && len(dialableEndpointsForHost(st.record)) > 0 {
			st.retryAttempt = 0
			toDial = append(toDial, sid)
		}
	}
	a.hub.mu.Unlock()

	for _, sid := range toDial {
		a.connectRemoteHostAsync(sid)
	}

	probeTimeout := a.mobileKeepAlive.probeTimeout
	if probeTimeout <= 0 {
		probeTimeout = mobileResumeProbeTimeout
	}

	for _, tgt := range live {
		a.mobileKeepAlive.mu.Lock()
		if a.mobileKeepAlive.healthChecking == nil {
			a.mobileKeepAlive.healthChecking = make(map[string]bool)
		}
		if a.mobileKeepAlive.healthChecking[tgt.sid] {
			a.mobileKeepAlive.mu.Unlock()
			continue
		}
		a.mobileKeepAlive.healthChecking[tgt.sid] = true
		a.mobileKeepAlive.mu.Unlock()

		go func(t liveTarget) {
			defer func() {
				a.mobileKeepAlive.mu.Lock()
				delete(a.mobileKeepAlive.healthChecking, t.sid)
				a.mobileKeepAlive.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			err := t.client.Ping(ctx)
			cancel()
			if err == nil {
				return
			}
			a.recordDiag("server", "zombie_detected", map[string]any{
				"server_id": t.sid,
				"reason":    reason,
				"error":     truncateDiagError(err.Error(), 180),
			})
			a.runHubUIUpdate(func() {
				a.recoverStaleRemoteHost(t.sid, t.gen, t.client, err)
			})
		}(tgt)
	}
}
