//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"

	"kong/internal/kongproto"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/net/tstun"
)

func newHostTailscaleClient(socketPath string) *local.Client {
	sock := strings.TrimSpace(socketPath)
	if sock != "" {
		return &local.Client{
			Socket:        sock,
			UseSocketOnly: true,
		}
	}
	return &local.Client{}
}

func setAdvertiseTags(ctx context.Context, lc *local.Client, raw string) error {
	if lc == nil {
		return nil
	}
	tags := splitAdvertiseTags(raw)
	_, err := lc.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs: ipn.Prefs{
			AdvertiseTags: tags,
		},
		AdvertiseTagsSet: true,
	})
	return err
}

func applyAdvertiseTags(ctx context.Context, lc *local.Client, raw string) {
	if lc == nil || strings.TrimSpace(raw) == "" {
		return
	}
	_ = setAdvertiseTags(ctx, lc, raw)
}

const (
	// wireMTUMinTunnelMTU is the floor for the suggested TS_DEBUG_MTU value.
	wireMTUMinTunnelMTU = 1200
)

// smallMTUInterfaces returns up, ordinary links whose MTU is too small for
// Tailscale's WireGuard packets. Loopback and point-to-point interfaces are
// skipped: tunnel devices such as utun* and PPP are point-to-point, and their
// MTU says nothing about the path a WireGuard packet actually travels. So is
// Tailscale's own adapter, which holds a tailnet address: on Windows it is not
// point-to-point, and its 1280-byte MTU is the tunnel's, not a link's.
func smallMTUInterfaces(ifaces []net.Interface, needed int, addrsOf func(net.Interface) []net.Addr) []net.Interface {
	var small []net.Interface
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		if iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		if iface.MTU <= 0 || iface.MTU >= needed {
			continue
		}
		if holdsTailnetAddr(addrsOf(iface)) {
			continue
		}
		small = append(small, iface)
	}
	return small
}

// tailnetPrefixes are the ranges Tailscale assigns tailnet addresses from.
var tailnetPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

func holdsTailnetAddr(addrs []net.Addr) bool {
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipNet.IP)
		if !ok {
			continue
		}
		for _, p := range tailnetPrefixes {
			if p.Contains(ip.Unmap()) {
				return true
			}
		}
	}
	return false
}

// interfaceAddrs returns an interface's addresses, none when they cannot be
// read.
func interfaceAddrs(iface net.Interface) []net.Addr {
	addrs, _ := iface.Addrs()
	return addrs
}

// smallMTURecommendedMTU is the tunnel MTU to suggest when a link is too
// small: the smallest offending link MTU minus the encapsulation overhead,
// floored at Tailscale's minimum tunnel MTU.
func smallMTURecommendedMTU(small []net.Interface) int {
	if len(small) == 0 {
		return 0
	}
	lowest := small[0].MTU
	for _, iface := range small[1:] {
		if iface.MTU < lowest {
			lowest = iface.MTU
		}
	}
	overhead := int(tstun.DefaultWireMTU()) - int(tstun.DefaultTUNMTU())
	recommended := lowest - overhead
	if recommended < wireMTUMinTunnelMTU {
		recommended = wireMTUMinTunnelMTU
	}
	return recommended
}

// detectSmallMTU reports the offending links and the suggested tunnel MTU.
func detectSmallMTU() ([]kongproto.SmallMTUInterface, int, int, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, 0, 0, err
	}
	// The reference app compares links against the tunnel MTU plus WireGuard overhead.
	// DefaultWireMTU follows TS_DEBUG_MTU, so setting it ahead of time
	// clears the warning instead of raising it.
	needed := int(tstun.DefaultWireMTU())
	small := smallMTUInterfaces(ifaces, needed, interfaceAddrs)
	if len(small) == 0 {
		return nil, 0, 0, nil
	}
	out := make([]kongproto.SmallMTUInterface, 0, len(small))
	for _, iface := range small {
		out = append(out, kongproto.SmallMTUInterface{Name: iface.Name, MTU: iface.MTU})
	}
	return out, needed, smallMTURecommendedMTU(small), nil
}

// smallMTUMessage states why the links are too small and how to fix it.
func smallMTUMessage(small []kongproto.SmallMTUInterface, required, recommended int) string {
	names := make([]string, 0, len(small))
	for _, iface := range small {
		names = append(names, fmt.Sprintf("%s (MTU %d)", iface.Name, iface.MTU))
	}
	return fmt.Sprintf(
		"%s smaller than the %d bytes that Tailscale's WireGuard packets need. "+
			"Packets will be fragmented, and connections may stall. "+
			"To fix this, raise the interface MTU (for an Apple container VM, pass "+
			"--network default,mtu=1500 to container create or container run), or "+
			"start the server with TS_DEBUG_MTU=%d.",
		strings.Join(names, ", "), required, recommended,
	)
}

// AuthorizeHostTailscaledTCP authenticates a direct TCP connection on a
// `tailnet://` listener strictly via host `tailscaled` WhoIs(remoteAddr).
// HTTP identity headers (`Tailscale-User-*`) are intentionally ignored so a
// remote peer can never spoof identity headers over TCP.
func AuthorizeHostTailscaledTCP(ctx context.Context, s *Server, remoteAddr string) (kongproto.Principal, error) {
	lc := newHostTailscaleClient(s.cfg.TailscaledSocket)
	who, err := lc.WhoIs(ctx, remoteAddr)
	if err != nil {
		return kongproto.Principal{}, errors.New("Cannot verify tailnet identity.")
	}
	s.mu.Lock()
	restrict := s.settings.RestrictAccount
	allowMembers := s.settings.AllowTailnetMembers
	s.mu.Unlock()

	st, err := lc.StatusWithoutPeers(ctx)
	if err != nil || st == nil || st.Self == nil {
		if restrict {
			return kongproto.Principal{}, errors.New("Cannot verify server identity.")
		}
	}
	return classifyTailscaleCaller(who, st, remoteAddr, "tailnet", "tailnet", restrict, allowMembers)
}

// AuthorizeTailnetServeUnix authenticates a request arriving over a `0600`
// same-UID `tailnet-serve://unix/<path>` Unix domain socket behind `tailscale serve`.
func AuthorizeTailnetServeUnix(ctx context.Context, s *Server, r *http.Request, connPeer kongproto.Principal) (kongproto.Principal, error) {
	if connPeer.Kind != "peer" || connPeer.UID == nil || *connPeer.UID != os.Getuid() {
		return kongproto.Principal{}, errors.New("tailnet-serve requires a same-user Unix peer.")
	}

	login := strings.TrimSpace(r.Header.Get("Tailscale-User-Login"))
	display := strings.TrimSpace(r.Header.Get("Tailscale-User-Name"))
	if login != "" {
		display = login
	}
	if display == "" {
		display = "anonymous"
	}

	if login == "" {
		return kongproto.Principal{
			Kind:       "anonymous",
			Admission:  kongproto.AdmissionAnonymous,
			Transport:  "tailnet-serve",
			Path:       "tailnet-serve",
			Display:    display,
			RemoteAddr: r.RemoteAddr,
		}, nil
	}

	s.mu.Lock()
	restrict := s.settings.RestrictAccount
	allowMembers := s.settings.AllowTailnetMembers
	ownerLogin := s.network.LoginName
	serverTagged := len(s.network.Tags) > 0
	s.mu.Unlock()

	lc := newHostTailscaleClient(s.cfg.TailscaledSocket)
	if st, err := lc.StatusWithoutPeers(ctx); err == nil && st != nil && st.Self != nil {
		if u, ok := st.User[st.Self.UserID]; ok && u.LoginName != "" {
			ownerLogin = u.LoginName
		}
		if st.Self.Tags != nil && st.Self.Tags.Len() > 0 {
			serverTagged = true
		}
	}

	if !serverTagged && ownerLogin != "" && strings.EqualFold(login, ownerLogin) {
		return kongproto.Principal{
			Kind:         kongproto.PrincipalKindExternal,
			Admission:    kongproto.AdmissionTailscale,
			Transport:    "tailnet-serve",
			Path:         "tailnet-serve",
			Display:      display,
			RemoteAddr:   r.RemoteAddr,
			TailnetLogin: login,
		}, nil
	}

	if restrict && !serverTagged {
		if ownerLogin == "" {
			return kongproto.Principal{}, errors.New("Cannot verify server identity.")
		}
		return kongproto.Principal{}, errors.New("This client belongs to another account.")
	}

	if allowMembers {
		return kongproto.Principal{
			Kind:         kongproto.PrincipalKindExternal,
			Admission:    kongproto.AdmissionTailscale,
			Transport:    "tailnet-serve",
			Path:         "tailnet-serve",
			Display:      display,
			RemoteAddr:   r.RemoteAddr,
			TailnetLogin: login,
		}, nil
	}

	return kongproto.Principal{
		Kind:         "anonymous",
		Admission:    kongproto.AdmissionAnonymous,
		Transport:    "tailnet-serve",
		Path:         "tailnet-serve",
		Display:      display,
		RemoteAddr:   r.RemoteAddr,
		TailnetLogin: login,
	}, nil
}
