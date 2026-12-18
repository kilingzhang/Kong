//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"strings"
	"time"

	"kong/internal/kongproto"
)

const (
	tailscaleAutoMeshOpTimeout = 10 * time.Second
	tailscaleAutoMeshDebounce  = 200 * time.Millisecond
	tailscaleAutoMeshMaxRetry  = 3
)

func defaultTailscaleAutoMeshBackoff(attempt int) time.Duration {
	schedule := [...]time.Duration{
		3 * time.Second,
		8 * time.Second,
		20 * time.Second,
	}
	if attempt <= 1 {
		return schedule[0]
	}
	idx := attempt - 1
	if idx >= len(schedule) {
		return schedule[len(schedule)-1]
	}
	return schedule[idx]
}

type tailscaleMeshSync struct {
	server       *Server
	debounce     time.Duration
	opTimeout    time.Duration
	retryBackoff func(int) time.Duration
	maxRetries   int

	wake    chan struct{}
	syncReq chan chan error
	cancel  context.CancelFunc
	done    chan struct{}

	retryAttempt int
	retryTimer   *time.Timer
	retryC       <-chan time.Time
}

func newTailscaleMeshSync(s *Server) *tailscaleMeshSync {
	return &tailscaleMeshSync{
		server:       s,
		debounce:     tailscaleAutoMeshDebounce,
		opTimeout:    tailscaleAutoMeshOpTimeout,
		retryBackoff: defaultTailscaleAutoMeshBackoff,
		maxRetries:   tailscaleAutoMeshMaxRetry,
		wake:         make(chan struct{}, 1),
		syncReq:      make(chan chan error, 4),
		done:         make(chan struct{}),
	}
}

func (m *tailscaleMeshSync) start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	m.cancel = cancel
	go m.run(ctx)
}

func (m *tailscaleMeshSync) stop() {
	if m == nil {
		return
	}
	if m.cancel != nil {
		m.cancel()
	}
	<-m.done
}

func (m *tailscaleMeshSync) wakeNow() {
	if m == nil {
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *tailscaleMeshSync) syncNow(ctx context.Context) error {
	if m == nil {
		return nil
	}
	reply := make(chan error, 1)
	select {
	case <-m.done:
		return errors.New("tailscale auto-mesh stopped")
	case <-ctx.Done():
		return ctx.Err()
	case m.syncReq <- reply:
	}
	select {
	case err := <-reply:
		return err
	case <-m.done:
		return errors.New("tailscale auto-mesh stopped")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *tailscaleMeshSync) clearRetryLocked() {
	m.retryAttempt = 0
	if m.retryTimer != nil {
		m.retryTimer.Stop()
		m.retryTimer = nil
	}
	m.retryC = nil
}

func (m *tailscaleMeshSync) scheduleRetryLocked() {
	maxRetries := m.maxRetries
	if maxRetries <= 0 {
		maxRetries = tailscaleAutoMeshMaxRetry
	}
	if m.retryAttempt >= maxRetries {
		m.clearRetryLocked()
		return
	}
	m.retryAttempt++
	backoffFn := m.retryBackoff
	if backoffFn == nil {
		backoffFn = defaultTailscaleAutoMeshBackoff
	}
	delay := backoffFn(m.retryAttempt)
	if delay <= 0 {
		delay = time.Millisecond
	}
	if m.retryTimer != nil {
		m.retryTimer.Stop()
	}
	m.retryTimer = time.NewTimer(delay)
	m.retryC = m.retryTimer.C
}

func (m *tailscaleMeshSync) run(ctx context.Context) {
	defer func() {
		m.clearRetryLocked()
		close(m.done)
	}()

	runCycle := func() error {
		timeout := m.opTimeout
		if timeout <= 0 {
			timeout = tailscaleAutoMeshOpTimeout
		}
		opCtx, cancel := context.WithTimeout(ctx, timeout)
		err, retryable := m.syncOnce(opCtx)
		cancel()
		if retryable && ctx.Err() == nil {
			m.scheduleRetryLocked()
		} else {
			m.clearRetryLocked()
		}
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-m.retryC:
			m.retryTimer = nil
			m.retryC = nil
			_ = runCycle()
		case <-m.wake:
			if m.debounce > 0 {
				t := time.NewTimer(m.debounce)
				select {
				case <-ctx.Done():
					t.Stop()
					return
				case <-t.C:
				}
			}
			// Drain any wake coalesced during debounce.
			select {
			case <-m.wake:
			default:
			}
			_ = runCycle()
		case reply := <-m.syncReq:
			waiters := []chan error{reply}
			for {
				select {
				case extra := <-m.syncReq:
					waiters = append(waiters, extra)
				default:
					goto executeSync
				}
			}
		executeSync:
			err := runCycle()
			for _, ch := range waiters {
				ch <- err
			}
		}
	}
}

func (m *tailscaleMeshSync) syncOnce(ctx context.Context) (error, bool) {
	s := m.server
	if s == nil || s.transports.tailnet == nil || s.transports.hosts == nil || !s.tailnetReady() {
		return nil, false
	}
	discovered, err := s.transports.tailnet.DiscoverPeers(ctx)
	if err != nil {
		return err, true
	}
	if len(discovered) == 0 {
		return nil, false
	}
	s.addTailnetDevices(discovered)
	return nil, false
}

// addTailnetDevices adds the tailnet devices Tailscale shows to be the
// user's to the user's devices, and keeps a record of how to reach each. A
// device removed from the list stays removed: the account adds a device
// only once.
func (s *Server) addTailnetDevices(hosts []kongproto.DiscoveredHost) {
	list := s.devicesList()
	for _, h := range hosts {
		if h.Card == nil {
			continue
		}
		list.addByAccount(h.IrohEndpointID, h.Label, h.Card.Platform, kongproto.DeviceAddedTailscale)
	}
	if s.transports.hosts == nil {
		return
	}
	if changed, listOut := s.transports.hosts.reconcileTailscalePeers(hosts, s.hostID); changed {
		s.broadcastHostsChanged(listOut)
	}
}

func (s *Server) startTailscaleAutoMesh(ctx context.Context) {
	if s == nil {
		return
	}
	sync := newTailscaleMeshSync(s)
	s.mu.Lock()
	s.meshSync.tailscaleMesh = sync
	ready := strings.EqualFold(strings.TrimSpace(s.network.State), "connected")
	s.mu.Unlock()
	sync.start(ctx)
	if ready {
		sync.wakeNow()
	}
}

func (s *Server) stopTailscaleAutoMesh() {
	if s == nil {
		return
	}
	s.mu.Lock()
	sync := s.meshSync.tailscaleMesh
	s.meshSync.tailscaleMesh = nil
	s.mu.Unlock()
	if sync != nil {
		sync.stop()
	}
}

func (s *Server) wakeTailscaleAutoMesh() {
	if s == nil {
		return
	}
	s.mu.Lock()
	sync := s.meshSync.tailscaleMesh
	s.mu.Unlock()
	if sync != nil {
		sync.wakeNow()
	}
}

//archlint:keep synchronous Tailscale mesh sync seam invoked by deterministic unit tests
func (s *Server) syncTailscaleAutoMeshNow(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	sync := s.meshSync.tailscaleMesh
	s.mu.Unlock()
	if sync == nil {
		return nil
	}
	return sync.syncNow(ctx)
}
