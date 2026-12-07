package remotedesktop

import (
	"strings"
	"testing"

	"kong/internal/kongproto"
)

func TestUnlockFailureTextSaysWhy(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "en"
	for detail, want := range map[string]string{
		"":                                         "Couldn't unlock this Mac.",
		"dial timeout":                             "dial timeout",
		kongproto.RemoteHostUnlockNoPassword:       "saved password",
		kongproto.RemoteHostUnlockRejected:         "rejected the sign-in",
		kongproto.RemoteHostUnlockStillLocked:      "password was accepted",
		kongproto.RemoteHostUnlockScreenSharingOff: "Screen Sharing is off",
	} {
		if got := r.unlockFailureText(detail); !strings.Contains(got, want) {
			t.Errorf("%q: %q does not say %q", detail, got, want)
		}
	}
}
