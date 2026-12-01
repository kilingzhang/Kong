//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package antigravity

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"sync"
)

var (
	_ agentsvc.ProviderDriver              = (*Driver)(nil)
	_ agentsvc.CapabilitiesProvider        = (*Driver)(nil)
	_ agentsvc.StatusProvider              = (*Driver)(nil)
	_ agentsvc.BinaryManagerProvider       = (*Driver)(nil)
	_ agentsvc.AuthProvider                = (*Driver)(nil)
	_ agentsvc.ExternalSessionProvider     = (*Driver)(nil)
	_ agentsvc.HistoryProvider             = (*Driver)(nil)
	_ agentsvc.SessionForkDriver           = (*Driver)(nil)
	_ agentsvc.SessionRollbackDriver       = (*Driver)(nil)
	_ agentsvc.HandoffSampler              = (*Driver)(nil)
	_ agentsvc.CompactableDriver           = (*Driver)(nil)
	_ agentsvc.SessionInterruptDriver      = (*Driver)(nil)
	_ agentsvc.RuntimeModeLimitsProvider   = (*Driver)(nil)
	_ agentsvc.BackgroundWorkProvider      = (*Driver)(nil)
	_ agentsvc.DriverHistoryHook           = (*Driver)(nil)
	_ agentsvc.PendingRequestObserver      = (*Driver)(nil)
	_ agentsvc.TurnStallInspector          = (*Driver)(nil)
	_ agentsvc.ThreadLoadedChecker         = (*Driver)(nil)
	_ agentsvc.CustomConnAntigravityDriver = (*Driver)(nil)
	_ agentsvc.ResourceAbortDriver         = (*Driver)(nil)
	_ agentsvc.SessionLifecycleObserver    = (*Driver)(nil)
	_ agentsvc.CachedUsageLimitsProvider   = (*Driver)(nil)
	_ agentsvc.UsageLimitsProber           = (*Driver)(nil)
)

// Options configures an Antigravity ACP ProviderDriver.
type Options struct {
	Service              *agentsvc.Service
	ReleaseFeedURL       string
	ConnFactory          agentproto.AntigravityConnFactory
	MCPProvider          agentproto.AntigravityMCPProvider
	OnBinaryStateChanged func(agentproto.ProviderBinaryState)
	OnStatusChanged      func(agentproto.AntigravityStatus)
}

// Driver implements the dedicated first-class Antigravity ACP ProviderDriver.
type Driver struct {
	svc       *agentsvc.Service
	agy       antigravityState
	closedMu  sync.RWMutex
	closeOnce sync.Once
	closed    bool
}

// NewDriver constructs the dedicated first-class Antigravity ProviderDriver.
func NewDriver(opts Options) *Driver {
	d := &Driver{
		svc: opts.Service,
		agy: newAntigravityState(opts),
	}
	if opts.Service != nil {
		d.initAntigravityBinaryManager()
		d.initAntigravityRuntimeManager()
	}
	return d
}

// Name implements ProviderDriver.
func (d *Driver) Name() string { return agentproto.EngineAntigravity }

// HasCustomConnFactory reports whether a test/custom ACP connection factory is installed.
func (d *Driver) HasCustomConnFactory() bool {
	if d == nil {
		return false
	}
	d.agy.rt.mu.Lock()
	defer d.agy.rt.mu.Unlock()
	return d.agy.rt.connFactory != nil
}

// OpenSession creates a session binding backed by Driver's ACP runtime.
func (d *Driver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	d.closedMu.RLock()
	closed := d.closed
	d.closedMu.RUnlock()
	if closed {
		return nil, agentsvc.ErrDriverClosed
	}
	return newAntigravitySession(d, cfg), nil
}

// Close shuts down the driver's ACP processes, timers, and resource marker hooks.
func (d *Driver) Close() error {
	d.closeOnce.Do(func() {
		d.closedMu.Lock()
		d.closed = true
		d.closedMu.Unlock()
		if d.svc != nil {
			d.closeAntigravityBinaryManager()
			d.closeAntigravityRuntime()
			if d.svc.ResourceMarkers() != nil {
				d.agy.rt.spawnMu.Lock()
				if profileDir := d.svc.AntigravityProfileRootDir(); profileDir != "" {
					_ = agentsvc.UpdateAntigravityResourceHook(profileDir, false)
				}
				d.agy.rt.spawnMu.Unlock()
			}
		}
	})
	return nil
}

func (d *Driver) currentCapabilities() agentproto.ProviderCapabilities {
	caps := agentproto.DefaultCapabilitiesForEngine(agentproto.EngineAntigravity)
	if d != nil && d.svc != nil {
		caps.SupportsNonDestructiveSteer = d.antigravitySupportsNonDestructiveSteer()
		caps.SupportsManualCompact = d.antigravitySupportsManualCompact()
	}
	return caps
}
