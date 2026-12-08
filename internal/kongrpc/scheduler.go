package kongrpc

import (
	"context"
	"errors"
	"math/rand/v2"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
)

// Every repeating call runs on the scheduler: it owns the interval and its
// jitter, the backoff after a failed round, and pausing a job while it is
// not ready (its device's link is down, or nobody can see the result).
// Feature code never runs a timer or loop of its own around calls.

// ErrJobDone ends a scheduled job when its Run returns it.
var ErrJobDone = errors.New("kongrpc: job done")

const (
	// jobJitter spreads rounds by up to this fraction of the interval either
	// way, so jobs started together do not stay in step.
	jobJitter = 0.1
	// jobMaxBackoff caps the backoff after failed rounds; a job with a
	// longer interval keeps its interval.
	jobMaxBackoff = 5 * time.Minute
)

// Job is one repeating call.
type Job struct {
	// Feature names the calling feature: its calls carry it, and a
	// flood_detected alarm reports it.
	Feature string
	// Every is the time between rounds.
	Every time.Duration
	// Now runs the first round at once instead of after Every.
	Now bool
	// Until ends the job at this time; zero runs it until stopped.
	Until time.Time
	// Ready reports whether a round may run now: the link to the device is
	// up and the surface that shows the result is visible. A round that is
	// not ready waits for the next tick or a Kick, without backing off. Nil
	// is always ready.
	Ready func() bool
	// Run makes one round. ErrJobDone ends the job; any other error backs
	// the next round off, and an overloaded error waits at least as long as
	// it asks.
	Run func(ctx context.Context) error
}

// Scheduler runs repeating calls. The zero value is ready to use.
type Scheduler struct {
	mu   sync.Mutex
	jobs map[*Scheduled]struct{}
}

// Scheduled is a job on the scheduler.
type Scheduled struct {
	s    *Scheduler
	job  Job
	kick chan struct{}
	stop context.CancelFunc
	done chan struct{}

	mu       sync.Mutex
	failures int
	lastRun  time.Time
}

// JobInfo describes a scheduled job, for diagnostics.
type JobInfo struct {
	Feature  string
	Every    time.Duration
	Failures int
	LastRun  time.Time
}

var sharedScheduler Scheduler

// Schedule runs job on the process's scheduler.
func Schedule(job Job) *Scheduled { return sharedScheduler.Schedule(job) }

// ScheduledJobs describes the jobs on the process's scheduler.
func ScheduledJobs() []JobInfo { return sharedScheduler.Jobs() }

// Schedule starts job. It panics on a job without Run or interval, which is
// a programming error.
func (s *Scheduler) Schedule(job Job) *Scheduled {
	if job.Run == nil || job.Every <= 0 {
		panic("kongrpc: a scheduled job needs Run and Every")
	}
	ctx, cancel := context.WithCancel(context.Background())
	j := &Scheduled{s: s, job: job, kick: make(chan struct{}, 1), stop: cancel, done: make(chan struct{})}
	s.mu.Lock()
	if s.jobs == nil {
		s.jobs = make(map[*Scheduled]struct{})
	}
	s.jobs[j] = struct{}{}
	s.mu.Unlock()
	go j.loop(WithFeature(ctx, job.Feature))
	return j
}

// Jobs describes the scheduled jobs, by feature.
func (s *Scheduler) Jobs() []JobInfo {
	s.mu.Lock()
	out := make([]JobInfo, 0, len(s.jobs))
	for j := range s.jobs {
		j.mu.Lock()
		out = append(out, JobInfo{Feature: j.job.Feature, Every: j.job.Every, Failures: j.failures, LastRun: j.lastRun})
		j.mu.Unlock()
	}
	s.mu.Unlock()
	sort.Slice(out, func(a, b int) bool { return out[a].Feature < out[b].Feature })
	return out
}

// Stop ends the job; a round in flight sees its context end. It is safe to
// call more than once and on nil.
func (j *Scheduled) Stop() {
	if j != nil {
		j.stop()
	}
}

// Kick runs a round now, if the job is ready, instead of at its next tick.
func (j *Scheduled) Kick() {
	if j == nil {
		return
	}
	select {
	case j.kick <- struct{}{}:
	default:
	}
}

// Done is closed once the job has ended.
func (j *Scheduled) Done() <-chan struct{} { return j.done }

func (j *Scheduled) loop(ctx context.Context) {
	defer func() {
		j.s.mu.Lock()
		delete(j.s.jobs, j)
		j.s.mu.Unlock()
		j.stop()
		close(j.done)
	}()
	delay := time.Duration(0)
	if !j.job.Now {
		delay = jittered(j.job.Every)
	}
	for {
		if !j.job.Until.IsZero() {
			left := time.Until(j.job.Until)
			if left <= 0 {
				return
			}
			delay = min(delay, left)
		}
		if delay > 0 {
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-j.kick:
				t.Stop()
			case <-t.C:
			}
		}
		if ctx.Err() != nil || (!j.job.Until.IsZero() && !time.Now().Before(j.job.Until)) {
			return
		}
		if j.job.Ready != nil && !j.job.Ready() {
			delay = jittered(j.job.Every)
			continue
		}
		err := j.job.Run(ctx)
		if errors.Is(err, ErrJobDone) || ctx.Err() != nil {
			return
		}
		j.mu.Lock()
		j.lastRun = time.Now()
		if err == nil {
			j.failures = 0
		} else {
			j.failures++
		}
		failures := j.failures
		j.mu.Unlock()
		delay = nextDelay(j.job.Every, failures, err)
	}
}

// nextDelay is the wait before the next round after failures failed rounds
// in a row, the last ending in err.
func nextDelay(every time.Duration, failures int, err error) time.Duration {
	d := every
	if failures > 0 {
		limit := max(every, jobMaxBackoff)
		for i := 0; i < failures && d < limit; i++ {
			d *= 2
		}
		d = min(d, limit)
	}
	d = jittered(d)
	if apiErr, ok := kongproto.AsAPIError(err); ok && apiErr.Code == kongproto.ErrCodeOverloaded {
		d = max(d, time.Duration(apiErr.RetryAfterMs)*time.Millisecond)
	}
	return d
}

func jittered(d time.Duration) time.Duration {
	spread := float64(d) * jobJitter
	return d + time.Duration((rand.Float64()*2-1)*spread)
}

// PollUntil waits for a condition by running check on the scheduler every
// interval, first at once, until check reports done, ctx ends, or limit
// passes. It reports whether check reported done. A failed check counts as
// not done and backs the next one off.
func PollUntil(ctx context.Context, feature string, every, limit time.Duration, check func(ctx context.Context) (bool, error)) bool {
	var done atomic.Bool
	j := Schedule(Job{
		Feature: feature,
		Every:   every,
		Now:     true,
		Until:   time.Now().Add(limit),
		Run: func(jctx context.Context) error {
			rctx, cancel := context.WithCancel(jctx)
			stop := context.AfterFunc(ctx, cancel)
			defer func() { stop(); cancel() }()
			ok, err := check(rctx)
			if ok {
				done.Store(true)
				return ErrJobDone
			}
			return err
		},
	})
	select {
	case <-j.Done():
	case <-ctx.Done():
		j.Stop()
		<-j.Done()
	}
	return done.Load()
}
