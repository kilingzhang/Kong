package kongd

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSharedLooks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var looks sharedLooks[string]
		began := 0
		look := func(ctx context.Context) (string, error) {
			began++
			n := began
			time.Sleep(time.Second)
			return fmt.Sprint("look ", n), ctx.Err()
		}
		var callers sync.WaitGroup
		ask := func(wait time.Duration, key, want string, wantErr error) {
			callers.Go(func() {
				time.Sleep(wait)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if got, err := looks.get(ctx, key, look); got != want || !errors.Is(err, wantErr) {
					t.Errorf("asked after %v for %s: got %q, %v, want %q", wait, key, got, err, want)
				}
			})
		}
		ask(0, "a", "look 1", nil)
		// These come while the first look runs. It may have passed what they
		// want to know, so they share the next one.
		ask(100*time.Millisecond, "a", "look 2", nil)
		ask(500*time.Millisecond, "a", "look 2", nil)
		// This one comes while the second look runs.
		ask(1500*time.Millisecond, "a", "look 3", nil)
		callers.Wait()
		if began != 3 {
			t.Fatalf("%d looks for four callers, want 3", began)
		}
		if len(looks.newest) != 0 {
			t.Fatalf("%d looks are kept after everyone has an answer", len(looks.newest))
		}
	})
}

func TestSharedLookEndsWhenNobodyWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var looks sharedLooks[int]
		var stopped atomic.Bool
		untilStopped := func(ctx context.Context) (int, error) {
			<-ctx.Done()
			stopped.Store(true)
			return 0, ctx.Err()
		}
		var callers sync.WaitGroup
		// Both ask while another look runs, so that they share the next one.
		callers.Go(func() {
			_, _ = looks.get(context.Background(), "a", func(context.Context) (int, error) {
				time.Sleep(time.Second / 2)
				return 0, nil
			})
		})
		synctest.Wait()
		for _, patience := range []time.Duration{time.Second, 3 * time.Second} {
			callers.Go(func() {
				ctx, cancel := context.WithTimeout(context.Background(), patience)
				defer cancel()
				if _, err := looks.get(ctx, "a", untilStopped); !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("a caller that gave up got %v", err)
				}
			})
		}
		time.Sleep(2 * time.Second)
		if stopped.Load() {
			t.Fatal("the look ended although one caller still waits")
		}
		callers.Wait()
		synctest.Wait()
		if !stopped.Load() {
			t.Fatal("the look went on although nobody waits")
		}
		// Whoever asks next gets a look of their own.
		got, err := looks.get(context.Background(), "a", func(context.Context) (int, error) { return 7, nil })
		if got != 7 || err != nil {
			t.Fatalf("got %d, %v after a look nobody waited for", got, err)
		}
	})
}
