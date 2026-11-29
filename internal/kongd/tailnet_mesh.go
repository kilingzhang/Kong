//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"sort"
	"strings"
	"time"
)

const (
	tailscaleAutoMeshConfigKey = "tailscale_mesh_opt_out"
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
	optedOut := s.tailscaleOptOutSet()
	changed, listOut := s.transports.hosts.reconcileTailscalePeers(discovered, s.hostID, optedOut)
	if changed {
		s.broadcastHostsChanged(listOut)
	}
	return nil, false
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

func (s *Server) loadTailscaleOptOutsLocked() {
	if s.meshOptOut.tsOptOutLoaded {
		return
	}
	s.meshOptOut.tsOptOutLoaded = true
	if s.meshOptOut.tsOptOut == nil {
		s.meshOptOut.tsOptOut = make(map[string]bool)
	}
	if s.db == nil {
		return
	}
	var ids []string
	if _, ok, err := s.db.GetConfigJSON(tailscaleAutoMeshConfigKey, &ids); err == nil && ok {
		for _, id := range ids {
			if norm := strings.ToLower(strings.TrimSpace(id)); norm != "" {
				s.meshOptOut.tsOptOut[norm] = true
			}
		}
	}
}

func (s *Server) persistTailscaleOptOutsLocked() {
	if s.db == nil {
		return
	}
	if len(s.meshOptOut.tsOptOut) == 0 {
		_ = s.db.DeleteConfig(tailscaleAutoMeshConfigKey)
		return
	}
	ids := make([]string, 0, len(s.meshOptOut.tsOptOut))
	for id := range s.meshOptOut.tsOptOut {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	_ = s.db.PutConfigJSON(tailscaleAutoMeshConfigKey, 1, s.hostID, time.Now().UnixMilli(), ids)
}

func (s *Server) tailscaleOptOutSet() map[string]bool {
	if s == nil {
		return nil
	}
	s.meshOptOut.tsOptOutMu.Lock()
	defer s.meshOptOut.tsOptOutMu.Unlock()
	s.loadTailscaleOptOutsLocked()
	if len(s.meshOptOut.tsOptOut) == 0 {
		return nil
	}
	cp := make(map[string]bool, len(s.meshOptOut.tsOptOut))
	for k, v := range s.meshOptOut.tsOptOut {
		cp[k] = v
	}
	return cp
}

func (s *Server) addTailscaleOptOut(hostID string) {
	if s == nil {
		return
	}
	norm := strings.ToLower(strings.TrimSpace(hostID))
	if norm == "" {
		return
	}
	s.meshOptOut.tsOptOutMu.Lock()
	defer s.meshOptOut.tsOptOutMu.Unlock()
	s.loadTailscaleOptOutsLocked()
	if s.meshOptOut.tsOptOut[norm] {
		return
	}
	s.meshOptOut.tsOptOut[norm] = true
	s.persistTailscaleOptOutsLocked()
}

func (s *Server) clearTailscaleOptOut(hostID string) {
	if s == nil {
		return
	}
	norm := strings.ToLower(strings.TrimSpace(hostID))
	if norm == "" {
		return
	}
	s.meshOptOut.tsOptOutMu.Lock()
	defer s.meshOptOut.tsOptOutMu.Unlock()
	s.loadTailscaleOptOutsLocked()
	if !s.meshOptOut.tsOptOut[norm] {
		return
	}
	delete(s.meshOptOut.tsOptOut, norm)
	s.persistTailscaleOptOutsLocked()
}

func (s *Server) resetTailscaleOptOuts() {
	if s == nil {
		return
	}
	s.meshOptOut.tsOptOutMu.Lock()
	defer s.meshOptOut.tsOptOutMu.Unlock()
	s.meshOptOut.tsOptOutLoaded = true
	s.meshOptOut.tsOptOut = make(map[string]bool)
	s.persistTailscaleOptOutsLocked()
}

func (s *Server) maybeWakeTailscaleAutoMeshForInboundPeer(p kongproto.Principal, info *kongproto.ClientSelfInfo) {
	if s == nil || info == nil || p.Admission != kongproto.AdmissionTailscale {
		return
	}
	if !strings.EqualFold(strings.TrimSpace(info.Kind), "mesh_peer") {
		return
	}
	peerHostID := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(info.Label), "kongd-peer:"))
	if peerHostID == "" || strings.EqualFold(peerHostID, strings.TrimSpace(s.hostID)) {
		return
	}
	if optOut := s.tailscaleOptOutSet(); optOut[strings.ToLower(peerHostID)] {
		return
	}
	if s.transports.hosts != nil {
		if out, err := s.transports.hosts.list(false); err == nil {
			for _, rec := range out.Hosts {
				if strings.EqualFold(strings.TrimSpace(rec.HostID), peerHostID) {
					return
				}
			}
		}
	}
	s.wakeTailscaleAutoMesh()
}
