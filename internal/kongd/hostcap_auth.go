//go:build !ios && !android

package kongd

import (
	"context"
	"strings"
	"time"
)

// Subject kinds for host capabilities.
const (
	hostCapSubjectLocalUI      = "local_ui"
	hostCapSubjectPairedDevice = "paired_device"
	hostCapSubjectUnverified   = "unverified"
)

// hostCapAction is one operation family gated by the authorizer.
type hostCapAction int

const (
	hostCapActionStatus hostCapAction = iota
	hostCapActionAdmin
	hostCapActionEnumerate
	hostCapActionCapture
	hostCapActionControl
	hostCapActionStopAll
)

// hostCapSubject is a verified caller identity for host capabilities.
type hostCapSubject struct {
	kind           string
	key            string
	label          string
	pairedClientID string
	authzVersion   int
}

func (s hostCapSubject) isLocal() bool {
	return s.kind == hostCapSubjectLocalUI
}

func (s hostCapSubject) isPairedDevice() bool {
	return s.kind == hostCapSubjectPairedDevice
}

type hostCapDenyAllLocalUI struct{}

func (hostCapDenyAllLocalUI) VerifyLocalUI(int) bool { return false }

// hostCapAuthorizer resolves callers and enforces host-capability permissions.
type hostCapAuthorizer struct {
	manager  *HostCapManager
	verifier HostCapLocalUIVerifier
}

func newHostCapAuthorizer(manager *HostCapManager, verifier HostCapLocalUIVerifier) *hostCapAuthorizer {
	if verifier == nil {
		verifier = hostCapDenyAllLocalUI{}
	}
	return &hostCapAuthorizer{manager: manager, verifier: verifier}
}

// Subject classifies an already-admission-checked principal.
func (a *hostCapAuthorizer) Subject(p Principal, _ time.Time) hostCapSubject {
	if id := strings.TrimSpace(p.PairedClientID); id != "" {
		subj := hostCapSubject{
			kind:           hostCapSubjectPairedDevice,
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
			return hostCapSubject{kind: hostCapSubjectLocalUI, key: "local-ui", label: "Kong.app"}
		}
	}
	return hostCapSubject{kind: hostCapSubjectUnverified, key: "unverified"}
}

// Authorize checks whether subj may perform action.
func (a *hostCapAuthorizer) Authorize(subj hostCapSubject, action hostCapAction) *APIError {
	if action == hostCapActionStatus {
		// Any admitted caller may read the passive host status summary.
		return nil
	}
	switch subj.kind {
	case hostCapSubjectLocalUI:
		return nil
	case hostCapSubjectPairedDevice:
		if action == hostCapActionAdmin || action == hostCapActionStopAll {
			return HostCapAPIError(ErrCodeLocalActionRequired, "Do this on the Mac running Kong Server.")
		}
		cred, ok := a.manager.deviceCredential(subj.pairedClientID)
		if !ok || cred.ID == "" {
			return HostCapAPIError(ErrCodeDesktopIdentityRequired, "This device is not paired.")
		}
		if !cred.HostScreenView {
			return HostCapAPIError(ErrCodeRemoteDisabled, "Screen viewing is not allowed for this device.")
		}
		if action == hostCapActionControl && !cred.HostDesktopControl {
			return HostCapAPIError(ErrCodeRemoteDisabled, "Desktop control is not allowed for this device.")
		}
		return nil
	default:
		return HostCapAPIError(ErrCodeDesktopIdentityRequired, "A paired device identity is required.")
	}
}

// contextWithHostCapSubject records the resolved subject on a request.
type hostCapSubjectKey struct{}

func hostCapSubjectFromContext(ctx context.Context) (hostCapSubject, bool) {
	s, ok := ctx.Value(hostCapSubjectKey{}).(hostCapSubject)
	return s, ok
}

func withHostCapSubject(ctx context.Context, s hostCapSubject) context.Context {
	return context.WithValue(ctx, hostCapSubjectKey{}, s)
}
