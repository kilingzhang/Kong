//go:build !ios && !android

package kongd

import (
	"strings"

	"kong/internal/kongproto"
)

// accessCapability is one thing a caller may do on this device. Every
// transport, pairing kind and Tailscale identity is resolved into these
// capabilities here so handlers do not invent their own trust rules.
type accessCapability int

const (
	capConnect accessCapability = iota
	capManageDevice
	capAutoPairDesktop
	capDesktopView
	capDesktopControl
	capRemoteExec
	capShortPairingPIN
	capAppleScreenRelay
)

// accessSource names where a caller's trust comes from. It is used for
// diagnostics and for the one capability table below.
type accessSource string

const (
	accessLocal     accessSource = "local"
	accessPaired    accessSource = "paired"
	accessTailscale accessSource = "tailscale"
	accessKongLink  accessSource = "kong_link"
	accessAnonymous accessSource = "anonymous"
)

// accessSourceOf classifies a principal without consulting per-request state.
func accessSourceOf(p kongproto.Principal) accessSource {
	switch {
	case isPrincipalLocal(p):
		return accessLocal
	case p.PairedClientID != "":
		return accessPaired
	case p.Admission == kongproto.AdmissionTailscale ||
		p.Kind == "tailscale_owner" ||
		p.Kind == "tailscale_identified":
		return accessTailscale
	case deviceLinkEndpointID(p) != "":
		return accessKongLink
	default:
		return accessAnonymous
	}
}

// deviceLinkEndpointID returns the peer's Iroh endpoint ID when the request
// arrived over a real Kong device link. A link shows that the peer can reach
// this computer; it is not proof that the owner paired it.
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

// desktopCredentialAllows is the one desktop permission table. The host
// settings and the remote-host authorizer both use it.
func desktopCredentialAllows(cred kongproto.PairedClientSummary, cap accessCapability) bool {
	switch cap {
	case capDesktopView:
		return cred.HostScreenView
	case capDesktopControl:
		return cred.HostDesktopControl
	default:
		return false
	}
}

// allows reports whether p may perform cap on this server.
func (s *Server) allows(p kongproto.Principal, cap accessCapability) bool {
	switch cap {
	// A device link can carry an automatic pairing request. What lets the
	// request through is the credential it presents; see handlePairAuto.
	case capAutoPairDesktop:
		return deviceLinkEndpointID(p) != ""
	case capShortPairingPIN:
		return p.Transport == "link" &&
			(p.Path == "lan" || p.Path == "tailnet")
	}
	if isPrincipalLocal(p) {
		return true
	}

	if p.PairedClientID != "" && s.transports.pairing != nil {
		cred, ok := s.transports.pairing.pairedCredentialByID(p.PairedClientID)
		if !ok {
			return false
		}
		switch cap {
		case capConnect, capManageDevice, capAppleScreenRelay:
			return true
		case capDesktopView, capDesktopControl:
			return desktopCredentialAllows(cred, cap)
		case capRemoteExec:
			return s.allowsRemoteExec(p)
		default:
			return false
		}
	}

	if accessSourceOf(p) == accessTailscale {
		switch cap {
		case capConnect:
			return s.tailnetIdentityAdmitted(p)
		case capManageDevice, capAppleScreenRelay:
			return true
		default:
			return false
		}
	}

	if cap == capConnect {
		return s.cfg.AllowAnonymous
	}
	return false
}

// grantCeiling is the most a new credential may hold when p asks for one.
// Only the local owner pairs a device with every grant. Anyone else, the
// shared iCloud credential included, can only pass on what its own
// credential holds, so a restricted device cannot pair its way back to full
// access.
func (s *Server) grantCeiling(p kongproto.Principal) deviceGrants {
	if isPrincipalLocal(p) {
		return fullDeviceGrants()
	}
	if p.PairedClientID != "" && s.transports.pairing != nil {
		if cred, ok := s.transports.pairing.pairedCredentialByID(p.PairedClientID); ok {
			return deviceGrants{ScreenView: cred.HostScreenView, DesktopControl: cred.HostDesktopControl, RemoteExec: cred.RemoteExec}
		}
	}
	return deviceGrants{}
}

// tailnetIdentityAdmitted applies the server's Tailscale account and member
// settings to a caller that arrived through the tailnet rather than a Kong
// pairing credential.
func (s *Server) tailnetIdentityAdmitted(p kongproto.Principal) bool {
	s.mu.Lock()
	serverTagged := len(s.network.Tags) > 0 || strings.TrimSpace(s.settings.AdvertiseTags) != ""
	restrict := s.settings.RestrictAccount
	allowMembers := s.settings.AllowTailnetMembers
	ownerLogin := s.network.LoginName
	s.mu.Unlock()
	if !serverTagged && restrict {
		if ownerLogin != "" && !strings.EqualFold(p.TailnetLogin, ownerLogin) {
			return false
		}
	} else if !allowMembers && ownerLogin != "" && !strings.EqualFold(p.TailnetLogin, ownerLogin) {
		return false
	}
	return true
}

// allowsRemoteExec reads the per-device grant. Tailscale mesh credentials keep
// the legacy host trust list as their source so upgrading preserves the
// previous allow/deny decision.
func (s *Server) allowsRemoteExec(p kongproto.Principal) bool {
	return s.remoteExecAllowedForCredential(p.PairedClientID)
}

// agentMethodsRequiringRemoteExec lists the agent RPCs that create work,
// start or steer turns, answer approvals, or open this computer to bots.
// They can run commands on this
// computer, so a caller reaches them only as the local owner or with the Run
// Commands grant; an anonymous listener never does.
var agentMethodsRequiringRemoteExec = map[string]bool{
	"agent.project.add":     true,
	"agent.session.create":  true,
	"agent.turn.start":      true,
	"agent.turn.enqueue":    true,
	"agent.turn.steer":      true,
	"agent.request.respond": true,

	"agent.bots.computer.access": true,
}

func (s *Server) remoteExecAllowedForCredential(id string) bool {
	if s.transports.pairing == nil || strings.TrimSpace(id) == "" {
		return false
	}
	kind, peerHostID, ok := s.transports.pairing.remoteExecCredential(id)
	if !ok {
		return false
	}
	cred, ok := s.transports.pairing.pairedCredentialByID(id)
	if !ok {
		return false
	}
	facts := remoteExecCallerFacts{
		HasCredential:  true,
		CredentialKind: kind,
		RemoteExec:     cred.RemoteExec,
	}
	if kind == remoteExecTailscaleKind {
		// Tailscale credentials predate the per-device remote_exec grant.
		// Their existing trust list stays authoritative so an upgrade does
		// not silently grant or revoke command execution.
		facts.PeerTrusted = s.remoteExecState().isTrusted(peerHostID)
	}
	return decideRemoteExecAccess(facts) == nil
}
