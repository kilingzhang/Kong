//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"sync"

	"kong/internal/agentsvc"
)

var (
	_ agentsvc.ProviderDriver            = (*Driver)(nil)
	_ agentsvc.ProviderSession           = (*Session)(nil)
	_ agentsvc.CapabilitiesProvider      = (*Driver)(nil)
	_ agentsvc.StatusProvider            = (*Driver)(nil)
	_ agentsvc.BinaryManagerProvider     = (*Driver)(nil)
	_ agentsvc.AuthProvider              = (*Driver)(nil)
	_ agentsvc.ExternalSessionProvider   = (*Driver)(nil)
	_ agentsvc.HistoryProvider           = (*Driver)(nil)
	_ agentsvc.SessionForkDriver         = (*Driver)(nil)
	_ agentsvc.HandoffSampler            = (*Driver)(nil)
	_ agentsvc.CompactableDriver         = (*Driver)(nil)
	_ agentsvc.SessionInterruptDriver    = (*Driver)(nil)
	_ agentsvc.RuntimeModeLimitsProvider = (*Driver)(nil)
)

// Options configures the managed Antigravity ACP ProviderDriver.
type Options struct {
	Service *agentsvc.Service
}

// Driver implements agentsvc.ProviderDriver and capability interfaces for
// Antigravity ACP over the L1 agentsvc runtime bridge.
type Driver struct {
	svc      *agentsvc.Service
	closedMu sync.RWMutex
	closed   bool
}

// NewDriver constructs an Antigravity ProviderDriver backed by opts.Service.
func NewDriver(opts Options) *Driver {
	return &Driver{svc: opts.Service}
}

// Name returns `"antigravity"`.
func (d *Driver) Name() string {
	return agentsvc.DriverAntigravity
}

// OpenSession creates an Antigravity ProviderSession handle for cfg.
func (d *Driver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	d.closedMu.RLock()
	closed := d.closed
	d.closedMu.RUnlock()
	if closed {
		return nil, errors.New("antigravity driver closed")
	}
	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "acp:antigravity"
	}
	return &Session{
		svc:          d.svc,
		sessionID:    strings.TrimSpace(cfg.SessionID),
		instanceID:   instID,
		serverID:     strings.TrimSpace(cfg.ServerID),
		nativeThread: strings.TrimSpace(cfg.ResumeNativeThreadID),
		cwd:          strings.TrimSpace(cfg.Cwd),
		runtimeMode:  agentproto.NormalizeRuntimeMode(cfg.RuntimeMode),
		model:        strings.TrimSpace(cfg.Profile.Model),
		effort:       strings.TrimSpace(cfg.Profile.Effort),
		mcpURL:       strings.TrimSpace(cfg.MCPEndpointURL),
		mcpToken:     strings.TrimSpace(cfg.MCPBearerToken),
		toolsSig:     agentsvc.VisibleToolsSignature(cfg.DynamicTools),
		alive:        true,
	}, nil
}

// Close marks the driver closed for subsequent OpenSession calls.
func (d *Driver) Close() error {
	if d == nil {
		return nil
	}
	d.closedMu.Lock()
	d.closed = true
	d.closedMu.Unlock()
	return nil
}
