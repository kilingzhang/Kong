//go:build !ios && !android

package kongd

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ServeExtHTTP handles /ext/<plugin-id>/{hub,board}/* requests using plugin-scoped view tickets
// (strictly rejecting kongd's main session cookie to prevent same-origin privilege escalation).
func (s *Server) handleExtHTTP(w http.ResponseWriter, r *http.Request) {
	if s.extMgr == nil {
		http.NotFound(w, r)
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/ext/")
	parts := strings.SplitN(trimmed, "/", 3)
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	pluginID := parts[0]
	routeKind := parts[1] // "hub" or "board"
	if routeKind != "hub" && routeKind != "board" {
		http.NotFound(w, r)
		return
	}
	restPath := "/"
	if len(parts) == 3 {
		restPath = "/" + parts[2]
	}

	// Authenticate strictly via plugin-scoped ticket (?kong_ext_ticket=... or X-Kong-Ext-Ticket header or ext cookie).
	ticket := strings.TrimSpace(r.URL.Query().Get("kong_ext_ticket"))
	if ticket == "" {
		ticket = strings.TrimSpace(r.Header.Get("X-Kong-Ext-Ticket"))
	}
	cookieName := "kong_ext_ticket_" + pluginID
	if ticket == "" {
		if ck, err := r.Cookie(cookieName); err == nil {
			ticket = strings.TrimSpace(ck.Value)
		}
	}
	releaseUseLock := func() {}
	if ticket != "" {
		releaseUseLock = s.extMgr.acquirePluginUseRLock(pluginID)
		defer releaseUseLock()
	}
	entry, ok := s.extMgr.validateViewTicket(ticket, pluginID)
	if !ok {
		http.Error(w, "extension view ticket required or expired", http.StatusForbidden)
		return
	}

	// Persist plugin-scoped HttpOnly SameSite=Strict cookie confined strictly to /ext/<pluginID>/.
	if qTok := r.URL.Query().Get("kong_ext_ticket"); qTok != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     cookieName,
			Value:    ticket,
			Path:     "/ext/" + pluginID + "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		})
	}

	if pluginID != "artideck" {
		if !entry.sidebarAction {
			http.NotFound(w, r)
			return
		}
		s.extMgr.proxyExtensionSocket(w, r, pluginID, routeKind, restPath)
		return
	}

	projRoot := entry.projectRoot
	if projRoot == "" && !entry.sidebarAction && s.agent != nil {
		snap := s.agent.Index()
		for _, pr := range snap.Projects {
			if fileExists(artideckProjectServerInfoPath(pr.RootPath)) {
				projRoot = pr.RootPath
				break
			}
		}
	}

	hubURL, boardURL, key, err := s.extMgr.readArtideckServerInfo(projRoot)
	if err != nil || hubURL == nil {
		http.Error(w, "Artideck local hub is not running for this project yet.", http.StatusBadGateway)
		return
	}
	upstream := hubURL
	if routeKind == "board" {
		if boardURL == nil {
			http.Error(w, "Artideck board origin is unavailable", http.StatusBadGateway)
			return
		}
		upstream = boardURL
	}
	viewHub := extLoopbackOrigin(r.Header.Get("X-Kong-Ext-Hub-Origin"))
	viewBoard := extLoopbackOrigin(r.Header.Get("X-Kong-Ext-Board-Origin"))
	viewOrigin := viewHub
	if routeKind == "board" {
		viewOrigin = viewBoard
	}
	backendOrigin := "http://127.0.0.1:" + upstream.Port()
	prepareHeaders := func(req *http.Request) {
		prepareArtideckProxyHeaders(req, viewOrigin, backendOrigin, projRoot)
	}

	// Hardened headers isolating the proxied response.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	// WebSocket upgrade passthrough to upstream 127.0.0.1:<port>.
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		proxyExtWebSocket(w, r, upstream, restPath, key, prepareHeaders, releaseUseLock)
		return
	}

	wantsGzip := r.Method == http.MethodGet &&
		r.Header.Get("Range") == "" &&
		strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip")
	filterHomeProjects := entry.sidebarAction && routeKind == "hub" && r.Method == http.MethodGet &&
		(restPath == "/api/status" || restPath == "/api/hub/artifacts" || restPath == "/api/hub/projects")

	rp := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = "127.0.0.1:" + upstream.Port()
			req.Host = req.URL.Host
			req.URL.Path = restPath
			req.URL.RawPath = ""
			q := req.URL.Query()
			q.Del("kong_ext_ticket")
			q.Del("project")
			if key != "" && q.Get("key") == "" {
				q.Set("key", key)
			}
			req.URL.RawQuery = q.Encode()
			prepareHeaders(req)
			if filterHomeProjects || viewBoard != "" && strings.HasPrefix(restPath, "/api/artifacts/artboard/") {
				req.Header.Del("Accept-Encoding") // Let Transport decode metadata before it is rewritten.
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
				releaseUseLock()
			}
			if filterHomeProjects {
				if err := s.extMgr.filterArtideckHomeProjects(resp); err != nil {
					return err
				}
			}
			if viewHub != "" && viewBoard != "" && boardURL != nil {
				if err := rewriteArtideckViewResponse(resp, hubURL.Port(), boardURL.Port(), viewHub, viewBoard); err != nil {
					return err
				}
			}
			if wantsGzip {
				maybeGzipExtResponse(resp)
			}
			return nil
		},
	}
	rp.ServeHTTP(w, r)
}

func prepareArtideckProxyHeaders(req *http.Request, viewOrigin, backendOrigin, projectRoot string) {
	for _, name := range []string{"Cookie", "Authorization", "X-Kong-Ext-Ticket", "X-Kong-Ext-Hub-Origin", "X-Kong-Ext-Board-Origin", "X-Ryugi-Project"} {
		req.Header.Del(name)
	}
	if viewOrigin != "" && req.Header.Get("Origin") == viewOrigin {
		req.Header.Set("Origin", backendOrigin)
	}
	if ref := req.Header.Get("Referer"); viewOrigin != "" && strings.HasPrefix(ref, viewOrigin+"/") {
		req.Header.Set("Referer", backendOrigin+strings.TrimPrefix(ref, viewOrigin))
	}
	if projectRoot != "" {
		req.Header.Set("X-Ryugi-Project", artideckLANProjectHeader(projectRoot))
	}
}

func extLoopbackOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || raw != "http://"+u.Host {
		return ""
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return ""
	}
	return raw
}

func rewriteArtideckViewResponse(resp *http.Response, hubPort, boardPort, viewHub, viewBoard string) error {
	replace := strings.NewReplacer(
		"http://localhost:"+hubPort, viewHub, "http://127.0.0.1:"+hubPort, viewHub,
		"http://localhost:"+boardPort, viewBoard, "http://127.0.0.1:"+boardPort, viewBoard,
	)
	for _, header := range []string{"Content-Security-Policy", "Location"} {
		for i, value := range resp.Header.Values(header) {
			resp.Header[header][i] = replace.Replace(value)
		}
	}
	if resp.StatusCode != http.StatusOK || resp.Request.Method != http.MethodGet ||
		!strings.HasPrefix(resp.Request.URL.Path, "/api/artifacts/artboard/") ||
		!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		return nil
	}
	var meta map[string]json.RawMessage
	const maxMetadataSize = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataSize+1))
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	if len(raw) > maxMetadataSize {
		return errors.New("Artideck artboard metadata is too large")
	}
	if json.Unmarshal(raw, &meta) == nil && len(meta["boardPort"]) != 0 {
		_, port, _ := net.SplitHostPort(strings.TrimPrefix(viewBoard, "http://"))
		meta["boardPort"] = json.RawMessage(port)
		if raw, err = json.Marshal(meta); err != nil {
			return err
		}
		resp.Header.Del("ETag")
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	resp.ContentLength = int64(len(raw))
	resp.Header.Set("Content-Length", strconv.Itoa(len(raw)))
	return nil
}

func isCompressibleExtContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	switch ct {
	case "application/javascript", "text/javascript", "text/css", "text/html",
		"application/json", "image/svg+xml", "application/wasm":
		return true
	default:
		return false
	}
}

// maybeGzipExtResponse streams gzip-compressed JS/CSS/HTML/JSON/WASM payloads
// when the upstream extension hub serves them uncompressed (for example Ryugi's
// 7.7 MB document editor bundle), cutting remote/mobile transfer size ~4x.
func maybeGzipExtResponse(resp *http.Response) {
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Body == nil ||
		resp.Header.Get("Content-Encoding") != "" ||
		!isCompressibleExtContentType(resp.Header.Get("Content-Type")) {
		return
	}
	if resp.ContentLength >= 0 && resp.ContentLength < 1024 {
		return
	}
	origBody := resp.Body
	pr, pw := io.Pipe()
	go func() {
		defer origBody.Close()
		gw, err := gzip.NewWriterLevel(pw, gzip.BestSpeed)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if _, err := io.Copy(gw, origBody); err != nil {
			_ = gw.Close()
			_ = pw.CloseWithError(err)
			return
		}
		if err := gw.Close(); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.Close()
	}()
	resp.Body = pr
	resp.ContentLength = -1
	resp.Header.Del("Content-Length")
	resp.Header.Del("Content-MD5")
	resp.Header.Del("Accept-Ranges")
	resp.Header.Del("ETag")
	resp.Header.Set("Content-Encoding", "gzip")
	if !strings.Contains(strings.ToLower(resp.Header.Get("Vary")), "accept-encoding") {
		resp.Header.Add("Vary", "Accept-Encoding")
	}
}

func proxyExtWebSocket(w http.ResponseWriter, r *http.Request, upstream *url.URL, restPath, key string, prepareHeaders func(*http.Request), onReady func()) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	upConn, err := net.DialTimeout("tcp", "127.0.0.1:"+upstream.Port(), 3*time.Second)
	if err != nil {
		http.Error(w, "dial extension upstream failed", http.StatusBadGateway)
		return
	}
	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}

	q := r.URL.Query()
	q.Del("kong_ext_ticket")
	q.Del("project")
	if key != "" && q.Get("key") == "" {
		q.Set("key", key)
	}
	outReq := r.Clone(r.Context())
	outReq.URL.Path = restPath
	outReq.URL.RawPath = ""
	outReq.URL.RawQuery = q.Encode()
	outReq.Host = "127.0.0.1:" + upstream.Port()
	prepareHeaders(outReq)

	if err := outReq.Write(upConn); err != nil {
		_ = upConn.Close()
		_ = clientConn.Close()
		return
	}
	if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
		buffered := make([]byte, clientBuf.Reader.Buffered())
		if n, _ := clientBuf.Read(buffered); n > 0 {
			_, _ = upConn.Write(buffered[:n])
		}
	}
	if onReady != nil {
		onReady()
	}

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upConn, clientConn)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, upConn)
		done <- struct{}{}
	}()
	<-done
	_ = upConn.Close()
	_ = clientConn.Close()
}
