package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/testpreview"
)

type fakeAgentServiceHarness struct {
	sdk     *fakeagent.Client
	svc     *agentsvc.Service
	idxCh   chan agentproto.IndexSnapshot
	evtCh   chan agentproto.SessionEvent
	repoDir string
}

func newFakeAgentServiceHarness(t *testing.T, cfg fakeagent.ClientConfig) *fakeAgentServiceHarness {
	t.Helper()
	if len(cfg.Models) == 0 {
		cfg.Models = []fakeagent.ModelInfo{
			{
				ID:               "fake-default",
				Model:            "fake-default",
				DisplayName:      "Default Model",
				IsDefault:        true,
				DefaultEffort:    "medium",
				SupportedEfforts: []string{"low", "medium", "high"},
			},
		}
	}
	if cfg.Capabilities == (fakeagent.Capabilities{}) {
		cfg.Capabilities = fakeagent.DefaultCapabilities()
	}
	if len(cfg.SupportedRuntimeModes) == 0 {
		cfg.SupportedRuntimeModes = []string{
			agentproto.RuntimeModeFullAccess,
			agentproto.RuntimeModeWorkspaceWrite,
			agentproto.RuntimeModeReadOnly,
		}
	}

	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	sdk := fakeagent.NewClient(cfg)
	idxCh := make(chan agentproto.IndexSnapshot, 32)
	evtCh := make(chan agentproto.SessionEvent, 128)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnIndexChanged: func(snap agentproto.IndexSnapshot) {
			idxCh <- snap
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evtCh <- ev
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	dispatcher := kongd.NewInMemoryAgentDispatcher(svc)
	dispatcher.AttachFakeClient(sdk)

	return &fakeAgentServiceHarness{
		sdk:     sdk,
		svc:     svc,
		idxCh:   idxCh,
		evtCh:   evtCh,
		repoDir: repoDir,
	}
}

func (h *fakeAgentServiceHarness) bindApp(t *testing.T, a *app) {
	t.Helper()
	a.setTestAgentService(h.svc)
	if st, err := h.svc.ProviderStatus(context.Background(), agentproto.EngineFake, agentproto.ProviderStatusOptions{}); err == nil {
		a.chatCtrl().ApplyProviderStatusSnapshot(localServerID, st)
	}
}

func (h *fakeAgentServiceHarness) createSession(t *testing.T, projectID, title, model, effort string) (agentproto.Session, agentproto.IndexSnapshot) {
	t.Helper()
	sess, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       projectID,
		Title:           title,
		Engine:          agentproto.EngineFake,
		Model:           model,
		ReasoningEffort: effort,
	})
	if err != nil {
		t.Fatal(err)
	}
	return sess, snap
}

func (h *fakeAgentServiceHarness) pump(a *app, tt *testpreview.Tester) []agentproto.SessionEvent {
	var seen []agentproto.SessionEvent
	for {
		select {
		case snap := <-h.idxCh:
			a.chatCtrl().ApplyAgentIndex(snap)
		case ev := <-h.evtCh:
			a.chatCtrl().ApplyAgentSessionEvent(ev)
			seen = append(seen, ev)
		default:
			tt.Frame()
			return seen
		}
	}
}

func (h *fakeAgentServiceHarness) waitForEvent(t *testing.T, a *app, tt *testpreview.Tester, evType string) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		for _, ev := range h.pump(a, tt) {
			if ev.Type == evType {
				h.pump(a, tt)
				return
			}
		}
		select {
		case snap := <-h.idxCh:
			a.chatCtrl().ApplyAgentIndex(snap)
		case ev := <-h.evtCh:
			a.chatCtrl().ApplyAgentSessionEvent(ev)
			if ev.Type == evType {
				h.pump(a, tt)
				return
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for session event %q", evType)
		}
	}
}
