//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/portfwd"
	"net"
	"net/http"
	"net/http/httptrace"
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

func (s *loopbackTicketStore) issue(port int) kongrpc.LoopbackTicketOutput {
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
	return kongrpc.LoopbackTicketOutput{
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
	s.RegisterMethod("workspace.loopback_ticket", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Issuing a loopback preview ticket is only for your devices.")
		}
		var in kongrpc.LoopbackTicketInput
		if err := json.Unmarshal(payload, &in); err != nil || in.Port < 1 || in.Port > 65535 {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "port must be between 1 and 65535")
		}
		if s.isOwnListeningPort(in.Port) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "refusing to bridge kong server control port")
		}
		if s.transports.loopbackTickets == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "loopback ticket store unavailable")
		}
		return s.transports.loopbackTickets.issue(in.Port), nil
	})
}

func (s *Server) loopbackHTTPTransport() *http.Transport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transports.loopbackHTTP == nil {
		s.transports.loopbackHTTP = &http.Transport{
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				_, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				d := &net.Dialer{Timeout: 4 * time.Second}
				conn, dErr := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
				if dErr != nil {
					if conn6, dErr6 := d.DialContext(ctx, "tcp", net.JoinHostPort("::1", port)); dErr6 == nil {
						return conn6, nil
					}
					return nil, dErr
				}
				return conn, nil
			},
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       30 * time.Second,
			ResponseHeaderTimeout: kongrpc.PageReplyBudget,
			DisableCompression:    true,
		}
	}
	return s.transports.loopbackHTTP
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
	if s.transports.loopbackTickets == nil || !s.transports.loopbackTickets.validate(ticket, port) {
		http.Error(w, "loopback preview ticket required", http.StatusUnauthorized)
		return
	}

	targetPath := "/" + strings.TrimLeft(subPath, "/")
	if strings.HasPrefix(targetPath, kongproto.RPCPathPrefix) || targetPath == kongproto.EventsPath {
		http.Error(w, "forbidden session path", http.StatusForbidden)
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
		Transport: s.loopbackHTTPTransport(),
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
// supporting HTTP, streaming Range downloads, and WebSocket upgrades (HMR,
// Device Hub, remote desktop host streams, whose datagrams it bridges to the
// app's datagram channel).
func (s *Server) handleMeshNodeProxyHTTP(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !isYourDevice(p) {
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
		case innerPath == kongproto.FSVideoPath:
			s.handleFSVideo(w, localReq)
		case innerPath == kongproto.WSFSChangesPath:
			s.handleWSFSChangesHTTP(w, localReq)
		case innerPath == "/api/host/stream":
			s.handleHostStream(w, localReq)
		default:
			http.Error(w, "forbidden mesh proxy target path", http.StatusForbidden)
		}
		return
	}
	if alreadyForwarded {
		http.Error(w, "forwarded mesh proxy request cannot be forwarded again", http.StatusBadRequest)
		return
	}

	if s.transports.peerHub == nil {
		http.Error(w, "peer hub unavailable", http.StatusServiceUnavailable)
		return
	}
	cli, tr, found := s.transports.peerHub.PeerProxyTransport(nodeID)
	if !found || cli == nil || tr == nil {
		w.Header().Set(portfwd.BrowseReasonHeader, string(portfwd.BrowseOffline))
		http.Error(w, "target mesh node is offline", http.StatusBadGateway)
		return
	}

	upstreamPath := innerPath
	lane := forwardedLane(upstreamPath, r.ContentLength)
	r = r.WithContext(httptrace.WithClientTrace(meshconn.WithLane(r.Context(), lane), &httptrace.ClientTrace{
		// A stream that carried another request before has the lane of that one.
		GotConn: func(got httptrace.GotConnInfo) { meshconn.SetStreamLane(got.Conn, lane) },
	}))

	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		rawQuery := r.URL.RawQuery
		if upstreamPath == "/api/host/stream" {
			var endMedia func()
			var hub *meshconn.DatagramHub
			if link := s.transports.peerHub.PeerLink(nodeID); link != nil {
				hub = meshconn.LinkDatagrams(link)
			}
			rawQuery, endMedia = s.hostStreamMedia(r, hub)
			defer endMedia()
		}
		forwardRawWebSocket(w, r, cli.DialRaw, "localhost", upstreamPath, rawQuery, func(hdr http.Header) {
			dummy := &http.Request{Header: hdr}
			cli.PrepareNodeHTTPRequest(dummy)
			hdr.Del(kongproto.HeaderClient)
			hdr.Set(meshForwardedHeader, "1")
		})
		return
	}

	var road http.RoundTripper = tr
	if strings.HasPrefix(upstreamPath, "/api/fs/") {
		road = cli.FileTransport()
	}
	rp := &httputil.ReverseProxy{
		Transport: road,
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = "localhost"
			req.Host = "localhost"
			req.URL.Path = upstreamPath
			req.URL.RawPath = ""
			req.URL.RawQuery = r.URL.RawQuery
			req.Header.Del("Authorization")
			cli.PrepareNodeHTTPRequest(req)
			req.Header.Set(meshForwardedHeader, "1")
		},
	}
	if upstreamPath == portfwd.BrowsePath {
		rp.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
			w.Header().Set(portfwd.BrowseReasonHeader, string(portfwd.BrowseOffline))
			http.Error(w, err.Error(), http.StatusBadGateway)
		}
	}
	rp.ServeHTTP(w, r)
}

// forwardedLane returns the lane in which a request for path with a body of
// size bytes, -1 when nobody knows, goes on to another computer. That computer
// sets the lane of its reply.
func forwardedLane(path string, size int64) kongproto.Lane {
	switch {
	case path == "/api/host/stream", path == "/api/data", path == appleShareRelayPath:
		return kongproto.LaneInteractive
	case path == "/api/portfwd/tunnel", path == portfwd.BrowsePath:
		return kongproto.LaneBulk
	case strings.HasPrefix(path, "/api/fs/"):
		if size < 0 {
			return kongproto.LaneBulk
		}
		return kongproto.FileLane(size)
	}
	return kongproto.LaneNormal
}

func isAllowedMeshProxyPath(p string) bool {
	return strings.HasPrefix(p, "/api/node/loopback/") ||
		p == "/api/host/stream" ||
		p == "/api/portfwd/tunnel" ||
		p == appleShareRelayPath ||
		p == portfwd.BrowsePath ||
		strings.HasPrefix(p, "/api/device-hub/") ||
		p == "/api/data" ||
		strings.HasPrefix(p, "/api/fs/upload") ||
		strings.HasPrefix(p, "/api/fs/download") ||
		strings.HasPrefix(p, "/api/fs/image") ||
		p == kongproto.FSVideoPath ||
		p == kongproto.WSFSChangesPath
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
	kongrpc.ProxyRawWebSocket(w, r, kongrpc.RawWebSocketProxyOptions{
		Dial:           dial,
		DialTimeout:    8 * time.Second,
		DialErrMsg:     "upstream websocket dial failed",
		UpstreamHost:   upstreamHost,
		UpstreamPath:   upstreamPath,
		RawQuery:       rawQuery,
		RelayHandshake: true,
		PrepareHeaders: func(hdr http.Header) {
			hdr.Del("Authorization")
			if prepareHeaders != nil {
				prepareHeaders(hdr)
			}
		},
	})
}
