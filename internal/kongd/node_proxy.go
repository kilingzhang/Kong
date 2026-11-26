//go:build !ios && !android

package kongd

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	loopbackTicketTTL    = 10 * time.Minute
	loopbackTicketHeader = "X-Kong-Loopback-Ticket"
	meshForwardedHeader  = "X-Kong-Forwarded"
)

type loopbackTicketEntry struct {
	port      int
	expiresAt time.Time
}

type loopbackTicketStore struct {
	mu      sync.Mutex
	tickets map[string]loopbackTicketEntry
}

func newLoopbackTicketStore() *loopbackTicketStore {
	return &loopbackTicketStore{tickets: make(map[string]loopbackTicketEntry)}
}

func (s *loopbackTicketStore) issue(port int) LoopbackTicketOutput {
	var raw [24]byte
	_, _ = rand.Read(raw[:])
	tok := hex.EncodeToString(raw[:])
	exp := time.Now().Add(loopbackTicketTTL)
	s.mu.Lock()
	now := time.Now()
	for k, v := range s.tickets {
		if now.After(v.expiresAt) {
			delete(s.tickets, k)
		}
	}
	s.tickets[tok] = loopbackTicketEntry{port: port, expiresAt: exp}
	s.mu.Unlock()
	return LoopbackTicketOutput{
		Ticket:      tok,
		Port:        port,
		ExpiresAtMs: exp.UnixMilli(),
	}
}

func (s *loopbackTicketStore) validate(tok string, port int) bool {
	tok = strings.TrimSpace(tok)
	if tok == "" || port <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ent, ok := s.tickets[tok]
	if !ok {
		return false
	}
	if time.Now().After(ent.expiresAt) {
		delete(s.tickets, tok)
		return false
	}
	return ent.port == port
}

func (s *Server) isOwnListeningPort(port int) bool {
	if port <= 0 {
		return false
	}
	if s.direct != nil && s.direct.Port() == port {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, li := range s.listeners {
		for _, addr := range li.Addresses {
			if _, pStr, err := net.SplitHostPort(addr); err == nil {
				if p, err := strconv.Atoi(pStr); err == nil && p == port {
					return true
				}
			}
		}
		if idx := strings.LastIndexByte(li.Endpoint, ':'); idx >= 0 {
			if p, err := strconv.Atoi(li.Endpoint[idx+1:]); err == nil && p == port {
				return true
			}
		}
	}
	return false
}

func (s *Server) registerNodeProxyMethods() {
	s.RegisterMethod("workspace.loopback_ticket", "Issue a short-lived capability ticket to proxy HTTP/WebSocket traffic to one loopback TCP port on this host.", false, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Issuing a loopback preview ticket requires an authenticated owner or paired device.")
		}
		var in LoopbackTicketInput
		if err := json.Unmarshal(payload, &in); err != nil || in.Port < 1 || in.Port > 65535 {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "port must be between 1 and 65535")
		}
		if s.isOwnListeningPort(in.Port) {
			return nil, NewAPIError(ErrCodeRefused, 403, "refusing to bridge kong server control port")
		}
		if s.loopbackTickets == nil {
			return nil, NewAPIError(ErrCodeInternal, 500, "loopback ticket store unavailable")
		}
		return s.loopbackTickets.issue(in.Port), nil
	})
}

// handleNodeLoopbackHTTP serves `/api/node/loopback/<port>/<path...>` by
// strictly dialing 127.0.0.1:<port> (or [::1]:<port>) on THIS host only.
// Non-loopback destinations and kongd's own control ports are rejected (403).
func (s *Server) handleNodeLoopbackHTTP(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/node/loopback/")
	portStr, subPath, _ := strings.Cut(rest, "/")
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		http.Error(w, "invalid loopback port", http.StatusBadRequest)
		return
	}
	if s.isOwnListeningPort(port) {
		http.Error(w, "forbidden control port target", http.StatusForbidden)
		return
	}

	// Authenticate strictly via short-lived loopback ticket scoped to this port.
	ticket := strings.TrimSpace(r.Header.Get(loopbackTicketHeader))
	if ticket == "" {
		ticket = strings.TrimSpace(r.URL.Query().Get("kong_loopback_ticket"))
	}
	if s.loopbackTickets == nil || !s.loopbackTickets.validate(ticket, port) {
		http.Error(w, "loopback preview ticket required", http.StatusUnauthorized)
		return
	}

	targetPath := "/" + strings.TrimLeft(subPath, "/")
	if strings.HasPrefix(targetPath, "/api/control") {
		http.Error(w, "forbidden control surface path", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	q.Del("kong_loopback_ticket")
	rawQuery := q.Encode()

	dialLoopback := func(ctx context.Context) (net.Conn, error) {
		d := &net.Dialer{Timeout: 4 * time.Second}
		conn, dErr := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if dErr != nil {
			conn6, dErr6 := d.DialContext(ctx, "tcp", net.JoinHostPort("::1", strconv.Itoa(port)))
			if dErr6 == nil {
				return conn6, nil
			}
			return nil, dErr
		}
		return conn, nil
	}

	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		forwardRawWebSocket(w, r, dialLoopback, fmt.Sprintf("127.0.0.1:%d", port), targetPath, rawQuery, nil)
		return
	}

	rp := &httputil.ReverseProxy{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialLoopback(ctx)
			},
			ResponseHeaderTimeout: 30 * time.Second,
			DisableCompression:    true,
		},
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = fmt.Sprintf("127.0.0.1:%d", port)
			req.Host = fmt.Sprintf("localhost:%d", port)
			req.URL.Path = targetPath
			req.URL.RawPath = ""
			req.URL.RawQuery = rawQuery
			req.Header.Del(loopbackTicketHeader)
			req.Header.Del("Authorization")
		},
	}
	rp.ServeHTTP(w, r)
}

// handleMeshNodeProxyHTTP forwards `/api/mesh/node/<nodeID>/<innerPath...>`
// from the ingress Server A to target direct peer Server B over PeerHub,
// supporting HTTP, streaming Range downloads, and WebSocket upgrades (HMR, Ryugi, Device Hub).
func (s *Server) handleMeshNodeProxyHTTP(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) || !canManageDevice(p) {
		http.Error(w, "forbidden mesh proxy caller", http.StatusForbidden)
		return
	}
	alreadyForwarded := strings.TrimSpace(r.Header.Get(meshForwardedHeader)) == "1"

	rest := strings.TrimPrefix(r.URL.Path, "/api/mesh/node/")
	nodeID, innerRest, ok := strings.Cut(rest, "/")
	if !ok || strings.TrimSpace(nodeID) == "" || strings.TrimSpace(innerRest) == "" {
		http.Error(w, "node_id and inner path are required", http.StatusBadRequest)
		return
	}
	innerPath := "/" + strings.TrimLeft(innerRest, "/")
	// Restrict forwarded paths strictly to allowed data/preview surfaces.
	if !isAllowedMeshProxyPath(innerPath) {
		http.Error(w, "forbidden mesh proxy target path", http.StatusForbidden)
		return
	}

	if strings.EqualFold(nodeID, s.hostID) || strings.EqualFold(nodeID, "local") || strings.EqualFold(nodeID, "self") {
		localReq := r.Clone(r.Context())
		localReq.URL.Path = innerPath
		localReq.URL.RawPath = ""
		switch {
		case strings.HasPrefix(innerPath, "/api/node/loopback/"):
			s.handleNodeLoopbackHTTP(w, localReq)
		case strings.HasPrefix(innerPath, "/ext/"):
			s.handleExtHTTP(w, localReq)
		case strings.HasPrefix(innerPath, "/api/device-hub/"):
			s.handleDeviceHubHTTP(w, localReq)
		case innerPath == "/api/data":
			s.handleDataWS(w, localReq)
		case strings.HasPrefix(innerPath, "/api/fs/upload"):
			s.handleFSUploadBinary(w, localReq)
		case strings.HasPrefix(innerPath, "/api/fs/download"):
			s.handleFSDownloadBinary(w, localReq)
		case strings.HasPrefix(innerPath, "/api/fs/image"):
			s.handleFSImagePreview(w, localReq)
		default:
			http.Error(w, "forbidden mesh proxy target path", http.StatusForbidden)
		}
		return
	}
	if alreadyForwarded {
		http.Error(w, "forwarded mesh proxy request cannot be forwarded again", http.StatusBadRequest)
		return
	}

	if s.peerHub == nil {
		http.Error(w, "peer hub unavailable", http.StatusServiceUnavailable)
		return
	}
	cli, found := s.peerHub.PeerClient(nodeID)
	if !found || cli == nil {
		http.Error(w, "target mesh node is offline", http.StatusBadGateway)
		return
	}

	upstreamPath := innerPath

	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		forwardRawWebSocket(w, r, cli.DialRaw, "localhost", upstreamPath, r.URL.RawQuery, func(hdr http.Header) {
			dummy := &http.Request{Header: hdr}
			cli.PrepareExtensionHTTPRequest(dummy)
			hdr.Set(meshForwardedHeader, "1")
		})
		return
	}

	rp := &httputil.ReverseProxy{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return cli.DialRaw(ctx)
			},
			ResponseHeaderTimeout: 30 * time.Second,
			DisableCompression:    true,
		},
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = "localhost"
			req.Host = "localhost"
			req.URL.Path = upstreamPath
			req.URL.RawPath = ""
			req.URL.RawQuery = r.URL.RawQuery
			req.Header.Del("Authorization")
			cli.PrepareExtensionHTTPRequest(req)
			req.Header.Set(meshForwardedHeader, "1")
		},
	}
	rp.ServeHTTP(w, r)
}

func isAllowedMeshProxyPath(p string) bool {
	return strings.HasPrefix(p, "/api/node/loopback/") ||
		strings.HasPrefix(p, "/ext/") ||
		strings.HasPrefix(p, "/api/device-hub/") ||
		p == "/api/data" ||
		strings.HasPrefix(p, "/api/fs/upload") ||
		strings.HasPrefix(p, "/api/fs/download") ||
		strings.HasPrefix(p, "/api/fs/image")
}

// forwardRawWebSocket hijacks an incoming HTTP WebSocket upgrade request and
// pipes the full-duplex TCP/stream bytes cleanly to an upstream dialer.
func forwardRawWebSocket(
	w http.ResponseWriter,
	r *http.Request,
	dial func(context.Context) (net.Conn, error),
	upstreamHost, upstreamPath, rawQuery string,
	prepareHeaders func(http.Header),
) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return
	}
	dCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	upConn, err := dial(dCtx)
	cancel()
	if err != nil {
		http.Error(w, "upstream websocket dial failed", http.StatusBadGateway)
		return
	}
	defer upConn.Close()

	reqTarget := upstreamPath
	if rawQuery != "" {
		reqTarget += "?" + rawQuery
	}
	outHdr := r.Header.Clone()
	outHdr.Del("Authorization")
	if prepareHeaders != nil {
		prepareHeaders(outHdr)
	}

	var reqBuf strings.Builder
	reqBuf.WriteString("GET " + reqTarget + " HTTP/1.1\r\n")
	reqBuf.WriteString("Host: " + upstreamHost + "\r\n")
	for k, vals := range outHdr {
		if strings.EqualFold(k, "Host") {
			continue
		}
		for _, v := range vals {
			reqBuf.WriteString(k + ": " + v + "\r\n")
		}
	}
	reqBuf.WriteString("\r\n")
	if _, err := io.WriteString(upConn, reqBuf.String()); err != nil {
		http.Error(w, "upstream handshake write failed", http.StatusBadGateway)
		return
	}

	upReader := bufio.NewReader(upConn)
	resp, err := http.ReadResponse(upReader, r)
	if err != nil {
		http.Error(w, "upstream handshake read failed", http.StatusBadGateway)
		return
	}

	clientConn, clientRW, err := hj.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()

	var respBuf strings.Builder
	respBuf.WriteString(fmt.Sprintf("HTTP/%d.%d %s\r\n", resp.ProtoMajor, resp.ProtoMinor, resp.Status))
	for k, vals := range resp.Header {
		for _, v := range vals {
			respBuf.WriteString(k + ": " + v + "\r\n")
		}
	}
	respBuf.WriteString("\r\n")
	if _, err := io.WriteString(clientConn, respBuf.String()); err != nil {
		return
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(clientConn, upReader)
		if tc, ok := clientConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		if clientRW.Reader.Buffered() > 0 {
			_, _ = io.CopyN(upConn, clientRW.Reader, int64(clientRW.Reader.Buffered()))
		}
		_, _ = io.Copy(upConn, clientConn)
		if tc, ok := upConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
}
