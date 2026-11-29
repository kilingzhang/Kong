package main

import (
	"context"
	"errors"
	"iter"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/mobilekeepalive"
	"kong/internal/transport/meshconn"
)

type mobileKeepAliveBackend interface {
	Configure(cfg mobilekeepalive.Config) (mobilekeepalive.Status, error)
	Status() (mobilekeepalive.Status, error)
	WatchEvents(ctx context.Context) iter.Seq2[mobilekeepalive.Status, error]
	ExportRecentCapture(ctx context.Context, kind string) (string, error)
	Close() error
}

type mobileKeepAliveState struct {
	mu             sync.Mutex
	initOnce       sync.Once
	backend        mobileKeepAliveBackend
	started        bool
	inBackground   bool
	configured     bool
	lastConfig     mobilekeepalive.Config
	lastStatus     mobilekeepalive.Status
	watchCancel    context.CancelFunc
	suspendOff     func()
	resumeOff      func()
	netOff         func()
	lastWakeAt     time.Time
	healthChecking bool
	configCh       chan mobilekeepalive.Config
	configDone     chan struct{}
	probeTimeout   time.Duration // test hook; defaults to mobileResumeProbeTimeout
}

const (
	mobileResumeProbeTimeout = 2500 * time.Millisecond
	mobileWakeDebounceWindow = 500 * time.Millisecond
)

func (a *app) ensureMobileKeepAliveBackend() mobileKeepAliveBackend {
	a.subsystems.mobileKeepAlive.mu.Lock()
	b := a.subsystems.mobileKeepAlive.backend
	a.subsystems.mobileKeepAlive.mu.Unlock()
	if b != nil {
		return b
	}
	a.subsystems.mobileKeepAlive.initOnce.Do(func() {
		svc, err := mobilekeepalive.NewService()
		a.subsystems.mobileKeepAlive.mu.Lock()
		defer a.subsystems.mobileKeepAlive.mu.Unlock()
		if a.subsystems.mobileKeepAlive.backend != nil {
			return
		}
		if err != nil {
			if !errors.Is(err, errors.ErrUnsupported) {
				a.subsystems.mobileKeepAlive.lastStatus.LastError = err.Error()
			}
			return
		}
		a.subsystems.mobileKeepAlive.backend = svc
	})
	a.subsystems.mobileKeepAlive.mu.Lock()
	defer a.subsystems.mobileKeepAlive.mu.Unlock()
	return a.subsystems.mobileKeepAlive.backend
}

func (a *app) mobileKeepAliveSnapshot() mobilekeepalive.Status {
	a.subsystems.mobileKeepAlive.mu.Lock()
	defer a.subsystems.mobileKeepAlive.mu.Unlock()
	return a.subsystems.mobileKeepAlive.lastStatus
}

func (a *app) isMobileInBackground() bool {
	if a == nil {
		return false
	}
	a.subsystems.mobileKeepAlive.mu.Lock()
	bg := a.subsystems.mobileKeepAlive.inBackground
	a.subsystems.mobileKeepAlive.mu.Unlock()
	return bg
}

// startDesktopWakeRecovery registers OS power resume and network-change hooks
// on desktop (macOS) so waking from sleep on the same interface immediately
// verifies and fast-resumes stale remote sockets instead of waiting for passive
// keepalive timeouts.
func (a *app) startDesktopWakeRecovery() {
	if a == nil || !a.isDesktopPlatform() || !a.winLifecycle.runtimeReady {
		return
	}
	a.subsystems.mobileKeepAlive.mu.Lock()
	if a.subsystems.mobileKeepAlive.started {
		a.subsystems.mobileKeepAlive.mu.Unlock()
		return
	}
	a.subsystems.mobileKeepAlive.started = true
	a.subsystems.mobileKeepAlive.mu.Unlock()

	resumeOff := mygo.Power.OnResume(func() {
		a.onMobileConnectionWake("power_resume")
	})
	netOff := mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
		if !st.Online {
			return
		}
		a.onMobileConnectionWake("network_changed")
	})

	a.subsystems.mobileKeepAlive.mu.Lock()
	if a.subsystems.mobileKeepAlive.started {
		a.subsystems.mobileKeepAlive.resumeOff = resumeOff
		a.subsystems.mobileKeepAlive.netOff = netOff
		a.subsystems.mobileKeepAlive.mu.Unlock()
	} else {
		a.subsystems.mobileKeepAlive.mu.Unlock()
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
	a.subsystems.mobileKeepAlive.mu.Lock()
	if a.subsystems.mobileKeepAlive.started {
		a.subsystems.mobileKeepAlive.mu.Unlock()
		a.syncMobileKeepAlive()
		return
	}
	a.subsystems.mobileKeepAlive.started = true
	cfgCh := make(chan mobilekeepalive.Config, 1)
	cfgDone := make(chan struct{})
	a.subsystems.mobileKeepAlive.configCh = cfgCh
	a.subsystems.mobileKeepAlive.configDone = cfgDone
	a.subsystems.mobileKeepAlive.mu.Unlock()

	svc := a.ensureMobileKeepAliveBackend()
	if svc != nil {
		go a.runMobileKeepAliveConfigWorker(svc, cfgCh, cfgDone)

		watchCtx, cancel := context.WithCancel(context.Background())
		a.subsystems.mobileKeepAlive.mu.Lock()
		if a.subsystems.mobileKeepAlive.started {
			a.subsystems.mobileKeepAlive.watchCancel = cancel
		} else {
			a.subsystems.mobileKeepAlive.mu.Unlock()
			cancel()
			return
		}
		a.subsystems.mobileKeepAlive.mu.Unlock()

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

	if a.winLifecycle.runtimeReady {
		suspendOff := mygo.Power.OnSuspend(func() {
			a.onMobilePowerSuspend()
		})
		resumeOff := mygo.Power.OnResume(func() {
			a.onMobilePowerResume()
		})
		netOff := mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
			a.onMobileNetworkChanged(st)
		})
		a.subsystems.mobileKeepAlive.mu.Lock()
		if a.subsystems.mobileKeepAlive.started {
			a.subsystems.mobileKeepAlive.suspendOff = suspendOff
			a.subsystems.mobileKeepAlive.resumeOff = resumeOff
			a.subsystems.mobileKeepAlive.netOff = netOff
			a.subsystems.mobileKeepAlive.mu.Unlock()
		} else {
			a.subsystems.mobileKeepAlive.mu.Unlock()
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
		a.subsystems.mobileKeepAlive.mu.Lock()
		a.subsystems.mobileKeepAlive.lastStatus = st
		a.subsystems.mobileKeepAlive.mu.Unlock()
	}
}

func (a *app) stopMobileKeepAliveRuntime() {
	if a == nil {
		return
	}
	a.subsystems.mobileKeepAlive.mu.Lock()
	wasStarted := a.subsystems.mobileKeepAlive.started
	a.subsystems.mobileKeepAlive.started = false
	a.subsystems.mobileKeepAlive.configured = false
	watchCancel := a.subsystems.mobileKeepAlive.watchCancel
	a.subsystems.mobileKeepAlive.watchCancel = nil
	suspendOff := a.subsystems.mobileKeepAlive.suspendOff
	a.subsystems.mobileKeepAlive.suspendOff = nil
	resumeOff := a.subsystems.mobileKeepAlive.resumeOff
	a.subsystems.mobileKeepAlive.resumeOff = nil
	netOff := a.subsystems.mobileKeepAlive.netOff
	a.subsystems.mobileKeepAlive.netOff = nil
	cfgCh := a.subsystems.mobileKeepAlive.configCh
	a.subsystems.mobileKeepAlive.configCh = nil
	cfgDone := a.subsystems.mobileKeepAlive.configDone
	a.subsystems.mobileKeepAlive.configDone = nil
	svc := a.subsystems.mobileKeepAlive.backend
	a.subsystems.mobileKeepAlive.mu.Unlock()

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
		a.shell().RecordDiag("mobile", "capture_event", map[string]any{"event": st.LastEvent})
		a.runHubUIUpdate(func() {
			a.shell().OnMobileCaptureEvent(st.LastEvent, time.Now())
		})
		return
	}

	a.subsystems.mobileKeepAlive.mu.Lock()
	prev := a.subsystems.mobileKeepAlive.lastStatus
	a.subsystems.mobileKeepAlive.lastStatus = st
	a.subsystems.mobileKeepAlive.inBackground = st.InBackground
	a.subsystems.mobileKeepAlive.mu.Unlock()

	if prev.LastEvent != st.LastEvent || prev.AudioKeepAliveActive != st.AudioKeepAliveActive || prev.LastError != st.LastError {
		a.shell().RecordDiag("mobile", "keepalive_event", map[string]any{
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
	case "foreground":
		a.onMobileConnectionWake("keepalive_" + st.LastEvent)
		a.runHubUIUpdate(func() {
			a.markVisibleActiveSessionRead()
			a.invalidateAllWindows()
		})
	case "audio_resumed":
		a.onMobileConnectionWake("keepalive_" + st.LastEvent)
	}
}

func (a *app) onMobilePowerSuspend() {
	if a == nil || a.allowQuit {
		return
	}
	a.subsystems.mobileKeepAlive.mu.Lock()
	a.subsystems.mobileKeepAlive.inBackground = true
	a.subsystems.mobileKeepAlive.mu.Unlock()
	a.syncMobileKeepAlive()
	a.shell().RecordDiag("mobile", "background_entered", map[string]any{
		"keepalive_enabled":  a.prefs.Network.BackgroundKeepAlive,
		"active_connections": a.activeRemoteHostConnectionCount(),
	})
}

func (a *app) onMobilePowerResume() {
	if a == nil || a.allowQuit {
		return
	}
	a.subsystems.mobileKeepAlive.mu.Lock()
	a.subsystems.mobileKeepAlive.inBackground = false
	a.subsystems.mobileKeepAlive.mu.Unlock()
	a.syncMobileKeepAlive()
	a.onMobileConnectionWake("power_resume")
	a.runHubUIUpdate(func() {
		a.markVisibleActiveSessionRead()
		a.invalidateAllWindows()
	})
}

func (a *app) onMobileNetworkChanged(st mygo.NetworkStatus) {
	if a == nil || a.allowQuit {
		return
	}
	a.shell().RecordDiag("mobile", "network_changed", map[string]any{
		"online":  st.Online,
		"metered": st.Metered,
	})
	if st.Online {
		a.onMobileConnectionWake("network_changed")
	}
}

// activeRemoteHostConnectionCount reports 1 when the single ingress gateway is
// active on a mobile/remote client, or 0 when idle so iOS background audio
// keep-alive stays disarmed with zero idle battery drain.
func (a *app) activeRemoteHostConnectionCount() int {
	if a == nil {
		return 0
	}
	if a.server.connected || a.server.connecting {
		return 1
	}
	if gw := a.gateway(); gw != nil && gw.Connected() {
		return 1
	}
	return 0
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

	a.subsystems.mobileKeepAlive.mu.Lock()
	if !a.subsystems.mobileKeepAlive.started {
		a.subsystems.mobileKeepAlive.mu.Unlock()
		return
	}
	if a.subsystems.mobileKeepAlive.configured && a.subsystems.mobileKeepAlive.lastConfig == want {
		a.subsystems.mobileKeepAlive.mu.Unlock()
		return
	}
	a.subsystems.mobileKeepAlive.configured = true
	a.subsystems.mobileKeepAlive.lastConfig = want
	cfgCh := a.subsystems.mobileKeepAlive.configCh
	svc := a.subsystems.mobileKeepAlive.backend
	a.subsystems.mobileKeepAlive.mu.Unlock()

	if svc == nil {
		return
	}
	if !a.winLifecycle.runtimeReady {
		// Synchronous path in headless unit tests for deterministic assertions.
		if st, err := svc.Configure(want); err == nil {
			a.subsystems.mobileKeepAlive.mu.Lock()
			a.subsystems.mobileKeepAlive.lastStatus = st
			a.subsystems.mobileKeepAlive.mu.Unlock()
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
	a.subsystems.mobileKeepAlive.mu.Lock()
	if reason != "network_changed" && !a.subsystems.mobileKeepAlive.lastWakeAt.IsZero() && now.Sub(a.subsystems.mobileKeepAlive.lastWakeAt) < mobileWakeDebounceWindow {
		a.subsystems.mobileKeepAlive.mu.Unlock()
		return
	}
	a.subsystems.mobileKeepAlive.lastWakeAt = now
	a.subsystems.mobileKeepAlive.mu.Unlock()

	a.verifyAndRecoverRemoteHosts(reason)
	if reason == "network_changed" || reason == "power_resume" {
		meshconn.NotifyIrohClientNetworkChanged()
		a.notifyNetworkPathChanged()
	}
	a.drainMobileOutboxForAllConnected()
}

// verifyAndRecoverRemoteHosts actively pings the single active ingress gateway
// on wake/network transition so silent OS-sleep or NAT drops recover immediately.
func (a *app) verifyAndRecoverRemoteHosts(reason string) {
	if a == nil || a.allowQuit {
		return
	}
	cli := a.activeKongdClient()
	if cli == nil {
		if !a.isDesktopPlatform() {
			a.triggerCloudMeshSync()
		}
		a.notifyNetworkPathChanged()
		return
	}
	a.subsystems.mobileKeepAlive.mu.Lock()
	if a.subsystems.mobileKeepAlive.healthChecking {
		a.subsystems.mobileKeepAlive.mu.Unlock()
		return
	}
	a.subsystems.mobileKeepAlive.healthChecking = true
	a.subsystems.mobileKeepAlive.mu.Unlock()

	probeTimeout := a.subsystems.mobileKeepAlive.probeTimeout
	if probeTimeout <= 0 {
		probeTimeout = mobileResumeProbeTimeout
	}
	gen := a.server.gen
	go func() {
		defer func() {
			a.subsystems.mobileKeepAlive.mu.Lock()
			a.subsystems.mobileKeepAlive.healthChecking = false
			a.subsystems.mobileKeepAlive.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		err := cli.Ping(ctx)
		cancel()
		if err == nil {
			return
		}
		a.shell().RecordDiag("server", "zombie_detected", map[string]any{
			"server_id": localServerID,
			"reason":    reason,
			"error":     truncateDiagError(err.Error(), 180),
		})
		// Attempt in-place fast resume using reconnect_token first so the
		// existing kongd.Client and clientID survive transient NAT drops.
		reconnCtx, reconnCancel := context.WithTimeout(context.Background(), 12*time.Second)
		boot, reconnErr := cli.Reconnect(reconnCtx)
		reconnCancel()
		if reconnErr == nil {
			a.runHubUIUpdate(func() {
				if a.server.gen == gen && !a.allowQuit {
					a.applyFastResumedGateway(cli, boot)
				}
			})
			return
		}
		a.runHubUIUpdate(func() {
			if a.server.gen == gen && !a.allowQuit {
				if !a.isDesktopPlatform() {
					a.notifyMobileSessionLost(reconnErr)
				} else {
					a.connectServerAsync()
				}
			}
		})
	}()
}
