package kongrpc

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestSchedulerRunsOnItsInterval(t *testing.T) {
	var s Scheduler
	var rounds atomic.Int32
	j := s.Schedule(Job{Feature: "test.interval", Every: 20 * time.Millisecond, Run: func(ctx context.Context) error {
		if FeatureFrom(ctx) != "test.interval" {
			t.Errorf("round context feature = %q", FeatureFrom(ctx))
		}
		rounds.Add(1)
		return nil
	}})
	time.Sleep(330 * time.Millisecond)
	j.Stop()
	<-j.Done()
	if n := rounds.Load(); n < 8 || n > 18 {
		t.Fatalf("%d rounds in 330ms at 20ms, want about 16", n)
	}
	if len(s.Jobs()) != 0 {
		t.Fatal("a stopped job is still listed")
	}
	j.Stop() // stopping twice is harmless
	var nilJob *Scheduled
	nilJob.Stop()
	nilJob.Kick()
}

func TestSchedulerJitterStaysWithinTenPercent(t *testing.T) {
	d := time.Second
	lo, hi := d, d
	for i := 0; i < 2000; i++ {
		j := jittered(d)
		lo, hi = min(lo, j), max(hi, j)
	}
	if lo < 900*time.Millisecond || hi > 1100*time.Millisecond {
		t.Fatalf("jitter spread %v..%v, want within 900ms..1.1s", lo, hi)
	}
	if hi-lo < 100*time.Millisecond {
		t.Fatalf("jitter spread %v..%v is too narrow to break lockstep", lo, hi)
	}
}

func TestSchedulerBackoff(t *testing.T) {
	every := 3 * time.Second
	within := func(got, want time.Duration) bool {
		return got >= want*9/10 && got <= want*11/10
	}
	if d := nextDelay(every, 0, nil); !within(d, every) {
		t.Fatalf("after a good round: %v, want about %v", d, every)
	}
	if d := nextDelay(every, 1, errors.New("x")); !within(d, 2*every) {
		t.Fatalf("after one failure: %v, want about %v", d, 2*every)
	}
	if d := nextDelay(every, 3, errors.New("x")); !within(d, 8*every) {
		t.Fatalf("after three failures: %v, want about %v", d, 8*every)
	}
	if d := nextDelay(every, 50, errors.New("x")); !within(d, jobMaxBackoff) {
		t.Fatalf("after many failures: %v, want about the %v cap", d, jobMaxBackoff)
	}
	if d := nextDelay(time.Hour, 3, errors.New("x")); !within(d, time.Hour) {
		t.Fatalf("an hourly job backed off to %v, want its interval", d)
	}
	overloaded := kongproto.ErrOverloaded("busy", 2*time.Minute)
	if d := nextDelay(every, 1, overloaded); d < 2*time.Minute {
		t.Fatalf("after overloaded asking 2m: %v", d)
	}
}

func TestSchedulerBacksOffAndRecovers(t *testing.T) {
	var s Scheduler
	var rounds atomic.Int32
	j := s.Schedule(Job{Feature: "test.backoff", Every: 20 * time.Millisecond, Now: true, Run: func(context.Context) error {
		rounds.Add(1)
		return errors.New("down")
	}})
	time.Sleep(330 * time.Millisecond)
	j.Stop()
	<-j.Done()
	// 0, ~40, ~120, ~280: about 4 rounds instead of 16.
	if n := rounds.Load(); n < 2 || n > 6 {
		t.Fatalf("%d failing rounds in 330ms, want about 4", n)
	}
}

func TestSchedulerReadyAndKick(t *testing.T) {
	var s Scheduler
	var ready atomic.Bool
	var rounds atomic.Int32
	ran := make(chan struct{}, 8)
	j := s.Schedule(Job{
		Feature: "test.ready",
		Every:   time.Hour,
		Ready:   ready.Load,
		Run: func(context.Context) error {
			rounds.Add(1)
			ran <- struct{}{}
			return nil
		},
	})
	defer j.Stop()
	j.Kick()
	time.Sleep(50 * time.Millisecond)
	if rounds.Load() != 0 {
		t.Fatal("a job that is not ready ran")
	}
	ready.Store(true)
	j.Kick()
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("Kick did not run a ready job")
	}
	infos := s.Jobs()
	if len(infos) != 1 || infos[0].Feature != "test.ready" || infos[0].LastRun.IsZero() {
		t.Fatalf("jobs = %+v", infos)
	}
}

func TestSchedulerJobDoneAndUntil(t *testing.T) {
	var s Scheduler
	var rounds atomic.Int32
	j := s.Schedule(Job{Feature: "test.done", Every: 5 * time.Millisecond, Now: true, Run: func(context.Context) error {
		if rounds.Add(1) == 3 {
			return ErrJobDone
		}
		return nil
	}})
	select {
	case <-j.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("ErrJobDone did not end the job")
	}
	if rounds.Load() != 3 {
		t.Fatalf("rounds = %d, want 3", rounds.Load())
	}

	until := s.Schedule(Job{Feature: "test.until", Every: 10 * time.Millisecond, Until: time.Now().Add(60 * time.Millisecond), Run: func(context.Context) error { return nil }})
	select {
	case <-until.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Until did not end the job")
	}
	if len(s.Jobs()) != 0 {
		t.Fatal("ended jobs are still listed")
	}
}

func TestSchedulerStopEndsARoundInFlight(t *testing.T) {
	var s Scheduler
	started := make(chan struct{})
	j := s.Schedule(Job{Feature: "test.stop", Every: time.Millisecond, Now: true, Run: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}})
	<-started
	j.Stop()
	select {
	case <-j.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not end the round in flight")
	}
}

func TestPollUntil(t *testing.T) {
	var checks atomic.Int32
	ok := PollUntil(context.Background(), "test.poll", 5*time.Millisecond, 5*time.Second, func(ctx context.Context) (bool, error) {
		return checks.Add(1) == 3, nil
	})
	if !ok || checks.Load() != 3 {
		t.Fatalf("PollUntil = %v after %d checks, want true after 3", ok, checks.Load())
	}

	start := time.Now()
	ok = PollUntil(context.Background(), "test.poll", 5*time.Millisecond, 50*time.Millisecond, func(ctx context.Context) (bool, error) {
		return false, nil
	})
	if ok || time.Since(start) > time.Second {
		t.Fatalf("PollUntil past its limit = %v after %v", ok, time.Since(start))
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	start = time.Now()
	ok = PollUntil(ctx, "test.poll", 5*time.Millisecond, time.Hour, func(ctx context.Context) (bool, error) {
		return false, nil
	})
	if ok || time.Since(start) > time.Second {
		t.Fatalf("PollUntil after its context ended = %v after %v", ok, time.Since(start))
	}
}
