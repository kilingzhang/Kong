//go:build !ios && !android

package kongd

import (
	"context"
	"strings"
	"time"
)

// Subject kinds for remote host access.
const (
	remoteHostSubjectLocalUI      = "local_ui"
	remoteHostSubjectPairedDevice = "paired_device"
	remoteHostSubjectUnverified   = "unverified"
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
	kind           string
	key            string
	label          string
	pairedClientID string
	authzVersion   int
}

func (s remoteHostSubject) isLocal() bool {
	return s.kind == remoteHostSubjectLocalUI
}

func (s remoteHostSubject) isPairedDevice() bool {
	return s.kind == remoteHostSubjectPairedDevice
}

type remoteHostDenyAllLocalUI struct{}

func (remoteHostDenyAllLocalUI) VerifyLocalUI(int) bool { return false }

// remoteHostAuthorizer resolves callers and enforces remote-host permissions.
type remoteHostAuthorizer struct {
	manager  *RemoteHostManager
	verifier RemoteHostLocalUIVerifier
}

func newRemoteHostAuthorizer(manager *RemoteHostManager, verifier RemoteHostLocalUIVerifier) *remoteHostAuthorizer {
	if verifier == nil {
		verifier = remoteHostDenyAllLocalUI{}
	}
	return &remoteHostAuthorizer{manager: manager, verifier: verifier}
}

// Subject classifies an already-admission-checked principal.
func (a *remoteHostAuthorizer) Subject(p Principal, _ time.Time) remoteHostSubject {
	if id := strings.TrimSpace(p.PairedClientID); id != "" {
		subj := remoteHostSubject{
			kind:           remoteHostSubjectPairedDevice,
			key:            "paired:" + id,
			label:          p.Display,
			pairedClientID: id,
		}
		if cred, ok := a.manager.deviceCredential(id); ok {
			subj.authzVersion = cred.AuthzVersion
			if cred.Label != "" {
				subj.label = cred.Label
			}
		}
		return subj
	}
	if p.Kind == "peer" && p.Transport == "unix" && p.UID != nil && p.PID != nil {
		if a.verifier.VerifyLocalUI(*p.PID) {
			return remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}
		}
	}
	return remoteHostSubject{kind: remoteHostSubjectUnverified, key: "unverified"}
}

// Authorize checks whether subj may perform action.
func (a *remoteHostAuthorizer) Authorize(subj remoteHostSubject, action remoteHostAction) *APIError {
	if action == remoteHostActionStatus {
		// Any admitted caller may read the passive host status summary.
		return nil
	}
	switch subj.kind {
	case remoteHostSubjectLocalUI:
		return nil
	case remoteHostSubjectPairedDevice:
		if action == remoteHostActionAdmin || action == remoteHostActionStopAll {
			return RemoteHostAPIError(ErrCodeLocalActionRequired, "Do this on the Mac running Kong Server.")
		}
		cred, ok := a.manager.deviceCredential(subj.pairedClientID)
		if !ok || cred.ID == "" {
			return RemoteHostAPIError(ErrCodeDesktopIdentityRequired, "This device is not paired.")
		}
		if !cred.HostScreenView {
			return RemoteHostAPIError(ErrCodeRemoteDisabled, "Screen viewing is not allowed for this device.")
		}
		if action == remoteHostActionControl && !cred.HostDesktopControl {
			return RemoteHostAPIError(ErrCodeRemoteDisabled, "Desktop control is not allowed for this device.")
		}
		return nil
	default:
		return RemoteHostAPIError(ErrCodeDesktopIdentityRequired, "A paired device identity is required.")
	}
}

// contextWithRemoteHostSubject records the resolved subject on a request.
type remoteHostSubjectKey struct{}

func remoteHostSubjectFromContext(ctx context.Context) (remoteHostSubject, bool) {
	s, ok := ctx.Value(remoteHostSubjectKey{}).(remoteHostSubject)
	return s, ok
}

func withRemoteHostSubject(ctx context.Context, s remoteHostSubject) context.Context {
	return context.WithValue(ctx, remoteHostSubjectKey{}, s)
}
