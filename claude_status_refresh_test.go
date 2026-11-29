//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func TestLocalClaudeStatusDoesNotSpawnPerSettingsFrame(t *testing.T) {
	a := newApp()
	var calls atomic.Int32
	entered := make(chan struct{}, 64)
	result := make(chan error)
	defer close(result)

	gw := newFakeGateway("")
	gw.Handle("provider.status", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		return nil, errors.New("cache miss")
	})
	gw.Handle("provider.refresh", func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		calls.Add(1)
		select {
		case entered <- struct{}{}:
		case <-ctx.Done():
			return agentproto.ProviderStatusSnapshot{}, ctx.Err()
		}
		select {
		case err := <-result:
			return agentproto.BuildClaudeProviderStatusSnapshot("", agentproto.ClaudeStatus{Installed: err == nil}), err
		case <-ctx.Done():
			return agentproto.ProviderStatusSnapshot{}, ctx.Err()
		}
	})
	a.setTestGateway(gw)

	callbacks := make(chan func(), 64)
	a.chatCtrl().State.BinCodex.BinaryDispatchMain = func(fn func()) { callbacks <- fn }
	var refreshLabel string
	a.settingsCtrl().Navigate(settingsui.CategoryIndex("agents"))
	a.settingsCtrl().Nav.Subpage = "agent_claude"
	tt := ui.NewTester(func(c *ui.Context) {
		refreshLabel = a.tx(c).ClaudeAccountRefreshAction()
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.Column(c).FillWidth().Children(func() {
			a.settingsCtrl().RenderBody(c, kit.Colors(c.Theme().Dark), card)
		})
	}, 980, 900)
	waitForQuery := func() {
		t.Helper()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("status query did not start")
		}
	}
	checkNoQuery := func() {
		t.Helper()
		select {
		case <-entered:
			t.Fatalf("unexpected concurrent or automatic retry, calls=%d", calls.Load())
		case <-time.After(50 * time.Millisecond):
		}
	}
	applyResult := func(err error) {
		t.Helper()
		select {
		case result <- err:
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
	a.settingsCtrl().RefreshClaudeStatusForServerAsync(localServerID, true)
	checkNoQuery()
	if n := calls.Load(); n != 1 {
		t.Fatalf("repeated frames and manual refresh started %d queries, want 1", n)
	}

	applyResult(errors.New("fixture status unavailable"))
	for range 6 {
		tt.Frame()
	}
	checkNoQuery()
	if n := calls.Load(); n != 1 {
		t.Fatalf("redrawing the error retried the query: %d calls", n)
	}

	retry, ok := tt.AccessByRole(ui.RoleButton, refreshLabel)
	if !ok {
		t.Fatal("settings did not offer a retry after the initial error")
	}
	tt.ClickAt(retry.Bounds.X+retry.Bounds.W/2, retry.Bounds.Y+retry.Bounds.H/2)
	tt.Frame()
	waitForQuery()
	if n := calls.Load(); n != 2 {
		t.Fatalf("explicit retry started %d queries in total, want 2", n)
	}
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{Installed: true})
	a.settingsCtrl().RefreshClaudeStatusAsync()
	checkNoQuery()
	if n := calls.Load(); n != 2 {
		t.Fatalf("status broadcast released the pending retry: %d calls", n)
	}
	applyResult(nil)
	tt.Frame()
	checkNoQuery()
	if !a.chatCtrl().State.ProviderStat.ClaudeLoaded || calls.Load() != 2 {
		t.Fatal("successful retry did not settle")
	}
}
