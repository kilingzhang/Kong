package mobile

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

// KeepAliveBackend abstracts OS background assertions, silent audio keep-alive,
// and capture lifecycle notifications.
type KeepAliveBackend interface {
	Configure(cfg mobilekeepalive.Config) (mobilekeepalive.Status, error)
	Status() (mobilekeepalive.Status, error)
	WatchEvents(ctx context.Context) iter.Seq2[mobilekeepalive.Status, error]
	ExportRecentCapture(ctx context.Context, kind string) (string, error)
	Close() error
}

// KeepAliveState stores background assertion, audio session, and wake probe state.
type KeepAliveState struct {
	mu             sync.Mutex
	initOnce       sync.Once
	Backend        KeepAliveBackend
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
	ProbeTimeout   time.Duration
}

const (
	mobileResumeProbeTimeout = 2500 * time.Millisecond
	mobileWakeDebounceWindow = 500 * time.Millisecond
)

// EnsureKeepAliveBackend lazily initializes the platform keep-alive service.
func (c *Controller) EnsureKeepAliveBackend() KeepAliveBackend {
	if c == nil {
		return nil
	}
	c.KeepAlive.mu.Lock()
	b := c.KeepAlive.Backend
	c.KeepAlive.mu.Unlock()
	if b != nil {
		return b
	}
	c.KeepAlive.initOnce.Do(func() {
		svc, err := mobilekeepalive.NewService()
		c.KeepAlive.mu.Lock()
		defer c.KeepAlive.mu.Unlock()
		if c.KeepAlive.Backend != nil {
			return
		}
		if err != nil {
			if !errors.Is(err, errors.ErrUnsupported) {
				c.KeepAlive.lastStatus.LastError = err.Error()
			}
			return
		}
		c.KeepAlive.Backend = svc
	})
	c.KeepAlive.mu.Lock()
	defer c.KeepAlive.mu.Unlock()
	return c.KeepAlive.Backend
}

// KeepAliveSnapshot returns the last observed mobile keep-alive status.
func (c *Controller) KeepAliveSnapshot() mobilekeepalive.Status {
	if c == nil {
		return mobilekeepalive.Status{}
	}
	c.KeepAlive.mu.Lock()
	defer c.KeepAlive.mu.Unlock()
	return c.KeepAlive.lastStatus
}

// IsInBackground reports whether the mobile client is currently suspended/backgrounded.
func (c *Controller) IsInBackground() bool {
	if c == nil {
		return false
	}
	c.KeepAlive.mu.Lock()
	bg := c.KeepAlive.inBackground
	c.KeepAlive.mu.Unlock()
	return bg
}

// StartDesktopWakeRecovery registers OS power resume and network-change hooks
// on desktop (macOS) so waking from sleep immediately probes stale sockets.
func (c *Controller) StartDesktopWakeRecovery() {
	if c == nil || c.host == nil || !c.host.IsDesktopPlatform() || !c.host.RuntimeReady() {
		return
	}
	c.KeepAlive.mu.Lock()
	if c.KeepAlive.started {
		c.KeepAlive.mu.Unlock()
		return
	}
	c.KeepAlive.started = true
	c.KeepAlive.mu.Unlock()

	resumeOff := mygo.Power.OnResume(func() {
		c.OnConnectionWake("power_resume")
	})
	netOff := mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
		if !st.Online {
			return
		}
		c.OnConnectionWake("network_changed")
	})

	c.KeepAlive.mu.Lock()
	if c.KeepAlive.started {
		c.KeepAlive.resumeOff = resumeOff
		c.KeepAlive.netOff = netOff
		c.KeepAlive.mu.Unlock()
		return
	}
	c.KeepAlive.mu.Unlock()
	resumeOff()
	netOff()
}

// StartKeepAliveRuntime wires OS background assertions, silent audio keep-alive,
// power suspend/resume hooks, and network change callbacks on mobile.
func (c *Controller) StartKeepAliveRuntime() {
	if c == nil || c.host == nil || c.host.IsDesktopPlatform() {
		return
	}
	c.KeepAlive.mu.Lock()
	if c.KeepAlive.started {
		c.KeepAlive.mu.Unlock()
		c.SyncKeepAlive()
		return
	}
	c.KeepAlive.started = true
	cfgCh := make(chan mobilekeepalive.Config, 1)
	cfgDone := make(chan struct{})
	c.KeepAlive.configCh = cfgCh
	c.KeepAlive.configDone = cfgDone
	c.KeepAlive.mu.Unlock()

	svc := c.EnsureKeepAliveBackend()
	if svc != nil {
		go c.runKeepAliveConfigWorker(svc, cfgCh, cfgDone)

		watchCtx, cancel := context.WithCancel(context.Background())
		c.KeepAlive.mu.Lock()
		if c.KeepAlive.started {
			c.KeepAlive.watchCancel = cancel
		} else {
			c.KeepAlive.mu.Unlock()
			cancel()
			return
		}
		c.KeepAlive.mu.Unlock()

		go func() {
			for st, err := range svc.WatchEvents(watchCtx) {
				if watchCtx.Err() != nil || err != nil {
					return
				}
				c.HandleKeepAliveStatus(st)
			}
		}()
	} else {
		close(cfgDone)
	}

	if c.host.RuntimeReady() && !c.bindMobileRuntimeHooks() {
		return
	}
	c.SyncKeepAlive()
}

func (c *Controller) bindMobileRuntimeHooks() bool {
	suspendOff := mygo.Power.OnSuspend(func() {
		c.OnPowerSuspend()
	})
	resumeOff := mygo.Power.OnResume(func() {
		c.OnPowerResume()
	})
	netOff := mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
		c.onNetworkChanged(st)
	})
	c.KeepAlive.mu.Lock()
	if c.KeepAlive.started {
		c.KeepAlive.suspendOff = suspendOff
		c.KeepAlive.resumeOff = resumeOff
		c.KeepAlive.netOff = netOff
		c.KeepAlive.mu.Unlock()
		return true
	}
	c.KeepAlive.mu.Unlock()
	suspendOff()
	resumeOff()
	netOff()
	return false
}

func (c *Controller) runKeepAliveConfigWorker(svc KeepAliveBackend, ch <-chan mobilekeepalive.Config, done chan<- struct{}) {
	defer close(done)
	for cfg := range ch {
		st, err := svc.Configure(cfg)
		if err != nil {
			continue
		}
		c.KeepAlive.mu.Lock()
		c.KeepAlive.lastStatus = st
		c.KeepAlive.mu.Unlock()
	}
}

// StopKeepAliveRuntime tears down OS hooks, watchers, and background assertions.
func (c *Controller) StopKeepAliveRuntime() {
	if c == nil {
		return
	}
	c.KeepAlive.mu.Lock()
	wasStarted := c.KeepAlive.started
	c.KeepAlive.started = false
	c.KeepAlive.configured = false
	watchCancel := c.KeepAlive.watchCancel
	c.KeepAlive.watchCancel = nil
	suspendOff := c.KeepAlive.suspendOff
	c.KeepAlive.suspendOff = nil
	resumeOff := c.KeepAlive.resumeOff
	c.KeepAlive.resumeOff = nil
	netOff := c.KeepAlive.netOff
	c.KeepAlive.netOff = nil
	cfgCh := c.KeepAlive.configCh
	c.KeepAlive.configCh = nil
	cfgDone := c.KeepAlive.configDone
	c.KeepAlive.configDone = nil
	svc := c.KeepAlive.Backend
	c.KeepAlive.mu.Unlock()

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

// HandleKeepAliveStatus processes lifecycle and capture notifications from OS keep-alive.
func (c *Controller) HandleKeepAliveStatus(st mobilekeepalive.Status) {
	if c == nil || c.host == nil {
		return
	}
	switch st.LastEvent {
	case "user_screenshot", "screen_recording_started", "screen_recording_stopped":
		c.host.RecordDiag("mobile", "capture_event", map[string]any{"event": st.LastEvent})
		c.host.RunUI(func() {
			c.host.OnMobileCaptureEvent(st.LastEvent, time.Now())
		})
		return
	}

	c.KeepAlive.mu.Lock()
	prev := c.KeepAlive.lastStatus
	c.KeepAlive.lastStatus = st
	c.KeepAlive.inBackground = st.InBackground
	c.KeepAlive.mu.Unlock()

	if prev.LastEvent != st.LastEvent || prev.AudioKeepAliveActive != st.AudioKeepAliveActive || prev.LastError != st.LastError {
		c.host.RecordDiag("mobile", "keepalive_event", map[string]any{
			"event":        st.LastEvent,
			"in_bg":        st.InBackground,
			"audio_active": st.AudioKeepAliveActive,
			"bg_task":      st.BackgroundTaskActive,
			"remaining_s":  st.BackgroundRemainingSecs,
			"error":        st.LastError,
		})
		c.host.RunUI(func() {
			c.host.InvalidateAllWindows()
		})
	}

	switch st.LastEvent {
	case "foreground":
		c.OnConnectionWake("keepalive_" + st.LastEvent)
		c.host.RunUI(func() {
			c.host.MarkVisibleActiveSessionRead()
			c.host.InvalidateAllWindows()
		})
	case "audio_resumed":
		c.OnConnectionWake("keepalive_" + st.LastEvent)
	}
}

// OnPowerSuspend records background entry and syncs keep-alive policy.
func (c *Controller) OnPowerSuspend() {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	c.KeepAlive.mu.Lock()
	c.KeepAlive.inBackground = true
	c.KeepAlive.mu.Unlock()
	c.SyncKeepAlive()
	c.host.RecordDiag("mobile", "background_entered", map[string]any{
		"keepalive_enabled":  c.host.BackgroundKeepAliveEnabled(),
		"active_connections": c.host.ActiveRemoteHostConnectionCount(),
	})
}

// OnPowerResume clears background state, syncs keep-alive, and wakes connections.
func (c *Controller) OnPowerResume() {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	c.KeepAlive.mu.Lock()
	c.KeepAlive.inBackground = false
	c.KeepAlive.mu.Unlock()
	c.SyncKeepAlive()
	c.OnConnectionWake("power_resume")
	c.host.RunUI(func() {
		c.host.MarkVisibleActiveSessionRead()
		c.host.InvalidateAllWindows()
	})
}

func (c *Controller) onNetworkChanged(st mygo.NetworkStatus) {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	c.host.RecordDiag("mobile", "network_changed", map[string]any{
		"online":  st.Online,
		"metered": st.Metered,
	})
	if st.Online {
		c.OnConnectionWake("network_changed")
	}
}

// SyncKeepAlive pushes dirty-checked keep-alive configuration to the native service.
func (c *Controller) SyncKeepAlive() {
	if c == nil || c.host == nil || c.host.IsDesktopPlatform() {
		return
	}
	enabled := !c.host.AllowQuit() && c.host.BackgroundKeepAliveEnabled()
	activeConns := 0
	if enabled {
		activeConns = c.host.ActiveRemoteHostConnectionCount()
	}
	want := mobilekeepalive.Config{
		Enabled:           enabled,
		SilentAudio:       enabled,
		ActiveConnections: activeConns,
	}

	c.KeepAlive.mu.Lock()
	if !c.KeepAlive.started {
		c.KeepAlive.mu.Unlock()
		return
	}
	if c.KeepAlive.configured && c.KeepAlive.lastConfig == want {
		c.KeepAlive.mu.Unlock()
		return
	}
	c.KeepAlive.configured = true
	c.KeepAlive.lastConfig = want
	cfgCh := c.KeepAlive.configCh
	svc := c.KeepAlive.Backend
	c.KeepAlive.mu.Unlock()

	if svc == nil {
		return
	}
	if !c.host.RuntimeReady() {
		if st, err := svc.Configure(want); err == nil {
			c.KeepAlive.mu.Lock()
			c.KeepAlive.lastStatus = st
			c.KeepAlive.mu.Unlock()
		}
		return
	}
	if cfgCh == nil {
		return
	}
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

// OnConnectionWake verifies active gateway connections on wake/network changes
// and drains pending offline outbox entries.
func (c *Controller) OnConnectionWake(reason string) {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	now := time.Now()
	c.KeepAlive.mu.Lock()
	if reason != "network_changed" && !c.KeepAlive.lastWakeAt.IsZero() && now.Sub(c.KeepAlive.lastWakeAt) < mobileWakeDebounceWindow {
		c.KeepAlive.mu.Unlock()
		return
	}
	c.KeepAlive.lastWakeAt = now
	c.KeepAlive.mu.Unlock()

	c.verifyAndRecoverRemoteHosts(reason)
	if reason == "network_changed" || reason == "power_resume" {
		meshconn.NotifyIrohClientNetworkChanged()
		c.host.NotifyNetworkPathChanged()
	}
	c.host.DrainMobileOutboxForAllConnected()
}

func (c *Controller) verifyAndRecoverRemoteHosts(reason string) {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	cli := c.host.ActiveKongdClient()
	if cli == nil {
		if !c.host.IsDesktopPlatform() {
			c.host.TriggerCloudMeshSync()
			if shouldProbeOfflineGatewayOnWake(reason) {
				c.host.ProbeMobileIngressIfOffline()
			}
		}
		c.host.NotifyNetworkPathChanged()
		return
	}
	c.KeepAlive.mu.Lock()
	if c.KeepAlive.healthChecking {
		c.KeepAlive.mu.Unlock()
		return
	}
	c.KeepAlive.healthChecking = true
	c.KeepAlive.mu.Unlock()

	probeTimeout := c.KeepAlive.ProbeTimeout
	if probeTimeout <= 0 {
		probeTimeout = mobileResumeProbeTimeout
	}
	gen := c.host.ServerGen()
	go func() {
		defer func() {
			c.KeepAlive.mu.Lock()
			c.KeepAlive.healthChecking = false
			c.KeepAlive.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		err := cli.Ping(ctx)
		cancel()
		if err == nil {
			return
		}
		c.host.RecordDiag("server", "zombie_detected", map[string]any{
			"server_id": localServerID,
			"reason":    reason,
			"error":     truncateDiagError(err.Error(), 180),
		})
		reconnCtx, reconnCancel := context.WithTimeout(context.Background(), 12*time.Second)
		boot, reconnErr := cli.Reconnect(reconnCtx)
		reconnCancel()
		if reconnErr == nil {
			c.host.RunUI(func() {
				if c.host.ServerGen() == gen && !c.host.AllowQuit() {
					c.host.ApplyFastResumedGateway(cli, boot)
				}
			})
			return
		}
		c.host.RunUI(func() {
			if c.host.ServerGen() == gen && !c.host.AllowQuit() {
				if !c.host.IsDesktopPlatform() {
					c.host.NotifyMobileSessionLost(reconnErr)
				} else {
					c.host.ConnectServerAsync()
				}
			}
		})
	}()
}

func shouldProbeOfflineGatewayOnWake(reason string) bool {
	switch reason {
	case "did_become_active", "keepalive_foreground", "power_resume":
		return true
	default:
		return false
	}
}
