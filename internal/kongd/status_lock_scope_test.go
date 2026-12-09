//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

// stuckAgentDriver stands in for an agent runtime that has stopped answering
// "which sessions are active?" until release is closed.
type stuckAgentDriver struct {
	agentsvc.ProviderDriver
	enter   sync.Once
	entered chan struct{}
	release chan struct{}
}

func (d *stuckAgentDriver) Name() string { return "stuck-test" }
func (d *stuckAgentDriver) Close() error { return nil }
func (d *stuckAgentDriver) ActiveSessions(time.Time) []string {
	d.enter.Do(func() { close(d.entered) })
	<-d.release
	return nil
}
func (d *stuckAgentDriver) HasBackgroundWorkForSession(string, time.Time) bool { return false }
func (d *stuckAgentDriver) BackgroundStateForSession(string, time.Time) agentsvc.SessionBackgroundSnapshot {
	return agentsvc.SessionBackgroundSnapshot{}
}
func (d *stuckAgentDriver) BackgroundStatesBySession() map[string]agentsvc.SessionBackgroundSnapshot {
	return nil
}
func (d *stuckAgentDriver) EnsurePendingWakeupQueueWatcher(string) {}

// Requests that ask the agent runtime something must not hold the server lock
// while they wait, or one stuck agent freezes every other request.
func TestStuckAgentDoesNotHoldTheServerLock(t *testing.T) {
	for _, method := range []string{"server.status", "management.status", "server.bootstrap", "server.stop"} {
		t.Run(method, func(t *testing.T) {
			s := managementServer(t)
			defer s.Shutdown()
			drv := &stuckAgentDriver{entered: make(chan struct{}), release: make(chan struct{})}
			s.agent.RegisterDriver(drv)

			// server.stop only records the intent to shut down; the test shuts down itself.
			ctx := context.WithValue(context.Background(), shutdownAfterResponseKey{}, new(bool))
			caller := kongproto.Principal{Transport: "internal"}
			cc := newTestConn("tester", caller, nil).cl
			done := make(chan *kongproto.APIError, 1)
			go func() {
				_, apiErr := s.dispatchMethod(ctx, cc, caller, method, []byte("{}"))
				done <- apiErr
			}()
			release := sync.OnceFunc(func() { close(drv.release) })
			defer release()

			select {
			case <-drv.entered:
			case apiErr := <-done:
				t.Fatalf("request finished without asking the agent: %v", apiErr)
			case <-time.After(5 * time.Second):
				t.Fatal("request never asked the agent")
			}
			deadline := time.Now().Add(time.Second)
			for !s.mu.TryLock() {
				if time.Now().After(deadline) {
					t.Fatal("server lock is held while waiting for the stuck agent")
				}
				time.Sleep(time.Millisecond)
			}
			s.mu.Unlock()

			release()
			select {
			case apiErr := <-done:
				if apiErr != nil {
					t.Fatalf("%s: %v", method, apiErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("request did not finish once the agent answered")
			}
		})
	}
}

// A status probe that waits on a wedged agent must not stop a new session from
// being created. The 0.2.44 freeze in kong-feedback#31 followed this path: a
// prompt suggestion wedged the agent runtime, status waited for it while
// holding the server lock, and agent.session.create timed out behind status.
func TestSessionCreateDoesNotWaitForAStuckStatusProbe(t *testing.T) {
	s := managementServer(t)
	defer s.Shutdown()
	drv := &stuckAgentDriver{entered: make(chan struct{}), release: make(chan struct{})}
	s.agent.RegisterDriver(drv)

	proj, _, err := s.agent.AddProject("StuckStatusCreate", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	payload, err := json.Marshal(map[string]string{"project_id": proj.ID})
	if err != nil {
		t.Fatalf("marshal session create payload: %v", err)
	}

	ctx := context.WithValue(context.Background(), shutdownAfterResponseKey{}, new(bool))
	caller := kongproto.Principal{Transport: "internal"}
	cc := newTestConn("tester", caller, nil).cl

	statusDone := make(chan *kongproto.APIError, 1)
	go func() {
		_, apiErr := s.dispatchMethod(ctx, cc, caller, "management.status", []byte("{}"))
		statusDone <- apiErr
	}()
	release := sync.OnceFunc(func() { close(drv.release) })
	defer release()
	select {
	case <-drv.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("status never asked the stuck agent")
	}

	createDone := make(chan *kongproto.APIError, 1)
	go func() {
		_, apiErr := s.dispatchMethod(ctx, cc, caller, "agent.session.create", payload)
		createDone <- apiErr
	}()
	select {
	case apiErr := <-createDone:
		if apiErr != nil {
			t.Fatalf("agent.session.create: %v", apiErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent.session.create waited on the stuck status probe")
	}

	release()
	select {
	case apiErr := <-statusDone:
		if apiErr != nil {
			t.Fatalf("management.status: %v", apiErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("management.status did not finish once the agent answered")
	}
}
