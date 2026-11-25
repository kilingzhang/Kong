package extbridge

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

const localServerID = "local"

type viewAccess struct {
	request kongd.PluginIssueViewTicketInput
	ticket  kongd.PluginIssueViewTicketOutput
}

type loopbackInstance struct {
	serverID     string
	nodeID       string // non-empty when routed through a single ingress gateway to a target node
	gatewayMode  bool
	pluginID     string
	access       atomic.Pointer[viewAccess]
	renewMu      sync.Mutex
	transportMu  sync.Mutex
	transportCli *kongd.Client
	transport    *http.Transport
	hubLn        net.Listener
	boardLn      net.Listener
	hubSrv       *http.Server
	boardSrv     *http.Server
	hubBaseURL   string
	boardURL     string
}

// Bridge manages on-demand loopback HTTP/WebSocket origins (127.0.0.1:<port>)
// so WKWebView can securely load extension surfaces over local Unix sockets, SSH tunnels,
// Iroh P2P, or Tailnet while enforcing strict RFC 6454 Web Origin isolation:
//   - Hub Origin   != kongd /api/control Origin
//   - Board Origin != Hub Origin
//   - Zero open ports when no extension preview is active.
type Bridge struct {
	mu         sync.Mutex
	instances  map[[3]string]*loopbackInstance // server, plugin, project
	acceptLang atomic.Pointer[string]
}

func isChineseLocale(appLocale string) bool {
	norm := strings.ToLower(strings.TrimSpace(appLocale))
	return norm == "zh" || strings.HasPrefix(norm, "zh-") || strings.HasPrefix(norm, "zh_")
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// BrowserLocale maps Kong's resolved app locale to the browser language
// tag, Accept-Language header, and navigator.languages list expected by Ryugi.
func BrowserLocale(appLocale string) (tag, acceptLanguage string, languages []string) {
	if isChineseLocale(appLocale) {
		return "zh-CN", "zh-CN,zh;q=0.9,en;q=0.8", []string{"zh-CN", "zh"}
	}
	return "en-US", "en-US,en;q=0.9", []string{"en-US", "en"}
}

// LocalePreloadScript builds a document-start script that aligns
// navigator.language and navigator.languages with Kong's display language
// before the extension bundle initializes i18n (including cross-origin iframes),
// and polyfills crypto.randomUUID on loopback HTTP origins where a mobile
// WebView does not treat http://127.0.0.1 as a secure context.
func LocalePreloadScript(appLocale string) string {
	tag, _, langs := BrowserLocale(appLocale)
	quoted := make([]string, len(langs))
	for i, l := range langs {
		quoted[i] = fmt.Sprintf("%q", l)
	}
	return fmt.Sprintf(`(() => {
  const lang = %q;
  const langs = Object.freeze([%s]);
  const patch = (target) => {
    if (!target) return;
    try {
      Object.defineProperty(target, "language", { get: () => lang, configurable: true });
      Object.defineProperty(target, "languages", { get: () => langs, configurable: true });
    } catch (_) {}
  };
  if (typeof Navigator !== "undefined") patch(Navigator.prototype);
  if (typeof navigator !== "undefined") patch(navigator);
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID !== "function" && typeof crypto.getRandomValues === "function") {
    try {
      crypto.randomUUID = () => {
        const b = crypto.getRandomValues(new Uint8Array(16));
        b[6] = (b[6] & 0x0f) | 0x40;
        b[8] = (b[8] & 0x3f) | 0x80;
        const h = Array.from(b, (v) => v.toString(16).padStart(2, "0")).join("");
        return h.slice(0, 8) + "-" + h.slice(8, 12) + "-" + h.slice(12, 16) + "-" + h.slice(16, 20) + "-" + h.slice(20);
      };
    } catch (_) {}
  }
  const injectImmersiveCSS = () => {
    try {
      if (typeof document === "undefined" || document.getElementById("kong-ext-immersive")) return;
      const root = document.head || document.documentElement;
      if (!root) return;
      const style = document.createElement("style");
      style.id = "kong-ext-immersive";
      style.textContent = "@media (max-width: 640px) { [data-local-shell-bar] { display: none !important; } }";
      root.appendChild(style);
    } catch (_) {}
  };
  injectImmersiveCSS();
  if (typeof document !== "undefined" && document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", injectImmersiveCSS, { once: true });
  }
})();`, tag, strings.Join(quoted, ", "))
}

func (b *Bridge) SetLocale(appLocale string) {
	_, header, _ := BrowserLocale(appLocale)
	b.acceptLang.Store(&header)
}

func (b *Bridge) AcceptLanguageHeader() string {
	if p := b.acceptLang.Load(); p != nil {
		return *p
	}
	return ""
}

func (b *Bridge) HasInstance(key [3]string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.instances[key] != nil
}

func (b *Bridge) InstanceCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.instances)
}

func (b *Bridge) RenewTicketForTest(key [3]string, ctx context.Context, cli *kongd.Client) (string, error) {
	b.mu.Lock()
	inst := b.instances[key]
	b.mu.Unlock()
	if inst == nil {
		return "", fmt.Errorf("missing bridge instance %v", key)
	}
	return inst.ticketForRequest(ctx, cli)
}

func (b *Bridge) TicketFor(key [3]string) string {
	b.mu.Lock()
	inst := b.instances[key]
	b.mu.Unlock()
	if inst == nil {
		return ""
	}
	if acc := inst.access.Load(); acc != nil {
		return acc.ticket.Ticket
	}
	return ""
}

func (b *Bridge) ExpireTicketForTest(key [3]string, ticket string, expiresAtMs int64) {
	b.mu.Lock()
	inst := b.instances[key]
	b.mu.Unlock()
	if inst == nil {
		return
	}
	expired := *inst.access.Load()
	expired.ticket.Ticket = ticket
	expired.ticket.ExpiresAtMs = expiresAtMs
	inst.access.Store(&expired)
}

func (b *Bridge) HTTPTransportForTest(key [3]string, cli *kongd.Client) *http.Transport {
	b.mu.Lock()
	inst := b.instances[key]
	b.mu.Unlock()
	if inst == nil {
		return nil
	}
	return inst.httpTransport(cli)
}

func (b *Bridge) EnsureOriginURL(
	resolveClient func(serverID string) *kongd.Client,
	serverID string, request kongd.PluginIssueViewTicketInput, ticket kongd.PluginIssueViewTicketOutput,
) (string, error) {
	return b.ensureOriginURLInternal(resolveClient, serverID, "", false, request, ticket)
}

// EnsureNodeOriginURL routes extension previews for any mesh nodeID through a
// single ingress gateway connection while preserving dual Hub/Board Origin isolation.
func (b *Bridge) EnsureNodeOriginURL(
	gateway func() *kongd.Client,
	nodeID string, request kongd.PluginIssueViewTicketInput, ticket kongd.PluginIssueViewTicketOutput,
) (string, error) {
	normNode := strings.TrimSpace(nodeID)
	if strings.EqualFold(normNode, "local") || strings.EqualFold(normNode, "self") {
		normNode = ""
	}
	sid := normNode
	if sid == "" {
		sid = localServerID
	}
	return b.ensureOriginURLInternal(func(string) *kongd.Client {
		if gateway == nil {
			return nil
		}
		return gateway()
	}, sid, normNode, true, request, ticket)
}

func (b *Bridge) ensureOriginURLInternal(
	resolveClient func(serverID string) *kongd.Client,
	serverID, nodeID string, gatewayMode bool,
	request kongd.PluginIssueViewTicketInput, ticket kongd.PluginIssueViewTicketOutput,
) (string, error) {
	if serverID == "" {
		serverID = localServerID
	}
	route, subpath := request.RouteKind, request.Subpath
	scope := firstNonEmptyString(ticket.ProjectRoot, request.ProjectRoot)
	if request.SidebarActionID != "" {
		// The server resolves the registered action. Keep its renewal request independent
		// of the active session, and its origins separate from workspace previews.
		scope = "action:" + request.SidebarActionID
		prefix := "/ext/" + request.PluginID + "/"
		switch {
		case strings.HasPrefix(ticket.TargetPath, prefix+"hub/"):
			route, subpath = "hub", strings.TrimPrefix(ticket.TargetPath, prefix+"hub/")
		case strings.HasPrefix(ticket.TargetPath, prefix+"board/"):
			route, subpath = "board", strings.TrimPrefix(ticket.TargetPath, prefix+"board/")
		default:
			return "", fmt.Errorf("invalid extension action target %q", ticket.TargetPath)
		}
	} else {
		request.ProjectRoot = scope
	}
	access := &viewAccess{request, ticket}
	key := [3]string{serverID, request.PluginID, scope}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.instances == nil {
		b.instances = make(map[[3]string]*loopbackInstance)
	}
	if inst, ok := b.instances[key]; ok {
		inst.access.Store(access)
		return inst.targetURL(route, subpath), nil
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

	inst := &loopbackInstance{
		serverID:    serverID,
		nodeID:      nodeID,
		gatewayMode: gatewayMode,
		pluginID:    request.PluginID,
		hubLn:       hubLn,
		boardLn:     boardLn,
		hubBaseURL:  "http://" + hubLn.Addr().String(),
		boardURL:    "http://" + boardLn.Addr().String(),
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
	return inst.targetURL(route, subpath), nil
}

// Renew on actual HTTP traffic so an idle review can submit without reloading
// its WebView. Parallel asset requests share the renewal. The original request,
// including a POST, is sent upstream exactly once.
func (inst *loopbackInstance) ticketForRequest(ctx context.Context, cli *kongd.Client) (string, error) {
	fresh := func(access *viewAccess) bool {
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
	if inst.gatewayMode && inst.nodeID != "" {
		if _, err := cli.CallNode(ctx, inst.nodeID, "plugin.view_ticket", access.request, &ticket); err != nil {
			return "", err
		}
	} else {
		if _, err := cli.Call(ctx, "plugin.view_ticket", access.request, &ticket); err != nil {
			return "", err
		}
	}
	wantRoot := firstNonEmptyString(access.ticket.ProjectRoot, access.request.ProjectRoot)
	if ticket.Ticket == "" || (ticket.ProjectRoot != "" && ticket.ProjectRoot != wantRoot) {
		return "", fmt.Errorf("extension ticket no longer matches its workspace")
	}
	inst.access.CompareAndSwap(access, &viewAccess{access.request, ticket})
	return inst.access.Load().ticket.Ticket, nil
}

// httpTransport reuses a small keep-alive connection pool for this server client
// so module-heavy Ryugi views (75+ ES chunks + 7.7 MB document editor) do not
// open a fresh P2P/SSH/TLS connection per asset.
func (inst *loopbackInstance) httpTransport(cli *kongd.Client) *http.Transport {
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

func (inst *loopbackInstance) targetURL(routeKind, subpath string) string {
	cleanSub := "/" + strings.TrimLeft(strings.TrimSpace(subpath), "/")
	if strings.EqualFold(routeKind, "board") || strings.EqualFold(routeKind, "artboard") {
		return inst.boardURL + cleanSub
	}
	return inst.hubBaseURL + cleanSub
}

func (b *Bridge) newOriginHandler(
	inst *loopbackInstance,
	routeKind string,
	resolveClient func(serverID string) *kongd.Client,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := path.Clean(r.URL.Path)
		action := inst.access.Load().request.SidebarActionID != ""
		// Forward only canonical paths under kongd's extension mount. Its control API
		// is never reachable from either extension origin.
		if (cleanPath != r.URL.Path && cleanPath+"/" != r.URL.Path) ||
			cleanPath == "/api/control" || strings.HasPrefix(cleanPath, "/api/control/") ||
			(!action && inst.pluginID != "ryugi" && strings.HasPrefix(cleanPath, "/api/")) {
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
		if inst.gatewayMode && inst.nodeID != "" && !strings.EqualFold(inst.nodeID, cli.ServerHostID()) {
			extPath = "/api/mesh/node/" + url.PathEscape(inst.nodeID) + extPath
		}
		q := r.URL.Query()
		q.Del("project")
		q.Del("kong_ext_ticket")
		// Replace client-supplied metadata with the listeners' actual origins.
		r.Header.Set("X-Kong-Ext-Hub-Origin", inst.hubBaseURL)
		r.Header.Set("X-Kong-Ext-Board-Origin", inst.boardURL)

		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			forwardWebSocket(w, r, cli, extPath, q.Encode(), ticket, b.AcceptLanguageHeader())
			return
		}

		acceptLang := b.AcceptLanguageHeader()
		rp := &httputil.ReverseProxy{
			Transport: inst.httpTransport(cli),
			Director: func(req *http.Request) {
				req.URL.Scheme = "http"
				req.URL.Host = "localhost"
				req.URL.Path = extPath
				req.URL.RawPath = ""
				req.URL.RawQuery = q.Encode()
				cli.PrepareExtensionHTTPRequest(req)
				req.Header.Set("X-Kong-Ext-Ticket", ticket)
				if acceptLang != "" {
					req.Header.Set("Accept-Language", acceptLang)
				}
			},
		}
		rp.ServeHTTP(w, r)
	})
}

func forwardWebSocket(
	w http.ResponseWriter,
	r *http.Request,
	cli *kongd.Client,
	extPath, rawQuery, ticket, acceptLang string,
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
	if acceptLang != "" {
		outReq.Header.Set("Accept-Language", acceptLang)
	}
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

func (b *Bridge) ClosePlugin(pluginID string) {
	b.closePlugin("", pluginID)
}

func (b *Bridge) CloseAll() {
	b.closePlugin("", "")
}

func (b *Bridge) CloseServerPlugin(serverID, pluginID string) {
	if serverID == "" {
		serverID = localServerID
	}
	b.closePlugin(serverID, pluginID)
}

func ViewOrigin(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (b *Bridge) CloseOrigin(origin string) {
	b.mu.Lock()
	var closing *loopbackInstance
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

func (b *Bridge) closePlugin(serverID, pluginID string) {
	b.mu.Lock()
	var closing []*loopbackInstance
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

func (inst *loopbackInstance) close() {
	_ = inst.hubLn.Close()
	_ = inst.boardLn.Close()
	_ = inst.hubSrv.Close()
	_ = inst.boardSrv.Close()
	inst.transportMu.Lock()
	tr := inst.transport
	inst.transport = nil
	inst.transportCli = nil
	inst.transportMu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}
