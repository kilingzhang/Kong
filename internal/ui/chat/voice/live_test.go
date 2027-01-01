package voice

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"kong/internal/mobilevoice"
)

// liveEars is a microphone that hears what the test says.
type liveEars struct {
	fakeEars
	asks, denies bool
	broken       error

	mu       sync.Mutex
	say      func(mobilevoice.Heard)
	finished bool
	closed   bool
}

func (e *liveEars) SpeechAuthorized() (bool, error) { return !e.asks, nil }
func (e *liveEars) RequestSpeechPermission(context.Context) (bool, error) {
	return !e.denies, nil
}

func (e *liveEars) Listen(_ string, _ []string, _ bool, on func(mobilevoice.Heard)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.say = on
	return e.broken
}

func (e *liveEars) FinishListening() error {
	e.mu.Lock()
	e.finished = true
	say := e.say
	e.mu.Unlock()
	say(mobilevoice.Heard{Words: "run the tests", Done: true})
	return nil
}

func (e *liveEars) Close() error {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	return nil
}

func (e *liveEars) is(check func() bool) func() bool {
	return func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return check()
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

// news collects what a time of listening tells.
type news struct {
	mu  sync.Mutex
	all []LiveUpdate
}

func (n *news) add(up LiveUpdate) {
	n.mu.Lock()
	n.all = append(n.all, up)
	n.mu.Unlock()
}

func (n *news) got() []LiveUpdate {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.all)
}

func listen(ears *liveEars, wait <-chan struct{}) (*Live, *news) {
	c := New(&fakeHost{})
	c.DictationServiceFactory = func() (mobilevoice.Service, error) {
		if wait != nil {
			<-wait
		}
		return ears, nil
	}
	n := &news{}
	return c.Listen(n.add), n
}

func TestWordsShowWhileTheyAreSaid(t *testing.T) {
	ears := &liveEars{asks: true}
	l, n := listen(ears, nil)
	eventually(t, "listening", ears.is(func() bool { return ears.say != nil }))
	ears.say(mobilevoice.Heard{Words: "run the", Level: 0.5})
	l.Finish()
	want := []LiveUpdate{{Words: "run the", Level: 0.5}, {Words: "run the tests", Done: true}}
	if got := n.got(); !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	eventually(t, "the microphone is given back", ears.is(func() bool { return ears.closed }))
	ears.say(mobilevoice.Heard{Words: "more"})
	if got := n.got(); len(got) != 2 {
		t.Fatalf("news after the end: %+v", got)
	}
}

func TestCancelledListeningSaysNothingMore(t *testing.T) {
	ears := &liveEars{}
	l, n := listen(ears, nil)
	eventually(t, "listening", ears.is(func() bool { return ears.say != nil }))
	l.Cancel()
	ears.say(mobilevoice.Heard{Words: "too late", Done: true})
	eventually(t, "the microphone is given back", ears.is(func() bool { return ears.closed }))
	if got := n.got(); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

// The user may be done before the microphone is even on. Then it never goes on.
func TestListeningThatEndsBeforeItBegan(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(*Live)
		want []LiveUpdate
	}{
		"finished":  {(*Live).Finish, []LiveUpdate{{Done: true}}},
		"cancelled": {(*Live).Cancel, nil},
	} {
		t.Run(name, func(t *testing.T) {
			ears, wait := &liveEars{}, make(chan struct{})
			l, n := listen(ears, wait)
			c.end(l)
			close(wait)
			eventually(t, "the microphone is given back", ears.is(func() bool { return ears.closed }))
			eventually(t, "the news", func() bool { return len(n.got()) == len(c.want) })
			if ears.is(func() bool { return ears.say != nil })() || !slices.Equal(n.got(), c.want) {
				t.Fatalf("got %+v", n.got())
			}
		})
	}
}

func TestListeningTellsWhyItCannot(t *testing.T) {
	for name, c := range map[string]struct {
		ears *liveEars
		want ErrorCode
	}{
		"no speech recognition": {&liveEars{fakeEars: fakeEars{unavailable: true}}, ErrUnavailable},
		"the user refused":      {&liveEars{asks: true, denies: true}, ErrSpeechDenied},
		"the microphone broke":  {&liveEars{broken: errors.New("busy")}, ErrStartFailed},
	} {
		t.Run(name, func(t *testing.T) {
			_, n := listen(c.ears, nil)
			eventually(t, "the reason", func() bool { return len(n.got()) == 1 })
			if got := n.got()[0]; got.Error != c.want {
				t.Fatalf("got %+v", got)
			}
			eventually(t, "the microphone is given back", c.ears.is(func() bool { return c.ears.closed }))
		})
	}
	ears := &liveEars{}
	_, n := listen(ears, nil)
	eventually(t, "listening", ears.is(func() bool { return ears.say != nil }))
	ears.say(mobilevoice.Heard{Words: "run", Error: "interrupted"})
	if got := n.got(); len(got) != 1 || got[0].Error != ErrTranscriptionFailed || got[0].Words != "run" {
		t.Fatalf("got %+v", got)
	}
}
