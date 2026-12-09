// Package meshjournal keeps a device's link and request journals: the
// evidence that attributes a stall to a device pair, a path and a method.
// Both are bounded rings in memory, always on, metadata only.
package meshjournal

import (
	"sync"
	"time"

	"kong/internal/kongproto"
)

// Journal holds the most recent link events and request records of one
// device. The zero value is not usable; use New.
type Journal struct {
	mu       sync.Mutex
	links    ring[kongproto.LinkJournalEntry]
	requests ring[kongproto.RequestJournalEntry]
	changed  chan struct{}
}

// New returns a journal that keeps the last n link events and the last n
// request records.
func New(n int) *Journal {
	return &Journal{
		links:    ring[kongproto.LinkJournalEntry]{max: n},
		requests: ring[kongproto.RequestJournalEntry]{max: n},
		changed:  make(chan struct{}),
	}
}

// AddLink records a link event. The same event and reason for the same
// device as the newest entry folds into it, so a device that stays off
// does not push everything else out with its failed redials.
func (j *Journal) AddLink(e kongproto.LinkJournalEntry) {
	if e.AtMs == 0 {
		e.AtMs = time.Now().UnixMilli()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if last := j.links.newest(); last != nil && last.Device == e.Device && last.Event == e.Event && last.Reason == e.Reason && last.Path == e.Path {
		if last.Count == 0 {
			last.Count = 1
		}
		last.Count++
		last.LastAtMs = e.AtMs
		last.State, last.RTTMs, last.LossPermille, last.Move, last.PausedMs = e.State, e.RTTMs, e.LossPermille, e.Move, e.PausedMs
	} else {
		j.links.push(e)
	}
	j.notifyLocked()
}

// AddRequest records a failed or slow request.
func (j *Journal) AddRequest(e kongproto.RequestJournalEntry) {
	if e.AtMs == 0 {
		e.AtMs = time.Now().UnixMilli()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.requests.push(e)
	j.notifyLocked()
}

// Snapshot returns both journals, oldest first.
func (j *Journal) Snapshot() ([]kongproto.LinkJournalEntry, []kongproto.RequestJournalEntry) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.links.items(), j.requests.items()
}

// Changed returns a channel that is closed at the next entry.
func (j *Journal) Changed() <-chan struct{} {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.changed
}

func (j *Journal) notifyLocked() {
	close(j.changed)
	j.changed = make(chan struct{})
}

// SlowRequest reports whether a request that succeeded belongs in the
// request journal: longer than 2 s, or longer than half its deadline.
func SlowRequest(took, deadline time.Duration) bool {
	return took > 2*time.Second || (deadline > 0 && took > deadline/2)
}

// ring keeps the last max items.
type ring[T any] struct {
	max   int
	buf   []T
	start int
}

func (r *ring[T]) push(v T) {
	if r.max <= 0 {
		return
	}
	if len(r.buf) < r.max {
		r.buf = append(r.buf, v)
		return
	}
	r.buf[r.start] = v
	r.start = (r.start + 1) % r.max
}

func (r *ring[T]) newest() *T {
	if len(r.buf) == 0 {
		return nil
	}
	i := len(r.buf) - 1
	if len(r.buf) == r.max {
		i = (r.start + r.max - 1) % r.max
	}
	return &r.buf[i]
}

func (r *ring[T]) items() []T {
	out := make([]T, 0, len(r.buf))
	out = append(out, r.buf[r.start:]...)
	return append(out, r.buf[:r.start]...)
}
