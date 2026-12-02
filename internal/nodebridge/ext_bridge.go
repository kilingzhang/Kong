package nodebridge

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

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const localServerID = "local"

type extViewAccess struct {
	request kongrpc.PluginIssueViewTicketInput
	ticket  kongrpc.PluginIssueViewTicketOutput
}

type extLoopbackInstance struct {
	serverID    string
	nodeID      string // non-empty when routed through a single ingress gateway to a target node
	gatewayMode bool
	pluginID    string
	access      atomic.Pointer[extViewAccess]
	renewMu     sync.Mutex
	transport   kongrpc.ClientTransportCache
	hubLn       net.Listener
	boardLn     net.Listener
	hubSrv      *http.Server
	boardSrv    *http.Server
	hubBaseURL  string
	boardURL    string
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
  %s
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
})();`, tag, strings.Join(quoted, ", "), kongproto.ArtideckRandomUUIDScript)
}

// AcceptLanguageHeader returns the configured Accept-Language header for extension views.
func (b *Bridge) AcceptLanguageHeader() string {
	if p := b.acceptLang.Load(); p != nil {
		return *p
	}
	return ""
}

// HasExtInstance reports whether an active extension origin listener exists for key.
func (b *Bridge) HasExtInstance(key [3]string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.extInstances[key] != nil
}

// ExtInstanceCount returns the count of open extension origin listeners.
func (b *Bridge) ExtInstanceCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.extInstances)
}

// RenewExtTicketForTest forces a ticket renewal lookup for the extension instance at key.
func (b *Bridge) RenewExtTicketForTest(key [3]string, ctx context.Context, cli *kongrpc.Client) (string, error) {
	b.mu.Lock()
	inst := b.extInstances[key]
	b.mu.Unlock()
	if inst == nil {
		return "", fmt.Errorf("missing bridge instance %v", key)
	}
	return inst.ticketForRequest(ctx, cli)
}

// ExtTicketFor returns the cached view ticket for the extension instance at key.
func (b *Bridge) ExtTicketFor(key [3]string) string {
	b.mu.Lock()
	inst := b.extInstances[key]
	b.mu.Unlock()
	if inst == nil {
		return ""
	}
	if acc := inst.access.Load(); acc != nil {
		return acc.ticket.Ticket
	}
	return ""
}

// ExpireExtTicketForTest overwrites the cached extension ticket in tests.
func (b *Bridge) ExpireExtTicketForTest(key [3]string, ticket string, expiresAtMs int64) {
	b.mu.Lock()
	inst := b.extInstances[key]
	b.mu.Unlock()
	if inst == nil {
		return
	}
	expired := *inst.access.Load()
	expired.ticket.Ticket = ticket
	expired.ticket.ExpiresAtMs = expiresAtMs
	inst.access.Store(&expired)
}

// ExtHTTPTransportForTest returns the pooled HTTP transport for the extension instance at key.
func (b *Bridge) ExtHTTPTransportForTest(key [3]string, cli *kongrpc.Client) *http.Transport {
	b.mu.Lock()
	inst := b.extInstances[key]
	b.mu.Unlock()
	if inst == nil {
		return nil
	}
	return inst.httpTransport(cli)
}

// EnsureExtOriginURL opens or reuses a per-server Origin-isolated extension URL.
func (b *Bridge) EnsureExtOriginURL(
	resolveClient func(serverID string) *kongrpc.Client,
	serverID string, request kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput,
) (string, error) {
	return b.ensureExtOriginURLInternal(resolveClient, serverID, "", false, request, ticket)
}

// EnsureExtURL returns a client-local Origin-isolated extension URL (Hub or Board)
// for a plugin running on any node in the mesh, routed over the single ingress Gateway.
func (b *Bridge) EnsureExtURL(
	gateway GatewayProvider,
	nodeID string, request kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput,
) (string, error) {
	normNode := normalizeNodeTarget(nodeID)
	sid := normNode
	if sid == "" {
		sid = localServerID
	}
	return b.ensureExtOriginURLInternal(func(string) *kongrpc.Client {
		if gateway == nil {
			return nil
		}
		return gateway()
	}, sid, normNode, true, request, ticket)
}

func (b *Bridge) ensureExtOriginURLInternal(
	resolveClient func(serverID string) *kongrpc.Client,
	serverID, nodeID string, gatewayMode bool,
	request kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput,
) (string, error) {
	if serverID == "" {
		serverID = localServerID
	}
	route, subpath := request.RouteKind, request.Subpath
	// Navigate to the server-resolved route, but keep the original request for renewal.
	if ticket.TargetPath != "" || request.SidebarActionID != "" {
		prefix := "/ext/" + request.PluginID + "/"
		switch {
		case strings.HasPrefix(ticket.TargetPath, prefix+"hub/"):
			route, subpath = "hub", strings.TrimPrefix(ticket.TargetPath, prefix+"hub/")
		case strings.HasPrefix(ticket.TargetPath, prefix+"board/"):
			route, subpath = "board", strings.TrimPrefix(ticket.TargetPath, prefix+"board/")
		default:
			return "", fmt.Errorf("invalid extension view target %q", ticket.TargetPath)
		}
	}
	scope := firstNonEmptyString(ticket.ProjectRoot, request.ProjectRoot)
	if request.SidebarActionID != "" {
		// Registered actions have separate origins and do not depend on the active session.
		scope = "action:" + request.SidebarActionID
	} else {
		request.ProjectRoot = scope
	}
	access := &extViewAccess{request, ticket}
	key := [3]string{serverID, request.PluginID, scope}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.extInstances == nil {
		b.extInstances = make(map[[3]string]*extLoopbackInstance)
	}
	if inst, ok := b.extInstances[key]; ok {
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

	inst := &extLoopbackInstance{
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
		Handler: b.newExtOriginHandler(inst, "hub", resolveClient),
	}
	inst.boardSrv = &http.Server{
		Handler: b.newExtOriginHandler(inst, "board", resolveClient),
	}
	go func() { _ = inst.hubSrv.Serve(hubLn) }()
	go func() { _ = inst.boardSrv.Serve(boardLn) }()

	b.extInstances[key] = inst
	return inst.targetURL(route, subpath), nil
}

// Renew on actual HTTP traffic so an idle review can submit without reloading
// its WebView. Parallel asset requests share the renewal. The original request,
// including a POST, is sent upstream exactly once.
func (inst *extLoopbackInstance) ticketForRequest(ctx context.Context, cli *kongrpc.Client) (string, error) {
	fresh := func(access *extViewAccess) bool {
		return access != nil && access.ticket.Ticket != "" && (access.ticket.ExpiresAtMs == 0 || time.Now().Add(5*time.Second).UnixMilli() < access.ticket.ExpiresAtMs)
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
	inst.access.CompareAndSwap(access, &extViewAccess{access.request, ticket})
	return inst.access.Load().ticket.Ticket, nil
}

func (inst *extLoopbackInstance) httpTransport(cli *kongrpc.Client) *http.Transport {
	return inst.transport.Get(cli, 8, 8)
}

func (inst *extLoopbackInstance) targetURL(routeKind, subpath string) string {
	cleanSub := "/" + strings.TrimLeft(strings.TrimSpace(subpath), "/")
	if strings.EqualFold(routeKind, "board") || strings.EqualFold(routeKind, "artboard") {
		return inst.boardURL + cleanSub
	}
	return inst.hubBaseURL + cleanSub
}

func (b *Bridge) newExtOriginHandler(
	inst *extLoopbackInstance,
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
			proxyNodeWebSocket(w, r, nodeWSProxyRequest{
				Client:         cli,
				DialTimeout:    5 * time.Second,
				DialErrMsg:     "dial remote kongd failed",
				UpstreamPath:   extPath,
				RawQuery:       q.Encode(),
				TicketHeader:   "X-Kong-Ext-Ticket",
				Ticket:         ticket,
				AcceptLanguage: b.AcceptLanguageHeader(),
				OnHandshake: func(statusCode int) {
					if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
						inst.invalidateTicket(ticket)
					}
				},
			})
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
		rp.ModifyResponse = func(resp *http.Response) error {
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				inst.invalidateTicket(ticket)
			}
			return nil
		}
		rp.ServeHTTP(w, r)
	})
}

func (inst *extLoopbackInstance) invalidateTicket(bad string) {
	for {
		cur := inst.access.Load()
		if cur == nil || cur.ticket.Ticket == "" || (bad != "" && cur.ticket.Ticket != bad) {
			return
		}
		cleared := *cur
		cleared.ticket.Ticket = ""
		cleared.ticket.ExpiresAtMs = 0
		if inst.access.CompareAndSwap(cur, &cleared) {
			return
		}
	}
}

// CloseExtPlugin tears down all extension loopback listeners for pluginID (or all when empty).
func (b *Bridge) CloseExtPlugin(pluginID string) {
	b.closeExtPlugin("", pluginID)
}

// CloseExtServerPlugin tears down extension loopback listeners for serverID and pluginID.
func (b *Bridge) CloseExtServerPlugin(serverID, pluginID string) {
	if serverID == "" {
		serverID = localServerID
	}
	b.closeExtPlugin(serverID, pluginID)
}

// ViewOrigin returns the scheme://host origin of rawURL.
func ViewOrigin(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// CloseExtOrigin closes any extension loopback listener bound to origin and
// returns its (serverID, pluginID, ticket) so callers can revoke the ticket promptly.
func (b *Bridge) CloseExtOrigin(origin string) (serverID, pluginID, ticket string) {
	b.mu.Lock()
	var closing *extLoopbackInstance
	for key, inst := range b.extInstances {
		if origin == inst.hubBaseURL || origin == inst.boardURL {
			delete(b.extInstances, key)
			closing = inst
			break
		}
	}
	b.mu.Unlock()
	if closing != nil {
		serverID, pluginID = closing.serverID, closing.pluginID
		if acc := closing.access.Load(); acc != nil {
			ticket = acc.ticket.Ticket
		}
		closing.close()
	}
	return serverID, pluginID, ticket
}

func (b *Bridge) closeExtPlugin(serverID, pluginID string) {
	b.mu.Lock()
	var closing []*extLoopbackInstance
	for k, inst := range b.extInstances {
		if (serverID == "" || inst.serverID == serverID) && (pluginID == "" || inst.pluginID == pluginID) {
			closing = append(closing, inst)
			delete(b.extInstances, k)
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
	inst.transport.Close()
}
