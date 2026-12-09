package portfwd

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const (
	// UpgradeProtocol is the HTTP Upgrade protocol identifier for raw TCP tunneling.
	UpgradeProtocol = "kong.portfwd.v1"

	// DefaultTicketTTL is the lifetime of a single-use port forwarding authorization ticket.
	DefaultTicketTTL = 15 * time.Second

	// DefaultDialTimeout bounds dialing the destination TCP service on the host.
	DefaultDialTimeout = 5 * time.Second

	// DefaultIdleTimeout closes completely inactive port forwarding tunnels.
	DefaultIdleTimeout = 10 * time.Minute

	// DefaultMaxConcurrentStreams caps concurrent active port forwarding streams per node.
	DefaultMaxConcurrentStreams = 128
)

const (
	// BrowsePath upgrades to a tunnel to an address as this host sees it, for
	// the pages another device browses through it.
	BrowsePath = "/api/portfwd/browse"

	// BrowseIdleTimeout closes browser connections nothing crossed this long.
	BrowseIdleTimeout = 3 * time.Minute

	// MaxBrowseStreams caps the open browser connections per host.
	MaxBrowseStreams = 512
)

var (
	// ErrInvalidTarget indicates a malformed target host or out-of-range port.
	ErrInvalidTarget = errors.New("portfwd: invalid target")

	// ErrPolicyDenied indicates the target address violates loopback/LAN/metadata policy.
	ErrPolicyDenied = errors.New("portfwd: target denied by policy")
)

// NormalizeHost trims whitespace and strips matching IPv6 brackets when present.
func NormalizeHost(raw string) string {
	h := strings.TrimSpace(raw)
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") && len(h) > 2 {
		inner := h[1 : len(h)-1]
		if strings.Contains(inner, ":") {
			return inner
		}
	}
	return h
}

// ValidateTarget enforces port range and host address policy.
// By default (allowLAN == false), only loopback targets (127.0.0.1, ::1, localhost)
// are permitted. When allowLAN == true, private RFC1918 and IPv6 ULA addresses are
// also permitted. Link-local/cloud metadata (169.254.0.0/16, fe80::/10),
// multicast, unspecified (0.0.0.0, ::), broadcast, public IPs, and invalid hosts
// are always rejected.
func ValidateTarget(host string, port int, allowLAN bool) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w: port %d must be between 1 and 65535", ErrInvalidTarget, port)
	}
	h := NormalizeHost(host)
	if h == "" || strings.ContainsAny(h, " \t\r\n/?#@\\") {
		return fmt.Errorf("%w: invalid target host %q", ErrInvalidTarget, host)
	}
	if strings.EqualFold(h, "localhost") {
		return nil
	}
	parsed, err := netip.ParseAddr(h)
	if err != nil {
		return fmt.Errorf("%w: host %q must be localhost or a valid IP literal", ErrInvalidTarget, host)
	}
	addr := parsed.Unmap()
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid target IP %q", ErrInvalidTarget, host)
	}
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return fmt.Errorf("%w: link-local and cloud metadata addresses are forbidden (%q)", ErrPolicyDenied, h)
	}
	if addr.IsUnspecified() {
		return fmt.Errorf("%w: unspecified address %q is forbidden", ErrPolicyDenied, h)
	}
	if addr.IsMulticast() || addr.IsInterfaceLocalMulticast() {
		return fmt.Errorf("%w: multicast address %q is forbidden", ErrPolicyDenied, h)
	}
	if addr.String() == "255.255.255.255" {
		return fmt.Errorf("%w: broadcast address is forbidden", ErrPolicyDenied)
	}
	if parsed.Zone() != "" {
		return fmt.Errorf("%w: zoned IP address %q is forbidden", ErrPolicyDenied, h)
	}
	if addr.IsLoopback() {
		return nil
	}
	if !allowLAN {
		return fmt.Errorf("%w: non-loopback host %q requires port_forward_allow_lan", ErrPolicyDenied, h)
	}
	if !addr.IsPrivate() {
		return fmt.Errorf("%w: non-LAN host %q is forbidden", ErrPolicyDenied, h)
	}
	return nil
}

// ValidateBrowseTarget accepts what browsing through a host may reach: any
// host name or IP address it can, but the addresses ValidateBrowseAddr
// refuses. Names are checked again once they resolve.
func ValidateBrowseTarget(host string, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w: port %d must be between 1 and 65535", ErrInvalidTarget, port)
	}
	h := NormalizeHost(host)
	if addr, err := netip.ParseAddr(h); err == nil {
		return ValidateBrowseAddr(addr)
	}
	if h == "" || len(h) > 253 || strings.ContainsAny(h, " \t\r\n/?#@\\:[]%") {
		return fmt.Errorf("%w: invalid target host %q", ErrInvalidTarget, host)
	}
	return nil
}

// ValidateBrowseAddr refuses the addresses no page needs and some must not
// reach: link-local (cloud metadata among them), multicast, broadcast and
// unspecified ones.
func ValidateBrowseAddr(addr netip.Addr) error {
	a := addr.Unmap()
	if !a.IsValid() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() ||
		a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() || a.String() == "255.255.255.255" {
		return fmt.Errorf("%w: address %s", ErrPolicyDenied, addr)
	}
	return nil
}

// NormalizeLocalBind validates and normalizes a client-side loopback listen address.
// Empty binds to "127.0.0.1:<defaultPort>", and ":<port>" binds to "127.0.0.1:<port>".
func NormalizeLocalBind(localBind string, defaultPort int) (string, error) {
	raw := strings.TrimSpace(localBind)
	if raw == "" {
		if defaultPort < 0 || defaultPort > 65535 {
			return "", fmt.Errorf("%w: local port %d must be between 0 and 65535", ErrInvalidTarget, defaultPort)
		}
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(defaultPort)), nil
	}
	if strings.HasPrefix(raw, ":") {
		port, err := strconv.Atoi(raw[1:])
		if err != nil || port < 0 || port > 65535 {
			return "", fmt.Errorf("%w: invalid local bind port %q", ErrInvalidTarget, localBind)
		}
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), nil
	}
	host, portStr, err := net.SplitHostPort(raw)
	if err != nil {
		return "", fmt.Errorf("%w: invalid local bind %q: %v", ErrInvalidTarget, localBind, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return "", fmt.Errorf("%w: invalid local bind port %q", ErrInvalidTarget, localBind)
	}
	host = NormalizeHost(host)
	if host == "" {
		host = "127.0.0.1"
	} else if !strings.EqualFold(host, "localhost") {
		addr, pErr := netip.ParseAddr(host)
		if pErr != nil || !addr.Unmap().IsLoopback() {
			return "", fmt.Errorf("%w: local bind %q must be a loopback address", ErrPolicyDenied, localBind)
		}
		host = addr.Unmap().String()
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}
