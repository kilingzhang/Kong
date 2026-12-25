package kongd

import (
	"slices"
	"testing"

	"kong/internal/kongproto"
)

// A relay that connected after the first one is shown as connected, and the
// order the device's card lists the relays in stays.
func TestRelayStatesStayCurrent(t *testing.T) {
	had := []kongproto.IrohRelayStatus{{URL: "a", Connected: true}, {URL: "b"}, {URL: "c", Connected: true}}
	now := []kongproto.IrohRelayStatus{{URL: "b", Connected: true, LatencyMs: 12}, {URL: "a", Connected: true}, {URL: "c", Error: "refused"}}
	got := withRelayStates(had, now)
	want := []kongproto.IrohRelayStatus{{URL: "a", Connected: true}, {URL: "b", Connected: true, LatencyMs: 12}, {URL: "c", Error: "refused"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	if had[1].Connected {
		t.Fatal("the states before were changed in place")
	}
}
