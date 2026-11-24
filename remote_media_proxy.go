package main

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// remoteMediaProxy is a lazily-started loopback HTTP Range bridge that forwards
// native AVPlayer / audio stream requests to a connected remote kongd's
// /api/fs/download endpoint. Zero sockets are opened until a remote video/audio
// stream is actually requested.
type remoteMediaProxy struct {
	mu    sync.Mutex
	ln    net.Listener
	srv   *http.Server
	addr  string
	token string
}

func (a *app) ensureRemoteMediaProxy() (addr, token string, ok bool) {
	if a == nil {
		return "", "", false
	}
	if a.remoteMediaProxy == nil {
		a.remoteMediaProxy = &remoteMediaProxy{}
	}
	p := a.remoteMediaProxy
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil && p.addr != "" && p.token != "" {
		return p.addr, p.token, true
	}
	var rawTok [24]byte
	if _, err := rand.Read(rawTok[:]); err != nil {
		return "", "", false
	}
	tok := hex.EncodeToString(rawTok[:])
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", false
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/m/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/m/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 || rest[:slash] != tok {
			http.NotFound(w, r)
			return
		}
		sid := normalizeServerID(r.URL.Query().Get("sid"))
		remotePath := strings.TrimSpace(r.URL.Query().Get("path"))
		if remotePath == "" {
			http.Error(w, "path is required", http.StatusBadRequest)
			return
		}
		client := a.serverClientFor(sid)
		if client == nil {
			http.Error(w, "remote host disconnected", http.StatusBadGateway)
			return
		}
		_ = client.ProxyMediaDownload(r.Context(), w, r, remotePath)
	})
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	p.ln = ln
	p.srv = srv
	p.addr = ln.Addr().String()
	p.token = tok
	go func() {
		_ = srv.Serve(ln)
	}()
	return p.addr, p.token, true
}

func (a *app) remoteMediaStreamURL(serverID, remotePath string) string {
	sid := normalizeServerID(serverID)
	pth := strings.TrimSpace(remotePath)
	if sid == "" || pth == "" || a.serverClientFor(sid) == nil {
		return ""
	}
	addr, tok, ok := a.ensureRemoteMediaProxy()
	if !ok {
		return ""
	}
	baseName := filepath.Base(pth)
	if baseName == "" || baseName == "." || baseName == "/" {
		baseName = "media.bin"
	}
	q := url.Values{}
	q.Set("sid", sid)
	q.Set("path", pth)
	return "http://" + addr + "/m/" + tok + "/" + url.PathEscape(baseName) + "?" + q.Encode()
}

func (a *app) closeRemoteMediaProxy() {
	if a == nil || a.remoteMediaProxy == nil {
		return
	}
	p := a.remoteMediaProxy
	p.mu.Lock()
	srv := p.srv
	ln := p.ln
	p.srv = nil
	p.ln = nil
	p.addr = ""
	p.token = ""
	p.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
}
