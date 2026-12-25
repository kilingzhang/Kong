//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// quietLink stands in for a browser that does all it is asked and reports
// nothing.
type quietLink struct {
	link
	done chan struct{}
}

func (l *quietLink) send(string, string, any) func(context.Context, any) error {
	return func(context.Context, any) error { return nil }
}

func (l *quietLink) closed() <-chan struct{} { return l.done }

// watchedScreen returns a screen, and how its page shows a picture.
func watchedScreen() (*Screen, func(picture string)) {
	s := New(Options{}).Screen("chat")
	ready := make(chan struct{})
	close(ready)
	page := &tab{p: &process{link: &quietLink{done: make(chan struct{})}}, ready: ready}
	s.active = page
	return s, func(picture string) {
		raw, _ := json.Marshal(map[string]any{"data": base64.StdEncoding.EncodeToString([]byte(picture)), "sessionId": 1})
		s.view.frame(page, raw)
		synctest.Wait()
	}
}

// ask asks for a picture and hands the answer on.
func ask(t *testing.T, s *Screen, q Watch) <-chan Frame {
	out := make(chan Frame, 1)
	go func() {
		f, err := s.Frame(t.Context(), q)
		if err != nil {
			t.Error(err)
		}
		out <- f
	}()
	synctest.Wait()
	return out
}

func answered(c <-chan Frame) bool { return len(c) > 0 }

func TestEachAnswerToAWatcherBringsSomethingNew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, show := watchedScreen()
		q := Watch{Who: "a", Wait: 4 * time.Second}
		asked := []<-chan Frame{ask(t, s, q), ask(t, s, q), ask(t, s, q)}
		var got []string
		take := func() Frame {
			t.Helper()
			for i, c := range asked {
				if answered(c) {
					asked = slices.Delete(asked, i, i+1)
					f := <-c
					got = append(got, fmt.Sprintf("%d %s", f.Turn, f.JPEG))
					return f
				}
			}
			t.Fatal("nobody was answered")
			return Frame{}
		}
		time.Sleep(time.Second)
		show("one")
		if f := take(); f.Held != time.Second || f.Seq != 1 {
			t.Fatalf("the first answer: %+v", f)
		}
		show("two")
		take()
		s.view.pointed(point{x: 3, y: 4}, 1)
		synctest.Wait()
		take()
		if want := []string{"1 one", "2 two", "3 "}; !slices.Equal(got, want) {
			t.Fatalf("answers = %q, want %q", got, want)
		}
		// Whoever looks for the first time sees the page at once.
		for _, q := range []Watch{{Who: "b", Wait: time.Second}, {Wait: time.Second}} {
			if c := ask(t, s, q); !answered(c) || string((<-c).JPEG) != "two" {
				t.Errorf("%q waits for a picture that is there", q.Who)
			}
		}
		// The next picture goes to the one who has not seen it, not to all.
		q.After = 2
		asked = []<-chan Frame{ask(t, s, q), ask(t, s, q)}
		show("three")
		if first, second := answered(asked[0]), answered(asked[1]); first == second {
			t.Fatalf("one picture answered %v and %v", first, second)
		}
		time.Sleep(4 * time.Second) // so the other one ends
	})
}

func TestAQuietPageIsSentOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, show := watchedScreen()
		q := Watch{Who: "a", Wait: 4 * time.Second}
		first, second := ask(t, s, q), ask(t, s, q)
		show("one")
		if !answered(first) {
			first, second = second, first
		}
		<-first
		q.After = 1 // it arrived
		third := ask(t, s, q)
		for _, c := range []<-chan Frame{second, third} {
			if f := <-c; f.JPEG != nil || f.Seq != 1 {
				t.Errorf("a page that did not change was sent again: %+v", f)
			}
		}
	})
}

func TestALostPictureIsSentAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, show := watchedScreen()
		q := Watch{Who: "a", Wait: 4 * time.Second}
		first := ask(t, s, q)
		show("one")
		<-first // and it never gets there
		if f := <-ask(t, s, q); string(f.JPEG) != "one" || f.Seq != 1 {
			t.Fatalf("the page stays out of date there: %+v", f)
		}
	})
}

func TestABrowserThatStartedAgainCountsAnew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, show := watchedScreen()
		first := ask(t, s, Watch{Who: "a", Wait: time.Second})
		show("one")
		<-first
		for _, who := range []string{"", "b"} {
			if c := ask(t, s, Watch{Who: who, After: 500, Wait: time.Second}); !answered(c) || string((<-c).JPEG) != "one" {
				t.Errorf("%q waits although it has a picture of the browser before", who)
			}
		}
	})
}

func TestStepsAreDoneInTheirOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Options{}).Screen("chat")
		var mu sync.Mutex
		var did []uint64
		results := map[uint64]error{}
		step := func(series string, turn uint64, takes time.Duration, err error) {
			go func() {
				got := s.InTurn(t.Context(), series, turn, func() error {
					time.Sleep(takes)
					did = append(did, turn)
					return err
				})
				mu.Lock()
				results[turn] = got
				mu.Unlock()
			}()
			synctest.Wait()
		}
		step("a", 3, 0, nil)
		step("a", 2, 0, nil)
		step("a", 1, 20*time.Second, nil) // the others wait for as long as it takes
		time.Sleep(21 * time.Second)
		synctest.Wait()
		if !slices.Equal(did, []uint64{1, 2, 3}) || results[1] != nil || results[2] != nil || results[3] != nil {
			t.Fatalf("did %v, %v", did, results)
		}
		// What comes after a step that did not work would land somewhere else.
		did = nil
		step("b", 2, 0, nil)
		step("b", 1, 0, errors.New("no"))
		step("b", 3, 0, nil)
		if !slices.Equal(did, []uint64{1}) || results[1] == nil || results[2] == nil || results[3] == nil {
			t.Fatalf("did %v, %v", did, results)
		}
		// One that never arrives does not hold the rest up for long.
		did = nil
		step("c", 2, 0, nil)
		time.Sleep(stepWait)
		synctest.Wait()
		if len(did) != 0 || results[2] == nil {
			t.Fatalf("did %v, %v", did, results)
		}
	})
}
