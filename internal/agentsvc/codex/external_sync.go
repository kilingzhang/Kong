//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

// ListExternalThreads discovers upstream Codex conversations matching tracked Kong workspaces.
func (d *Driver) ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]agentproto.ExternalThreadCandidate, error) {
	if d.svc == nil {
		return nil, errors.New("codex host service unavailable")
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	snap := d.svc.StoreSnapshot()
	projByPath, targetProjects, err := agentsvc.ExternalTargetProjectsByPath(snap, projectID)
	if err != nil {
		return nil, err
	}
	existing := agentsvc.ExistingNativeThreadSet(snap, agentproto.EngineCodex)
	seen := make(map[string]int)
	var out []agentproto.ExternalThreadCandidate

	fetchScope := func(cwd *string, archived bool) error {
		var cursor *string
		for page := 0; page < 20; page++ {
			params := protocol.ThreadListParams{
				Cursor:   cursor,
				Limit:    protocol.Ptr(uint32(50)),
				Archived: protocol.Ptr(archived),
			}
			if cwd != nil {
				params.Cwd = cwd
			}
			resp, err := proc.Client.Thread.List(rpcCtx, params)
			if err != nil {
				return err
			}
			for _, th := range resp.Data {
				if extractParentThreadFromThread(th) != "" || isSubagentThreadSource(th) {
					continue
				}
				if _, matched := agentsvc.LookupExternalProjectByCwd(projByPath, th.Cwd); !matched {
					continue
				}
				tid := strings.TrimSpace(th.ID)
				if tid == "" {
					continue
				}
				name := strings.TrimSpace(derefStr(th.Name))
				cand := agentproto.ExternalThreadCandidate{
					ThreadID:        tid,
					Title:           agentsvc.FirstNonEmptyTrimmed(name, th.Preview),
					Preview:         strings.TrimSpace(th.Preview),
					Model:           strings.TrimSpace(derefStr(th.Model)),
					CreatedAtMs:     agentsvc.UnixSecOrMsToMs(th.CreatedAt),
					UpdatedAtMs:     agentsvc.UnixSecOrMsToMs(th.UpdatedAt),
					Archived:        archived,
					AlreadyImported: existing[tid],
				}
				if idx, dup := seen[tid]; dup {
					if out[idx].Archived && !cand.Archived {
						out[idx] = cand
					}
					continue
				}
				seen[tid] = len(out)
				out = append(out, cand)
			}
			if resp.NextCursor == nil || *resp.NextCursor == "" {
				break
			}
			cursor = resp.NextCursor
		}
		return nil
	}

	targetCwd := ""
	if projectID != "" && len(targetProjects) > 0 {
		targetCwd = targetProjects[0].RootPath
	}
	if err := agentsvc.FetchCodexThreadScopes(fetchScope, targetCwd, includeArchived, func() bool { return len(out) == 0 }); err != nil {
		return nil, err
	}
	agentsvc.SortExternalThreadCandidates(out)
	return out, nil
}

// SyncExternalThreads imports upstream Codex conversations matching tracked Kong workspaces.
func (d *Driver) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	if d.svc == nil {
		return 0, agentproto.IndexSnapshot{}, errors.New("codex host service unavailable")
	}
	snap := d.svc.StoreSnapshot()
	projByPath, targetProjects, err := agentsvc.ExternalTargetProjectsByPath(snap, projectID)
	if err != nil {
		return 0, agentproto.IndexSnapshot{}, err
	}
	filterSet, filtered := agentsvc.ThreadIDFilterSet(threadIDs)
	if filtered && len(filterSet) == 0 {
		return 0, d.svc.Index(), nil
	}

	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return 0, agentproto.IndexSnapshot{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	imported := 0
	fetchScope := func(cwd *string, archived bool) error {
		var cursor *string
		for page := 0; page < 20; page++ {
			params := protocol.ThreadListParams{
				Cursor:   cursor,
				Limit:    protocol.Ptr(uint32(50)),
				Archived: protocol.Ptr(archived),
			}
			if cwd != nil {
				params.Cwd = cwd
			}
			resp, err := proc.Client.Thread.List(rpcCtx, params)
			if err != nil {
				return err
			}
			var parents []protocol.Thread
			var subagents []protocol.Thread
			for _, th := range resp.Data {
				if extractParentThreadFromThread(th) != "" || isSubagentThreadSource(th) {
					subagents = append(subagents, th)
				} else {
					parents = append(parents, th)
				}
			}
			for _, th := range parents {
				if filtered && !filterSet[strings.TrimSpace(th.ID)] {
					continue
				}
				proj, matched := agentsvc.LookupExternalProjectByCwd(projByPath, th.Cwd)
				if !matched {
					continue
				}
				name := strings.TrimSpace(derefStr(th.Name))
				rec := agentproto.ThreadImportRecord{
					ThreadID:    th.ID,
					Title:       agentsvc.UpstreamSessionTitle(agentsvc.FirstNonEmptyTrimmed(name, th.Preview)),
					TitleAuto:   name == "",
					Model:       derefStr(th.Model),
					CreatedAtMs: agentsvc.UnixSecOrMsToMs(th.CreatedAt),
					UpdatedAtMs: agentsvc.UnixSecOrMsToMs(th.UpdatedAt),
					Archived:    archived,
					Status:      threadStatusToSessionStatus(th.Status.Value),
				}
				if th.ForkedFromID != nil {
					rec.ForkedFromID = *th.ForkedFromID
				}
				if th.ReasoningEffort != nil {
					rec.ReasoningEffort = string(*th.ReasoningEffort)
				}
				if _, changed, iErr := d.svc.ImportExternalCodexThread(proj.ID, rec); iErr == nil && changed {
					imported++
				}
			}
			for _, th := range subagents {
				d.importExternalSubagentThread(th, archived, filtered, filterSet)
			}
			if resp.NextCursor == nil || *resp.NextCursor == "" {
				break
			}
			cursor = resp.NextCursor
		}
		return nil
	}

	targetCwd := ""
	if projectID != "" && len(targetProjects) > 0 {
		targetCwd = targetProjects[0].RootPath
	}
	if err := agentsvc.FetchCodexThreadScopes(fetchScope, targetCwd, includeArchived, func() bool { return imported == 0 }); err != nil {
		return imported, d.svc.Index(), err
	}
	return imported, d.svc.Index(), nil
}

func (d *Driver) importExternalSubagentThread(th protocol.Thread, archived, filtered bool, filterSet map[string]bool) {
	parentThreadID := extractParentThreadFromThread(th)
	if parentThreadID == "" {
		return
	}
	if filtered && !filterSet[parentThreadID] {
		return
	}
	parentSess, _, ok := d.svc.FindSessionByThreadIDAny(parentThreadID)
	if !ok {
		return
	}
	d.svc.RegisterChildThread(parentThreadID, th.ID)
	d.registerChildThread(parentThreadID, th.ID)
	if archived {
		return
	}
	agentPath, role, nickname := extractSubagentMetaFromThread(th)
	name := strings.TrimSpace(derefStr(th.Name))
	title := agentsvc.FirstNonEmptyTrimmed(name, agentproto.FormatSubagentDisplayTitle(agentPath, agentsvc.FirstNonEmptyTrimmed(role, nickname), th.Preview, th.ID))
	status := subagentStatusFromThreadStatus(th.Status.Value)
	opts := agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parentSess.ID,
		ParentThreadID:  parentThreadID,
		ThreadID:        th.ID,
		SubagentID:      "codex:" + th.ID,
		AgentPath:       agentPath,
		Role:            agentsvc.FirstNonEmptyTrimmed(role, nickname),
		Title:           title,
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          status,
		Model:           derefStr(th.Model),
		StartedAtMs:     agentsvc.UnixSecOrMsToMs(th.CreatedAt),
	}
	if th.ReasoningEffort != nil {
		opts.ReasoningEffort = string(*th.ReasoningEffort)
	}
	if agentproto.IsSubagentSettledStatus(status) {
		completedAt := agentsvc.UnixSecOrMsToMs(th.UpdatedAt)
		if completedAt <= 0 {
			completedAt = agentsvc.UnixSecOrMsToMs(th.CreatedAt)
		}
		opts.CompletedAtMs = completedAt
	}
	if _, _, _, uErr := d.svc.UpsertSubagentSession(opts); uErr == nil {
		d.svc.NotifyRuntimeRevisionIndexChanged()
	}
}
