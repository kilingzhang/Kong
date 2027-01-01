//go:build (darwin || windows || linux) && !ios && !android

package remotehostsvc

import (
	"context"
	"sync"
	"time"
)

// presenceSlack is how close to Kong's own input the system's last input may be
// and still be that one.
const presenceSlack = 700 * time.Millisecond

// presence tells the person at the computer from Kong. The system knows only
// when the last input came, and what Kong sends for a viewer may count as such.
type presence struct {
	mu sync.Mutex
	// since is when Kong began to look. Before the first sign of a person it
	// stands for one, so that a screen is never taken for unused too early.
	since  time.Time
	person time.Time
	kong   time.Time
}

// saw takes in that the last input came at last.
func (p *presence) saw(last time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if last.After(p.person) && (p.kong.IsZero() || last.Before(p.kong.Add(-presenceSlack)) || last.After(p.kong.Add(presenceSlack))) {
		p.person = last
	}
}

// begins reports whether Kong's input starts after a pause, when the system's
// last input can still tell of a person.
func (p *presence) begins(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return now.Sub(p.kong) > presenceSlack
}

func (p *presence) sent(now time.Time) {
	p.mu.Lock()
	p.kong = now
	p.mu.Unlock()
}

func (p *presence) unusedFor(now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	last := p.person
	if last.IsZero() {
		last = p.since
	}
	return max(0, now.Sub(last))
}

func (b *backend) look(ctx context.Context) error {
	idle, err := b.service.IdleSeconds(ctx)
	if err != nil {
		return err
	}
	b.presence.saw(time.Now().Add(-time.Duration(idle * float64(time.Second))))
	return nil
}

// asKong runs what sends input, and remembers that it was no person.
func (b *backend) asKong(ctx context.Context, send func() error) error {
	if b.presence.begins(time.Now()) {
		_ = b.look(ctx) // a computer that cannot tell still takes input
	}
	err := send()
	b.presence.sent(time.Now())
	return backendError(err)
}

// UnusedFor is how long nobody at the computer has touched its keyboard or
// pointer.
func (b *backend) UnusedFor(ctx context.Context) (time.Duration, error) {
	if err := b.look(ctx); err != nil {
		return 0, backendError(err)
	}
	return b.presence.unusedFor(time.Now()), nil
}
