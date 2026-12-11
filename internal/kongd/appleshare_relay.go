//go:build !ios && !android

package kongd

import (
	"net/http"

	"kong/internal/kongproto"
	"kong/internal/transport/appleshare"
	"kong/internal/transport/portfwd"
)

// appleShareRelayPath carries a viewer's Apple Screen Sharing session through
// this Mac's Kong, so its High-Performance media reaches viewers whose network
// takes no unsolicited UDP from this Mac. Screen Sharing still asks for the
// Mac's own password; this only moves the bytes.
const appleShareRelayPath = kongproto.AppleShareRelayPath

func (s *Server) handleAppleShareRelayHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := principalFromContext(r.Context())
	if !s.allows(p, capConnect) || !s.allows(p, capAppleScreenRelay) {
		http.Error(w, "forbidden screen sharing relay caller", http.StatusForbidden)
		return
	}
	conn, err := portfwd.ServeUpgrade(w, r)
	if err != nil {
		return
	}
	err = appleshare.ServeRelay(wrapPortfwdIrohCloseWrite(conn), s.appleShareRelayPorts)
	result, detail := "closed", ""
	if err != nil {
		result, detail = "error", err.Error()
	}
	if s.remoteHost != nil {
		s.remoteHost.Audit(kongproto.RemoteHostAuditRecord{
			Event:           "appleshare.relay",
			PrincipalKind:   p.Kind,
			DesktopDeviceID: p.PairedClientID,
			Result:          result,
			Detail:          detail,
		})
	}
}
