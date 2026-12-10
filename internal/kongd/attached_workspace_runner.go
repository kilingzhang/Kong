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
	}
}

func (m *runnerMountManager) bindSession(sessionID, attID string) {
	m.mu.Lock()
	m.bySess[sessionID] = attID
	m.mu.Unlock()
}

func (m *runnerMountManager) mount(ctx context.Context, att kongproto.WorkspaceAttachment) (string, error) {
	if m == nil || m.mounter == nil {
		return "", fmt.Errorf("%w: workspace mounter unavailable", wsfsmount.ErrMountUnavailable)
	}
	m.mu.Lock()
	if existing, ok := m.byAttID[att.AttachmentID]; ok && existing != nil {
		mp := existing.MountRoot
		m.mu.Unlock()
		return mp, nil
	}
	m.mu.Unlock()

	tr := &peerHubWSFSTransport{srv: m.srv, hostKey: att.HostDeviceKey}
	vc := wsfsclient.New(wsfsclient.Options{
		Attachment: att,
		Transport:  tr,
		OnRevoked: func() {
			m.unmountByAtt(att.AttachmentID, true)
		},
	})
	handle, err := m.mounter.Mount(ctx, vc, att.RepoName)
	if err != nil {
		vc.Close(false)
		return "", err
	}
	m.mu.Lock()
	m.byAttID[att.AttachmentID] = handle
	m.mu.Unlock()
	return handle.MountRoot, nil
}

func (m *runnerMountManager) unmountByAtt(attID string, force bool) {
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

func (m *runnerMountManager) unmountBySession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if m == nil || sid == "" {
		return
	}
	m.mu.Lock()
	attID := m.bySess[sid]
	delete(m.bySess, sid)
	m.mu.Unlock()
	if attID != "" {
		m.unmountByAtt(attID, false)
	}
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

func (s *Server) mountRunnerAttachedWorkspace(ctx context.Context, att kongproto.WorkspaceAttachment) (string, error) {
	if s == nil || s.transports.wsfsMounts == nil {
		return "", fmt.Errorf("%w: runner mount manager unavailable", wsfsmount.ErrMountUnavailable)
	}
	return s.transports.wsfsMounts.mount(ctx, att)
}

func (s *Server) unmountRunnerAttachedWorkspace(sessionID string) {
	if s == nil || s.transports.wsfsMounts == nil {
		return
	}
	s.transports.wsfsMounts.unmountBySession(sessionID)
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
