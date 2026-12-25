package nodebridge

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Every page in every browser of this computer can send requests to a port of
// this computer, and the bridge adds the ticket the other end asks for. So the
// bridge itself has to tell its own pages from foreign ones.

// addressedToThisComputer reports whether the request names this computer as
// its host. A foreign page can point its own name at 127.0.0.1 and would then
// count as the same site as the port; the name in Host gives it away.
func addressedToThisComputer(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// fromOwnPage reports whether the request comes from a page this very port
// served, or from no page at all. A page on another port of this computer is a
// foreign one too.
func fromOwnPage(r *http.Request) bool {
	if !addressedToThisComputer(r) {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "http://"+r.Host) {
		return false
	}
	// Browsers send no Origin with pictures and plain reads.
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "none", "same-origin":
		return true
	}
	return false
}
