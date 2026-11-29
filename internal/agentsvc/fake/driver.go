//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package fake

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
)

// Options configures constructing a Fake ProviderDriver wired to an optional agentsvc.Service and DemoSuite hooks.
type Options struct {
	Client         *fakeagent.Client
	Service        *agentsvc.Service
	ComplianceMode bool
	SetLocale      func(string)
	SetStreamTick  func(time.Duration)
	CloseHook      func() error
}

// Driver adapts an in-memory *fakeagent.Client to agentsvc.ProviderDriver.
type Driver struct {
	client        *fakeagent.Client
	svc           *agentsvc.Service
	setLocale     func(string)
	setStreamTick func(time.Duration)
	closeHook     func() error
	limitsSeeded  atomic.Bool

	mu       sync.RWMutex
	closed   bool
	sessions map[*Session]struct{}
	limits   *kongproto.ProviderAccountLimits

	childMu  sync.Mutex
	children map[string]*childSubagentRecord
}

// NewDriver constructs a thin ProviderDriver backed by fakeagent.Client.
func NewDriver(client *fakeagent.Client) *Driver {
	return NewDriverWithOptions(Options{Client: client})
}

// NewDriverWithClientAny constructs a Fake ProviderDriver when the caller passes a *fakeagent.Client opaque value.
func NewDriverWithClientAny(svc *agentsvc.Service, client any) *Driver {
	c, _ := client.(*fakeagent.Client)
	return NewDriverWithOptions(Options{
		Client:  c,
		Service: svc,
	})
}

// NewDemoDriver constructs a Fake ProviderDriver wired to fakeagent's interactive demo suite.
func NewDemoDriver(svc *agentsvc.Service, assetsDir string, streamTick time.Duration) *Driver {
	cli, demo := fakeagent.NewDemoSuite(fakeagent.DemoSuiteConfig{
		Profile:    fakeagent.DemoProfileFull,
		StreamTick: streamTick,
		AssetsDir:  assetsDir,
	})
	return NewDriverWithOptions(Options{
		Client:        cli,
		Service:       svc,
		SetLocale:     demo.SetLocale,
		SetStreamTick: demo.SetStreamTick,
		CloseHook:     demo.Close,
	})
}

// NewDriverWithOptions constructs a ProviderDriver backed by fakeagent.Client and optional agentsvc/DemoSuite hooks.
func NewDriverWithOptions(opts Options) *Driver {
	client := opts.Client
	if client == nil {
		if opts.ComplianceMode {
			client = newComplianceClient()
		} else {
			client = fakeagent.NewClient(fakeagent.ClientConfig{
				Capabilities: fakeagent.DefaultCapabilities(),
			})
		}
	}
	d := &Driver{
		client:        client,
		svc:           opts.Service,
		setLocale:     opts.SetLocale,
		setStreamTick: opts.SetStreamTick,
		closeHook:     opts.CloseHook,
		sessions:      make(map[*Session]struct{}),
		children:      make(map[string]*childSubagentRecord),
	}
	client.SetOnConfigChanged(d.notifyConfigChanged)
	client.SetOnChildSessionEvent(d.handleChildSessionEvent)
	return d
}

func (d *Driver) notifyConfigChanged() {
	if d == nil {
		return
	}
	snap, err := d.Status(context.Background(), agentproto.ProviderStatusOptions{})
	if err != nil {
		return
	}
	if d.svc != nil {
		d.svc.NotifyProviderStatusChanged(snap)
	}
}

func (d *Driver) maybeSeedDefaultRateLimits() {
	if d == nil {
		return
	}
	if d.limitsSeeded.CompareAndSwap(false, true) {
		d.reportRateLimitWindow("5h window", 18, "")
	}
}

func (d *Driver) reportRateLimitWindow(label string, usedPct float64, resetAt string) {
	if d == nil {
		return
	}
	if strings.TrimSpace(label) == "" {
		label = "5h window"
	}
	lim := kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderKind(agentproto.EngineFake),
		AccountKey: "fake-demo",
		PlanType:   "sandbox",
		CheckedAt:  time.Now().Format(time.RFC3339),
		Windows: []kongproto.LimitWindow{{
			ID:                 "session",
			Kind:               kongproto.LimitWindowSession,
			Label:              label,
			UsedPercent:        usedPct,
			WindowDurationMins: 300,
			ResetsAt:           strings.TrimSpace(resetAt),
		}},
	}
	d.mu.Lock()
	cp := lim
	cp.Windows = append([]kongproto.LimitWindow(nil), lim.Windows...)
	d.limits = &cp
	svc := d.svc
	d.mu.Unlock()
	if svc != nil {
		svc.NotifyRateLimitsUpdated(lim)
	}
}

// CachedUsageLimits returns the latest cached simulated Fake Agent quota window, if any.
func (d *Driver) CachedUsageLimits() []kongproto.ProviderAccountLimits {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.limits == nil {
		return nil
	}
	cp := *d.limits
	cp.Windows = append([]kongproto.LimitWindow(nil), d.limits.Windows...)
	return []kongproto.ProviderAccountLimits{cp}
}

// Client returns the wrapped fakeagent.Client.
func (d *Driver) Client() *fakeagent.Client {
	if d == nil {
		return nil
	}
	return d.client
}

// Name returns `"fake"`.
func (d *Driver) Name() string {
	return agentproto.DriverFake
}

// OpenSession opens an in-memory fakeagent session wrapped as an agentsvc.ProviderSession.
func (d *Driver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	if d == nil || d.client == nil {
		return nil, errors.New("fake driver unavailable")
	}
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		return nil, errors.New("fake driver closed")
	}
	d.mu.RUnlock()

	d.maybeSeedDefaultRateLimits()

	inst := strings.TrimSpace(cfg.ProviderInstanceID)
	if inst == "" {
		inst = "fake:default"
	}
	s := &Session{
		driver:             d,
		sessionID:          strings.TrimSpace(cfg.SessionID),
		providerInstanceID: inst,
		serverID:           strings.TrimSpace(cfg.ServerID),
		onEvent:            cfg.OnEvent,
		onStep:             cfg.OnStep,
		onApproval:         cfg.OnApproval,
	}
	s.sdkSess = d.client.OpenSession(fakeagent.SessionConfig{
		SessionID:     s.sessionID,
		ThreadID:      strings.TrimSpace(cfg.ResumeNativeThreadID),
		Cwd:           strings.TrimSpace(cfg.Cwd),
		RuntimeMode:   agentproto.NormalizeRuntimeMode(cfg.RuntimeMode),
		Model:         strings.TrimSpace(cfg.Profile.Model),
		Effort:        strings.TrimSpace(cfg.Profile.Effort),
		OnEvent:       s.handleSDKEvent,
		OnInteraction: s.handleSDKInteraction,
	})

	d.mu.Lock()
	d.sessions[s] = struct{}{}
	d.mu.Unlock()
	return s, nil
}

// ListModels returns model definitions exposed by fakeagent.Client.
func (d *Driver) ListModels(_ context.Context, _ string) ([]agentproto.ModelOption, error) {
	if d == nil || d.client == nil {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	return toModelOptions(d.client.Models()), nil
}

// ListSkills returns synthetic workspace skills configured on fakeagent.Client.
func (d *Driver) ListSkills(_ context.Context, _ string) ([]agentproto.SkillMeta, error) {
	if d == nil || d.client == nil {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	names := d.client.Skills()
	out := make([]agentproto.SkillMeta, 0, len(names))
	for _, name := range names {
		out = append(out, agentproto.SkillMeta{
			Name:    name,
			Enabled: true,
			Scope:   "workspace",
		})
	}
	return out, nil
}

// Close closes all opened fake sessions and any driver-owned demo asset hooks.
func (d *Driver) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	d.closed = true
	list := make([]*Session, 0, len(d.sessions))
	for s := range d.sessions {
		list = append(list, s)
	}
	d.sessions = make(map[*Session]struct{})
	d.mu.Unlock()

	for _, s := range list {
		_ = s.Close()
	}
	if d.closeHook != nil {
		return d.closeHook()
	}
	return nil
}
