//go:build !ios && !android

package kongd

import (
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/locales"
)

const (
	artideckLANScriptPath        = "/_kong_artideck.js"
	artideckLANLibraryScriptPath = "/_kong_artideck_library.js"
)

func (m *ExtensionManager) handleArtideckLAN(w http.ResponseWriter, r *http.Request, b *artideckLANBinding, board bool) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	pub := b.hub.Addr
	if board {
		pub = b.board.Addr
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	remote, err := netip.ParseAddr(host)
	if err != nil || !b.subnet.Contains(remote.Unmap()) || r.Host != pub || !artideckLANValidPath(r) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	if board && r.URL.Path == "/robots.txt" && artideckLANRead(r) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n")) // The viewer probes this without credentials.
		return
	}
	if !board {
		if token := r.URL.Query().Get(artideckLANGrantParam); token != "" {
			b.redeemGrant(w, r, token)
			return
		}
	}
	content := !board && strings.HasPrefix(r.URL.Path, artideckLANContentPath)
	if !content && !artideckLANRequestOrigin(r, pub, board) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	session := b.auth.session(r)
	if !content && !time.Now().Before(session.expiresAt) {
		http.Error(w, artideckLANMessages(r).ExtArtideckLANLinkInvalid(), http.StatusForbidden)
		return
	}
	up, err := m.managedArtideckLANUpstream()
	if err != nil {
		artideckLANUnavailable(w, r)
		return
	}
	if !board && m.serveArtideckLANHubPage(w, r, b, up, session) {
		return
	}
	var route artideckLANRoute
	if board {
		route = m.artideckLANBoardRoute(r, b, up)
	} else {
		route = m.artideckLANHubRoute(r, b, up)
	}
	if route.path == "" {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	}
	m.proxyArtideckLAN(w, r, artideckLANProxy{b, up, route, session, board})
}

// API writes and WebSocket connections must come from the Hub's own page.
// A board may read its assets while it is framed by the Hub on a different port.
func artideckLANRequestOrigin(r *http.Request, pub string, board bool) bool {
	origin, site := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
	own := "http://" + pub
	if !artideckLANRead(r) || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return !board && origin == own && (site == "" || site == "same-origin")
	}
	if origin != "" && origin != own {
		return false
	}
	return site == "" || site == "none" || site == "same-origin" ||
		board && site == "same-site" || !board && artideckLANNavigation(r)
}

func (m *ExtensionManager) serveArtideckLANHubPage(w http.ResponseWriter, r *http.Request, b *artideckLANBinding, up artideckLANUpstream, session artideckLANSession) bool {
	switch r.URL.Path {
	case "/":
		if !artideckLANRead(r) {
			return false
		}
		m.serveArtideckLANLibrary(w, r, b, up)
	case artideckLANScriptPath:
		if !artideckLANRead(r) {
			return false
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write([]byte(kongproto.ArtideckRandomUUIDScript))
	case artideckLANLibraryScriptPath:
		if !artideckLANRead(r) {
			return false
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write([]byte(artideckLANLibraryScript))
	case "/api/cloud/status":
		if !artideckLANRead(r) {
			return false
		}
		// The viewer treats null as an unavailable cloud session.
		writeJSON(w, http.StatusOK, nil)
	case "/ws":
		m.serveArtideckLANSocket(w, r, b, up, session)
	default:
		return false
	}
	return true
}

func artideckLANUnavailable(w http.ResponseWriter, r *http.Request) {
	http.Error(w, artideckLANMessages(r).ExtArtideckLANNotReady(), http.StatusServiceUnavailable)
}

func artideckLANMessages(r *http.Request) locales.Messages {
	return locales.In(artideckLANLanguage(r))
}

func artideckLANLanguage(r *http.Request) string {
	primary, _, _ := strings.Cut(r.Header.Get("Accept-Language"), ",")
	primary, _, _ = strings.Cut(primary, ";")
	language, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(primary)), "-")
	if language == "zh" {
		return "zh-Hans"
	}
	return "en"
}

type artideckLANProxy struct {
	binding *artideckLANBinding
	up      artideckLANUpstream
	route   artideckLANRoute
	session artideckLANSession
	board   bool
}

func (m *ExtensionManager) proxyArtideckLAN(w http.ResponseWriter, r *http.Request, p artideckLANProxy) {
	b, up := p.binding, p.up
	upstream, public := up.hub, b.hub.Addr
	if p.board {
		upstream, public = up.board, b.board.Addr
	}
	proxy := &httputil.ReverseProxy{
		Transport: b.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			req := pr.Out
			req.URL.Scheme, req.URL.Host, req.Host = "http", upstream, upstream
			req.URL.Path, req.URL.RawPath = p.route.path, ""
			q := req.URL.Query()
			for _, key := range []string{artideckLANGrantParam, "key", "project", "at", "kong_ext_ticket"} {
				q.Del(key)
			}
			if up.key != "" {
				q.Set("key", up.key)
			}
			if item := p.route.artifact; item.Path != "" && !p.board {
				q.Set("at", item.Path)
			}
			req.URL.RawQuery = q.Encode()
			prepareArtideckProxyHeaders(req, "http://"+public, "http://"+upstream, "")
			req.Header.Del("Referer")
			if item := p.route.artifact; item.Root != "" && !p.board {
				req.Header.Set("X-Ryugi-Project", artideckLANProjectHeader(item.Root))
			}
			if p.route.artifact.Path != "" {
				req.Header.Del("Accept-Encoding") // The transport decodes text before URL rewriting.
				req.Header.Del("If-None-Match")
				req.Header.Del("If-Modified-Since")
			}
		},
		ModifyResponse: p.rewriteResponse,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
			artideckLANUnavailable(w, r)
		},
	}
	proxy.ServeHTTP(w, r)
}
