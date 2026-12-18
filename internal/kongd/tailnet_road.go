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
	"kong/internal/pathfmt"

	"tailscale.com/tsnet"
)

// The tailnet road is this device on the Tailscale network. Two things run
// on its tailnet address, both on port 7843:
//
//   - the tailnet path of the link (UDP): the device's one QUIC connection,
//     carried across the tailnet; and
//   - the introduction service (TCP, plain HTTP inside WireGuard): two
//     tailnet devices swap cards, which carry their device keys. Callers are
//     identified by Tailscale WhoIs; a caller Tailscale shows to be the
//     user's (tailnetCallerIsYours) joins the user's devices on both sides
//     in that one exchange, so a tailnet whose rules let only one side open
//     connections still joins both.
//
// No session traffic runs over the introduction service.

const (
	tailnetIntroCardPath = "/v1/tailnet/card"
	tailnetIntroTimeout  = 3 * time.Second
	tailnetIntroMaxBody  = 1 << 20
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

func (s *Server) tailnetIntroHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+tailnetIntroCardPath, s.handleTailnetCard)
	return mux
}

// handleTailnetCard swaps cards with a tailnet device Tailscale shows to be
// the user's: the caller joins the user's devices here, and gets this
// device's card to do the same on its side.
func (s *Server) handleTailnetCard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, err := s.transports.tailnet.Authorize(r.Context(), r.RemoteAddr)
	if err != nil || p.Admission != kongproto.AdmissionTailscale {
		http.Error(w, "This tailnet device is not one of your devices.", http.StatusForbidden)
		return
	}
	var caller kongproto.NodeCard
	if err := json.NewDecoder(io.LimitReader(r.Body, tailnetIntroMaxBody)).Decode(&caller); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	caller = caller.Normalized()
	s.mu.Lock()
	card := s.currentNodeCardLocked()
	s.mu.Unlock()
	if h, ok := tailnetDiscoveredHost(caller, firstNonEmptyString(p.TailnetNode, p.TailnetLogin), s.hostID); ok {
		s.addTailnetDevices([]kongproto.DiscoveredHost{h})
	}
	writeJSON(w, http.StatusOK, card)
}

// tailnetDiscoveredHost turns a card a tailnet device sent into what the
// host store keeps of it, unless it is this device's or has no device key.
func tailnetDiscoveredHost(card kongproto.NodeCard, label, selfHostID string) (kongproto.DiscoveredHost, bool) {
	key := card.DeviceKey()
	if card.HostID == "" || strings.EqualFold(card.HostID, strings.TrimSpace(selfHostID)) || key == "" {
		return kongproto.DiscoveredHost{}, false
	}
	return kongproto.DiscoveredHost{
		HostID:          card.HostID,
		Label:           firstNonEmptyString(pathfmt.DisplayHostLabel(card.Label), pathfmt.DisplayHostLabel(label), card.HostID),
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
		IrohEndpointID:  key,
		IrohRelayURLs:   card.Channels.P2P.RelayURLs,
		IrohDirectAddrs: card.Channels.P2P.DirectAddrs,
		Source:          "tailscale",
		Card:            &card,
	}, true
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

// swapTailnetCards sends this device's card to the device at one of its
// tailnet road addresses and reads its card back, trying them in order.
func swapTailnetCards(ctx context.Context, hc *http.Client, addrs []string, self kongproto.NodeCard) (kongproto.NodeCard, error) {
	body, err := json.Marshal(self)
	if err != nil {
		return kongproto.NodeCard{}, err
	}
	var lastErr error = errors.New("no tailnet address")
	for _, a := range addrs {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+a+tailnetIntroCardPath, bytes.NewReader(body))
		if err != nil {
			return kongproto.NodeCard{}, err
		}
		req.Header.Set("Content-Type", "application/json")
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
