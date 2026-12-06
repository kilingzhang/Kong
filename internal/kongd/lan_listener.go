//go:build !ios && !android

package kongd

import (
	"crypto/tls"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

const defaultDirectPort = 8421

// directListenerService manages Kong's unified direct TLS listener serving both
// private LAN clients (via pinned SPKI + pairing bearer) and host tailscaled IPs
// (via Tailscale WhoIs admission).
type directListenerService struct {
	owner *Server

	mu         sync.Mutex
	cert       tls.Certificate
	fp         string
	ln         net.Listener
	httpServer *http.Server
	port       int
	bindHost   string
	closed     bool
}

func newDirectListenerService(s *Server) (*directListenerService, string, error) {
	var (
		cert tls.Certificate
		fp   string
		err  error
	)
	if s.db != nil {
		_, cert, err = ensureNodeIdentity(s.db)
		if err == nil {
			fp = meshconn.SPKIFingerprint(cert.Leaf)
		}
	} else {
		cert, fp, err = loadOrCreateMeshTLS(s.cfg.StateDir)
	}
	if err != nil {
		return nil, "", err
	}
	return &directListenerService{
		owner: s,
		cert:  cert,
		fp:    fp,
	}, fp, nil
}

func (d *directListenerService) Fingerprint() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.fp
}

func (d *directListenerService) Port() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.port
}

func (d *directListenerService) Snapshot() (port int, bindHost, fp string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.port, d.bindHost, d.fp
}

// Reconcile starts or stops the direct TLS listener according to settings and tailscaled state.
func (d *directListenerService) Reconcile(wantLAN, wantTailscaled bool, savedPort int) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, nil
	}
	want := wantLAN || wantTailscaled
	if !want {
		d.stopLocked()
		return 0, nil
	}
	// Never implicitly bind 0.0.0.0 inside Go test binaries unless explicitly requested,
	// avoiding macOS firewall dialogs and port collisions across parallel tests.
	explicitAddr := strings.TrimSpace(d.owner.cfg.DirectListenAddr)
	if meshconn.IsTestBinary() && explicitAddr == "" {
		return d.port, nil
	}
	if d.ln != nil {
		return d.port, nil
	}

	var rawLn net.Listener
	var err error
	if explicitAddr != "" {
		rawLn, err = net.Listen("tcp", explicitAddr)
	} else {
		tryPorts := []int{}
		if savedPort > 0 {
			tryPorts = append(tryPorts, savedPort)
		} else {
			tryPorts = append(tryPorts, defaultDirectPort)
		}
		tryPorts = append(tryPorts, 0)
		for _, port := range tryPorts {
			rawLn, err = net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
			if err == nil {
				break
			}
		}
	}
	if err != nil {
		return 0, err
	}

	tcpAddr, _ := rawLn.Addr().(*net.TCPAddr)
	port := 0
	bindHost := ""
	if tcpAddr != nil {
		port = tcpAddr.Port
		if tcpAddr.IP != nil && !tcpAddr.IP.IsUnspecified() {
			bindHost = tcpAddr.IP.String()
		}
	}
	tlsLn := tls.NewListener(rawLn, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{d.cert},
	})
	srv := &http.Server{
		Handler:           d.owner.remoteServeHandler(d.owner.authorizeDirectRequest),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	d.ln = tlsLn
	d.httpServer = srv
	d.port = port
	d.bindHost = bindHost

	go func() {
		sErr := srv.Serve(tlsLn)
		if sErr != nil && !errors.Is(sErr, http.ErrServerClosed) && !errors.Is(sErr, net.ErrClosed) {
			d.mu.Lock()
			if d.httpServer == srv {
				d.httpServer = nil
				d.ln = nil
				d.port = 0
			}
			d.mu.Unlock()
			d.owner.logger.Printf("direct TLS listener error: %v", sErr)
		}
	}()
	return port, nil
}

func (d *directListenerService) stopLocked() {
	if d.httpServer != nil {
		_ = d.httpServer.Close()
		d.httpServer = nil
	}
	if d.ln != nil {
		_ = d.ln.Close()
		d.ln = nil
	}
	d.port = 0
	d.bindHost = ""
}

func (d *directListenerService) Close() {
	d.mu.Lock()
	d.closed = true
	d.stopLocked()
	d.mu.Unlock()
}

func (s *Server) authorizeDirectRequest(r *http.Request) (kongproto.Principal, error) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if isTailscaleIP(ip) {
		// Verify via host tailscaled WhoIs whenever available.
		p, wErr := AuthorizeHostTailscaledTCP(r.Context(), s, r.RemoteAddr)
		if wErr == nil {
			return p, nil
		}
		if r.URL.Path == "/api/pair/exchange" || strings.HasPrefix(r.URL.Path, "/api/hooks/") {
			return kongproto.Principal{
				Kind:       "anonymous",
				Admission:  kongproto.AdmissionAnonymous,
				Transport:  "tailnet",
				Path:       "tailnet",
				Display:    "tailnet-pair",
				RemoteAddr: r.RemoteAddr,
			}, nil
		}
		return kongproto.Principal{}, wErr
	}
	return kongproto.Principal{
		Kind:       "anonymous",
		Admission:  kongproto.AdmissionAnonymous,
		Transport:  "lan",
		Path:       "lan",
		Display:    "lan",
		RemoteAddr: r.RemoteAddr,
	}, nil
}

func isTailscaleIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		// 100.64.0.0/10 Tailscale CGNAT range
		return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
	}
	// fd7a:115c:a1e0::/48 Tailscale ULA range
	return len(ip) == net.IPv6len && ip[0] == 0xfd && ip[1] == 0x7a && ip[2] == 0x11 && ip[3] == 0x5c && ip[4] == 0xa1 && ip[5] == 0xe0
}

func isPrivateLANIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsMulticast() {
		return false
	}
	// Exclude Tailscale CGNAT 100.64.0.0/10 from LAN list (reported separately in TailscaleAddresses).
	if isTailscaleIP(ip4) {
		return false
	}
	switch {
	case ip4[0] == 10:
		return true
	case ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31:
		return true
	case ip4[0] == 192 && ip4[1] == 168:
		return true
	default:
		return false
	}
}

type lanIPv4Address struct {
	iface  string
	prefix netip.Prefix // address plus the interface's prefix length
}

func lanIPv4Inventory() []lanIPv4Address {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var addresses []lanIPv4Address
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		if kongproto.IsVirtualOrNonLANInterface(iface.Name) {
			continue
		}
		ifAddrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range ifAddrs {
			var ip net.IP
			bits := 32
			switch v := raw.(type) {
			case *net.IPNet:
				ip = v.IP
				bits, _ = v.Mask.Size()
			case *net.IPAddr:
				ip = v.IP
			}
			if bits < 1 || bits > 32 || !isPrivateLANIPv4(ip) || meshconn.IsVirtualBridgeIPv4(ip) {
				continue
			}
			addr, _ := netip.AddrFromSlice(ip.To4())
			addresses = append(addresses, lanIPv4Address{iface.Name, netip.PrefixFrom(addr, bits)})
		}
	}
	return addresses
}

func enumerateLANIPv4s() []net.IP {
	var ips []net.IP
	seen := make(map[netip.Addr]struct{})
	for _, entry := range lanIPv4Inventory() {
		ip := entry.prefix.Addr()
		if _, ok := seen[ip]; !ok {
			seen[ip] = struct{}{}
			ips = append(ips, ip.AsSlice())
		}
	}
	sort.Slice(ips, func(i, j int) bool { return ips[i].String() < ips[j].String() })
	return ips
}

func enumerateLANAddresses(port int, bindHost string) []string {
	if port <= 0 {
		return nil
	}
	if bindHost != "" {
		return []string{fmt.Sprintf("https://%s", net.JoinHostPort(bindHost, fmt.Sprint(port)))}
	}
	ips := enumerateLANIPv4s()
	addrs := make([]string, 0, len(ips))
	for _, ip := range ips {
		addrs = append(addrs, fmt.Sprintf("https://%s", net.JoinHostPort(ip.String(), fmt.Sprint(port))))
	}
	return addrs
}
