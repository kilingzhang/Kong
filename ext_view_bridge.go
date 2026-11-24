package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongd"
)

type extViewAccess struct {
	request kongd.PluginIssueViewTicketInput
	ticket  kongd.PluginIssueViewTicketOutput
}

type extLoopbackInstance struct {
	serverID   string
	pluginID   string
	access     atomic.Pointer[extViewAccess]
	renewMu    sync.Mutex
	hubLn      net.Listener
	boardLn    net.Listener
	hubSrv     *http.Server
	boardSrv   *http.Server
	hubBaseURL string
	boardURL   string
}

// extViewBridge manages on-demand loopback HTTP/WebSocket origins (127.0.0.1:<port>)
// so WKWebView can securely load extension surfaces over local Unix sockets, SSH tunnels,
// Iroh P2P, or Tailnet while enforcing strict RFC 6454 Web Origin isolation:
//   - Hub Origin   != kongd /api/control Origin
//   - Board Origin != Hub Origin
//   - Zero open ports when no extension preview is active.
type extViewBridge struct {
	mu        sync.Mutex
	instances map[[3]string]*extLoopbackInstance // server, plugin, project
}

func (b *extViewBridge) ensureOriginURL(
	resolveClient func(serverID string) *kongd.Client,
	serverID string, request kongd.PluginIssueViewTicketInput, ticket kongd.PluginIssueViewTicketOutput,
) (string, error) {
	if serverID == "" {
		serverID = localServerID
	}
	request.ProjectRoot = firstNonEmptyString(ticket.ProjectRoot, request.ProjectRoot)
	access := &extViewAccess{request, ticket}
	key := [3]string{serverID, request.PluginID, request.ProjectRoot}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.instances == nil {
		b.instances = make(map[[3]string]*extLoopbackInstance)
	}
	if inst, ok := b.instances[key]; ok {
		inst.access.Store(access)
		return inst.targetURL(request.RouteKind, request.Subpath), nil
	}

	hubLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	boardLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = hubLn.Close()
		return "", err
	}

	inst := &extLoopbackInstance{
		serverID:   serverID,
		pluginID:   request.PluginID,
		hubLn:      hubLn,
		boardLn:    boardLn,
		hubBaseURL: "http://" + hubLn.Addr().String(),
		boardURL:   "http://" + boardLn.Addr().String(),
	}
	inst.access.Store(access)
	inst.hubSrv = &http.Server{
		Handler: b.newOriginHandler(inst, "hub", resolveClient),
	}
	inst.boardSrv = &http.Server{
		Handler: b.newOriginHandler(inst, "board", resolveClient),
	}
	go func() { _ = inst.hubSrv.Serve(hubLn) }()
	go func() { _ = inst.boardSrv.Serve(boardLn) }()

	b.instances[key] = inst
	return inst.targetURL(request.RouteKind, request.Subpath), nil
}

// Renew on actual HTTP traffic so an idle review can submit without reloading
// its WebView. Parallel asset requests share the renewal. The original request,
// including a POST, is sent upstream exactly once.
func (inst *extLoopbackInstance) ticketForRequest(ctx context.Context, cli *kongd.Client) (string, error) {
	fresh := func(access *extViewAccess) bool {
		return access.ticket.ExpiresAtMs == 0 || time.Now().Add(5*time.Second).UnixMilli() < access.ticket.ExpiresAtMs
	}
	if access := inst.access.Load(); fresh(access) {
		return access.ticket.Ticket, nil
	}
	inst.renewMu.Lock()
	defer inst.renewMu.Unlock()
	access := inst.access.Load()
	if fresh(access) {
		return access.ticket.Ticket, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var ticket kongd.PluginIssueViewTicketOutput
	if _, err := cli.Call(ctx, "plugin.view_ticket", access.request, &ticket); err != nil {
		return "", err
	}
	if ticket.Ticket == "" || (ticket.ProjectRoot != "" && ticket.ProjectRoot != access.request.ProjectRoot) {
		return "", fmt.Errorf("extension ticket no longer matches its workspace")
	}
	inst.access.CompareAndSwap(access, &extViewAccess{access.request, ticket})
	return inst.access.Load().ticket.Ticket, nil
}

func (inst *extLoopbackInstance) targetURL(routeKind, subpath string) string {
	cleanSub := "/" + strings.TrimLeft(strings.TrimSpace(subpath), "/")
	if strings.EqualFold(routeKind, "board") || strings.EqualFold(routeKind, "artboard") {
		return inst.boardURL + cleanSub
	}
	return inst.hubBaseURL + cleanSub
}

func (b *extViewBridge) newOriginHandler(
	inst *extLoopbackInstance,
	routeKind string,
	resolveClient func(serverID string) *kongd.Client,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := path.Clean(r.URL.Path)
		// Forward only canonical paths under kongd's extension mount. Its control API
		// is never reachable from either extension origin.
		if (cleanPath != r.URL.Path && cleanPath+"/" != r.URL.Path) ||
			cleanPath == "/api/control" || strings.HasPrefix(cleanPath, "/api/control/") ||
			(inst.pluginID != "ryugi" && strings.HasPrefix(cleanPath, "/api/")) {
			http.Error(w, "forbidden cross-surface API request", http.StatusForbidden)
			return
		}
		origin := inst.hubBaseURL
		if routeKind == "board" {
			origin = inst.boardURL
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			if requestOrigin := r.Header.Get("Origin"); (requestOrigin != "" && requestOrigin != origin) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "extension requests must come from their own origin", http.StatusForbidden)
				return
			}
		}
		cli := resolveClient(inst.serverID)
		if cli == nil {
			http.Error(w, "target Kong server is disconnected", http.StatusBadGateway)
			return
		}

		ticket, err := inst.ticketForRequest(r.Context(), cli)
		if err != nil {
			http.Error(w, "extension preview is unavailable", http.StatusBadGateway)
			return
		}

		extPath := fmt.Sprintf("/ext/%s/%s/%s", inst.pluginID, routeKind, strings.TrimLeft(r.URL.Path, "/"))
		q := r.URL.Query()
		q.Del("project")
		q.Del("kong_ext_ticket")
		// Replace client-supplied metadata with the listeners' actual origins.
		r.Header.Set("X-Kong-Ext-Hub-Origin", inst.hubBaseURL)
		r.Header.Set("X-Kong-Ext-Board-Origin", inst.boardURL)

		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			forwardExtBridgeWebSocket(w, r, cli, extPath, q.Encode(), ticket)
			return
		}

		rp := &httputil.ReverseProxy{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return cli.DialRaw(ctx)
				},
				DisableKeepAlives: true,
			},
			Director: func(req *http.Request) {
				req.URL.Scheme = "http"
				req.URL.Host = "localhost"
				req.URL.Path = extPath
				req.URL.RawPath = ""
				req.URL.RawQuery = q.Encode()
				cli.PrepareExtensionHTTPRequest(req)
				req.Header.Set("X-Kong-Ext-Ticket", ticket)
			},
		}
		rp.ServeHTTP(w, r)
	})
}

func forwardExtBridgeWebSocket(
	w http.ResponseWriter,
	r *http.Request,
	cli *kongd.Client,
	extPath, rawQuery, ticket string,
) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	upConn, err := cli.DialRaw(ctx)
	cancel()
	if err != nil {
		http.Error(w, "dial remote kongd failed", http.StatusBadGateway)
		return
	}
	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}

	outReq := r.Clone(r.Context())
	outReq.URL.Path = extPath
	outReq.URL.RawPath = ""
	outReq.URL.RawQuery = rawQuery
	cli.PrepareExtensionHTTPRequest(outReq)
	outReq.Header.Set("X-Kong-Ext-Ticket", ticket)
	if err := outReq.Write(upConn); err != nil {
		_ = upConn.Close()
		_ = clientConn.Close()
		return
	}
	if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
		buf := make([]byte, clientBuf.Reader.Buffered())
		if n, _ := clientBuf.Read(buf); n > 0 {
			_, _ = upConn.Write(buf[:n])
		}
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

func (b *extViewBridge) ClosePlugin(pluginID string) {
	b.closePlugin("", pluginID)
}

func (b *extViewBridge) CloseServerPlugin(serverID, pluginID string) {
	if serverID == "" {
		serverID = localServerID
	}
	b.closePlugin(serverID, pluginID)
}

func extensionViewOrigin(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (b *extViewBridge) CloseOrigin(origin string) {
	b.mu.Lock()
	var closing *extLoopbackInstance
	for key, inst := range b.instances {
		if origin == inst.hubBaseURL || origin == inst.boardURL {
			delete(b.instances, key)
			closing = inst
			break
		}
	}
	b.mu.Unlock()
	if closing != nil {
		closing.close()
	}
}

func (b *extViewBridge) closePlugin(serverID, pluginID string) {
	b.mu.Lock()
	var closing []*extLoopbackInstance
	for k, inst := range b.instances {
		if (serverID == "" || inst.serverID == serverID) && (pluginID == "" || inst.pluginID == pluginID) {
			closing = append(closing, inst)
			delete(b.instances, k)
		}
	}
	b.mu.Unlock()

	for _, inst := range closing {
		inst.close()
	}
}

func (inst *extLoopbackInstance) close() {
	_ = inst.hubLn.Close()
	_ = inst.boardLn.Close()
	_ = inst.hubSrv.Close()
	_ = inst.boardSrv.Close()
}
