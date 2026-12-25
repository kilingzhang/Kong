package agentchat

import (
	"context"
	"time"

	"kong/internal/kongrpc"
)

const (
	// askAgainAfter is how long after a failed request a computer is asked
	// again. Each further failure waits twice as long as the one before.
	askAgainAfter = 5 * time.Second
	askAgainMost  = 5 * time.Minute
)

// unanswered is for what a computer has to say and did not: asked with every
// frame, one that refuses would be asked as fast as its answers travel; asked
// only after a reconnect, what it keeps would be missing until then.
type unanswered struct {
	failures int
	waiting  bool
}

// failed has ask run on the main thread in a while.
func (u *unanswered) failed(post func(func()), feature string, ask func()) {
	u.failures++
	u.waiting = true
	n := u.failures
	kongrpc.Schedule(kongrpc.Job{
		Feature: feature,
		Every:   min(askAgainAfter<<min(n-1, 10), askAgainMost),
		Run: func(context.Context) error {
			post(func() {
				if u.waiting && u.failures == n {
					u.waiting = false
					ask()
				}
			})
			return kongrpc.ErrJobDone
		},
	})
}

// answered ends the waiting: the computer was heard.
func (u *unanswered) answered() { *u = unanswered{} }
