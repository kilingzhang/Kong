//go:build !ios && !android

package kongd

import (
	"context"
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
			cc := newControlConn(nil, 0, caller, &clientState{ID: "tester"})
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
