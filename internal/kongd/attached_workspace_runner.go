//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
	"kong/internal/wsfsmount"
)

type runnerMountManager struct {
	srv     *Server
	mounter wsfsmount.Mounter
	custom  bool

	mu      sync.Mutex
	byAttID map[string]*wsfsmount.MountHandle
	bySess  map[string]string
	// changing has a lock for each attachment. A session's workspace is
	// mounted at the same path every time, so one mount has to be gone before
	// the next is made.
	changing map[string]*sync.Mutex
	// lost has the mounts the system took away that could not be put back yet.
	lost map[string]*lostMount
}

const (
	// lostMountCheckEvery is how often the mounts are compared with the
	// system's own list, which costs no call to a project's computer.
	lostMountCheckEvery = 5 * time.Second
	// lostMountRetryMax is the longest wait between two tries to put a mount
	// back. A try runs a program of the system, and none works while the
	// user has the file system extension turned off.
	lostMountRetryMax    = time.Minute
	lostMountRemountWait = 30 * time.Second
)

// lostMount is when a mount the system took away is tried again.
type lostMount struct {
	wait time.Duration
	next time.Time
}

func newRunnerMountManager(srv *Server, customMounter wsfsmount.Mounter) *runnerMountManager {
	m := customMounter
	if m == nil && srv != nil {
		m = wsfsmount.NewMounter(srv.cfg.StateDir)
	}
	return &runnerMountManager{
		srv:     srv,
		mounter: m,
		custom:  customMounter != nil,
		byAttID: make(map[string]*wsfsmount.MountHandle),
		bySess:  make(map[string]string),

		changing: make(map[string]*sync.Mutex),
		lost:     make(map[string]*lostMount),
	}
}

// watchLost puts back the mounts the system takes away, until stop closes. A
// turn that runs gets its folder back within seconds instead of working in an
// empty one until the user writes again. The system takes every mount away at
// once when Kong.app is replaced, which an update does
// (docs/incidents/2026-12-26-an-update-emptied-the-project-folders.md).
func (m *runnerMountManager) watchLost(stop <-chan struct{}) {
	tick := time.NewTicker(lostMountCheckEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			m.restoreLost(now)
		}
	}
}

// restoreLost looks at every mount once and tries to put back those that are
// gone and due.
func (m *runnerMountManager) restoreLost(now time.Time) {
	m.mu.Lock()
	handles := maps.Clone(m.byAttID)
	for attID := range m.lost {
		if handles[attID] == nil {
			delete(m.lost, attID)
		}
	}
	m.mu.Unlock()
	for attID, h := range handles {
		if h.Mounted() {
			m.mu.Lock()
			delete(m.lost, attID)
			m.mu.Unlock()
			continue
		}
		m.restore(attID, now)
	}
}

// restore puts the mount of attID back when the system took it away. One that
// cannot be put back is tried again after a wait that doubles.
func (m *runnerMountManager) restore(attID string, now time.Time) {
	m.mu.Lock()
	l := m.lost[attID]
	first := l == nil
	if first {
		l = &lostMount{}
		m.lost[attID] = l
	}
	due, failedBefore := !now.Before(l.next), l.wait > 0
	m.mu.Unlock()
	if !due {
		return
	}
	defer m.change(attID)()
	h := m.mounted(attID, "")
	if h == nil || h.Client == nil || h.Client.Ended() || h.Mounted() {
		return // Unmounted, or mounted anew by a message, in the meantime.
	}
	ctx, cancel := context.WithTimeout(context.Background(), lostMountRemountWait)
	err := h.Remount(ctx)
	cancel()
	if err == nil {
		m.mu.Lock()
		delete(m.lost, attID)
		m.mu.Unlock()
		m.logf("workspace mount %s was removed by the system and is mounted again", h.MountRoot)
		if failedBefore && m.srv != nil {
			// The other computers hear that this one can open their files again.
			m.srv.findSystemAccess()
		}
		return
	}
	m.mu.Lock()
	l.wait = min(max(2*l.wait, lostMountCheckEvery), lostMountRetryMax)
	l.next = now.Add(l.wait)
	m.mu.Unlock()
	if first {
		m.logf("workspace mount %s was removed by the system and cannot be mounted again yet: %v", h.MountRoot, err)
		if m.srv != nil {
			// The other computers hear that this one cannot open their files now.
			m.srv.findSystemAccess()
		}
	}
}

func (m *runnerMountManager) logf(format string, args ...any) {
	if m.srv != nil && m.srv.logger != nil {
		m.srv.logger.Printf(format, args...)
	}
}

// handleForSession returns the mount of the folder a session here borrowed,
// or nil.
func (m *runnerMountManager) handleForSession(sessionID string) *wsfsmount.MountHandle {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byAttID[m.bySess[sessionID]]
}

// workingSessions counts the sessions here whose agent works right now in a
// folder mounted from another computer. Replacing Kong.app on a Mac takes
// those folders away for a moment, so an install by hand waits for zero.
func (m *runnerMountManager) workingSessions() int {
	if m == nil || m.srv == nil || m.srv.agent == nil {
		return 0
	}
	m.mu.Lock()
	sessions := slices.Collect(maps.Keys(m.bySess))
	m.mu.Unlock()
	n := 0
	for _, id := range sessions {
		if m.srv.agent.LoanState(id).Working {
			n++
		}
	}
	return n
}

// change waits until nothing else mounts or unmounts attID, and holds that off
// until done is called.
func (m *runnerMountManager) change(attID string) (done func()) {
	m.mu.Lock()
	lock := m.changing[attID]
	if lock == nil {
		lock = new(sync.Mutex)
		m.changing[attID] = lock
	}
	m.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// mounted returns the mount of attID when it is on the lease with token, or on
// any lease for an empty token.
func (m *runnerMountManager) mounted(attID, token string) *wsfsmount.MountHandle {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.byAttID[attID]
	if h == nil || token != "" && (h.Client == nil || h.Client.Attachment().CapabilityToken != token) {
		return nil
	}
	return h
}

// unmount removes the mount of attID. The caller holds change.
func (m *runnerMountManager) unmount(attID string, force bool) {
	m.mu.Lock()
	handle := m.byAttID[attID]
	delete(m.byAttID, attID)
	delete(m.lost, attID)
	for sid, id := range m.bySess {
		if id == attID {
			delete(m.bySess, sid)
		}
	}
	m.mu.Unlock()
	if handle != nil {
		_ = handle.Unmount(force)
	}
}

// unmountBySession lets go of the folder that a session here borrowed.
func (m *runnerMountManager) unmountBySession(sessionID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	attID := m.bySess[strings.TrimSpace(sessionID)]
	m.mu.Unlock()
	if attID == "" {
		return
	}
	defer m.change(attID)()
	m.unmount(attID, false)
}

func (m *runnerMountManager) clientForAtt(attID string) *wsfsclient.Client {
	if m == nil || attID == "" {
		return nil
	}
	m.mu.Lock()
	h := m.byAttID[attID]
	m.mu.Unlock()
	if h == nil {
		return nil
	}
	return h.Client
}

func (m *runnerMountManager) clientForSession(sessionID string) *wsfsclient.Client {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	attID := m.bySess[sessionID]
	m.mu.Unlock()
	return m.clientForAtt(attID)
}

func (m *runnerMountManager) closeAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	handles := make([]*wsfsmount.MountHandle, 0, len(m.byAttID))
	for id, h := range m.byAttID {
		delete(m.byAttID, id)
		if h != nil {
			handles = append(handles, h)
		}
	}
	clear(m.bySess)
	m.mu.Unlock()
	for _, h := range handles {
		_ = h.Unmount(true)
	}
}

func (s *Server) runnerWSFSClient(attID string) *wsfsclient.Client {
	if s == nil || s.transports.wsfsMounts == nil {
		return nil
	}
	return s.transports.wsfsMounts.clientForAtt(attID)
}

type peerHubWSFSTransport struct {
	srv     *Server
	hostKey string
}

func (t *peerHubWSFSTransport) Call(ctx context.Context, method string, in, out any) error {
	if t.srv == nil || t.srv.transports.peerHub == nil {
		return fmt.Errorf("peer hub unavailable")
	}
	cli, ok := t.srv.transports.peerHub.PeerClient(t.hostKey)
	if !ok || cli == nil {
		return fmt.Errorf("workspace host %q is offline", t.hostKey)
	}
	return cli.Call(ctx, method, in, out)
}

func (t *peerHubWSFSTransport) OpenChangesStream(ctx context.Context, attachmentID, capabilityToken string) (io.ReadCloser, error) {
	if t.srv == nil || t.srv.transports.peerHub == nil {
		return nil, fmt.Errorf("peer hub unavailable")
	}
	cli, tr, ok := t.srv.transports.peerHub.PeerProxyTransport(t.hostKey)
	if !ok || cli == nil || tr == nil {
		return nil, fmt.Errorf("workspace host %q proxy transport unavailable", t.hostKey)
	}
	u := "http://localhost" + kongproto.WSFSChangesPath + "?attachment_id=" + url.QueryEscape(attachmentID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Kong-WSFS-Token", capabilityToken)
	cli.PrepareNodeHTTPRequest(req)
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("wsfs changes stream failed with HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}
