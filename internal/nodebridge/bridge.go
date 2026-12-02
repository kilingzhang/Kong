package nodebridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// GatewayProvider resolves the single active ingress *kongd.Client.
type GatewayProvider func() *kongrpc.Client

// DeviceEventLogEntry mirrors the viewer's device event log payload.
type DeviceEventLogEntry struct {
	ID        int64  `json:"id"`
	Timestamp string `json:"timestamp"`
	Kind      string `json:"kind"`
	Summary   string `json:"summary"`
}

// DeviceViewerEvent is posted by the embedded device viewer WebView back to Kong.
type DeviceViewerEvent struct {
	ViewID         string                   `json:"viewId"`
	Type           string                   `json:"type"` // "status" | "input" | "screen" | "foreground" | "eventLog"
	Status         string                   `json:"status,omitempty"`
	Detail         string                   `json:"detail,omitempty"`
	MjpegMode      *bool                    `json:"mjpegMode,omitempty"`
	InputConnected *bool                    `json:"inputConnected,omitempty"`
	Width          int                      `json:"width,omitempty"`
	Height         int                      `json:"height,omitempty"`
	Orientation    string                   `json:"orientation,omitempty"`
	ForegroundApp  *kongproto.ForegroundApp `json:"foregroundApp,omitempty"`
	EventLogReset  bool                     `json:"eventLogReset,omitempty"`
	EventLogItems  []DeviceEventLogEntry    `json:"eventLogItems,omitempty"`
}

// DeviceViewerParams configures a remote/local simulator/emulator WebView stream.
type DeviceViewerParams struct {
	NodeID    string
	ViewID    string
	HostID    string
	DeviceID  string
	Platform  kongproto.Platform
	Name      string
	Dark      bool
	AccentHex string
	Floating  bool
}

type loopbackKey struct {
	nodeID string
	port   int
}

type loopbackPortProxy struct {
	nodeID    string
	port      int
	ticket    atomic.Pointer[kongrpc.LoopbackTicketOutput]
	renewMu   sync.Mutex
	transport kongrpc.ClientTransportCache
	ln        net.Listener
	srv       *http.Server
	baseURL   string
}

type deviceLoopbackProxy struct {
	nodeID    string
	ticket    atomic.Pointer[kongproto.HubTicketOutput]
	renewMu   sync.Mutex
	transport kongrpc.ClientTransportCache
	ln        net.Listener
	srv       *http.Server
	baseURL   string // http://localhost:<port> (secure context in WKWebView)
}

type mediaProxyInstance struct {
	ln        net.Listener
	srv       *http.Server
	addr      string
	token     string
	transport kongrpc.ClientTransportCache
}

// Bridge unifies all client-side on-demand loopback HTTP/WebSocket bridges
// (target-node localhost:<port> web apps, /ext/* plugin views like Artideck,
// remote device hub streams, and AVPlayer media Range downloads) over a single
// ingress Gateway connection with strict Web Origin isolation and zero open
// ports when idle.
type Bridge struct {
	mu            sync.Mutex
	extInstances  map[[3]string]*extLoopbackInstance // server, plugin, project
	ports         map[loopbackKey]*loopbackPortProxy
	devices       map[string]*deviceLoopbackProxy // normalized nodeID -> listener
	deviceHTML    string
	onDeviceEvent func(nodeID string, ev DeviceViewerEvent)
	media         *mediaProxyInstance
	acceptLang    atomic.Pointer[string]
}

// ParseLocalhostURL parses http(s)://localhost:<port>/... or
// http(s)://127.0.0.1:<port>/... links emitted in remote sessions.
func ParseLocalhostURL(raw string) (port int, subpath string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return 0, "", false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return 0, "", false
	}
	pStr := strings.TrimSpace(u.Port())
	if pStr == "" {
		if u.Scheme == "https" {
			port = 443
		} else {
			port = 80
		}
	} else {
		p, err := strconv.Atoi(pStr)
		if err != nil || p < 1 || p > 65535 {
			return 0, "", false
		}
		port = p
	}
	sub := u.EscapedPath()
	if sub == "" {
		sub = "/"
	}
	if u.RawQuery != "" {
		sub += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		sub += "#" + u.Fragment
	}
	return port, sub, true
}

func (b *Bridge) SetLocale(appLocale string) {
	_, header, _ := BrowserLocale(appLocale)
	b.acceptLang.Store(&header)
}

func (b *Bridge) ConfigureDeviceViewer(html string, onEvent func(nodeID string, ev DeviceViewerEvent)) {
	b.mu.Lock()
	b.deviceHTML = html
	b.onDeviceEvent = onEvent
	b.mu.Unlock()
}

func normalizeNodeTarget(nodeID string) string {
	n := strings.TrimSpace(nodeID)
	if n == "" || strings.EqualFold(n, "local") || strings.EqualFold(n, "self") {
		return ""
	}
	return n
}

func isLocalToGateway(cli *kongrpc.Client, nodeID string) bool {
	norm := normalizeNodeTarget(nodeID)
	if norm == "" {
		return true
	}
	if cli != nil {
		if hostID := cli.ServerHostID(); hostID != "" && strings.EqualFold(hostID, norm) {
			return true
		}
	}
	return false
}

func upstreamPathForClient(cli *kongrpc.Client, nodeID, innerPath string) string {
	if isLocalToGateway(cli, nodeID) {
		return innerPath
	}
	return "/api/mesh/node/" + url.PathEscape(normalizeNodeTarget(nodeID)) + innerPath
}

// EnsureLoopbackPortURL returns a client-local Origin-isolated http://127.0.0.1:<ephemeral>
// URL that forwards HTTP and WebSocket traffic (including HMR) through the single
// ingress Gateway to target nodeID's 127.0.0.1:<port>.
func (b *Bridge) EnsureLoopbackPortURL(
	gateway GatewayProvider,
	nodeID string,
	port int,
	subpath string,
) (string, error) {
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid port %d", port)
	}
	normNode := normalizeNodeTarget(nodeID)
	key := loopbackKey{nodeID: normNode, port: port}

	b.mu.Lock()
	if b.ports == nil {
		b.ports = make(map[loopbackKey]*loopbackPortProxy)
	}
	if existing, ok := b.ports[key]; ok {
		base := existing.baseURL
		b.mu.Unlock()
		return joinSubpath(base, subpath), nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.mu.Unlock()
		return "", err
	}
	inst := &loopbackPortProxy{
		nodeID:  normNode,
		port:    port,
		ln:      ln,
		baseURL: "http://" + ln.Addr().String(),
	}
	inst.srv = &http.Server{
		Handler:           b.newLoopbackHandler(inst, gateway),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() { _ = inst.srv.Serve(ln) }()
	b.ports[key] = inst
	b.mu.Unlock()
	return joinSubpath(inst.baseURL, subpath), nil
}

// EnsureDeviceViewerURL opens (or reuses) a per-node http://localhost:<ephemeral>
// listener serving the embedded device viewer and proxying /api/device-hub/* over
// the single ingress Gateway to target nodeID.
func (b *Bridge) EnsureDeviceViewerURL(gateway GatewayProvider, params DeviceViewerParams) (string, error) {
	normNode := normalizeNodeTarget(params.NodeID)
	b.mu.Lock()
	if b.devices == nil {
		b.devices = make(map[string]*deviceLoopbackProxy)
	}
	inst, ok := b.devices[normNode]
	if !ok {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			b.mu.Unlock()
			return "", err
		}
		port := ln.Addr().(*net.TCPAddr).Port
		inst = &deviceLoopbackProxy{
			nodeID:  normNode,
			ln:      ln,
			baseURL: fmt.Sprintf("http://localhost:%d", port),
		}
		inst.srv = &http.Server{
			Handler:           b.newDeviceHandler(inst, gateway),
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() { _ = inst.srv.Serve(ln) }()
		b.devices[normNode] = inst
	}
	base := inst.baseURL
	b.mu.Unlock()

	q := url.Values{}
	q.Set("viewId", params.ViewID)
	q.Set("hostId", params.HostID)
	q.Set("deviceId", params.DeviceID)
	q.Set("platform", string(params.Platform))
	q.Set("name", params.Name)
	if params.Dark {
		q.Set("theme", "dark")
	} else {
		q.Set("theme", "light")
	}
	if params.AccentHex != "" {
		q.Set("accent", params.AccentHex)
	}
	if params.Floating {
		q.Set("floating", "1")
	}
	return base + "/viewer?" + q.Encode(), nil
}

func joinSubpath(base, subpath string) string {
	s := strings.TrimSpace(subpath)
	if s == "" {
		return base + "/"
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return base + s
}

func (inst *loopbackPortProxy) ensureTicket(ctx context.Context, cli *kongrpc.Client) (string, error) {
	fresh := func(t *kongrpc.LoopbackTicketOutput) bool {
		return t != nil && t.Ticket != "" && (t.ExpiresAtMs == 0 || time.Now().Add(5*time.Second).UnixMilli() < t.ExpiresAtMs)
	}
	if cur := inst.ticket.Load(); fresh(cur) {
		return cur.Ticket, nil
	}
	inst.renewMu.Lock()
	defer inst.renewMu.Unlock()
	if cur := inst.ticket.Load(); fresh(cur) {
		return cur.Ticket, nil
	}
	tCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out kongrpc.LoopbackTicketOutput
	targetNode := inst.nodeID
	if isLocalToGateway(cli, targetNode) {
		targetNode = ""
	}
	if _, err := cli.CallNode(tCtx, targetNode, "workspace.loopback_ticket", kongrpc.LoopbackTicketInput{Port: inst.port}, &out); err != nil {
		return "", err
	}
	if out.Ticket == "" {
		return "", fmt.Errorf("empty loopback ticket returned for port %d", inst.port)
	}
	inst.ticket.Store(&out)
	return out.Ticket, nil
}

func (inst *loopbackPortProxy) httpTransport(cli *kongrpc.Client) *http.Transport {
	return inst.transport.Get(cli, 8, 8)
}

func (b *Bridge) newLoopbackHandler(inst *loopbackPortProxy, gateway GatewayProvider) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cli := gateway()
		if cli == nil {
			http.Error(w, "gateway server is disconnected", http.StatusBadGateway)
			return
		}
		ticket, err := inst.ensureTicket(r.Context(), cli)
		if err != nil {
			http.Error(w, "failed to authorize target loopback port", http.StatusBadGateway)
			return
		}

		innerPath := fmt.Sprintf("/api/node/loopback/%d/%s", inst.port, strings.TrimLeft(r.URL.Path, "/"))
		upPath := upstreamPathForClient(cli, inst.nodeID, innerPath)

		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			proxyNodeWebSocket(w, r, nodeWSProxyRequest{
				Client:       cli,
				DialTimeout:  8 * time.Second,
				DialErrMsg:   "gateway dial failed",
				UpstreamHost: "localhost",
				UpstreamPath: upPath,
				RawQuery:     r.URL.RawQuery,
				TicketHeader: "X-Kong-Loopback-Ticket",
				Ticket:       ticket,
				OnHandshake: func(statusCode int) {
					if statusCode == http.StatusUnauthorized {
						inst.invalidateTicket(ticket)
					}
				},
			})
			return
		}

		rp := &httputil.ReverseProxy{
			Transport: inst.httpTransport(cli),
			Director: func(req *http.Request) {
				req.URL.Scheme = "http"
				req.URL.Host = "localhost"
				req.Host = "localhost"
				req.URL.Path = upPath
				req.URL.RawPath = ""
				req.URL.RawQuery = r.URL.RawQuery
				cli.PrepareExtensionHTTPRequest(req)
				req.Header.Set("X-Kong-Loopback-Ticket", ticket)
				if al := b.acceptLang.Load(); al != nil && *al != "" {
					req.Header.Set("Accept-Language", *al)
				}
			},
			ModifyResponse: func(resp *http.Response) error {
				if resp.StatusCode == http.StatusUnauthorized {
					inst.invalidateTicket(ticket)
				}
				return nil
			},
		}
		rp.ServeHTTP(w, r)
	})
}

func (inst *deviceLoopbackProxy) ensureTicket(ctx context.Context, cli *kongrpc.Client) (string, error) {
	fresh := func(t *kongproto.HubTicketOutput) bool {
		return t != nil && t.Ticket != "" && (t.ExpiresAtMs == 0 || time.Now().Add(15*time.Second).UnixMilli() < t.ExpiresAtMs)
	}
	if cur := inst.ticket.Load(); fresh(cur) {
		return cur.Ticket, nil
	}
	inst.renewMu.Lock()
	defer inst.renewMu.Unlock()
	if cur := inst.ticket.Load(); fresh(cur) {
		return cur.Ticket, nil
	}
	tCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out kongproto.HubTicketOutput
	targetNode := inst.nodeID
	if isLocalToGateway(cli, targetNode) {
		targetNode = ""
	}
	if _, err := cli.CallNode(tCtx, targetNode, "device.hub_ticket", struct{}{}, &out); err != nil {
		return "", err
	}
	if out.Ticket == "" {
		return "", fmt.Errorf("empty device hub ticket")
	}
	inst.ticket.Store(&out)
	return out.Ticket, nil
}

func (inst *deviceLoopbackProxy) httpTransport(cli *kongrpc.Client) *http.Transport {
	return inst.transport.Get(cli, 12, 0)
}

func (b *Bridge) newDeviceHandler(inst *deviceLoopbackProxy, gateway GatewayProvider) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := path.Clean(r.URL.Path)
		switch {
		case cleanPath == "/viewer":
			b.mu.Lock()
			html := b.deviceHTML
			b.mu.Unlock()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = io.WriteString(w, html)
			return

		case cleanPath == "/_kong/event":
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			var ev DeviceViewerEvent
			if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&ev); err != nil {
				http.Error(w, "bad event", http.StatusBadRequest)
				return
			}
			b.mu.Lock()
			cb := b.onDeviceEvent
			b.mu.Unlock()
			if cb != nil {
				cb(inst.nodeID, ev)
			}
			w.WriteHeader(http.StatusNoContent)
			return

		case strings.HasPrefix(cleanPath, kongproto.HubRoutePrefix+"/"):
			cli := gateway()
			if cli == nil {
				http.Error(w, "gateway server is disconnected", http.StatusBadGateway)
				return
			}
			ticket, err := inst.ensureTicket(r.Context(), cli)
			if err != nil {
				http.Error(w, "device hub unavailable: "+err.Error(), http.StatusBadGateway)
				return
			}
			q := r.URL.Query()
			q.Del("kong_device_ticket")
			upPath := upstreamPathForClient(cli, inst.nodeID, cleanPath)
			if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				proxyNodeWebSocket(w, r, nodeWSProxyRequest{
					Client:       cli,
					DialTimeout:  8 * time.Second,
					DialErrMsg:   "gateway dial failed",
					UpstreamHost: "localhost",
					UpstreamPath: upPath,
					RawQuery:     q.Encode(),
					TicketHeader: "X-Kong-Device-Ticket",
					Ticket:       ticket,
					OnHandshake: func(statusCode int) {
						if statusCode == http.StatusUnauthorized {
							inst.invalidateTicket(ticket)
						}
					},
				})
				return
			}
			rp := &httputil.ReverseProxy{
				FlushInterval: -1,
				Transport:     inst.httpTransport(cli),
				Director: func(req *http.Request) {
					req.URL.Scheme = "http"
					req.URL.Host = "localhost"
					req.Host = "localhost"
					req.URL.Path = upPath
					req.URL.RawPath = ""
					req.URL.RawQuery = q.Encode()
					cli.PrepareExtensionHTTPRequest(req)
					req.Header.Set("X-Kong-Device-Ticket", ticket)
				},
				ModifyResponse: func(resp *http.Response) error {
					if resp.StatusCode == http.StatusUnauthorized {
						inst.invalidateTicket(ticket)
					}
					return nil
				},
			}
			rp.ServeHTTP(w, r)
			return

		default:
			http.NotFound(w, r)
		}
	})
}

func (inst *loopbackPortProxy) invalidateTicket(bad string) {
	cur := inst.ticket.Load()
	if cur != nil && (bad == "" || cur.Ticket == bad) {
		inst.ticket.CompareAndSwap(cur, nil)
	}
}

func (inst *deviceLoopbackProxy) invalidateTicket(bad string) {
	cur := inst.ticket.Load()
	if cur != nil && (bad == "" || cur.Ticket == bad) {
		inst.ticket.CompareAndSwap(cur, nil)
	}
}

type nodeWSProxyRequest struct {
	Client         *kongrpc.Client
	DialTimeout    time.Duration
	DialErrMsg     string
	UpstreamHost   string
	UpstreamPath   string
	RawQuery       string
	TicketHeader   string
	Ticket         string
	AcceptLanguage string
	OnHandshake    func(statusCode int)
}

func proxyNodeWebSocket(w http.ResponseWriter, r *http.Request, req nodeWSProxyRequest) {
	kongrpc.ProxyRawWebSocket(w, r, kongrpc.RawWebSocketProxyOptions{
		Dial:                req.Client.DialRaw,
		DialTimeout:         req.DialTimeout,
		DialErrMsg:          req.DialErrMsg,
		UpstreamHost:        req.UpstreamHost,
		UpstreamPath:        req.UpstreamPath,
		RawQuery:            req.RawQuery,
		RelayHandshake:      true,
		OnHandshakeResponse: req.OnHandshake,
		PrepareHeaders: func(hdr http.Header) {
			req.Client.PrepareExtensionHTTPRequest(&http.Request{Header: hdr})
			if req.TicketHeader != "" && req.Ticket != "" {
				hdr.Set(req.TicketHeader, req.Ticket)
			}
			if req.AcceptLanguage != "" {
				hdr.Set("Accept-Language", req.AcceptLanguage)
			}
		},
	})
}

func (m *mediaProxyInstance) httpTransport(cli *kongrpc.Client) *http.Transport {
	return m.transport.Get(cli, 8, 0)
}

// MediaStreamURL returns an on-demand local HTTP Range URL for streaming a
// media file stored on any node in the mesh through the single Gateway connection.
func (b *Bridge) MediaStreamURL(gateway GatewayProvider, nodeID, remotePath string) string {
	pth := strings.TrimSpace(remotePath)
	if pth == "" || gateway == nil || gateway() == nil {
		return ""
	}
	b.mu.Lock()
	if b.media == nil {
		var rawTok [24]byte
		if _, err := rand.Read(rawTok[:]); err != nil {
			b.mu.Unlock()
			return ""
		}
		tok := hex.EncodeToString(rawTok[:])
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			b.mu.Unlock()
			return ""
		}
		mediaInst := &mediaProxyInstance{ln: ln, addr: ln.Addr().String(), token: tok}
		mux := http.NewServeMux()
		mux.HandleFunc("/m/", func(w http.ResponseWriter, r *http.Request) {
			rest := strings.TrimPrefix(r.URL.Path, "/m/")
			gotTok, _, ok := strings.Cut(rest, "/")
			if !ok || gotTok != tok {
				http.NotFound(w, r)
				return
			}
			cli := gateway()
			if cli == nil {
				http.Error(w, "gateway disconnected", http.StatusBadGateway)
				return
			}
			nid := normalizeNodeTarget(r.URL.Query().Get("node_id"))
			rpPath := strings.TrimSpace(r.URL.Query().Get("path"))
			if rpPath == "" {
				http.Error(w, "path is required", http.StatusBadRequest)
				return
			}
			if isLocalToGateway(cli, nid) {
				_ = cli.ProxyMediaDownload(r.Context(), w, r, rpPath)
				return
			}
			// Forward Range media request to target mesh node via ingress proxy.
			upPath := upstreamPathForClient(cli, nid, "/api/fs/download")
			q := url.Values{}
			q.Set("path", rpPath)
			rp := &httputil.ReverseProxy{
				Transport: mediaInst.httpTransport(cli),
				Director: func(req *http.Request) {
					req.URL.Scheme = "http"
					req.URL.Host = "localhost"
					req.Host = "localhost"
					req.URL.Path = upPath
					req.URL.RawQuery = q.Encode()
					cli.PrepareExtensionHTTPRequest(req)
				},
			}
			rp.ServeHTTP(w, r)
		})
		mediaInst.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		b.media = mediaInst
		go func() { _ = mediaInst.srv.Serve(ln) }()
	}
	addr := b.media.addr
	tok := b.media.token
	b.mu.Unlock()

	baseName := filepath.Base(pth)
	if baseName == "" || baseName == "." || baseName == "/" {
		baseName = "media.bin"
	}
	q := url.Values{}
	if norm := normalizeNodeTarget(nodeID); norm != "" {
		q.Set("node_id", norm)
	}
	q.Set("path", pth)
	return "http://" + addr + "/m/" + tok + "/" + url.PathEscape(baseName) + "?" + q.Encode()
}

// LoopbackPortCount returns the number of active ephemeral loopback port listeners.
func (b *Bridge) LoopbackPortCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.ports)
}

// ActiveListenerCount returns the total count of open ephemeral loopback listeners
// across ports, device viewers, extensions, and media proxy (0 when idle).
func (b *Bridge) ActiveListenerCount() int {
	b.mu.Lock()
	n := len(b.ports) + len(b.devices) + len(b.extInstances)
	if b.media != nil {
		n++
	}
	b.mu.Unlock()
	return n
}

// CloseLoopbackPort tears down the ephemeral loopback listener for (nodeID, port).
func (b *Bridge) CloseLoopbackPort(nodeID string, port int) {
	key := loopbackKey{nodeID: normalizeNodeTarget(nodeID), port: port}
	b.mu.Lock()
	inst := b.ports[key]
	delete(b.ports, key)
	b.mu.Unlock()
	if inst != nil {
		if inst.srv != nil {
			_ = inst.srv.Close()
		}
		if inst.ln != nil {
			_ = inst.ln.Close()
		}
	}
}

// CloseDeviceNode tears down the device viewer loopback listener for nodeID.
func (b *Bridge) CloseDeviceNode(nodeID string) {
	norm := normalizeNodeTarget(nodeID)
	b.mu.Lock()
	inst := b.devices[norm]
	delete(b.devices, norm)
	b.mu.Unlock()
	if inst != nil {
		if inst.srv != nil {
			_ = inst.srv.Close()
		}
		if inst.ln != nil {
			_ = inst.ln.Close()
		}
	}
}

// CloseAll tears down every active loopback listener (ports, devices, extensions,
// and media), ensuring zero open client ports when previews are closed.
func (b *Bridge) CloseAll() {
	b.mu.Lock()
	extInsts := b.extInstances
	b.extInstances = nil
	ports := b.ports
	b.ports = nil
	devices := b.devices
	b.devices = nil
	media := b.media
	b.media = nil
	b.mu.Unlock()

	for _, inst := range extInsts {
		inst.close()
	}

	for _, inst := range ports {
		if inst.srv != nil {
			_ = inst.srv.Close()
		}
		if inst.ln != nil {
			_ = inst.ln.Close()
		}
	}
	for _, inst := range devices {
		if inst.srv != nil {
			_ = inst.srv.Close()
		}
		if inst.ln != nil {
			_ = inst.ln.Close()
		}
	}
	if media != nil {
		if media.srv != nil {
			_ = media.srv.Close()
		}
		if media.ln != nil {
			_ = media.ln.Close()
		}
	}
}
