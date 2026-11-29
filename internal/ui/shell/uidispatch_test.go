package shell

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUIDispatchFIFOOrderAndBatchCoalescing(t *testing.T) {
	t.Parallel()
	fh := newFakeHost()
	fh.runtimeReady = true
	ctl := New(fh)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var batchCalls atomic.Int32
	ctl.Dispatch.RunOnMainHook = func(fn func()) {
		if batchCalls.Add(1) == 1 {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
		}
		fn()
	}

	var mu sync.Mutex
	var got []int
	done := make(chan struct{})
	ctl.PostHubUIUpdate(func() {
		mu.Lock()
		got = append(got, 0)
		mu.Unlock()
	})
	<-entered
	for i := 1; i < 8; i++ {
		idx := i
		ctl.PostHubUIUpdate(func() {
			mu.Lock()
			got = append(got, idx)
			if len(got) == 8 {
				close(done)
			}
			mu.Unlock()
		})
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("queued UI updates did not drain")
	}
	want := []int{0, 1, 2, 3, 4, 5, 6, 7}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got, want) {
		t.Fatalf("FIFO order mismatch: got=%v want=%v", got, want)
	}

	ctl.WithUIUpdateBatch(func() {
		if !ctl.Dispatch.DeferInvalidate() || !ctl.Dispatch.DeferTraySync() {
			t.Fatal("expected DeferInvalidate/DeferTraySync true during batch")
		}
	})
	if ctl.Dispatch.DeferInvalidate() || ctl.Dispatch.DeferTraySync() {
		t.Fatal("expected Defer* false outside batch")
	}
}

func TestActionBlockedToastSetsTitleAndReason(t *testing.T) {
	t.Parallel()
	fh := newFakeHost()
	ctl := New(fh)
	ctl.ActionBlockedToast("", "blocked-reason")
	if len(ctl.Toasts.Pending) != 1 || ctl.Toasts.Pending[0].Title != "blocked-reason" || ctl.Toasts.Pending[0].Description != "" {
		t.Fatalf("unexpected blocked toast without title: %+v", ctl.Toasts.Pending)
	}
	ctl.ActionBlockedToast("Action", "")
	if len(ctl.Toasts.Pending) != 1 {
		t.Fatal("empty reason must not queue blocked toast")
	}
}
