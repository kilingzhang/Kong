//go:build !ios && !android

package wsfs

import (
	"errors"
	"sync"

	"github.com/fsnotify/fsnotify"
)

// maxQueuedEvents bounds the reports of the system that wait to be handled. What
// comes on top is lost, which the runner is told.
const maxQueuedEvents = 50000

// eventQueue takes the reports of the system at once and keeps them until they
// are handled. Handling one adds and removes watches, which on Windows only the
// thread that sends the reports can do: when that one waited for a report to be
// taken meanwhile, both waited for good, and nothing was reported any more.
type eventQueue struct {
	mu     sync.Mutex
	events []fsnotify.Event
	// lost is set when reports were dropped, and troubled when a watch
	// failed, so that something may have gone unreported.
	lost, troubled bool
	// ready holds a token while there is something to take.
	ready chan struct{}
	marks []chan struct{}
	// ended is set when ready is closed.
	ended bool
}

func newEventQueue() *eventQueue { return &eventQueue{ready: make(chan struct{}, 1)} }

// fill moves everything the watcher sends into the queue, until it is closed.
func (q *eventQueue) fill(w *fsnotify.Watcher) {
	defer q.end()
	events, errs := w.Events, w.Errors
	for events != nil || errs != nil {
		select {
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			q.add(ev)
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			q.fail(err)
		}
	}
}

func (q *eventQueue) add(ev fsnotify.Event) {
	q.mu.Lock()
	if len(q.events) >= maxQueuedEvents {
		q.lost = true
	} else {
		q.events = append(q.events, ev)
	}
	q.mu.Unlock()
	q.wake()
}

func (q *eventQueue) fail(err error) {
	q.mu.Lock()
	if errors.Is(err, fsnotify.ErrEventOverflow) {
		q.lost = true
	} else {
		q.troubled = true
	}
	q.mu.Unlock()
	q.wake()
}

// mark returns a channel that is closed once everything that is in the queue now
// was handled.
func (q *eventQueue) mark() <-chan struct{} {
	mark := make(chan struct{})
	q.mu.Lock()
	q.marks = append(q.marks, mark)
	q.mu.Unlock()
	q.wake()
	return mark
}

// takeMarks comes before take, so that nothing a mark stands for is left behind.
func (q *eventQueue) takeMarks() []chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	marks := q.marks
	q.marks = nil
	return marks
}

func (q *eventQueue) wake() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.ended {
		return
	}
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// end says that nothing more comes. What comes all the same is not waited for.
func (q *eventQueue) end() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ended = true
	close(q.ready)
}

func (q *eventQueue) take() (events []fsnotify.Event, lost, troubled bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	events, lost, troubled = q.events, q.lost, q.troubled
	q.events, q.lost, q.troubled = nil, false, false
	return events, lost, troubled
}
