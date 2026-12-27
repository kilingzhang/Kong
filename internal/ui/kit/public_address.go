package kit

import (
	"net/netip"
	"net/url"
	"strings"

	"kong/internal/kongproto"
)

// PublicAddress reports whether a service outside the user's network may
// reach address. A name counts as public, since only its owner knows better.
func PublicAddress(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || strings.EqualFold(u.Hostname(), "localhost") {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err != nil || ip.IsGlobalUnicast() && !ip.IsPrivate() && !kongproto.IsTailnetAddr(ip)
}
