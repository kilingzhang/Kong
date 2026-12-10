//go:build !ios && !android

package pi

import (
	"context"
	"os"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestLocalPiStatusIntegration(t *testing.T) {
	if os.Getenv("PI_STATUS_INTEGRATION") != "1" {
		t.Skip("set PI_STATUS_INTEGRATION=1 to inspect the local Pi installation")
	}
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer svc.Close()
	svc.RegisterDriver(NewDriver(Options{
		Service: svc,
		ResolveExecutablePath: func(ctx context.Context) string {
			return svc.ResolveExternalCLIBinaryPath(ctx, agentproto.EnginePi)
		},
		RuntimePath: func(ctx context.Context) string {
			return svc.MergedRuntimePath(ctx)
		},
	}))

	snap, err := svc.ProviderStatus(context.Background(), agentproto.EnginePi, agentproto.ProviderStatusOptions{})
	if err != nil {
		t.Fatalf("ProviderStatus: %v", err)
	}
	st, ok := agentproto.DecodeProviderStatusDetail[agentproto.PiStatus](snap)
	if !ok {
		t.Fatalf("missing Pi status detail: %s", snap.Detail)
	}
	if !snap.Installed || !snap.Authenticated {
		t.Fatalf("unexpected Pi readiness: snap=%+v detail=%+v", snap, st)
	}
	if len(st.Models) == 0 || len(st.ModelProviders) == 0 || len(st.AuthProviders) == 0 {
		t.Fatalf("Pi status is missing account or model data: %+v", st)
	}
	t.Logf("Pi %s, auth=%v, defaults=%s/%s, models=%d, providers=%d",
		st.Version, st.AuthProviders, st.DefaultProvider, st.DefaultModel, len(st.Models), len(st.ModelProviders))

	models, err := svc.ProviderModels(context.Background(), agentproto.EnginePi, "pi:default", false)
	if err != nil {
		t.Fatalf("ProviderModels: %v", err)
	}
	if len(models) == 0 {
		t.Fatal("Pi RPC returned no models")
	}
	t.Logf("Pi RPC models: %d", len(models))
}
