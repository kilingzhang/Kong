//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"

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
	}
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
