//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/resourcediag"
)

const (
	DefaultServiceProbeTimeout         = 2 * time.Second
	DefaultServicePinRecheckInterval   = 30 * time.Second
	DefaultMaxIdlePinDuration          = 4 * time.Hour
)

// ServiceProbeState is the result of checking a provider process tree for
// user-visible listeners. Unknown means the probe could not complete and the
// provider must be treated as if a service might still be running.
type ServiceProbeState int

const (
	ServiceProbeNone ServiceProbeState = iota
	ServiceProbeFound
	ServiceProbeUnknown
)

// ProviderServiceOwner is implemented by provider sessions whose Close tears
// down a local process tree. Restart and provider-switch paths consult it so a
// model or agent change cannot terminate a dev server that the old process
// still owns.
type ProviderServiceOwner interface {
	OwnsProviderService() bool
}

// providerSessionOwnsService reports whether a live provider session still
// owns a user listener. Sessions that cannot probe locally (for example a
// remote host binding) are treated as having no local service.
func providerSessionOwnsService(ps ProviderSession) bool {
	owner, ok := ps.(ProviderServiceOwner)
	return ok && owner.OwnsProviderService()
}

// ProbeProviderService checks rootPID's descendants for TCP listeners. Direct
// children count because a user-configured MCP server may listen there.
func ProbeProviderService(ctx context.Context, rootPID int) ServiceProbeState {
	if ctx == nil {
		ctx = context.Background()
	}
	pids, known := resourcediag.ProbeListeningDescendantPIDs(ctx, rootPID, 1)
	return serviceProbeStateFromResult(pids, known)
}

// ProbeProviderServiceWithTimeout checks rootPID with customProbe when non-nil or a 2s bounded live probe.
func ProbeProviderServiceWithTimeout(rootPID int, customProbe func(int) ServiceProbeState) ServiceProbeState {
	if rootPID <= 1 {
		return ServiceProbeNone
	}
	if customProbe != nil {
		return customProbe(rootPID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultServiceProbeTimeout)
	defer cancel()
	return ProbeProviderService(ctx, rootPID)
}

// SetSessionServicePinned updates PinnedByService on sessionID inside Store when changed.
func SetSessionServicePinned(svc *Service, sessionID string, pinned bool) {
	if svc == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	_, _, _ = svc.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		if st.PinnedByService == pinned {
			return false
		}
		st.PinnedByService = pinned
		return true
	})
}

// IdleServiceReaperConfig parameterizes idle reaping and listener service pinning for per-session drivers.
type IdleServiceReaperConfig struct {
	IdleTimeout           time.Duration
	RecheckInterval       time.Duration
	MaxPinDuration        time.Duration
	CanArm                func() bool
	HasProcessBoundWork   func() bool
	DelegatedTaskWillWake func() bool
	PID                   func() int
	ServiceProbe          func(int) ServiceProbeState
	OnServicePinned       func(bool)
	OnIdleClose           func()
}

// IdleServiceReaper manages an idle shutdown timer with wake guards and listener-service pinning.
type IdleServiceReaper struct {
	cfg          IdleServiceReaperConfig
	mu           sync.Mutex
	gen          uint64
	timer        *time.Timer
	pinStartedAt time.Time
}

// NewIdleServiceReaper constructs an IdleServiceReaper with sane defaults for intervals.
func NewIdleServiceReaper(cfg IdleServiceReaperConfig) *IdleServiceReaper {
	if cfg.RecheckInterval <= 0 {
		cfg.RecheckInterval = DefaultServicePinRecheckInterval
	}
	if cfg.MaxPinDuration <= 0 {
		cfg.MaxPinDuration = DefaultMaxIdlePinDuration
	}
	return &IdleServiceReaper{cfg: cfg}
}

// Stop cancels any pending idle timer. Safe to call while holding caller locks.
func (r *IdleServiceReaper) Stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.gen++
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.mu.Unlock()
}

// Arm schedules the idle timer using IdleTimeout. Safe to call while holding caller locks.
func (r *IdleServiceReaper) Arm() {
	if r == nil {
		return
	}
	r.ArmAfter(r.cfg.IdleTimeout)
}

// ArmAfter schedules the idle timer after delay (falling back to IdleTimeout if <= 0).
func (r *IdleServiceReaper) ArmAfter(delay time.Duration) {
	if r == nil {
		return
	}
	if delay <= 0 {
		delay = r.cfg.IdleTimeout
	}
	r.mu.Lock()
	r.gen++
	myGen := r.gen
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	if delay > 0 {
		r.timer = time.AfterFunc(delay, func() { r.onTimer(myGen) })
	}
	r.mu.Unlock()
}

// ResetPinStart clears the delegated-wake pin start timestamp.
func (r *IdleServiceReaper) ResetPinStart() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.pinStartedAt = time.Time{}
	r.mu.Unlock()
}

// SetPinStartedAt overrides the delegated-wake pin start timestamp (for tests).
func (r *IdleServiceReaper) SetPinStartedAt(t time.Time) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.pinStartedAt = t
	r.mu.Unlock()
}

// PinStartedAt returns the current delegated-wake pin start timestamp (for tests).
func (r *IdleServiceReaper) PinStartedAt() time.Time {
	if r == nil {
		return time.Time{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pinStartedAt
}

// CheckService probes the owning process tree without mutating idle timers.
func (r *IdleServiceReaper) CheckService() ServiceProbeState {
	if r == nil || r.cfg.PID == nil {
		return ServiceProbeNone
	}
	return ProbeProviderServiceWithTimeout(r.cfg.PID(), r.cfg.ServiceProbe)
}

// OwnsService probes the process tree, syncs pin state via OnServicePinned, and reports whether a service is active.
func (r *IdleServiceReaper) OwnsService() bool {
	state := r.CheckService()
	owns := state == ServiceProbeFound || state == ServiceProbeUnknown
	if r != nil && r.cfg.OnServicePinned != nil {
		r.cfg.OnServicePinned(owns)
	}
	return owns
}

func (r *IdleServiceReaper) withinWakePinWindow() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pinStartedAt.IsZero() {
		r.pinStartedAt = time.Now()
		return true
	}
	return time.Since(r.pinStartedAt) < r.cfg.MaxPinDuration
}

func (r *IdleServiceReaper) isCurrentGen(gen uint64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gen == gen
}

func (r *IdleServiceReaper) stopIfGen(gen uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gen != gen {
		return
	}
	r.gen++
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
}

func (r *IdleServiceReaper) armIfGen(gen uint64, delay time.Duration) {
	if delay <= 0 {
		delay = r.cfg.IdleTimeout
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gen != gen {
		return
	}
	r.gen++
	myGen := r.gen
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	if delay > 0 {
		r.timer = time.AfterFunc(delay, func() { r.onTimer(myGen) })
	}
}

func (r *IdleServiceReaper) onTimer(gen uint64) {
	if !r.isCurrentGen(gen) {
		return
	}
	if r.cfg.CanArm != nil && !r.cfg.CanArm() {
		r.stopIfGen(gen)
		return
	}
	if r.cfg.HasProcessBoundWork != nil && r.cfg.HasProcessBoundWork() {
		r.armIfGen(gen, r.cfg.IdleTimeout)
		return
	}
	if r.cfg.DelegatedTaskWillWake != nil && r.cfg.DelegatedTaskWillWake() && r.withinWakePinWindow() {
		r.armIfGen(gen, r.cfg.IdleTimeout)
		return
	}
	state := r.CheckService()
	if !r.isCurrentGen(gen) {
		return
	}
	if state == ServiceProbeFound || state == ServiceProbeUnknown {
		if r.cfg.OnServicePinned != nil {
			r.cfg.OnServicePinned(true)
		}
		r.armIfGen(gen, r.cfg.RecheckInterval)
		return
	}
	if r.cfg.OnServicePinned != nil {
		r.cfg.OnServicePinned(false)
	}
	// Re-check after the 2s probe so work starting concurrently cannot be closed mid-flight.
	if r.cfg.CanArm != nil && !r.cfg.CanArm() {
		return
	}
	if r.cfg.HasProcessBoundWork != nil && r.cfg.HasProcessBoundWork() {
		r.armIfGen(gen, r.cfg.IdleTimeout)
		return
	}
	if r.cfg.DelegatedTaskWillWake != nil && r.cfg.DelegatedTaskWillWake() && r.withinWakePinWindow() {
		r.armIfGen(gen, r.cfg.IdleTimeout)
		return
	}
	r.mu.Lock()
	if r.gen != gen {
		r.mu.Unlock()
		return
	}
	r.gen++
	r.timer = nil
	r.pinStartedAt = time.Time{}
	r.mu.Unlock()
	if r.cfg.OnIdleClose != nil {
		r.cfg.OnIdleClose()
	}
}

func serviceProbeStateFromResult(pids []int, known bool) ServiceProbeState {
	if len(pids) > 0 {
		return ServiceProbeFound
	}
	if !known {
		return ServiceProbeUnknown
	}
	return ServiceProbeNone
}
