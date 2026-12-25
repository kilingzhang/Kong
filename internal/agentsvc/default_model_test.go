//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"testing"

	"kong/internal/agentproto"
)

type defaultModelListerStub struct {
	models []agentproto.ModelOption
	err    error
}

func (s defaultModelListerStub) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return s.models, s.err
}

type configuredDefaultModelStub struct {
	defaultModelListerStub
	configured string
	configErr  error
}

func (s configuredDefaultModelStub) ConfiguredDefaultModel(context.Context, string, string) (string, error) {
	return s.configured, s.configErr
}

func TestResolveDefaultModelForProvider(t *testing.T) {
	got, err := ResolveDefaultModelForProvider(context.Background(), defaultModelListerStub{
		models: []agentproto.ModelOption{
			{ID: "first", Model: "first"},
			{ID: "default", Model: "provider-default", IsDefault: true},
		},
	}, "codex:default", "")
	if err != nil {
		t.Fatalf("ResolveDefaultModelForProvider: %v", err)
	}
	if got != "provider-default" {
		t.Fatalf("default model = %q, want provider-default", got)
	}
}

func TestResolveDefaultModelForProviderPrefersConfiguredDefault(t *testing.T) {
	drv := configuredDefaultModelStub{
		defaultModelListerStub: defaultModelListerStub{models: []agentproto.ModelOption{
			{ID: "catalog-default", Model: "catalog-default", IsDefault: true},
		}},
		configured: "configured-default",
	}
	got, err := ResolveDefaultModelForProvider(context.Background(), drv, "codex:default", "")
	if err != nil {
		t.Fatalf("ResolveDefaultModelForProvider: %v", err)
	}
	if got != "configured-default" {
		t.Fatalf("default model = %q, want configured-default", got)
	}

	drv.configured = ""
	got, err = ResolveDefaultModelForProvider(context.Background(), drv, "codex:default", "")
	if err != nil {
		t.Fatalf("ResolveDefaultModelForProvider fallback: %v", err)
	}
	if got != "catalog-default" {
		t.Fatalf("fallback default model = %q, want catalog-default", got)
	}
}

func TestResolveDefaultModelForProviderRejectsMissingCatalog(t *testing.T) {
	if _, err := ResolveDefaultModelForProvider(context.Background(), defaultModelListerStub{}, "", ""); err == nil {
		t.Fatal("expected an error when the provider returns no models")
	}
	if _, err := ResolveDefaultModelForProvider(context.Background(), defaultModelListerStub{err: errors.New("offline")}, "", ""); err == nil {
		t.Fatal("expected an error when the provider catalog is unavailable")
	}
}

func TestResolveProviderTurnModel(t *testing.T) {
	svc := &Service{}
	drv := defaultModelListerStub{models: []agentproto.ModelOption{
		{ID: "default", Model: "provider-default", IsDefault: true},
	}}

	model, forced, err := svc.resolveProviderTurnModel(context.Background(), drv, agentproto.ExecutionProfile{}, "", false)
	if err != nil || model != "provider-default" || forced {
		t.Fatalf("automatic empty selection = (%q, %v, %v), want (provider-default, false, nil)", model, forced, err)
	}
	model, forced, err = svc.resolveProviderTurnModel(context.Background(), drv, agentproto.ExecutionProfile{}, "", true)
	if err != nil || model != "provider-default" || !forced {
		t.Fatalf("explicit empty selection = (%q, %v, %v), want (provider-default, true, nil)", model, forced, err)
	}

	if model, forced, err := svc.resolveProviderTurnModel(context.Background(), defaultModelListerStub{err: errors.New("offline")}, agentproto.ExecutionProfile{}, "", false); err != nil || model != "" || forced {
		t.Fatalf("automatic catalog failure = (%q, %v, %v), want graceful empty selection", model, forced, err)
	}
	if _, _, err := svc.resolveProviderTurnModel(context.Background(), defaultModelListerStub{err: errors.New("offline")}, agentproto.ExecutionProfile{}, "", true); err == nil {
		t.Fatal("explicit default switch must fail instead of inheriting stale state")
	}
}

// defaultListingDriver lists a default model of its own.
type defaultListingDriver struct {
	*crossEngineSteerMockDriver
}

func (defaultListingDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return []agentproto.ModelOption{{ID: "listed", Model: "listed", IsDefault: true}}, nil
}

// A session without a model of its own opens on the default, and still counts
// as following it: a message during the turn that says "default" again changes
// nothing.
func TestSessionOnTheDefaultOpensOnItAndKeepsFollowing(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	drv := defaultListingDriver{&crossEngineSteerMockDriver{name: agentproto.EngineCodex}}
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("Default", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "Default", Engine: agentproto.EngineCodex})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Go", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	drv.mu.Lock()
	opened := drv.activeSessions[sess.ID].cfg.Profile.Model
	drv.mu.Unlock()
	if opened != "listed" {
		t.Fatalf("opened on %q, want the listed default", opened)
	}
	latest, _, _ := svc.FindSessionByID(sess.ID)
	live := svc.liveProviderSelection(latest)
	target := steerTargetSelection(latest, agentproto.StartTurnOptions{SessionID: sess.ID, ForceModel: true})
	if !live.available || selectionSwitchRequired(target, live.profile, true) {
		t.Fatalf("default to default is no switch: live=%+v target model=%q", live, target.Model)
	}
}
