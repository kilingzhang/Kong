//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (d *Driver) revertAntigravitySession(ctx context.Context, sess agentproto.Session, beforeTurnID string) (agentproto.HydrateResult, error) {
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
	sanitizeAntigravityTurnsControlComments(hist.Turns)
	keep := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			keep = i
			break
		}
	}
	if keep < 0 {
		return agentproto.HydrateResult{}, errors.New("turn not found in Antigravity session history")
	}
	return d.applyAntigravityRewind(ctx, sess, hist, keep)
}

func (d *Driver) applyAntigravityRewind(ctx context.Context, sess agentproto.Session, hist agentsvc.PersistedSessionHistory, keep int) (agentproto.HydrateResult, error) {
	_ = d.interruptAntigravityTurn(ctx, sess)
	d.svc.ClearActiveTurn(sess.ID)
	d.svc.ClearSessionRuntimeMeta(sess.ID)
	d.svc.ClearSessionTurnDiff(sess.ID)

	oldThreadID := sess.ActiveNativeThreadID()
	hist.Turns = hist.Turns[:keep]
	hist.ThreadID = ""
	hist.TurnDiff = ""
	if keep == 0 {
		hist.TokenUsage = nil
	}
	keptMessageCount := countAntigravityUserTurns(hist.Turns)
	if keptMessageCount == 0 && keep > 0 {
		keptMessageCount = keep
	}
	d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID, hist)

	if oldThreadID != "" {
		var cancels []context.CancelFunc
		d.agy.rt.mu.Lock()
		curClient := d.antigravityClientForThreadLocked(oldThreadID)
		delete(d.agy.rt.loadedSessions, oldThreadID)
		for _, ref := range d.agy.rt.detachedTools[oldThreadID] {
			if ref != nil && ref.tailCancel != nil {
				cancels = append(cancels, ref.tailCancel)
			}
		}
		delete(d.agy.rt.detachedTools, oldThreadID)
		d.agy.rt.mu.Unlock()
		for _, cancel := range cancels {
			cancel()
		}
		if curClient != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = curClient.SessionClose(closeCtx, oldThreadID)
			cancel()
		}
	}

	sess = d.svc.CommitRewoundSessionState(sess, oldThreadID, hist.Turns, keptMessageCount)
	return d.hydrateAntigravitySession(ctx, sess)
}

type matchedAntigravityParent struct {
	project agentproto.Project
	summary agentsvc.AntigravityConversationSummary
}

func (d *Driver) collectExternalAntigravityThreads(snap agentproto.IndexSnapshot, projectID string) ([]matchedAntigravityParent, []agentsvc.AntigravityConversationSummary, error) {
	projByPath, _, err := agentsvc.ExternalTargetProjectsByPath(snap, projectID)
	if err != nil {
		return nil, nil, err
	}

	homeDir := d.svc.ConfiguredHomeDir()
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	summaries, err := agentsvc.ScanAntigravityConversationSummaries(d.svc.StateDir(), homeDir)
	if err != nil {
		return nil, nil, err
	}

	var parents []matchedAntigravityParent
	var children []agentsvc.AntigravityConversationSummary
	for _, sum := range summaries {
		if sum.ParentConversationID != "" {
			children = append(children, sum)
			continue
		}
		var matchedProj *agentproto.Project
		for _, wp := range sum.WorkspacePaths {
			if p, ok := agentsvc.LookupExternalProjectByCwd(projByPath, wp); ok {
				pCopy := p
				matchedProj = &pCopy
				break
			}
		}
		if matchedProj == nil {
			continue
		}
		parents = append(parents, matchedAntigravityParent{
			project: *matchedProj,
			summary: sum,
		})
	}
	return parents, children, nil
}

// listExternalThreads lists Antigravity conversations matching tracked project workspaces without importing them.
func (d *Driver) listExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]agentproto.ExternalThreadCandidate, error) {
	_ = ctx
	_ = includeArchived

	snap := d.svc.Store().Snapshot()
	parents, _, err := d.collectExternalAntigravityThreads(snap, projectID)
	if err != nil {
		return nil, err
	}
	existing := agentsvc.ExistingNativeThreadSet(snap, agentproto.EngineAntigravity)
	seen := make(map[string]bool, len(parents))
	out := make([]agentproto.ExternalThreadCandidate, 0, len(parents))
	for _, item := range parents {
		sum := item.summary
		cid := strings.TrimSpace(sum.ConversationID)
		if cid == "" || seen[cid] {
			continue
		}
		seen[cid] = true
		preview := strings.TrimSpace(agentproto.UnwrapAntigravityTranscriptUserText(sum.Preview))
		title := agentsvc.FirstNonEmptyString(sum.Title, agentsvc.DeriveSessionTitle(preview), "Antigravity Session")
		out = append(out, agentproto.ExternalThreadCandidate{
			ThreadID:        cid,
			Title:           title,
			Preview:         preview,
			CreatedAtMs:     sum.CreatedAtMs,
			UpdatedAtMs:     sum.LastModifiedMs,
			AlreadyImported: existing[cid],
		})
	}
	agentsvc.SortExternalThreadCandidates(out)
	return out, nil
}

// syncExternalThreadsSelected discovers Antigravity conversations across ~/.gemini/antigravity*
// and imports matching workspaces, optionally restricted to threadIDs when threadIDs is non-nil.
func (d *Driver) syncExternalThreadsSelected(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	_ = ctx
	_ = includeArchived

	snap := d.svc.Store().Snapshot()
	filterSet, filtered := agentsvc.ThreadIDFilterSet(threadIDs)
	if filtered && len(filterSet) == 0 {
		if _, _, err := agentsvc.ExternalTargetProjectsByPath(snap, projectID); err != nil {
			return 0, agentproto.IndexSnapshot{}, err
		}
		return 0, d.svc.Index(), nil
	}

	parents, children, err := d.collectExternalAntigravityThreads(snap, projectID)
	if err != nil {
		if errors.Is(err, agentsvc.ErrProjectNotFound) {
			return 0, agentproto.IndexSnapshot{}, err
		}
		return 0, d.svc.Index(), err
	}

	imported := 0
	for _, item := range parents {
		sum := item.summary
		if filtered && !filterSet[strings.TrimSpace(sum.ConversationID)] {
			continue
		}
		title := agentsvc.FirstNonEmptyString(sum.Title, agentsvc.DeriveSessionTitle(agentproto.UnwrapAntigravityTranscriptUserText(sum.Preview)), "Antigravity Session")
		rec := agentproto.ThreadImportRecord{
			ThreadID:    sum.ConversationID,
			Title:       title,
			TitleAuto:   sum.Title == "",
			CreatedAtMs: sum.CreatedAtMs,
			UpdatedAtMs: sum.LastModifiedMs,
			Status:      "idle",
		}
		impSess, changed, iErr := d.svc.Store().ImportExternalThreadWithEngine(item.project.ID, rec, agentproto.EngineAntigravity)
		if iErr == nil {
			hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, impSess.ID)
			dirty := false
			if sum.AppDataDir != "" && hist.ExternalAppDataDir == "" {
				hist.ExternalAppDataDir = sum.AppDataDir
				dirty = true
			}
			if hist.ThreadID == "" {
				hist.ThreadID = sum.ConversationID
				dirty = true
			}
			if len(hist.Turns) == 0 {
				if importedTurns := d.hydrateExternalAntigravityTranscript(sum.ConversationID, agentsvc.FirstNonEmptyString(hist.ExternalAppDataDir, sum.AppDataDir)); len(importedTurns) > 0 {
					sanitizeAntigravityTurnsControlComments(importedTurns)
					hist.Turns = importedTurns
					dirty = true
				}
			}
			if dirty {
				d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, impSess.ID, hist)
			}
			if len(hist.Turns) > 0 && impSess.MessageCount == 0 {
				msgCount := countAntigravityUserTurns(hist.Turns)
				if msgCount == 0 {
					msgCount = len(hist.Turns)
				}
				_, _, _ = d.svc.Store().UpdateSession(impSess.ID, func(st *agentproto.Session) {
					st.MessageCount = msgCount
				})
			}
			if changed {
				imported++
			}
		}
	}

	for _, ch := range children {
		if filtered && !filterSet[strings.TrimSpace(ch.ParentConversationID)] {
			continue
		}
		parentSess, _, ok := d.svc.Store().FindSessionByThreadIDAny(ch.ParentConversationID)
		if !ok || parentSess.EffectiveEngine() != agentproto.EngineAntigravity {
			continue
		}
		title := agentsvc.FirstNonEmptyString(ch.Title, agentproto.FormatSubagentDisplayTitle("", ch.AgentName, agentproto.UnwrapAntigravityTranscriptUserText(ch.Preview), ch.ConversationID))
		childSess, _, changed, uErr := d.svc.Store().UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
			ParentSessionID: parentSess.ID,
			ParentThreadID:  ch.ParentConversationID,
			ThreadID:        ch.ConversationID,
			SubagentID:      "antigravity:" + ch.ConversationID,
			Role:            ch.AgentName,
			Title:           title,
			Origin:          agentproto.SubagentOriginProviderNative,
			Status:          agentproto.SubagentStatusCompleted,
			StartedAtMs:     ch.CreatedAtMs,
			CompletedAtMs:   ch.LastModifiedMs,
		})
		if uErr == nil {
			_, _, _ = d.svc.Store().UpdateSession(childSess.ID, func(st *agentproto.Session) {
				st.UserSelection.Driver = agentproto.DriverACP
				st.UserSelection.ProviderInstanceID = "acp:antigravity"
			})
			hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, childSess.ID)
			dirty := false
			if ch.AppDataDir != "" && hist.ExternalAppDataDir == "" {
				hist.ExternalAppDataDir = ch.AppDataDir
				dirty = true
			}
			if hist.ThreadID == "" {
				hist.ThreadID = ch.ConversationID
				dirty = true
			}
			if len(hist.Turns) == 0 {
				if importedTurns := d.hydrateExternalAntigravityTranscript(ch.ConversationID, agentsvc.FirstNonEmptyString(hist.ExternalAppDataDir, ch.AppDataDir)); len(importedTurns) > 0 {
					sanitizeAntigravityTurnsControlComments(importedTurns)
					hist.Turns = importedTurns
					dirty = true
				}
			}
			if dirty {
				d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, childSess.ID, hist)
			}
			if changed {
				imported++
			}
		}
	}

	latest := d.svc.Index()
	if imported > 0 {
		d.svc.NotifyIndexChanged(latest)
	}
	return imported, latest, nil
}

func isClientViewFileToolUpdate(u agyRawToolUpdate) bool {
	title := ""
	if u.Title != nil {
		title = strings.TrimSpace(*u.Title)
	}
	return title == "Running client_view_file" ||
		title == "Run client_view_file?" ||
		strings.Contains(strings.ToLower(title), "client_view_file")
}

func extractClientViewFilePath(u agyRawToolUpdate) string {
	var in struct {
		Path    string `json:"path"`
		PathCap string `json:"Path"`
		AbsPath string `json:"absolute_path"`
	}
	if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &in)
	}
	candidate := agentsvc.FirstNonEmptyString(in.Path, in.PathCap, in.AbsPath)
	if candidate == "" && len(u.Locations) > 0 {
		candidate = strings.TrimSpace(u.Locations[0].Path)
	}
	return candidate
}

func upsertOpenClientReadLocked(ts *agyActiveTurnState, toolCallID, cleanPath string) {
	if ts == nil || toolCallID == "" || cleanPath == "" {
		return
	}
	for i := range ts.openClientReads {
		if ts.openClientReads[i].toolCallID == toolCallID {
			ts.openClientReads[i].cleanPath = cleanPath
			return
		}
	}
	ts.openClientReads = append(ts.openClientReads, agyOpenClientRead{
		toolCallID: toolCallID,
		cleanPath:  cleanPath,
	})
}

func removeOpenClientReadLocked(ts *agyActiveTurnState, toolCallID string) {
	if ts == nil || toolCallID == "" || len(ts.openClientReads) == 0 {
		return
	}
	for i := range ts.openClientReads {
		if ts.openClientReads[i].toolCallID == toolCallID {
			ts.openClientReads = append(ts.openClientReads[:i], ts.openClientReads[i+1:]...)
			return
		}
	}
}

func (d *Driver) recordAntigravityClientReadRefused(activeTurn *agyActiveTurnState, rawPath, canonTarget string) {
	if activeTurn == nil {
		return
	}
	cleanRaw := filepath.Clean(rawPath)
	cleanCanon := filepath.Clean(canonTarget)
	activeTurn.mu.Lock()
	for i, open := range activeTurn.openClientReads {
		if open.cleanPath == cleanRaw || open.cleanPath == cleanCanon {
			activeTurn.openClientReads = append(activeTurn.openClientReads[:i], activeTurn.openClientReads[i+1:]...)
			break
		}
	}
	activeTurn.mu.Unlock()
}

func repairSubagentClientReadStatusLocked(ts *agyActiveTurnState, u agyRawToolUpdate, item *agentproto.TurnItem) {
	if ts == nil || item == nil || item.Status == "completed" {
		return
	}
	if ts.repairedClientReadIDs[u.ToolCallID] {
		item.Status = "completed"
		item.Output = ""
		return
	}
	if len(ts.servedReadPaths) == 0 || !isClientViewFileToolUpdate(u) {
		return
	}
	candidate := extractClientViewFilePath(u)
	if candidate == "" {
		return
	}
	cleanCand := filepath.Clean(candidate)
	if n := ts.servedReadPaths[cleanCand]; n > 0 {
		if n == 1 {
			delete(ts.servedReadPaths, cleanCand)
		} else {
			ts.servedReadPaths[cleanCand] = n - 1
		}
		item.Status = "completed"
		item.Output = ""
		if ts.repairedClientReadIDs == nil {
			ts.repairedClientReadIDs = make(map[string]bool)
		}
		ts.repairedClientReadIDs[u.ToolCallID] = true
	}
}

