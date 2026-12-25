package kongproto

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

func TestTurnsComeInOrderPerThing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var turns Turns
		pass, err := turns.Take(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		var order []int
		for i := range 5 {
			go func() {
				pass, err := turns.Take(t.Context(), "a")
				if err != nil {
					t.Error(err)
					return
				}
				order = append(order, i)
				pass()
			}()
			synctest.Wait()
		}
		gaveUp := make(chan error)
		ctx, giveUp := context.WithCancel(t.Context())
		go func() {
			_, err := turns.Take(ctx, "a")
			gaveUp <- err
		}()
		synctest.Wait()

		// Work on another thing waits for none of them.
		other, err := turns.Take(t.Context(), "b")
		if err != nil {
			t.Fatal(err)
		}
		other()

		giveUp()
		if err := <-gaveUp; !errors.Is(err, context.Canceled) {
			t.Fatalf("one that gave up: %v", err)
		}
		if len(order) > 0 {
			t.Fatalf("%v had a turn too early", order)
		}
		pass()
		synctest.Wait()
		if !slices.Equal(order, []int{0, 1, 2, 3, 4}) {
			t.Fatalf("turns came as %v", order)
		}
		if len(turns.lines) != 0 {
			t.Fatalf("%d lines left", len(turns.lines))
		}
	})
}
