package extbridge

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongrpc"
)

const localServerID = "local"

type viewAccess struct {
	request kongrpc.PluginIssueViewTicketInput
	ticket  kongrpc.PluginIssueViewTicketOutput
}

type loopbackInstance struct {
	serverID    string
	nodeID      string // non-empty when routed through a single ingress gateway to a target node
	gatewayMode bool
	pluginID    string
	access      atomic.Pointer[viewAccess]
	renewMu     sync.Mutex
	transport   kongrpc.ClientTransportCache
	hubLn       net.Listener
	boardLn     net.Listener
	hubSrv      *http.Server
	boardSrv    *http.Server
	hubBaseURL  string
	boardURL    string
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
// tag, Accept-Language header, and navigator.languages list expected by Artideck.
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

func (b *Bridge) RenewTicketForTest(key [3]string, ctx context.Context, cli *kongrpc.Client) (string, error) {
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

func (b *Bridge) HTTPTransportForTest(key [3]string, cli *kongrpc.Client) *http.Transport {
	b.mu.Lock()
	inst := b.instances[key]
	b.mu.Unlock()
	if inst == nil {
		return nil
	}
	return inst.httpTransport(cli)
}

func (b *Bridge) EnsureOriginURL(
	resolveClient func(serverID string) *kongrpc.Client,
	serverID string, request kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput,
) (string, error) {
	return b.ensureOriginURLInternal(resolveClient, serverID, "", false, request, ticket)
}

// EnsureNodeOriginURL routes extension previews for any mesh nodeID through a
// single ingress gateway connection while preserving dual Hub/Board Origin isolation.
func (b *Bridge) EnsureNodeOriginURL(
	gateway func() *kongrpc.Client,
	nodeID string, request kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput,
) (string, error) {
	normNode := strings.TrimSpace(nodeID)
	if strings.EqualFold(normNode, "local") || strings.EqualFold(normNode, "self") {
		normNode = ""
	}
	sid := normNode
	if sid == "" {
		sid = localServerID
	}
	return b.ensureOriginURLInternal(func(string) *kongrpc.Client {
		if gateway == nil {
			return nil
		}
		return gateway()
	}, sid, normNode, true, request, ticket)
}

func (b *Bridge) ensureOriginURLInternal(
	resolveClient func(serverID string) *kongrpc.Client,
	serverID, nodeID string, gatewayMode bool,
	request kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput,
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
func (inst *loopbackInstance) ticketForRequest(ctx context.Context, cli *kongrpc.Client) (string, error) {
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
	var ticket kongrpc.PluginIssueViewTicketOutput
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
// so module-heavy Artideck views (75+ ES chunks + 7.7 MB document editor) do not
// open a fresh P2P/SSH/TLS connection per asset.
func (inst *loopbackInstance) httpTransport(cli *kongrpc.Client) *http.Transport {
	return inst.transport.Get(cli, 8, 8)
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
	resolveClient func(serverID string) *kongrpc.Client,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := path.Clean(r.URL.Path)
		action := inst.access.Load().request.SidebarActionID != ""
		// Forward only canonical paths under kongd's extension mount. Its control API
		// is never reachable from either extension origin.
		if (cleanPath != r.URL.Path && cleanPath+"/" != r.URL.Path) ||
			cleanPath == "/api/control" || strings.HasPrefix(cleanPath, "/api/control/") ||
			(!action && inst.pluginID != "artideck" && strings.HasPrefix(cleanPath, "/api/")) {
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
	cli *kongrpc.Client,
	extPath, rawQuery, ticket, acceptLang string,
) {
	kongrpc.ProxyRawWebSocket(w, r, kongrpc.RawWebSocketProxyOptions{
		Dial:         cli.DialRaw,
		DialTimeout:  5 * time.Second,
		DialErrMsg:   "dial remote kongd failed",
		UpstreamPath: extPath,
		RawQuery:     rawQuery,
		PrepareHeaders: func(hdr http.Header) {
			cli.PrepareExtensionHTTPRequest(&http.Request{Header: hdr})
			hdr.Set("X-Kong-Ext-Ticket", ticket)
			if acceptLang != "" {
				hdr.Set("Accept-Language", acceptLang)
			}
		},
	})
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
	inst.transport.Close()
}
