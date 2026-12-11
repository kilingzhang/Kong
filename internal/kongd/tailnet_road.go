//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"

	"tailscale.com/tsnet"
)

// The tailnet road is this device on the Tailscale network. Two things run
// on its tailnet address, both on port 7843:
//
//   - the tailnet path of the link (UDP): the device's one QUIC connection,
//     carried across the tailnet; and
//   - the introduction service (TCP, plain HTTP inside WireGuard): another
//     tailnet device reads this device's card, which carries its device key,
//     and asks for a token. Callers are identified by Tailscale WhoIs and
//     admitted by the same rules as before.
//
// No session traffic runs over the introduction service.

const (
	tailnetIntroCardPath  = "/v1/tailnet/card"
	tailnetIntroTokenPath = "/v1/tailnet/token"
	tailnetIntroTimeout   = 3 * time.Second
	tailnetIntroMaxBody   = 1 << 20
)

type tailnetRoad struct {
	owner *Server

	mu    sync.Mutex
	sig   string
	intro []net.Listener
	srv   *http.Server
	gw    *tailnetGateway
}

func newTailnetRoad(s *Server) *tailnetRoad { return &tailnetRoad{owner: s} }

// apply puts the road on this device's tailnet addresses, through the
// embedded node when node is set, or takes it down when self is empty.
func (r *tailnetRoad) apply(node *tsnet.Server, self []netip.Addr) {
	self = tailnetSelfAddrs(self)
	sig := ""
	if len(self) > 0 {
		sig = fmt.Sprintf("%p|%v", node, self)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if sig == r.sig {
		return
	}
	r.stopLocked()
	r.sig = sig
	links := r.owner.transports.links
	if sig == "" {
		links.SetTailnet(irohp2p.TailnetConfig{})
		return
	}
	addr := netip.AddrPortFrom(self[0], kongproto.TailnetLinkPort).String()
	if node == nil {
		links.SetTailnet(irohp2p.TailnetConfig{Bind: addr})
	} else if gw, err := startTailnetGateway(node, addr, links.TailnetLocalSocket); err != nil {
		r.owner.logger.Printf("tailnet path: %v", err)
		links.SetTailnet(irohp2p.TailnetConfig{})
	} else {
		r.gw = gw
		links.SetTailnet(irohp2p.TailnetConfig{Gateway: gw.loopback(), Addr: addr})
	}

	r.srv = &http.Server{
		Handler:           r.owner.tailnetIntroHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	listen := func(a string) (net.Listener, error) { return net.Listen("tcp", a) }
	targets := make([]string, 0, len(self))
	if node != nil {
		listen = func(a string) (net.Listener, error) { return node.Listen("tcp", a) }
		targets = append(targets, ":"+strconv.Itoa(kongproto.TailnetLinkPort))
	} else {
		for _, ip := range self {
			targets = append(targets, netip.AddrPortFrom(ip, kongproto.TailnetLinkPort).String())
		}
	}
	for _, a := range targets {
		ln, err := listen(a)
		if err != nil {
			r.owner.logger.Printf("tailnet introduction on %s: %v", a, err)
			continue
		}
		r.intro = append(r.intro, ln)
		go func(srv *http.Server, ln net.Listener) {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
				r.owner.logger.Printf("tailnet introduction: %v", err)
			}
		}(r.srv, ln)
	}
}

func (r *tailnetRoad) stopLocked() {
	if r.srv != nil {
		_ = r.srv.Close()
		r.srv = nil
	}
	for _, ln := range r.intro {
		_ = ln.Close()
	}
	r.intro = nil
	if r.gw != nil {
		r.gw.close()
		r.gw = nil
	}
	r.sig = ""
}

func (r *tailnetRoad) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sig == "" {
		return
	}
	r.stopLocked()
	r.owner.transports.links.SetTailnet(irohp2p.TailnetConfig{})
}

// tailnetSelfAddrs keeps the valid tailnet addresses, IPv4 first.
func tailnetSelfAddrs(in []netip.Addr) []netip.Addr {
	var v4, v6 []netip.Addr
	for _, ip := range in {
		ip = ip.Unmap()
		switch {
		case !ip.IsValid() || !kongproto.IsTailnetAddr(ip):
		case ip.Is4():
			v4 = append(v4, ip)
		default:
			v6 = append(v6, ip)
		}
	}
	return append(v4, v6...)
}

// tailnetLinkAddrs lists the addresses of this device's tailnet road
// ("ip:7843"), which its card carries.
func tailnetLinkAddrs(self []netip.Addr) []string {
	var out []string
	for _, ip := range tailnetSelfAddrs(self) {
		out = append(out, netip.AddrPortFrom(ip, kongproto.TailnetLinkPort).String())
	}
	return out
}

// tailnetGateway carries the tailnet path for the embedded Tailscale node:
// it moves packets between the node's UDP socket on the tailnet and the link
// endpoint's loopback socket. Each packet on the loopback side carries the
// tailnet address it is for or from in front: family (4 or 6), address,
// port.
type tailnetGateway struct {
	pc    net.PacketConn // on the tailnet, inside the embedded node
	lo    *net.UDPConn   // loopback, to and from the link endpoint
	local func() string  // the endpoint's loopback socket
}

const tailnetGatewayHeaderMax = 19

func startTailnetGateway(node *tsnet.Server, addr string, local func() string) (*tailnetGateway, error) {
	pc, err := node.ListenPacket("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on the tailnet: %w", err)
	}
	lo, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("open the loopback gateway: %w", err)
	}
	g := &tailnetGateway{pc: pc, lo: lo, local: local}
	go g.fromTailnet()
	go g.fromLink()
	return g, nil
}

func (g *tailnetGateway) loopback() string { return g.lo.LocalAddr().String() }

func (g *tailnetGateway) close() {
	_ = g.pc.Close()
	_ = g.lo.Close()
}

func (g *tailnetGateway) endpoint() (netip.AddrPort, bool) {
	ap, err := netip.ParseAddrPort(g.local())
	return ap, err == nil
}

func (g *tailnetGateway) fromTailnet() {
	buf := make([]byte, tailnetGatewayHeaderMax+65535)
	for {
		n, from, err := g.pc.ReadFrom(buf[tailnetGatewayHeaderMax:])
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		ua, ok := from.(*net.UDPAddr)
		if !ok {
			continue
		}
		src := ua.AddrPort()
		ip := src.Addr().Unmap()
		hdr := 7
		if ip.Is6() {
			hdr = tailnetGatewayHeaderMax
		}
		start := tailnetGatewayHeaderMax - hdr
		if ip.Is4() {
			buf[start] = 4
		} else {
			buf[start] = 6
		}
		copy(buf[start+1:], ip.AsSlice())
		binary.BigEndian.PutUint16(buf[tailnetGatewayHeaderMax-2:], src.Port())
		to, ok := g.endpoint()
		if !ok {
			continue
		}
		_, _ = g.lo.WriteToUDPAddrPort(buf[start:tailnetGatewayHeaderMax+n], to)
	}
}

func (g *tailnetGateway) fromLink() {
	buf := make([]byte, tailnetGatewayHeaderMax+65535)
	for {
		n, src, err := g.lo.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		// Only the link endpoint may send onto the tailnet.
		if want, ok := g.endpoint(); !ok || src != want {
			continue
		}
		var ip netip.Addr
		off := 0
		switch {
		case n >= 7 && buf[0] == 4:
			ip = netip.AddrFrom4([4]byte(buf[1:5]))
			off = 7
		case n >= tailnetGatewayHeaderMax && buf[0] == 6:
			ip = netip.AddrFrom16([16]byte(buf[1:17]))
			off = tailnetGatewayHeaderMax
		default:
			continue
		}
		port := binary.BigEndian.Uint16(buf[off-2 : off])
		if !kongproto.IsTailnetAddr(ip) {
			continue
		}
		_, _ = g.pc.WriteTo(buf[off:n], net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, port)))
	}
}

// tailnetTokenRequest asks another device on the tailnet for a token.
type tailnetTokenRequest struct {
	HostID string `json:"host_id"`
	Label  string `json:"label,omitempty"`
}

type tailnetTokenResponse struct {
	Token string `json:"token"`
}

func (s *Server) tailnetIntroHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+tailnetIntroCardPath, s.handleTailnetCard)
	mux.HandleFunc("POST "+tailnetIntroTokenPath, s.handleTailnetToken)
	return mux
}

// tailnetCaller admits a caller on the introduction service: a tailnet
// device this server would trust under its account settings.
func (s *Server) tailnetCaller(w http.ResponseWriter, r *http.Request) (kongproto.Principal, bool) {
	w.Header().Set("Cache-Control", "no-store")
	p, err := s.transports.tailnet.Authorize(r.Context(), r.RemoteAddr)
	if err != nil || p.Admission != kongproto.AdmissionTailscale {
		http.Error(w, "This tailnet device is not admitted.", http.StatusForbidden)
		return p, false
	}
	return p, true
}

func (s *Server) handleTailnetCard(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.tailnetCaller(w, r); !ok {
		return
	}
	s.mu.Lock()
	card := s.currentNodeCardLocked()
	s.mu.Unlock()
	// A device that looks for this one and is not known here yet is met in
	// return.
	s.meetTailnetDevice(r.URL.Query().Get("host_id"))
	writeJSON(w, http.StatusOK, card)
}

func (s *Server) handleTailnetToken(w http.ResponseWriter, r *http.Request) {
	p, ok := s.tailnetCaller(w, r)
	if !ok {
		return
	}
	var in tailnetTokenRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, tailnetIntroMaxBody)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	peerHostID := strings.TrimSpace(in.HostID)
	if peerHostID == "" || strings.EqualFold(peerHostID, strings.TrimSpace(s.hostID)) {
		http.Error(w, "host_id is required and cannot be this device.", http.StatusBadRequest)
		return
	}
	if s.transports.pairing == nil {
		http.Error(w, "Pairing service is unavailable.", http.StatusInternalServerError)
		return
	}
	label := firstNonEmptyString(in.Label, p.TailnetNode, p.TailnetLogin, peerHostID)
	tok, summary, err := s.transports.pairing.ensureTailscalePeerToken(peerHostID, label)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	summary.RemoteExec = s.remoteExecAllowedForCredential(summary.ID)
	s.mu.Lock()
	s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, tailnetTokenResponse{Token: tok})
}

// meetTailnetDevice runs the tailnet introduction now when a device this
// server does not know yet introduced itself.
func (s *Server) meetTailnetDevice(hostID string) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || strings.EqualFold(hostID, strings.TrimSpace(s.hostID)) {
		return
	}
	if s.tailscaleOptOutSet()[strings.ToLower(hostID)] {
		return
	}
	if s.transports.hosts != nil {
		if out, err := s.transports.hosts.list(false); err == nil {
			for _, rec := range out.Hosts {
				if strings.EqualFold(strings.TrimSpace(rec.HostID), hostID) {
					return
				}
			}
		}
	}
	s.wakeTailscaleAutoMesh()
}

// tailnetIntroClient reaches other devices' introduction services, through
// the embedded node when there is one.
func tailnetIntroClient(node *tsnet.Server) (*http.Client, func()) {
	dial := (&net.Dialer{Timeout: tailnetIntroTimeout}).DialContext
	if node != nil {
		dial = node.Dial
	}
	tr := &http.Transport{DialContext: dial, DisableKeepAlives: true, ResponseHeaderTimeout: tailnetIntroTimeout}
	return &http.Client{Transport: tr, Timeout: tailnetIntroTimeout}, tr.CloseIdleConnections
}

// fetchTailnetCard reads the card of the device at one of its tailnet road
// addresses, trying them in order.
func fetchTailnetCard(ctx context.Context, hc *http.Client, addrs []string, selfHostID string) (kongproto.NodeCard, error) {
	var lastErr error = errors.New("no tailnet address")
	for _, a := range addrs {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+a+tailnetIntroCardPath+"?host_id="+selfHostID, nil)
		if err != nil {
			return kongproto.NodeCard{}, err
		}
		var card kongproto.NodeCard
		if lastErr = doTailnetIntro(hc, req, &card); lastErr == nil {
			return card.Normalized(), nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return kongproto.NodeCard{}, lastErr
}

// fetchTailnetToken asks the device at one of its tailnet road addresses for
// a token, trying them in order.
func fetchTailnetToken(ctx context.Context, hc *http.Client, addrs []string, self tailnetTokenRequest) (string, error) {
	body, _ := json.Marshal(self)
	var lastErr error = errors.New("no tailnet address")
	for _, a := range addrs {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+a+tailnetIntroTokenPath, bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		var out tailnetTokenResponse
		if lastErr = doTailnetIntro(hc, req, &out); lastErr == nil {
			if strings.TrimSpace(out.Token) == "" {
				return "", errors.New("the device returned no token")
			}
			return out.Token, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return "", lastErr
}

func doTailnetIntro(hc *http.Client, req *http.Request, out any) error {
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, tailnetIntroMaxBody)).Decode(out)
}
