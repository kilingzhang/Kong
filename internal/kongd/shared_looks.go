package kongd

import (
	"context"
	"sync"
)

// sharedLooks lets callers that ask for the same thing at the same time share
// one look at it: several devices show the same project, and a look at a large
// one keeps its computer busy. An answer is never older than the question:
// whoever asks while a look runs waits for the next one, together with all
// others who ask until that one begins.
type sharedLooks[T any] struct {
	mu     sync.Mutex
	newest map[string]*sharedLook[T]
}

type sharedLook[T any] struct {
	closed  bool // no longer open to callers: it began, or nobody waits for it
	waiting int
	stop    context.CancelFunc
	done    chan struct{}
	value   T
	err     error
}

// get returns the value of a look that begins after the call. The look ends
// early once nobody waits for it.
func (s *sharedLooks[T]) get(ctx context.Context, key string, look func(context.Context) (T, error)) (T, error) {
	s.mu.Lock()
	next := s.newest[key]
	if next == nil || next.closed {
		next = s.lookAfter(next, key, look)
	}
	next.waiting++
	s.mu.Unlock()

	select {
	case <-next.done:
		return next.value, next.err
	case <-ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if next.waiting--; next.waiting == 0 {
		next.closed = true
		next.stop()
	}
	var none T
	return none, ctx.Err()
}

// lookAfter starts a look as soon as the one before it is done. The caller
// holds the lock.
func (s *sharedLooks[T]) lookAfter(before *sharedLook[T], key string, look func(context.Context) (T, error)) *sharedLook[T] {
	ctx, stop := context.WithCancel(context.Background())
	next := &sharedLook[T]{stop: stop, done: make(chan struct{})}
	if s.newest == nil {
		s.newest = make(map[string]*sharedLook[T])
	}
	s.newest[key] = next
	go func() {
		defer stop()
		if before != nil {
			<-before.done
		}
		s.mu.Lock()
		next.closed = true
		s.mu.Unlock()
		next.value, next.err = look(ctx)
		s.mu.Lock()
		if s.newest[key] == next {
			delete(s.newest, key)
		}
		s.mu.Unlock()
		close(next.done)
	}()
	return next
}
