package kongproto

import (
	"context"
	"sync"
)

// Turns lets work on the same thing run one after another, in the order it was
// asked for, while work on different things waits for nothing. The zero value
// is ready to use.
type Turns struct {
	mu    sync.Mutex
	lines map[string]*turnLine
}

type turnLine struct {
	free  chan struct{} // holds a token while nobody has the turn
	users int           // who has the turn or waits for it
}

// Take waits for the turn to work on thing. pass gives it to the next in line.
func (t *Turns) Take(ctx context.Context, thing string) (pass func(), err error) {
	t.mu.Lock()
	line := t.lines[thing]
	if line == nil {
		line = &turnLine{free: make(chan struct{}, 1)}
		line.free <- struct{}{}
		if t.lines == nil {
			t.lines = make(map[string]*turnLine)
		}
		t.lines[thing] = line
	}
	line.users++
	t.mu.Unlock()
	leave := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if line.users--; line.users == 0 {
			delete(t.lines, thing)
		}
	}
	select {
	case <-line.free:
		return func() {
			line.free <- struct{}{}
			leave()
		}, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}
