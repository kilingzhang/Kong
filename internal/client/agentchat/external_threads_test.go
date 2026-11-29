package agentchat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

type fakeExternalThreadsHost struct {
	calls   []string
	params  []map[string]any
	gen     uint64
	busy    bool
	idxRec  int
	inval   int
	pending map[string]bool
}

func (f *fakeExternalThreadsHost) SplitServerEntityID(id string) (string, string) {
	return "host:dev", strings.TrimPrefix(id, "@host:dev/")
}
func (f *fakeExternalThreadsHost) EnsureServerReadyForAction(string) {}
func (f *fakeExternalThreadsHost) ServerGenFor(string) uint64        { return f.gen }
func (f *fakeExternalThreadsHost) RunAgentRPC(fn func())             { fn() }
func (f *fakeExternalThreadsHost) CallAgentRPC(_ context.Context, _, method string, params, out any) (string, error) {
	f.calls = append(f.calls, method)
	if m, ok := params.(map[string]any); ok {
		f.params = append(f.params, m)
	}
	switch method {
	case "provider.external_sessions.list":
		b, _ := json.Marshal(map[string]any{"threads": []agentproto.ExternalThreadCandidate{{ThreadID: "ext-1", Title: "Imported"}}})
		_ = json.Unmarshal(b, out)
	case "provider.external_sessions.sync":
		b, _ := json.Marshal(map[string]any{"imported": 2})
		_ = json.Unmarshal(b, out)
	}
	return "", nil
}
func (f *fakeExternalThreadsHost) RunOnMain(fn func())    { fn() }
func (f *fakeExternalThreadsHost) InterruptedErr() string { return "interrupted" }
func (f *fakeExternalThreadsHost) BusyErr() string        { return "busy" }
func (f *fakeExternalThreadsHost) BeginPendingSync(projectID string, _ time.Duration) (string, bool) {
	if f.busy {
		return "", false
	}
	if f.pending == nil {
		f.pending = make(map[string]bool)
	}
	f.pending[projectID] = true
	return projectID, true
}
func (f *fakeExternalThreadsHost) FinishPendingOp(opKey string) { delete(f.pending, opKey) }
func (f *fakeExternalThreadsHost) RecordMutationAgentIndex(string, *agentproto.IndexSnapshot) {
	f.idxRec++
}
func (f *fakeExternalThreadsHost) InvalidateAllWindows() { f.inval++ }

func TestExternalThreadsListAndSync(t *testing.T) {
	h := &fakeExternalThreadsHost{gen: 7}
	var got []agentproto.ExternalThreadCandidate
	ListExternalThreads(h, "codex", "@host:dev/proj-1", func(threads []agentproto.ExternalThreadCandidate, err error) {
		if err != nil {
			t.Fatalf("ListExternalThreads err: %v", err)
		}
		got = threads
	})
	if len(got) != 1 || got[0].ThreadID != "ext-1" {
		t.Fatalf("unexpected listed threads: %+v", got)
	}

	var imported int
	SyncExternalThreads(h, "codex", "@host:dev/proj-1", []string{"ext-1"}, func(n int, err error) {
		if err != nil {
			t.Fatalf("SyncExternalThreads err: %v", err)
		}
		imported = n
	})
	if imported != 2 || len(h.pending) != 0 || h.idxRec != 1 || h.inval != 1 {
		t.Fatalf("unexpected sync state: imported=%d pending=%d idx=%d inval=%d", imported, len(h.pending), h.idxRec, h.inval)
	}

	h.busy = true
	var busyErr error
	SyncExternalThreads(h, "codex", "proj-1", nil, func(_ int, err error) { busyErr = err })
	if busyErr == nil || busyErr.Error() != "busy" {
		t.Fatalf("expected busy error, got %v", busyErr)
	}
}
