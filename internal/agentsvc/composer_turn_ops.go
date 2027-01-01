//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const crossEngineSteerStopTimeout = 8 * time.Second

// SteerTurn injects a steering message into an active turn, switches engines when
// opts.Engine differs from the running engine, or falls back to starting a new turn.
func (s *Service) SteerTurn(ctx context.Context, opts agentproto.StartTurnOptions) (agentproto.Session, string, error) {
	sess, turnID, _, err := s.SteerTurnDetailed(ctx, opts)
	return sess, turnID, err
}

// SteerTurnDetailed injects a steering message into an active turn (steered == true),
// applies a selection change through the live provider when it supports that,
// restarts the turn on the new selection when it does not, or falls back to
// starting a new turn when idle (steered == false).
func (s *Service) SteerTurnDetailed(ctx context.Context, opts agentproto.StartTurnOptions) (agentproto.Session, string, bool, error) {
	return s.steerTurn(ctx, opts, false)
}

// steerTurn is SteerTurnDetailed. noted says that a bot was told already that
// the user wrote this.
func (s *Service) steerTurn(ctx context.Context, opts agentproto.StartTurnOptions, noted bool) (agentproto.Session, string, bool, error) {
	if err := s.checkSessionCreationPolicy(opts.SessionID); err != nil {
		return agentproto.Session{}, "", false, err
	}
	trimmedPrompt := strings.TrimSpace(opts.Prompt)
	_, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		return agentproto.Session{}, "", false, errors.New("prompt must not be empty")
	}

	sess, _, ok := s.store.FindSession(opts.SessionID)
	if !ok {
		return agentproto.Session{}, "", false, ErrSessionNotFound
	}
	if sess.ResourcePaused() {
		return sess, "", false, agentproto.ErrResourcePaused
	}
	if err := s.declineRedirectedApprovals(ctx, sess.ID, opts.DeclineRequestIDs); err != nil {
		return agentproto.Session{}, "", false, err
	}
	if !noted {
		s.noteBotUserMessage(ctx, sess.ID, opts.Prompt, opts.ClientMessageID, opts.Media)
	}
	// A turn of a bot's chat runs with the effort for talking, so a message
	// into it finds nothing changed.
	target := s.talkingSelection(sess, steerTargetSelection(sess, opts))
	live := s.liveProviderSelection(sess)
	if opts.ForceSelectionSwitch {
		s.keepTurnSelection(sess.ID, false)
	} else if live.available && s.turnKeepsSelection(sess.ID) {
		target = live.profile
	}
	liveEngine := sess.EffectiveEngine()
	if live.available {
		liveEngine = live.engine
	}
	engineSwitch := agentproto.EngineForProfile(target) != liveEngine
	selectionSwitch := live.available && selectionSwitchRequired(target, live.profile, opts.ForceModel)
	// An authoritative empty model is a deliberate switch to the provider
	// default. Restart instead of steering, because a steer keeps the live
	// model when the request model is empty.
	if engineSwitch || (selectionSwitch && (opts.ForceModel || !canSteerSelectionSwitch(target, live.profile, live))) {
		return s.restartTurnForSelectionSwitch(ctx, sess, opts)
	}
	if sess.Status == "running" {
		if _, proj, okProj := s.store.FindSession(opts.SessionID); okProj {
			cwd := s.resolveSessionCwd(sess, proj)
			opts.Skills = s.ResolveInlinePromptSkills(cwd, opts.Prompt, opts.Skills)
		}
	}
	steerOpts := opts
	steerOpts.Engine = agentproto.EngineForProfile(target)
	steerOpts.Model = target.Model
	steerOpts.ReasoningEffort = target.Effort
	steerOpts.ServiceTier = target.ServiceTier
	steerOpts.ContextWindow = target.ContextWindow
	steerOpts.AlwaysThinking = cloneOptionalBool(target.AlwaysThinking)
	steerOpts.Ultracode = target.Ultracode
	if turnID := s.activeTurn(sess.ID); sess.Status == "running" && !selectionSwitch && s.holdBotMessage(sess, turnID, steerOpts) {
		s.rememberSteeredMessage(sess.ID, opts.ClientMessageID, turnID)
		return sess, turnID, true, nil
	}
	if psSess, psTurnID, psSteered, handled, psErr := s.steerLiveProviderSession(ctx, sess, steerOpts, nil); handled {
		if psErr != nil {
			if selectionSwitch && errors.Is(psErr, ErrSelectionSwitchRequiresRestart) {
				return s.restartTurnForSelectionSwitch(ctx, sess, opts)
			}
			return agentproto.Session{}, "", false, psErr
		}
		if psSteered {
			if turnOriginForPrompt(opts.Prompt, false) == TurnOriginUser {
				s.markTurnUserSteered(sess.ID)
			}
			s.rememberSteeredMessage(sess.ID, opts.ClientMessageID, psTurnID)
		}
		return psSess, psTurnID, psSteered, nil
	}
	startOpts := opts
	if latest, _, found := s.store.FindSession(opts.SessionID); found {
		startOpts = startTurnOptionsWithSelection(opts, steerTargetSelection(latest, opts))
	} else {
		startOpts = startTurnOptionsWithSelection(opts, target)
	}
	startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, startOpts.SessionID, startOpts.Prompt, startOpts.ToTurnOptions())
	return startedSess, startedTurn, false, err
}

// rememberSteeredMessage remembers for a client_message_id which turn took the
// message. Without this, a queued message that was steered into the running
// turn leaves its replay record pointing at the removed queue item, and a late
// retry enqueues it again.
func (s *Service) rememberSteeredMessage(sessionID, clientMessageID, turnID string) {
	if strings.TrimSpace(turnID) == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	s.rememberClientTurnStartLocked(sessionID, clientMessageID, turnID)
	s.turnRT.runtimeMu.Unlock()
}

// restartTurnForSelectionSwitch stops the old turn and starts a fresh one with
// the newest selection. It is used when the live provider cannot switch the
// selection through steer, including cross-engine switches.
func (s *Service) restartTurnForSelectionSwitch(ctx context.Context, sess agentproto.Session, opts agentproto.StartTurnOptions) (agentproto.Session, string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !opts.ForceSelectionSwitch && s.hasBackgroundWorkForSession(sess.ID, time.Now()) {
		return agentproto.Session{}, "", false, errors.New("The running agent still has background agents or commands, and switching would end them. Wait for them to finish, or press Stop, then send the message again.")
	}

	handoff, ok := s.beginCrossEngineSteerHandoff(sess.ID, crossEngineSteerStopping)
	if !ok {
		return agentproto.Session{}, "", false, errors.New("cross-engine steer already in progress")
	}
	started := false
	defer func() {
		s.endCrossEngineSteerHandoff(sess.ID, handoff)
		if !started {
			s.releaseHeldTurnCompletion(sess.ID, 0, false, "", "")
		}
	}()

	latest, _, found := s.store.FindSession(sess.ID)
	if !found {
		return agentproto.Session{}, "", false, ErrSessionNotFound
	}
	if latest.ResourcePaused() {
		return latest, "", false, agentproto.ErrResourcePaused
	}

	wasBackendBusy := s.hasActiveTurnOrWorkForSession(sess.ID)
	if wasBackendBusy || (latest.Status == "running" && !s.hasHeldTurnCompletion(sess.ID)) {
		intrErr := s.interruptTurn(ctx, sess.ID, false)
		if wasBackendBusy {
			if waitErr := s.waitForCrossEngineSteerSettle(ctx, sess.ID, handoff); waitErr != nil {
				if intrErr != nil {
					return agentproto.Session{}, "", false, errors.Join(intrErr, waitErr)
				}
				return agentproto.Session{}, "", false, waitErr
			}
		} else if intrErr != nil && ctx.Err() != nil {
			return agentproto.Session{}, "", false, intrErr
		}
	}

	// Keep the handoff registered in launching phase while StartTurnWithOptions
	// opens the target provider and starts the new turn so ActiveTurnCount() never
	// dips to 0 and idle server-restart monitors cannot interrupt the switch.
	s.markCrossEngineSteerLaunching(sess.ID, handoff)

	startOpts := opts
	if refreshed, _, found := s.store.FindSession(opts.SessionID); found {
		startOpts = startTurnOptionsWithSelection(opts, steerTargetSelection(refreshed, opts))
	} else {
		startOpts = startTurnOptionsWithSelection(opts, steerTargetSelection(latest, opts))
	}
	startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, startOpts.SessionID, startOpts.Prompt, startOpts.ToTurnOptions())
	if err != nil {
		return agentproto.Session{}, "", false, err
	}
	started = true
	return startedSess, startedTurn, false, nil
}

// steerProviderTurn gives a message to the running turn. Some agents take one in
// only by ending that turn and starting another. That end is not the end of the
// session's work, so whoever waits for the work goes on waiting.
func (s *Service) steerProviderTurn(ctx context.Context, ps ProviderSession, live agentproto.ExecutionProfile, req ProviderTurnRequest) (string, bool, error) {
	if drv, ok := s.DriverForProfile(live); ok && CapabilitiesForDriver(drv).SupportsNonDestructiveSteer {
		return ps.SteerTurn(ctx, req)
	}
	handoff, ok := s.beginCrossEngineSteerHandoff(req.SessionID, crossEngineSteerRestarting)
	if !ok { // another message is on its way in
		return ps.SteerTurn(ctx, req)
	}
	turnID, steered, err := ps.SteerTurn(ctx, req)
	s.endCrossEngineSteerHandoff(req.SessionID, handoff)
	if err != nil {
		select {
		case <-handoff.settled: // cut, and nothing runs in its place
			s.releaseHeldTurnCompletion(req.SessionID, 0, false, "", "")
			s.triggerSessionWakeOnDone(req.SessionID, "interrupted", "")
		default:
		}
	}
	return turnID, steered, err
}

func (s *Service) waitForCrossEngineSteerSettle(ctx context.Context, sessionID string, handoff *crossEngineSteerHandoff) error {
	select {
	case <-handoff.settled:
		return nil
	default:
	}
	timer := time.NewTimer(crossEngineSteerStopTimeout)
	defer timer.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-handoff.settled:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			if !s.hasActiveTurnOrWorkForSession(sessionID) {
				return nil
			}
			return errors.New("timed out waiting for the active turn to stop before switching engines")
		case <-ticker.C:
			if !s.hasActiveTurnOrWorkForSession(sessionID) && !s.hasHeldTurnCompletion(sessionID) {
				if cur, _, ok := s.store.FindSession(sessionID); !ok || cur.Status != "running" {
					return nil
				}
			}
		}
	}
}

// SearchFiles searches files in projectID via Codex fuzzy file search, with shallow empty-query fallback.
func (s *Service) SearchFiles(ctx context.Context, projectID, query string, limit int) ([]agentproto.FuzzyFileHit, error) {
	proj, ok := s.store.FindProject(projectID)
	if !ok {
		return nil, ErrProjectNotFound
	}
	if limit <= 0 {
		limit = defaultFileSearchLimit
	} else if limit > maxFileSearchLimit {
		limit = maxFileSearchLimit
	}

	var hits []agentproto.FuzzyFileHit
	if drv, ok := s.DriverForEngine(agentproto.EngineCodex); ok && drv != nil {
		if ws, ok := drv.(WorkspaceFileSearcher); ok && ws != nil {
			res, err := ws.SearchFiles(ctx, []string{proj.RootPath}, query, limit)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, err
			}
			hits = res
		} else {
			hits = fuzzySearchWorkspaceFilesLocal(proj.RootPath, query, limit)
		}
	} else {
		hits = fuzzySearchWorkspaceFilesLocal(proj.RootPath, query, limit)
	}

	if len(hits) == 0 && strings.TrimSpace(query) == "" {
		hits = listShallowWorkspaceFiles(proj.RootPath, limit)
	}
	if hits == nil {
		return []agentproto.FuzzyFileHit{}, nil
	}
	return hits, nil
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

func listShallowWorkspaceFiles(rootPath string, limit int) []agentproto.FuzzyFileHit {
	if limit <= 0 || rootPath == "" {
		return []agentproto.FuzzyFileHit{}
	}
	type dirFrame struct {
		rel   string
		depth int
	}
	queue := []dirFrame{{rel: "", depth: 0}}
	visitedDirs := 0
	hits := make([]agentproto.FuzzyFileHit, 0, limit)

	for len(queue) > 0 && len(hits) < limit && visitedDirs < shallowWalkMaxVisited {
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
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
		for _, entry := range entries {
			if len(hits) >= limit {
				break
			}
			name := entry.Name()
			if entry.IsDir() {
				switch name {
				case ".git", "node_modules", "build", "vendor":
					continue
				}
				if frame.depth < shallowWalkMaxDepth {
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
			hits = append(hits, agentproto.FuzzyFileHit{
				Root:     rootPath,
				Path:     relPath,
				FileName: name,
				Score:    0,
			})
		}
	}
	return hits
}

// ListSkills returns merged skills scoped to projectID across engines (legacy union view),
// backed by a per-project cache unless forceReload is true.
func (s *Service) ListSkills(ctx context.Context, projectID string, forceReload bool) ([]agentproto.SkillMeta, error) {
	return s.ListSkillsForEngine(ctx, projectID, "", forceReload)
}

// ListSkillsForEngine returns skills actually available to `engine` in `projectID`
// (or the legacy cross-engine union when `engine == ""`), backed by a cache keyed by `(rootPath, engine)`.
// Without a project it returns the personal skills of this computer, which an agent that works on
// the project of another computer has too.
func (s *Service) ListSkillsForEngine(ctx context.Context, projectID, engine string, forceReload bool) ([]agentproto.SkillMeta, error) {
	normEng := ""
	if strings.TrimSpace(engine) != "" {
		normEng = agentproto.NormalizeEngine(engine)
	}
	proj := agentproto.Project{RootPath: s.userHomeDir()}
	if projectID != "" || normEng == "" {
		var ok bool
		if proj, ok = s.store.FindProject(projectID); !ok {
			return nil, ErrProjectNotFound
		}
	}
	cacheKey := filepath.Clean(proj.RootPath)
	if normEng != "" {
		cacheKey += "\x00" + normEng
	}
	if !forceReload {
		if cached, hit := s.skills.Get(cacheKey); hit {
			return cached, nil
		}
	}

	storeAndReturn := func(list []agentproto.SkillMeta) ([]agentproto.SkillMeta, error) {
		s.skills.Put(cacheKey, list)
		return list, nil
	}

	if normEng != "" {
		if normEng == agentproto.EngineCodex && forceReload {
			if drv, ok := s.DriverForEngine(agentproto.EngineCodex); ok && drv != nil {
				if rp, ok := drv.(SkillsReloadProvider); ok && rp != nil {
					skills, err := rp.ListProjectSkillsReload(ctx, proj.RootPath, true)
					if err != nil {
						return nil, err
					}
					return storeAndReturn(skills)
				}
			}
		}
		skills, err := s.ProviderSkills(ctx, normEng, "", proj.RootPath)
		if err != nil {
			return nil, err
		}
		return storeAndReturn(skills)
	}

	if drv, ok := s.DriverForEngine(agentproto.EngineCodex); ok && drv != nil {
		if rp, ok := drv.(SkillsReloadProvider); ok && rp != nil {
			skills, err := rp.ListUnionProjectSkills(ctx, proj, forceReload)
			if err != nil {
				return nil, err
			}
			return storeAndReturn(skills)
		}
	}
	localSkills := s.listLocalAndAntigravitySkills(proj.RootPath)
	claudeSkills, _ := s.ProviderSkills(ctx, agentproto.EngineClaude, "", proj.RootPath)
	seenLocal := make(map[string]bool, len(localSkills))
	for _, lsk := range localSkills {
		seenLocal[strings.ToLower(lsk.Name)] = true
	}
	for _, csk := range claudeSkills {
		if !seenLocal[strings.ToLower(csk.Name)] {
			seenLocal[strings.ToLower(csk.Name)] = true
			localSkills = append(localSkills, csk)
		}
	}
	return storeAndReturn(localSkills)
}

func (s *Service) invalidateSkillsCache() {
	s.skills.Clear()
}

// compactableProviderSession is implemented by ProviderSessions that support native
// manual context compaction (e.g. Pi RPC `{"type":"compact"}`).
type compactableProviderSession interface {
	Compact(ctx context.Context) error
}

// CompactSession triggers thread context compaction for sessionID through the registered
// ProviderDriver or live ProviderSession optional capability interface.
func (s *Service) CompactSession(ctx context.Context, sessionID string) error {
	if err := s.checkSessionCreationPolicy(sessionID); err != nil {
		return err
	}
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sessionID]
	s.providers.providerMu.Unlock()
	if managed != nil && managed.ps != nil && managed.ps.Alive() {
		if cs, ok := managed.ps.(compactableProviderSession); ok {
			s.noteCompactionRequested(sess.ID)
			if err := cs.Compact(ctx); err != nil {
				s.clearPreCompactionTokens(sess.ID)
				return fmt.Errorf("compact session: %w", err)
			}
			s.emitEvent(agentproto.SessionEvent{
				Type:      "compacted",
				SessionID: sess.ID,
				ThreadID:  managed.ps.NativeThreadID(),
				Status:    "completed",
			})
			return nil
		}
	}
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if cd, ok := drv.(CompactableDriver); ok {
			return s.withProjectFolder(ctx, sess, proj, func(sess agentproto.Session, proj agentproto.Project) error {
				return cd.CompactSession(ctx, sess, proj)
			})
		}
		if CapabilitiesForDriver(drv).SupportsManualCompact {
			return errors.New("Session is not active yet; send a message first")
		}
	}
	return errors.New("Manual compaction is not supported by this CLI runtime")
}

func (s *Service) clearActiveTurnIfMatch(sessionID, turnID string) {
	if sessionID == "" || turnID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	cleared := false
	if s.turnRT.activeTurnBySession[sessionID] == turnID {
		delete(s.turnRT.activeTurnBySession, sessionID)
		delete(s.turnRT.turnStartedAt, turnKey{sessionID: sessionID, turnID: turnID})
		cleared = true
	}
	idle := cleared && len(s.turnRT.activeTurnBySession) == 0 && len(s.turnRT.startingTurnBySession) == 0
	s.turnRT.runtimeMu.Unlock()
	if idle {
		s.maybeRecycleDeferredDaemonAsync()
	}
	if cleared {
		s.rescheduleAutoArchive()
	}
}
