//go:build !ios && !android

package kongd

// Browsing through this host: the built-in browser of another device sends the
// connections of pages that belong to sessions here, so they reach exactly what
// this computer reaches. Whoever may open a terminal here may do it.

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	xproxy "golang.org/x/net/proxy"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/netproxy"
	"kong/internal/transport/portfwd"
)

func (s *Server) registerBrowseMethods() {
	s.RegisterMethod("portfwd.listening_ports", func(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Listing ports is only for your devices.")
		}
		ports := []int{}
		for _, port := range listeningLocalPorts(ctx) {
			if !s.isOwnListeningPort(port) {
				ports = append(ports, port)
			}
		}
		return kongrpc.ListeningPortsOutput{Ports: ports}, nil
	})
}

// handleBrowseTunnelHTTP upgrades to a raw stream to ?host=&port=.
func (s *Server) handleBrowseTunnelHTTP(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !isYourDevice(p) {
		http.Error(w, "forbidden browse caller", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet || portfwd.ValidateUpgradeRequest(r) != nil {
		w.Header().Set("Upgrade", portfwd.UpgradeProtocol)
		w.Header().Set("Connection", "Upgrade")
		http.Error(w, "upgrade to "+portfwd.UpgradeProtocol+" required", http.StatusUpgradeRequired)
		return
	}
	host := portfwd.NormalizeHost(r.URL.Query().Get("host"))
	port, _ := strconv.Atoi(r.URL.Query().Get("port"))
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	deny := func(status int, reason string) {
		s.auditPortfwd("portfwd.browse", p, "", addr, "denied", reason)
		if status == http.StatusForbidden {
			w.Header().Set(portfwd.BrowseReasonHeader, string(portfwd.BrowseBlocked))
		}
		http.Error(w, reason, status)
	}
	if err := portfwd.ValidateBrowseTarget(host, port); err != nil {
		deny(http.StatusForbidden, "policy_denied")
		return
	}
	pm := s.portfwdState()
	if pm.browseStreams.Add(1) > portfwd.MaxBrowseStreams {
		pm.browseStreams.Add(-1)
		deny(http.StatusTooManyRequests, "stream_limit")
		return
	}
	defer pm.browseStreams.Add(-1)

	target, err := s.dialBrowse(r.Context(), host, port)
	if errors.Is(err, portfwd.ErrPolicyDenied) {
		deny(http.StatusForbidden, "policy_denied")
		return
	}
	if err != nil {
		w.Header().Set(portfwd.BrowseReasonHeader, string(portfwd.BrowseReasonOf(err)))
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	client, err := portfwd.ServeUpgrade(w, r)
	if err != nil {
		_ = target.Close()
		return
	}
	client = &pageConn{Conn: wrapPortfwdIrohCloseWrite(client), setLane: func(lane kongproto.Lane) {
		meshconn.SetRequestLane(r.Context(), lane)
	}}
	if !pm.trackConns(client, target) {
		_ = client.Close()
		_ = target.Close()
		return
	}
	defer pm.untrackConns(client, target)
	_ = portfwd.PipeHalfClose(client, target, portfwd.BrowseIdleTimeout)
}

// pageQuiet is how long a page's connection carries nothing before what comes
// next counts as a new answer.
const pageQuiet = 250 * time.Millisecond

// pageConn is the page's end of a browser connection. An answer goes ahead of
// whole files, since somebody looks at a page that is not there yet, until it
// is as large as one itself.
type pageConn struct {
	net.Conn
	setLane func(kongproto.Lane)
	lane    kongproto.Lane // what setLane was last told
	answer  int64          // bytes since the connection was last quiet
	wrote   time.Time
}

// CloseWrite tells the page that the site has said everything.
func (c *pageConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errors.ErrUnsupported
}

func (c *pageConn) Write(p []byte) (int, error) {
	if time.Since(c.wrote) > pageQuiet {
		c.answer = 0
	}
	c.answer += int64(len(p))
	if lane := kongproto.FileLane(c.answer); lane != c.lane {
		c.lane = lane
		c.setLane(lane)
	}
	n, err := c.Conn.Write(p)
	c.wrote = time.Now()
	return n, err
}

// dialBrowse connects to host:port the way this computer would: through the
// proxy Kong uses here for addresses that need one, otherwise directly.
func (s *Server) dialBrowse(ctx context.Context, host string, port int) (net.Conn, error) {
	d := &net.Dialer{Timeout: portfwd.DefaultDialTimeout, Control: s.refuseBrowseAddress}
	if name := strings.ToLower(strings.TrimSuffix(host, ".")); name == "localhost" || strings.HasSuffix(name, ".localhost") {
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			if conn6, err6 := d.DialContext(ctx, "tcp", net.JoinHostPort("::1", strconv.Itoa(port))); err6 == nil {
				return conn6, nil
			}
		}
		return conn, err
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	scheme := "https"
	if port == 80 {
		scheme = "http"
	}
	if proxy, err := netproxy.ProxyForURL(&url.URL{Scheme: scheme, Host: addr}); err == nil && proxy != nil {
		conn, err := dialThroughProxy(ctx, proxy, addr)
		if err != nil {
			return nil, &portfwd.BrowseError{Reason: portfwd.BrowseProxy, Err: err}
		}
		return conn, nil
	}
	return d.DialContext(ctx, "tcp", addr)
}

// refuseBrowseAddress checks the address a name resolved to before connecting:
// no refused addresses, and never kongd's own ports on this computer.
func (s *Server) refuseBrowseAddress(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: address %s", portfwd.ErrPolicyDenied, address)
	}
	ip := ap.Addr().Unmap()
	if err := portfwd.ValidateBrowseAddr(ip); err != nil {
		return err
	}
	if s.isOwnListeningPort(int(ap.Port())) && isThisComputer(ip) {
		return fmt.Errorf("%w: kong's own port %d", portfwd.ErrPolicyDenied, ap.Port())
	}
	return nil
}

func isThisComputer(ip netip.Addr) bool {
	if ip.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return true
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if own, ok := netip.AddrFromSlice(n.IP); ok && own.Unmap() == ip {
				return true
			}
		}
	}
	return false
}

// dialThroughProxy connects to addr through an HTTP or SOCKS5 proxy.
func dialThroughProxy(ctx context.Context, proxy *url.URL, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: portfwd.DefaultDialTimeout}
	if strings.HasPrefix(proxy.Scheme, "socks5") {
		var auth *xproxy.Auth
		if proxy.User != nil {
			password, _ := proxy.User.Password()
			auth = &xproxy.Auth{User: proxy.User.Username(), Password: password}
		}
		socks, err := xproxy.SOCKS5("tcp", proxy.Host, auth, d)
		if err != nil {
			return nil, err
		}
		return socks.(xproxy.ContextDialer).DialContext(ctx, "tcp", addr)
	}
	proxyAddr := proxy.Host
	if proxy.Port() == "" {
		port := "80"
		if proxy.Scheme == "https" {
			port = "443"
		}
		proxyAddr = net.JoinHostPort(proxy.Hostname(), port)
	}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if proxy.Scheme == "https" {
		conn = tls.Client(conn, &tls.Config{ServerName: proxy.Hostname(), MinVersion: tls.VersionTLS12})
	}
	ctx, cancel := context.WithTimeout(ctx, portfwd.DefaultDialTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: addr}, Host: addr, Header: http.Header{}}
	if proxy.User != nil {
		password, _ := proxy.User.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(proxy.User.Username()+":"+password)))
	}
	br := bufio.NewReader(conn)
	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("proxy %s refused to connect to %s: %s", proxy.Host, addr, resp.Status)
	}
	_ = conn.SetDeadline(time.Time{})
	return portfwd.NewBufferedConn(conn, br), nil
}
