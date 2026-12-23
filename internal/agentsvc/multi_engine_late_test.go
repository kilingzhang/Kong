package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"kong/internal/agentproto"
)

// lateHistoryDriver is an engine whose history does not arrive in time.
type lateHistoryDriver struct{ *crossEngineSteerMockDriver }

func (lateHistoryDriver) HydrateSession(context.Context, agentproto.Session, agentproto.Project, []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	return agentproto.HydrateResult{}, ErrUnsupportedCapability
}

func (lateHistoryDriver) LoadPersistedTurns(context.Context, agentproto.Session, agentproto.Project, HistoryLoadOptions) (HistorySnapshot, error) {
	return HistorySnapshot{}, fmt.Errorf("read thread: %w", context.DeadlineExceeded)
}

// A session that spans agents is not shown, or rewound, with one agent's part
// missing because it was slow. A handoff takes what there is.
func TestSwitchedSessionReportsALateHistory(t *testing.T) {
	svc, sess, _, _ := newClearContextService(t)
	svc.RegisterDriver(lateHistoryDriver{&crossEngineSteerMockDriver{name: agentproto.DriverCodex}})
	sess, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "codex-thr", 1)
	})
	if err != nil {
		t.Fatal(err)
	}
	_, proj, _ := svc.store.FindSessionAny(sess.ID)

	if _, err := svc.hydrateMultiEngineSession(context.Background(), sess, proj); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hydrate err = %v, want a timeout", err)
	}
	if _, err := svc.RollbackSession(context.Background(), sess.ID, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("rollback err = %v, want a timeout", err)
	}
	turns, _ := svc.collectSessionTurnsForHandoff(context.Background(), sess, proj, agentproto.EngineClaude, false)
	if len(turns) != 1 {
		t.Fatalf("handoff carried %d turns, want the one that could be read", len(turns))
	}
}
