package main

import (
	"context"
	"errors"
	"kong/internal/agentproto"
)

func (a *app) providerListExternalThreads(driver, projectID string, done func(threads []agentproto.ExternalThreadCandidate, err error)) {
	finish := func(threads []agentproto.ExternalThreadCandidate, err error) {
		if done != nil {
			done(threads, err)
		}
	}
	sid := localServerID
	rpcProjID := projectID
	if projectID != "" {
		sid, rpcProjID = splitServerEntityID(projectID)
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
		defer cancel()
		var out struct {
			Threads []agentproto.ExternalThreadCandidate `json:"threads"`
		}
		_, err := a.callAgentRPC(ctx, sid, "provider.external_sessions.list", map[string]any{
			"driver":           driver,
			"project_id":       rpcProjID,
			"include_archived": true,
		}, &out)
		a.agentRunOnMain(func() {
			if err != nil {
				finish(nil, err)
				return
			}
			if a.serverGenFor(sid) != gen {
				finish(nil, errors.New(a.msg().HistoryImportInterrupted()))
				return
			}
			finish(out.Threads, nil)
		})
	})
}

func (a *app) providerSyncExternalThreads(driver, projectID string, threadIDs []string, done func(imported int, err error)) {
	finish := func(imported int, err error) {
		if done != nil {
			done(imported, err)
		}
	}
	opKey := agentPendingOpKey(agentPendingSync, projectID)
	if opKey != "" && !a.beginAgentPendingOp(opKey, agentSyncOpTimeout, "") {
		finish(0, errors.New(a.msg().HistoryImportBusy()))
		return
	}
	complete := func(imported int, err error) {
		a.finishAgentPendingOp(opKey)
		finish(imported, err)
	}
	sid := localServerID
	rpcProjID := projectID
	if projectID != "" {
		sid, rpcProjID = splitServerEntityID(projectID)
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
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
		_, err := a.callAgentRPC(ctx, sid, "provider.external_sessions.sync", params, &out)
		a.agentRunOnMain(func() {
			if err != nil {
				complete(0, err)
				return
			}
			if a.serverGenFor(sid) != gen {
				complete(0, errors.New(a.msg().HistoryImportInterrupted()))
				return
			}
			a.recordMutationAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
			complete(out.Imported, nil)
		})
	})
}
