package main

import (
	"context"
	"errors"

	"kong/internal/agentsvc"
)

func (a *app) providerListExternalThreads(driver, projectID string, stripServerPrefix bool, done func(threads []agentsvc.ExternalThreadCandidate, err error)) {
	finish := func(threads []agentsvc.ExternalThreadCandidate, err error) {
		if done != nil {
			done(threads, err)
		}
	}
	sid := localServerID
	rpcProjID := projectID
	if projectID != "" {
		var stripped string
		sid, stripped = splitServerEntityID(projectID)
		if stripServerPrefix {
			rpcProjID = stripped
		}
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
		defer cancel()
		var out struct {
			Threads []agentsvc.ExternalThreadCandidate `json:"threads"`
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
	}()
}

func (a *app) providerSyncExternalThreads(driver, projectID string, stripServerPrefix bool, threadIDs []string, done func(imported int, err error)) {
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
		var stripped string
		sid, stripped = splitServerEntityID(projectID)
		if stripServerPrefix {
			rpcProjID = stripped
		}
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
		defer cancel()
		var out struct {
			Imported int                     `json:"imported"`
			Index    *agentsvc.IndexSnapshot `json:"index,omitempty"`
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
			if a.serverGenFor(sid) == gen {
				a.recordMutationAgentIndex(sid, out.Index)
				a.invalidateAllWindows()
			}
			complete(out.Imported, nil)
		})
	}()
}
