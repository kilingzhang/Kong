package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"sync/atomic"
	"testing"
)

func TestCodexStatusDiskCacheAndDirtyCheckedBroadcast(t *testing.T) {
	stateDir := t.TempDir()

	var broadcasts atomic.Int32
	svc1, err := New(Options{
		StateDir: stateDir,
		OnCodexStatusChanged: func(agentproto.DaemonStatus) {
			broadcasts.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("New(svc1): %v", err)
	}
	defer func() { _ = svc1.Close() }()

	models1 := []agentproto.ModelOption{
		{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, SupportedEfforts: []string{"low", "medium", "high"}},
	}
	svc1.RecordCodexStatusCache("/usr/local/bin/codex", "0.200.0", agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.test"}, models1)

	st1 := agentproto.DaemonStatus{
		Running:       true,
		CodexPath:     "/usr/local/bin/codex",
		ServerVersion: "0.200.0",
		Account:       agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.test"},
		Models:        models1,
	}
	svc1.MaybeBroadcastCodexStatus(st1)
	svc1.MaybeBroadcastCodexStatus(st1) // identical snapshot must be dirty-checked (0 extra broadcasts)
	if got := broadcasts.Load(); got != 1 {
		t.Fatalf("broadcasts after identical snapshot = %d, want 1", got)
	}

	models2 := append(agentproto.CloneModelOptions(models1), agentproto.ModelOption{Model: "gpt-5.4-pro", DisplayName: "GPT-5.4 Pro"})
	st2 := st1
	st2.Models = models2
	svc1.MaybeBroadcastCodexStatus(st2)
	if got := broadcasts.Load(); got != 2 {
		t.Fatalf("broadcasts after changed model list = %d, want 2", got)
	}

	// New service instance on the same stateDir must immediately serve persisted models
	// via zero-subprocess CachedStatus without starting codex app-server.
	svc2, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New(svc2): %v", err)
	}
	defer func() { _ = svc2.Close() }()

	cached := svc2.CachedStatus(context.Background())
	if len(cached.Models) != 1 || cached.Models[0].Model != "gpt-5.4" {
		t.Fatalf("CachedStatus models = %+v, want persisted gpt-5.4", cached.Models)
	}
	if cached.CodexPath != "/usr/local/bin/codex" || cached.Account.AccountLabel != "dev@example.test" {
		t.Fatalf("CachedStatus metadata mismatch: path=%q label=%q", cached.CodexPath, cached.Account.AccountLabel)
	}
}
