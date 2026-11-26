package nodebridge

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
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/devicesvc"
	"kong/internal/extbridge"
	"kong/internal/kongd"
)

// GatewayProvider resolves the single active ingress *kongd.Client.
type GatewayProvider func() *kongd.Client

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
	ForegroundApp  *devicesvc.ForegroundApp `json:"foregroundApp,omitempty"`
	EventLogReset  bool                     `json:"eventLogReset,omitempty"`
	EventLogItems  []DeviceEventLogEntry    `json:"eventLogItems,omitempty"`
}

// DeviceViewerParams configures a remote/local simulator/emulator WebView stream.
type DeviceViewerParams struct {
	NodeID    string
	ViewID    string
	HostID    string
	DeviceID  string
	Platform  devicesvc.Platform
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
	nodeID       string
	port         int
	ticket       atomic.Pointer[kongd.LoopbackTicketOutput]
	renewMu      sync.Mutex
	transportMu  sync.Mutex
	transportCli *kongd.Client
	transport    *http.Transport
	ln           net.Listener
	srv          *http.Server
	baseURL      string
}

type deviceLoopbackProxy struct {
	nodeID       string
	ticket       atomic.Pointer[devicesvc.HubTicketOutput]
	renewMu      sync.Mutex
	transportMu  sync.Mutex
	transportCli *kongd.Client
	transport    *http.Transport
	ln           net.Listener
	srv          *http.Server
	baseURL      string // http://localhost:<port> (secure context in WKWebView)
}

type mediaProxyInstance struct {
	ln           net.Listener
	srv          *http.Server
	addr         string
	token        string
	transportMu  sync.Mutex
	transportCli *kongd.Client
	transport    *http.Transport
}

// Bridge unifies all client-side on-demand loopback HTTP/WebSocket bridges
// (target-node localhost:<port> web apps, /ext/* plugin views like Ryugi,
// remote device hub streams, and AVPlayer media Range downloads) over a single
// ingress Gateway connection with strict Web Origin isolation and zero open
// ports when idle.
type Bridge struct {
	Ext extbridge.Bridge

	mu            sync.Mutex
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
	b.Ext.SetLocale(appLocale)
	_, header, _ := extbridge.BrowserLocale(appLocale)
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

func isLocalToGateway(cli *kongd.Client, nodeID string) bool {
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

func upstreamPathForClient(cli *kongd.Client, nodeID, innerPath string) string {
	if isLocalToGateway(cli, nodeID) {
		return innerPath
	}
	return "/api/mesh/node/" + url.PathEscape(normalizeNodeTarget(nodeID)) + innerPath
}

// EnsureExtURL returns a client-local Origin-isolated extension URL (Hub or Board)
// for a plugin running on any node in the mesh, routed over the single ingress Gateway.
func (b *Bridge) EnsureExtURL(
	gateway GatewayProvider,
	nodeID string,
	request kongd.PluginIssueViewTicketInput,
	ticket kongd.PluginIssueViewTicketOutput,
) (string, error) {
	return b.Ext.EnsureNodeOriginURL(gateway, nodeID, request, ticket)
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

func (inst *loopbackPortProxy) ensureTicket(ctx context.Context, cli *kongd.Client) (string, error) {
	fresh := func(t *kongd.LoopbackTicketOutput) bool {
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
	var out kongd.LoopbackTicketOutput
	targetNode := inst.nodeID
	if isLocalToGateway(cli, targetNode) {
		targetNode = ""
	}
	if _, err := cli.CallNode(tCtx, targetNode, "workspace.loopback_ticket", kongd.LoopbackTicketInput{Port: inst.port}, &out); err != nil {
		return "", err
	}
	if out.Ticket == "" {
		return "", fmt.Errorf("empty loopback ticket returned for port %d", inst.port)
	}
	inst.ticket.Store(&out)
	return out.Ticket, nil
}

func (inst *loopbackPortProxy) httpTransport(cli *kongd.Client) *http.Transport {
	inst.transportMu.Lock()
	if inst.transport != nil && inst.transportCli == cli {
		tr := inst.transport
		inst.transportMu.Unlock()
		return tr
	}
	old := inst.transport
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return cli.DialRaw(ctx)
		},
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   8,
		MaxConnsPerHost:       8,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
	}
	inst.transportCli = cli
	inst.transport = tr
	inst.transportMu.Unlock()
	if old != nil {
		old.CloseIdleConnections()
	}
	return tr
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
			proxyClientWebSocket(w, r, cli, upPath, r.URL.RawQuery, "X-Kong-Loopback-Ticket", ticket)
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
					inst.ticket.Store(nil)
				}
				return nil
			},
		}
		rp.ServeHTTP(w, r)
	})
}

func (inst *deviceLoopbackProxy) ensureTicket(ctx context.Context, cli *kongd.Client) (string, error) {
	fresh := func(t *devicesvc.HubTicketOutput) bool {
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
	var out devicesvc.HubTicketOutput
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

func (inst *deviceLoopbackProxy) httpTransport(cli *kongd.Client) *http.Transport {
	inst.transportMu.Lock()
	if inst.transport != nil && inst.transportCli == cli {
		tr := inst.transport
		inst.transportMu.Unlock()
		return tr
	}
	old := inst.transport
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return cli.DialRaw(ctx)
		},
		MaxIdleConns:          12,
		MaxIdleConnsPerHost:   12,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
	}
	inst.transportCli = cli
	inst.transport = tr
	inst.transportMu.Unlock()
	if old != nil {
		old.CloseIdleConnections()
	}
	return tr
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

		case strings.HasPrefix(cleanPath, devicesvc.HubRoutePrefix+"/"):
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
				proxyClientWebSocket(w, r, cli, upPath, q.Encode(), "X-Kong-Device-Ticket", ticket)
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
						inst.ticket.Store(nil)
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

func proxyClientWebSocket(w http.ResponseWriter, r *http.Request, cli *kongd.Client, upPath, rawQuery, ticketHeader, ticket string) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return
	}
	dCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	upConn, err := cli.DialRaw(dCtx)
	cancel()
	if err != nil {
		http.Error(w, "gateway dial failed", http.StatusBadGateway)
		return
	}
	defer upConn.Close()

	target := upPath
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	hdr := r.Header.Clone()
	dummy := &http.Request{Header: hdr}
	cli.PrepareExtensionHTTPRequest(dummy)
	if ticketHeader != "" && ticket != "" {
		hdr.Set(ticketHeader, ticket)
	}

	var reqBuf strings.Builder
	reqBuf.WriteString("GET " + target + " HTTP/1.1\r\n")
	reqBuf.WriteString("Host: localhost\r\n")
	for k, vals := range hdr {
		if strings.EqualFold(k, "Host") {
			continue
		}
		for _, v := range vals {
			reqBuf.WriteString(k + ": " + v + "\r\n")
		}
	}
	reqBuf.WriteString("\r\n")
	if _, err := io.WriteString(upConn, reqBuf.String()); err != nil {
		http.Error(w, "upstream ws write failed", http.StatusBadGateway)
		return
	}

	upReader := bufio.NewReader(upConn)
	resp, err := http.ReadResponse(upReader, r)
	if err != nil {
		http.Error(w, "upstream ws read failed", http.StatusBadGateway)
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

func (m *mediaProxyInstance) httpTransport(cli *kongd.Client) *http.Transport {
	m.transportMu.Lock()
	if m.transport != nil && m.transportCli == cli {
		tr := m.transport
		m.transportMu.Unlock()
		return tr
	}
	old := m.transport
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return cli.DialRaw(ctx)
		},
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
	}
	m.transportCli = cli
	m.transport = tr
	m.transportMu.Unlock()
	if old != nil {
		old.CloseIdleConnections()
	}
	return tr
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
	n := len(b.ports) + len(b.devices)
	if b.media != nil {
		n++
	}
	b.mu.Unlock()
	n += b.Ext.InstanceCount()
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
	b.Ext.CloseAll()

	b.mu.Lock()
	ports := b.ports
	b.ports = nil
	devices := b.devices
	b.devices = nil
	media := b.media
	b.media = nil
	b.mu.Unlock()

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
