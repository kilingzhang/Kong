//go:build !ios && !android

package agentsvc

import (
	"testing"
	"time"
)

func TestWorkMayBeginWhileSomebodyWaitsForTheRest(t *testing.T) {
	const moment = 100 * time.Microsecond
	var w workCount
	for range 1000 {
		w.Add(1)
		waited := make(chan struct{})
		go func() {
			w.Wait()
			close(waited)
		}()
		time.Sleep(moment) // Now it waits.
		w.Done()
		w.Go(func() { time.Sleep(moment) })
		<-waited
	}
	w.Wait()
}

func TestWaitEndsWithTheLastWork(t *testing.T) {
	var w workCount
	w.Wait() // Nothing has begun.

	first, second := make(chan struct{}), make(chan struct{})
	w.Go(func() { <-first })
	w.Go(func() { <-second })
	waited := make(chan struct{})
	for range 2 {
		go func() {
			w.Wait()
			waited <- struct{}{}
		}()
	}
	close(first)
	select {
	case <-waited:
		t.Fatal("a wait ended while work was going on")
	case <-time.After(20 * time.Millisecond):
	}
	close(second)
	for range 2 {
		select {
		case <-waited:
		case <-time.After(5 * time.Second):
			t.Fatal("a wait went on after the last work had ended")
		}
	}
}
