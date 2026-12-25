// Package silence ends work that has gone quiet. How long a download or a
// streamed answer takes depends on its size and the line, so a limit on the
// whole of it cuts off slow work that is going well. What tells a dead one
// apart is that nothing arrives any more.
package silence

import (
	"context"
	"fmt"
	"io"
	"time"
)

// Error is the cause of a context that Watch ended.
type Error struct{ Limit time.Duration }

func (e Error) Error() string { return fmt.Sprintf("nothing arrived for %v", e.Limit) }

// Watch returns a context that ends once heard has not been called for limit.
// stop releases it.
func Watch(parent context.Context, limit time.Duration) (ctx context.Context, heard func(), stop context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	timer := time.AfterFunc(limit, func() { cancel(Error{limit}) })
	return ctx, func() { timer.Reset(limit) }, func() {
		timer.Stop()
		cancel(context.Canceled)
	}
}

// Ended reports whether ctx, from Watch, ended because of silence, and as
// which error.
func Ended(ctx context.Context) (Error, bool) {
	err, ok := context.Cause(ctx).(Error)
	return err, ok
}

// Reader calls heard for every piece read from r.
func Reader(r io.Reader, heard func()) io.Reader { return &reader{r, heard} }

type reader struct {
	io.Reader
	heard func()
}

func (r *reader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.heard()
	}
	return n, err
}
