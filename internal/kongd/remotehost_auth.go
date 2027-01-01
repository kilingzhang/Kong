//go:build !ios && !android

package kongd

import (
	"kong/internal/kongproto"
	"time"
)

// Subject kinds for remote host access.
const (
	remoteHostSubjectLocalUI    = "local_ui"
	remoteHostSubjectDevice     = "device"
	remoteHostSubjectAgent      = "agent" // an agent of this computer whose chat the user allowed
	remoteHostSubjectUnverified = "unverified"
)

// remoteHostAction is one operation family gated by the authorizer.
type remoteHostAction int

const (
	remoteHostActionStatus remoteHostAction = iota
	remoteHostActionAdmin
	remoteHostActionEnumerate
	remoteHostActionCapture
	remoteHostActionControl
	remoteHostActionStopAll
)

// remoteHostSubject is a verified caller identity for remote host access.
type remoteHostSubject struct {
	kind  string
	key   string
	label string
	// deviceKey is the caller's device key when it is another one of the
	// user's devices.
	deviceKey string
}

func (s remoteHostSubject) isLocal() bool {
	return s.kind == remoteHostSubjectLocalUI
}

func (s remoteHostSubject) isDevice() bool {
	return s.kind == remoteHostSubjectDevice
}

type remoteHostDenyAllLocalUI struct{}

func (remoteHostDenyAllLocalUI) VerifyLocalUI(int) bool { return false }

// remoteHostAuthorizer resolves callers and enforces remote-host access. The
// rule is the devices rule (docs/specs/devices.md): one of the user's devices
// may view and control this screen; only the person at this computer may
// change its host settings or stop every session.
type remoteHostAuthorizer struct {
	manager  *RemoteHostManager
	verifier kongproto.RemoteHostLocalUIVerifier
}

func newRemoteHostAuthorizer(manager *RemoteHostManager, verifier kongproto.RemoteHostLocalUIVerifier) *remoteHostAuthorizer {
	if verifier == nil {
		verifier = remoteHostDenyAllLocalUI{}
	}
	return &remoteHostAuthorizer{manager: manager, verifier: verifier}
}

// Subject classifies an already-admission-checked principal.
func (a *remoteHostAuthorizer) Subject(p kongproto.Principal, _ time.Time) remoteHostSubject {
	if key := principalDeviceKey(p); key != "" {
		return remoteHostSubject{
			kind:      remoteHostSubjectDevice,
			key:       "device:" + key,
			label:     p.Display,
			deviceKey: key,
		}
	}
	if p.Kind == "peer" && p.Transport == "unix" && p.UID != nil && p.PID != nil {
		if a.verifier.VerifyLocalUI(*p.PID) {
			return remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}
		}
	}
	return remoteHostSubject{kind: remoteHostSubjectUnverified, key: "unverified"}
}

// Authorize checks whether subj may perform action.
func (a *remoteHostAuthorizer) Authorize(subj remoteHostSubject, action remoteHostAction) *kongproto.APIError {
	if action == remoteHostActionStatus {
		// Any admitted caller may read the passive host status summary.
		return nil
	}
	switch subj.kind {
	case remoteHostSubjectLocalUI:
		return nil
	case remoteHostSubjectDevice, remoteHostSubjectAgent:
		if action == remoteHostActionAdmin || action == remoteHostActionStopAll {
			return kongproto.RemoteHostAPIError(kongproto.ErrCodeLocalActionRequired, "Do this on the Mac running Kong Server.")
		}
		return nil
	default:
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeNotInDevices, "Only your devices can use this screen.")
	}
}
