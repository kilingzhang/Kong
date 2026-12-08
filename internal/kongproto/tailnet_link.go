package kongproto

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// TailnetLinkPort is the UDP port of the tailnet path of a device link, and
// the TCP port of the tailnet introduction listener.
const TailnetLinkPort = 7843

var tailnetULAPrefix = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

// IsTailnetAddr reports whether addr is a Tailscale address: 100.64.0.0/10
// or fd7a:115c:a1e0::/48.
func IsTailnetAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return (addr.Is4() && rfc6598CGNATPrefix.Contains(addr)) || (addr.Is6() && tailnetULAPrefix.Contains(addr))
}

// LinkAddrs returns the tailnet addresses ("ip:7843") the tailnet path of a
// link reaches the device on.
func (t TailscaleChannelInfo) LinkAddrs() []string {
	var out []string
	for _, raw := range t.Addrs {
		host := strings.TrimSpace(raw)
		if u, err := url.Parse(host); err == nil && u.Host != "" {
			host = u.Hostname()
		} else if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
		if err != nil || !IsTailnetAddr(ip) {
			continue
		}
		out = AppendUniqueString(out, net.JoinHostPort(ip.Unmap().String(), strconv.Itoa(TailnetLinkPort)))
	}
	return out
}
