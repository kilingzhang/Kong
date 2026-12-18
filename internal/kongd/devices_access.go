//go:build !ios && !android

package kongd

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"kong/internal/kongproto"
)

// The one access rule (docs/specs/devices.md 2.1). A caller is admitted when
// it is the person at this computer, one of the user's devices, or a browser
// signed in to this computer's own Tailscale login. Being admitted is all
// there is: every admitted caller may do everything the person at this
// computer may do through Kong. Any other device may only ask to join.

// deviceLinkEndpointID returns the device key a link verified for a request
// that arrived over a Kong device link, or "".
func deviceLinkEndpointID(p kongproto.Principal) string {
	if p.Transport != "link" {
		return ""
	}
	raw := strings.TrimSpace(p.RemoteAddr)
	if !strings.HasPrefix(raw, "p2p://") {
		return ""
	}
	key := strings.TrimSpace(strings.TrimPrefix(raw, "p2p://"))
	if !kongproto.IsIrohEndpointID(key) {
		return ""
	}
	return key
}

// principalDeviceKey returns the device key of an admitted caller that is
// another one of the user's devices, or "".
func principalDeviceKey(p kongproto.Principal) string {
	if p.Admission != kongproto.AdmissionDevice {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(p.DeviceKey))
}

// isYourDevice reports whether an admitted caller is the person at this
// computer or one of the user's devices. The link check that admitted it ran
// when the request arrived (linkPrincipal), and a device that is removed has
// its connections closed, so handlers read only the principal.
func isYourDevice(p kongproto.Principal) bool {
	return isPrincipalLocal(p) ||
		p.Admission == kongproto.AdmissionDevice ||
		p.Admission == kongproto.AdmissionTailscale
}

// yourDeviceRequired refuses a caller that only the anonymous development
// listener let in: running commands and reading files is for the person at
// this computer and the user's devices.
func yourDeviceRequired(p kongproto.Principal) *kongproto.APIError {
	if isYourDevice(p) {
		return nil
	}
	return kongproto.NewAPIError(kongproto.ErrCodeNotInDevices, http.StatusForbidden, "Only your devices can do this.")
}

// checkAdmission reports whether p may connect at all. The anonymous
// development listener (--allow-anonymous) connects without being one of the
// user's devices.
func (s *Server) checkAdmission(p kongproto.Principal) bool {
	return isYourDevice(p) || s.cfg.AllowAnonymous
}

// linkPrincipal classifies a request that arrived over a device link with
// the verified key: one of the user's devices, or a device that may only
// join.
func (s *Server) linkPrincipal(p kongproto.Principal, key string) kongproto.Principal {
	key = strings.ToLower(strings.TrimSpace(key))
	p.DeviceKey = key
	if e, ok := s.devicesList().member(key); ok {
		p.Kind = kongproto.PrincipalKindExternal
		p.Admission = kongproto.AdmissionDevice
		if e.Name != "" {
			p.Display = e.Name
		}
		return p
	}
	p.Kind = "anonymous"
	p.Admission = kongproto.AdmissionAnonymous
	return p
}

// joinCodeRoadAllowed reports whether a 6-digit code may be redeemed over the
// link a request arrived on. Six digits alone cannot find a device across the
// internet and could be guessed there, so the short code works only on the
// local network or the tailnet. The link secret of a QR code or link works on
// any road.
func joinCodeRoadAllowed(p kongproto.Principal) bool {
	return p.Transport == "link" && (p.Path == "lan" || p.Path == "tailnet")
}

// writeNotInDevices refuses a device that is not one of the user's devices,
// naming this device so the app can say which one refused.
func (s *Server) writeNotInDevices(w http.ResponseWriter) {
	s.mu.Lock()
	name := s.currentHostLabelLocked()
	s.mu.Unlock()
	writeJSON(w, http.StatusForbidden, kongproto.NewAPIError(kongproto.ErrCodeNotInDevices, http.StatusForbidden,
		fmt.Sprintf("%s isn't one of your devices yet.", name)))
}

// requestPrincipal names the caller of a management request for command
// results: "" for the person at this computer.
func requestPrincipal(r *http.Request) string {
	p := principalFromContext(r.Context())
	if p.Kind != kongproto.PrincipalKindExternal {
		return ""
	}
	if key := principalDeviceKey(p); key != "" {
		return "device:" + key
	}
	if p.TailnetLogin != "" {
		return "ts:" + p.TailnetLogin
	}
	if p.Display != "" {
		return "ext:" + p.Display
	}
	return "external"
}

func requestOwnsClient(r *http.Request, c *clientState) bool {
	p := requestPrincipal(r)
	return p == "" && sameUserManagement(principalFromContext(r.Context())) && c.Principal.UID != nil && *c.Principal.UID == os.Getuid()
}
