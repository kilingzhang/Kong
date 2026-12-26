package usage

import (
	"context"
	"testing"

	"kong/internal/ui/kit"
)

func TestOpeningQuotaAlwaysReadsProvidersLive(t *testing.T) {
	h := newFakeHost()
	h.prefs.Metric = "limits"
	u := New(h)
	var refreshed []bool
	h.rpcHandler = func(_ context.Context, _, method string, params, _ any) error {
		if method == "usage.limits" {
			refreshed = append(refreshed, params.(map[string]bool)["refresh"])
		}
		return nil
	}

	// Reopening inside the automatic cooldown still reads again.
	u.OpenModal()
	u.Close()
	u.OpenModal()
	if len(refreshed) != 2 || !refreshed[0] || !refreshed[1] {
		t.Fatalf("refresh flags per open = %v, want [true true]", refreshed)
	}
	if u.Refreshing {
		t.Fatal("Refreshing stayed set after both reads finished")
	}

	// A live read still in flight answers a second open.
	pending := &deferredHost{fakeHost: newFakeHost()}
	pending.prefs.Metric = "limits"
	u = New(pending)
	u.OpenModal()
	u.Close()
	u.OpenModal()
	if len(pending.queued) != 2 || !u.Refreshing { // the other one looks for a Magpie
		t.Fatalf("queued reads = %d refreshing = %v, want one read in flight", len(pending.queued), u.Refreshing)
	}
	pending.queued[0]()
	if u.Refreshing || u.HostData.LimitsLoading[kit.LocalServerID] {
		t.Fatal("finished read left the host marked as loading")
	}
}

type deferredHost struct {
	*fakeHost
	queued []func()
}

func (h *deferredHost) RunAsync(fn func()) { h.queued = append(h.queued, fn) }
