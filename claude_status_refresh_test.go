//go:build !ios && !android

package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
)

type blockingClaudeStatusService struct {
	localAgentService
	calls   atomic.Int32
	entered chan struct{}
	result  chan error
}

func (s *blockingClaudeStatusService) RefreshClaudeStatus(ctx context.Context, _ bool) (agentsvc.ClaudeStatus, error) {
	s.calls.Add(1)
	select {
	case s.entered <- struct{}{}:
	case <-ctx.Done():
		return agentsvc.ClaudeStatus{}, ctx.Err()
	}
	select {
	case err := <-s.result:
		return agentsvc.ClaudeStatus{Installed: err == nil}, err
	case <-ctx.Done():
		return agentsvc.ClaudeStatus{}, ctx.Err()
	}
}

func TestLocalClaudeStatusDoesNotSpawnPerSettingsFrame(t *testing.T) {
	a := newApp()
	svc := &blockingClaudeStatusService{result: make(chan error), entered: make(chan struct{}, 64)}
	defer close(svc.result)
	a.agent.localSvc = svc
	callbacks := make(chan func(), 64)
	a.agent.binaryDispatchMain = func(fn func()) { callbacks <- fn }
	var refreshLabel string
	tt := ui.NewTester(func(c *ui.Context) {
		refreshLabel = a.tx(c).ClaudeAccountRefreshAction()
		_, card, _, _, _, _, _, _ := settingsSurfacesFor(c.Theme())
		ui.Column(c).FillWidth().Children(func() {
			a.claudeAccountSettingsSection(c, uiColors(c.Theme().Dark), card)
		})
	}, 980, 900)
	waitForQuery := func() {
		t.Helper()
		select {
		case <-svc.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("status query did not start")
		}
	}
	checkNoQuery := func() {
		t.Helper()
		select {
		case <-svc.entered:
			t.Fatalf("unexpected concurrent or automatic retry, calls=%d", svc.calls.Load())
		case <-time.After(50 * time.Millisecond):
		}
	}
	applyResult := func(err error) {
		t.Helper()
		select {
		case svc.result <- err:
		case <-time.After(2 * time.Second):
			t.Fatal("query did not accept result")
		}
		select {
		case callback := <-callbacks:
			callback()
		case <-time.After(2 * time.Second):
			t.Fatal("query did not return to the UI")
		}
	}
	tt.Frame()
	waitForQuery()
	for range 12 {
		tt.Frame()
	}
	a.refreshClaudeStatusForServerAsync(localServerID, true)
	checkNoQuery()
	if n := svc.calls.Load(); n != 1 {
		t.Fatalf("repeated frames and manual refresh started %d queries, want 1", n)
	}

	applyResult(errors.New("fixture status unavailable"))
	for range 6 {
		tt.Frame()
	}
	checkNoQuery()
	if n := svc.calls.Load(); n != 1 {
		t.Fatalf("redrawing the error retried the query: %d calls", n)
	}

	retry, ok := tt.AccessByRole(ui.RoleButton, refreshLabel)
	if !ok {
		t.Fatal("settings did not offer a retry after the initial error")
	}
	tt.ClickAt(retry.Bounds.X+retry.Bounds.W/2, retry.Bounds.Y+retry.Bounds.H/2)
	tt.Frame()
	waitForQuery()
	if n := svc.calls.Load(); n != 2 {
		t.Fatalf("explicit retry started %d queries in total, want 2", n)
	}
	a.applyClaudeStatus(localServerID, agentsvc.ClaudeStatus{Installed: true})
	a.refreshClaudeStatusAsync()
	checkNoQuery()
	if n := svc.calls.Load(); n != 2 {
		t.Fatalf("status broadcast released the pending retry: %d calls", n)
	}
	applyResult(nil)
	tt.Frame()
	checkNoQuery()
	if !a.agent.claudeLoaded || svc.calls.Load() != 2 {
		t.Fatal("successful retry did not settle")
	}
}
