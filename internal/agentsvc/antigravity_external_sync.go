//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/usagesvc"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *Service) revertAntigravitySession(ctx context.Context, sess agentproto.Session, beforeTurnID string) (agentproto.HydrateResult, error) {
	hist := s.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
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
	return s.applyAntigravityRewind(ctx, sess, hist, keep)
}

func (s *Service) applyAntigravityRewind(ctx context.Context, sess agentproto.Session, hist PersistedSessionHistory, keep int) (agentproto.HydrateResult, error) {
	_ = s.interruptAntigravityTurn(ctx, sess)
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)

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
	s.saveLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID, hist)

	if oldThreadID != "" {
		var cancels []context.CancelFunc
		s.agy.rt.mu.Lock()
		curClient := s.antigravityClientForThreadLocked(oldThreadID)
		delete(s.agy.rt.loadedSessions, oldThreadID)
		for _, ref := range s.agy.rt.detachedTools[oldThreadID] {
			if ref != nil && ref.tailCancel != nil {
				cancels = append(cancels, ref.tailCancel)
			}
		}
		delete(s.agy.rt.detachedTools, oldThreadID)
		s.agy.rt.mu.Unlock()
		for _, cancel := range cancels {
			cancel()
		}
		if curClient != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = curClient.SessionClose(closeCtx, oldThreadID)
			cancel()
		}
	}

	sess = s.commitRewoundSessionState(sess, oldThreadID, hist.Turns, keptMessageCount)
	return s.hydrateAntigravitySession(ctx, sess)
}

type matchedAntigravityParent struct {
	project agentproto.Project
	summary usagesvc.AntigravityConversationSummary
}

func (s *Service) collectExternalAntigravityThreads(snap agentproto.IndexSnapshot, projectID string) ([]matchedAntigravityParent, []usagesvc.AntigravityConversationSummary, error) {
	projByPath, _, err := ExternalTargetProjectsByPath(snap, projectID)
	if err != nil {
		return nil, nil, err
	}

	homeDir := s.kongCLI.homeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	summaries, err := usagesvc.ScanAntigravityConversationSummaries(s.stateDir, homeDir)
	if err != nil {
		return nil, nil, err
	}

	var parents []matchedAntigravityParent
	var children []usagesvc.AntigravityConversationSummary
	for _, sum := range summaries {
		if sum.ParentConversationID != "" {
			children = append(children, sum)
			continue
		}
		var matchedProj *agentproto.Project
		for _, wp := range sum.WorkspacePaths {
			if p, ok := LookupExternalProjectByCwd(projByPath, wp); ok {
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

// ListExternalAntigravityThreads lists Antigravity conversations matching tracked project workspaces without importing them.
func (s *Service) ListExternalAntigravityThreads(ctx context.Context, projectID string, includeArchived bool) ([]agentproto.ExternalThreadCandidate, error) {
	_ = ctx
	_ = includeArchived

	snap := s.store.Snapshot()
	parents, _, err := s.collectExternalAntigravityThreads(snap, projectID)
	if err != nil {
		return nil, err
	}
	existing := existingNativeThreadSet(snap, agentproto.EngineAntigravity)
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
		title := firstNonEmptyString(sum.Title, deriveSessionTitle(preview), "Antigravity Session")
		out = append(out, agentproto.ExternalThreadCandidate{
			ThreadID:        cid,
			Title:           title,
			Preview:         preview,
			CreatedAtMs:     sum.CreatedAtMs,
			UpdatedAtMs:     sum.LastModifiedMs,
			AlreadyImported: existing[cid],
		})
	}
	SortExternalThreadCandidates(out)
	return out, nil
}

// SyncExternalAntigravityThreads discovers Antigravity conversations across ~/.gemini/antigravity* and imports matching workspaces.
func (s *Service) SyncExternalAntigravityThreads(ctx context.Context, projectID string, includeArchived bool) (int, agentproto.IndexSnapshot, error) {
	return s.SyncExternalAntigravityThreadsSelected(ctx, projectID, includeArchived, nil)
}

// SyncExternalAntigravityThreadsSelected discovers Antigravity conversations across ~/.gemini/antigravity*
// and imports matching workspaces, optionally restricted to threadIDs when threadIDs is non-nil.
func (s *Service) SyncExternalAntigravityThreadsSelected(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	_ = ctx
	_ = includeArchived

	snap := s.store.Snapshot()
	filterSet, filtered := ThreadIDFilterSet(threadIDs)
	if filtered && len(filterSet) == 0 {
		if _, _, err := ExternalTargetProjectsByPath(snap, projectID); err != nil {
			return 0, agentproto.IndexSnapshot{}, err
		}
		return 0, s.Index(), nil
	}

	parents, children, err := s.collectExternalAntigravityThreads(snap, projectID)
	if err != nil {
		if errors.Is(err, ErrProjectNotFound) {
			return 0, agentproto.IndexSnapshot{}, err
		}
		return 0, s.Index(), err
	}

	imported := 0
	for _, item := range parents {
		sum := item.summary
		if filtered && !filterSet[strings.TrimSpace(sum.ConversationID)] {
			continue
		}
		title := firstNonEmptyString(sum.Title, deriveSessionTitle(agentproto.UnwrapAntigravityTranscriptUserText(sum.Preview)), "Antigravity Session")
		rec := agentproto.ThreadImportRecord{
			ThreadID:    sum.ConversationID,
			Title:       title,
			TitleAuto:   sum.Title == "",
			CreatedAtMs: sum.CreatedAtMs,
			UpdatedAtMs: sum.LastModifiedMs,
			Status:      "idle",
		}
		impSess, changed, iErr := s.store.ImportExternalThreadWithEngine(item.project.ID, rec, agentproto.EngineAntigravity)
		if iErr == nil {
			hist := s.loadLocalHistory(LocalHistoryNamespaceAntigravity, impSess.ID)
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
				if importedTurns := s.hydrateExternalAntigravityTranscript(sum.ConversationID, firstNonEmptyString(hist.ExternalAppDataDir, sum.AppDataDir)); len(importedTurns) > 0 {
					sanitizeAntigravityTurnsControlComments(importedTurns)
					hist.Turns = importedTurns
					dirty = true
				}
			}
			if dirty {
				s.saveLocalHistory(LocalHistoryNamespaceAntigravity, impSess.ID, hist)
			}
			if len(hist.Turns) > 0 && impSess.MessageCount == 0 {
				msgCount := countAntigravityUserTurns(hist.Turns)
				if msgCount == 0 {
					msgCount = len(hist.Turns)
				}
				_, _, _ = s.store.UpdateSession(impSess.ID, func(st *agentproto.Session) {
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
		parentSess, _, ok := s.store.FindSessionByThreadIDAny(ch.ParentConversationID)
		if !ok || parentSess.EffectiveEngine() != agentproto.EngineAntigravity {
			continue
		}
		title := firstNonEmptyString(ch.Title, agentproto.FormatSubagentDisplayTitle("", ch.AgentName, agentproto.UnwrapAntigravityTranscriptUserText(ch.Preview), ch.ConversationID))
		childSess, _, changed, uErr := s.store.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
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
			_, _, _ = s.store.UpdateSession(childSess.ID, func(st *agentproto.Session) {
				st.UserSelection.Driver = agentproto.DriverACP
				st.UserSelection.ProviderInstanceID = "acp:antigravity"
			})
			hist := s.loadLocalHistory(LocalHistoryNamespaceAntigravity, childSess.ID)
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
				if importedTurns := s.hydrateExternalAntigravityTranscript(ch.ConversationID, firstNonEmptyString(hist.ExternalAppDataDir, ch.AppDataDir)); len(importedTurns) > 0 {
					sanitizeAntigravityTurnsControlComments(importedTurns)
					hist.Turns = importedTurns
					dirty = true
				}
			}
			if dirty {
				s.saveLocalHistory(LocalHistoryNamespaceAntigravity, childSess.ID, hist)
			}
			if changed {
				imported++
			}
		}
	}

	latest := s.Index()
	if imported > 0 {
		s.notifyIndexChanged(latest)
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
	candidate := firstNonEmptyString(in.Path, in.PathCap, in.AbsPath)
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

func (s *Service) recordAntigravityClientReadRefused(activeTurn *agyActiveTurnState, rawPath, canonTarget string) {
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

func osUserHomeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

func listSkillDirectory(dir, scope string) []agentproto.SkillMeta {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []agentproto.SkillMeta
	for _, entry := range entries {
		skillPath := filepath.Join(dir, entry.Name(), "SKILL.md")
		raw, rErr := os.ReadFile(skillPath)
		if rErr != nil {
			continue
		}
		name, desc := parseSkillFrontmatter(string(raw), entry.Name())
		if name == "" {
			continue
		}
		shortDesc := desc
		if utf8.RuneCountInString(shortDesc) > 100 {
			runes := []rune(shortDesc)
			shortDesc = strings.TrimSpace(string(runes[:99])) + "…"
		}
		out = append(out, agentproto.SkillMeta{
			Name:             name,
			Description:      desc,
			ShortDescription: shortDesc,
			Path:             skillPath,
			Scope:            scope,
			Enabled:          true,
		})
	}
	return out
}

func parseSkillFrontmatter(content, fallbackName string) (name, description string) {
	name = fallbackName
	trimmed := strings.TrimLeft(content, "\ufeff \t\r\n")
	if !strings.HasPrefix(trimmed, "---") {
		return name, ""
	}
	rest := trimmed[3:]
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return name, ""
	}
	block := rest[:endIdx]
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch key {
		case "name":
			if val != "" {
				name = val
			}
		case "description":
			if val != "" {
				description = val
			}
		}
	}
	return name, description
}

func fuzzySearchWorkspaceFilesLocal(rootPath, query string, limit int) []agentproto.FuzzyFileHit {
	cleanQuery := strings.ToLower(strings.TrimSpace(query))
	if cleanQuery == "" {
		return listShallowWorkspaceFiles(rootPath, limit)
	}
	type dirFrame struct {
		rel   string
		depth int
	}
	queue := []dirFrame{{rel: "", depth: 0}}
	visitedDirs := 0
	const maxVisited = 256
	const maxDepth = 6

	var hits []agentproto.FuzzyFileHit
	for len(queue) > 0 && visitedDirs < maxVisited && len(hits) < limit*4 {
		frame := queue[0]
		queue = queue[1:]
		visitedDirs++

		fullDir := rootPath
		if frame.rel != "" {
			fullDir = filepath.Join(rootPath, frame.rel)
		}
		entries, err := os.ReadDir(fullDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				switch name {
				case ".git", "node_modules", "build", "vendor", ".next", "dist", "target":
					continue
				}
				if frame.depth < maxDepth {
					relSub := name
					if frame.rel != "" {
						relSub = filepath.Join(frame.rel, name)
					}
					queue = append(queue, dirFrame{rel: relSub, depth: frame.depth + 1})
				}
				continue
			}
			relPath := name
			if frame.rel != "" {
				relPath = filepath.ToSlash(filepath.Join(frame.rel, name))
			}
			if score, indices, matched := matchSubsequenceScore(relPath, cleanQuery); matched {
				hits = append(hits, agentproto.FuzzyFileHit{
					Root:     rootPath,
					Path:     relPath,
					FileName: name,
					Score:    score,
					Indices:  indices,
				})
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Path < hits[j].Path
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func matchSubsequenceScore(candidate, lowerQuery string) (int32, []int, bool) {
	lowerCand := strings.ToLower(candidate)
	qRunes := []rune(lowerQuery)
	if len(qRunes) == 0 {
		return 0, nil, true
	}
	indices := make([]int, 0, len(qRunes))
	qi := 0
	score := int32(100)
	prevMatch := -2
	charIdx := 0
	for _, r := range lowerCand {
		if qi < len(qRunes) && r == qRunes[qi] {
			indices = append(indices, charIdx)
			if charIdx == prevMatch+1 {
				score += 15
			}
			if charIdx == 0 || lowerCand[max(0, charIdx-1)] == '/' || lowerCand[max(0, charIdx-1)] == '_' || lowerCand[max(0, charIdx-1)] == '-' {
				score += 10
			}
			prevMatch = charIdx
			qi++
		}
		charIdx++
	}
	if qi < len(qRunes) {
		return 0, nil, false
	}
	score -= int32(min(len(candidate), 80))
	return score, indices, true
}
