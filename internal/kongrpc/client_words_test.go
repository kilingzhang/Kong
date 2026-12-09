package kongrpc

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// TestFailedCallsNameTheDevice checks that a call the device left
// unanswered, and the calls a pause then refuses, read as sentences that
// name the device, while an error a forwarder passed on keeps the device
// and road it named.
func TestFailedCallsNameTheDevice(t *testing.T) {
	c := newLinkGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}), newRoadLink(), ClientOptions{HostLabel: "dev-remote"})
	c.testBudget = map[string]time.Duration{guardInteractiveMethod: 50 * time.Millisecond}
	err := c.Call(context.Background(), guardInteractiveMethod, nil, nil)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeDeadlineExceeded {
		t.Fatalf("unanswered call: %v", err)
	}
	if got := err.Error(); got != "dev-remote did not answer in time" {
		t.Fatalf("unanswered call reads %q", got)
	}
	for i := 1; i < breakerFailures; i++ {
		_ = c.Call(context.Background(), guardInteractiveMethod, nil, nil)
	}
	err = c.Call(context.Background(), guardInteractiveMethod, nil, nil)
	if !isPaused(err) || !strings.HasPrefix(err.Error(), "Calls to dev-remote are paused for ") {
		t.Fatalf("paused call reads %q", err)
	}

	forwarded := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAPIErr(w, &kongproto.APIError{Code: kongproto.ErrCodeDeadlineExceeded, Status: 504, Message: "no reply within the budget",
			Device: "game", Road: "relay", RoadMs: 2700})
	}), ClientOptions{HostLabel: "studio"})
	err = forwarded.Call(context.Background(), guardInteractiveMethod, nil, nil)
	if got := err.Error(); got != "game did not answer in time (Relay · 2.7 s)" {
		t.Fatalf("forwarded error reads %q", got)
	}
}
