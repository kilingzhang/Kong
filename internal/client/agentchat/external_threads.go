package agentchat

import (
	"context"
	"errors"
	"time"

	"kong/internal/agentproto"
)

const externalSyncTimeout = 30 * time.Second

// ExternalThreadsHost bridges RPC execution, main-thread dispatch, and pending-op locking to the shell.
type ExternalThreadsHost interface {
	SplitServerEntityID(id string) (serverID, rawID string)
	EnsureServerReadyForAction(sid string)
	ServerGenFor(sid string) uint64
	RunAgentRPC(fn func())
	CallAgentRPC(ctx context.Context, sid, method string, params, out any) (string, error)
	RunOnMain(fn func())
	InterruptedErr() string
	BusyErr() string
	BeginPendingSync(projectID string, timeout time.Duration) (opKey string, ok bool)
	FinishPendingOp(opKey string)
	RecordMutationAgentIndex(sid string, idx *agentproto.IndexSnapshot)
	InvalidateAllWindows()
}

// ListExternalThreads fetches importable external threads for driver/projectID from its owning server.
func ListExternalThreads(h ExternalThreadsHost, driver, projectID string, done func([]agentproto.ExternalThreadCandidate, error)) {
	finish := func(threads []agentproto.ExternalThreadCandidate, err error) {
		if done != nil {
			done(threads, err)
		}
	}
	if h == nil {
		finish(nil, errors.New("external threads host is nil"))
		return
	}
	sid := localServerID
	rpcProjID := projectID
	if projectID != "" {
		sid, rpcProjID = h.SplitServerEntityID(projectID)
	}
	h.EnsureServerReadyForAction(sid)
	gen := h.ServerGenFor(sid)
	h.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), externalSyncTimeout)
		defer cancel()
		var out struct {
			Threads []agentproto.ExternalThreadCandidate `json:"threads"`
		}
		_, err := h.CallAgentRPC(ctx, sid, "provider.external_sessions.list", map[string]any{
			"driver":           driver,
			"project_id":       rpcProjID,
			"include_archived": true,
		}, &out)
		h.RunOnMain(func() {
			if err != nil {
				finish(nil, err)
				return
			}
			if h.ServerGenFor(sid) != gen {
				finish(nil, errors.New(h.InterruptedErr()))
				return
			}
			finish(out.Threads, nil)
		})
	})
}

// SyncExternalThreads imports selected (or all when threadIDs is nil) external threads on the owning server.
func SyncExternalThreads(h ExternalThreadsHost, driver, projectID string, threadIDs []string, done func(int, error)) {
	finish := func(imported int, err error) {
		if done != nil {
			done(imported, err)
		}
	}
	if h == nil {
		finish(0, errors.New("external threads host is nil"))
		return
	}
	opKey, ok := h.BeginPendingSync(projectID, externalSyncTimeout)
	if !ok {
		finish(0, errors.New(h.BusyErr()))
		return
	}
	complete := func(imported int, err error) {
		h.FinishPendingOp(opKey)
		finish(imported, err)
	}
	sid := localServerID
	rpcProjID := projectID
	if projectID != "" {
		sid, rpcProjID = h.SplitServerEntityID(projectID)
	}
	h.EnsureServerReadyForAction(sid)
	gen := h.ServerGenFor(sid)
	h.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), externalSyncTimeout)
		defer cancel()
		var out struct {
			Imported int                       `json:"imported"`
			Index    *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		params := map[string]any{
			"driver":           driver,
			"project_id":       rpcProjID,
			"include_archived": true,
		}
		if threadIDs != nil {
			params["thread_ids"] = threadIDs
		}
		_, err := h.CallAgentRPC(ctx, sid, "provider.external_sessions.sync", params, &out)
		h.RunOnMain(func() {
			if err != nil {
				complete(0, err)
				return
			}
			if h.ServerGenFor(sid) != gen {
				complete(0, errors.New(h.InterruptedErr()))
				return
			}
			h.RecordMutationAgentIndex(sid, out.Index)
			h.InvalidateAllWindows()
			complete(out.Imported, nil)
		})
	})
}
