//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const crossEngineSteerStopTimeout = 8 * time.Second

// SteerTurn injects a steering message into an active turn, switches engines when
// opts.Engine differs from the running engine, or falls back to starting a new turn.
func (s *Service) SteerTurn(ctx context.Context, opts StartTurnOptions) (Session, string, error) {
	sess, turnID, _, err := s.SteerTurnDetailed(ctx, opts)
	return sess, turnID, err
}

// SteerTurnDetailed injects a steering message into an active turn (steered == true),
// interrupts and hands off to opts.Engine when steering across engines (steered == false),
// or falls back to starting a new turn when idle (steered == false).
func (s *Service) SteerTurnDetailed(ctx context.Context, opts StartTurnOptions) (Session, string, bool, error) {
	trimmedPrompt := strings.TrimSpace(opts.Prompt)
	_, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		return Session{}, "", false, errors.New("prompt must not be empty")
	}

	sess, _, ok := s.store.FindSession(opts.SessionID)
	if !ok {
		return Session{}, "", false, ErrSessionNotFound
	}
	if sess.ResourcePaused() {
		return sess, "", false, ErrResourcePaused
	}
	if targetEngine := strings.TrimSpace(opts.Engine); targetEngine != "" && NormalizeEngine(targetEngine) != sess.EffectiveEngine() {
		return s.steerCrossEngineTurn(ctx, sess, opts)
	}
	if sess.Status == "running" {
		if _, proj, okProj := s.store.FindSession(opts.SessionID); okProj {
			cwd := s.resolveSessionCwd(sess, proj)
			opts.Skills = s.ResolveInlinePromptSkills(proj.ID, cwd, opts.Prompt, opts.Skills)
			cleanSkills = normalizeSkillInputs(opts.Skills)
		}
	}
	if psSess, psTurnID, psSteered, handled, psErr := s.steerLiveProviderSession(ctx, sess, opts); handled {
		if psErr != nil {
			return Session{}, "", false, psErr
		}
		if psSteered {
			s.resetSchedulerLoopCount(sess.ID)
			s.NotifyUserInterjection(sess.ID, opts.Prompt)
		}
		return psSess, psTurnID, psSteered, nil
	}
	startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.toTurnOptions())
	return startedSess, startedTurn, false, err
}

func (s *Service) steerCrossEngineTurn(ctx context.Context, sess Session, opts StartTurnOptions) (Session, string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.liveProviderSessionHasBackgroundTasks(sess.ID) {
		return Session{}, "", false, errors.New("The previous provider is still running background agents or commands, and switching would end them. Wait for them to finish, or press Stop, then send the message again.")
	}

	handoff, ok := s.beginCrossEngineSteerHandoff(sess.ID)
	if !ok {
		return Session{}, "", false, errors.New("cross-engine steer already in progress")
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
		return Session{}, "", false, ErrSessionNotFound
	}
	if latest.ResourcePaused() {
		return latest, "", false, ErrResourcePaused
	}

	wasBackendBusy := s.hasActiveTurnOrWorkForSession(sess.ID)
	if wasBackendBusy || (latest.Status == "running" && !s.hasHeldTurnCompletion(sess.ID)) {
		intrErr := s.interruptTurn(ctx, sess.ID, false)
		if wasBackendBusy {
			if waitErr := s.waitForCrossEngineSteerSettle(ctx, sess.ID, handoff); waitErr != nil {
				if intrErr != nil {
					return Session{}, "", false, errors.Join(intrErr, waitErr)
				}
				return Session{}, "", false, waitErr
			}
		} else if intrErr != nil && ctx.Err() != nil {
			return Session{}, "", false, intrErr
		}
	}

	// Keep the handoff registered in launching phase while StartTurnWithOptions
	// opens the target provider and starts the new turn so ActiveTurnCount() never
	// dips to 0 and idle server-restart monitors cannot interrupt the switch.
	s.markCrossEngineSteerLaunching(sess.ID, handoff)

	startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.toTurnOptions())
	if err != nil {
		return Session{}, "", false, err
	}
	started = true
	s.NotifyUserInterjection(sess.ID, opts.Prompt)
	return startedSess, startedTurn, false, nil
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

func (s *Service) steerCodexTurn(ctx context.Context, sess Session, opts StartTurnOptions) (Session, string, bool, error) {
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)

	threadID := sess.ActiveNativeThreadID()
	expectedTurnID := s.activeTurn(sess.ID)
	proc, _, hasProc := s.currentProc()
	if sess.Status != "running" || threadID == "" || expectedTurnID == "" || !hasProc || proc == nil {
		startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.toTurnOptions())
		return startedSess, startedTurn, false, err
	}

	cleanMedia = s.prepareSessionMediaForSend(sess.ID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)
	wirePrompt := orchestratorExecuteSteerDirective(sess, opts.Prompt)
	if extra := strings.TrimSpace(opts.ExtraContext); extra != "" {
		if !strings.Contains(extra, "<kong_scheduler_context>") {
			extra = "<kong_scheduler_context>\n" + extra + "\n</kong_scheduler_context>"
		}
		wirePrompt = extra + "\n\n" + wirePrompt
	}
	inputs := buildTurnInputs(wirePrompt, cleanMedia, cleanSkills, cleanMentions)
	clientMsgID := newID("steer")

	// Pre-register the steer marker BEFORE calling Turn.Steer so item/started notifications
	// arriving before the RPC response returns are immediately deduplicated by clientID.
	s.recordSteeredTurnItem(sess.ID, steeredTurnMarker{
		turnID:      expectedTurnID,
		clientID:    clientMsgID,
		prompt:      opts.Prompt,
		attachments: cleanAttachments,
		media:       cleanMedia,
		skills:      cleanSkills,
		mentions:    cleanMentions,
	})

	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	s.recordCodexWireRPC(sess.ID, threadID, "turn/steer", sess.UserSelection.Model, sess.UserSelection.Effort, "turn/steer", wirePrompt)
	resp, err := proc.Client.Turn.Steer(rpcCtx, protocol.TurnSteerParams{
		ThreadID:            threadID,
		ExpectedTurnID:      expectedTurnID,
		Input:               inputs,
		ClientUserMessageID: protocol.Ptr(clientMsgID),
	})
	cancel()
	if err != nil {
		s.removeSteeredTurnItem(sess.ID, clientMsgID)
		if ctx.Err() != nil {
			return Session{}, "", false, err
		}
		if shouldFallbackSteerToStart(err) {
			s.clearActiveTurnIfMatch(sess.ID, expectedTurnID)
			startedSess, startedTurn, startErr := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.toTurnOptions())
			return startedSess, startedTurn, false, startErr
		}
		return Session{}, "", false, err
	}

	turnID := resp.TurnID
	if turnID == "" {
		turnID = expectedTurnID
	}
	if turnID != expectedTurnID {
		s.updateSteeredTurnItemTurnID(sess.ID, clientMsgID, turnID)
	}

	// Flush all buffered deltas from the interrupted/prior segment before appending the steered user message.
	s.batcher.FlushTurn(sess.ID, expectedTurnID)
	if turnID != "" && turnID != expectedTurnID {
		s.batcher.FlushTurn(sess.ID, turnID)
	}

	steeredItem := TurnItem{
		ID:          clientMsgID,
		Kind:        "user",
		Phase:       "steer",
		Text:        opts.Prompt,
		Attachments: append([]string(nil), cleanAttachments...),
		Media:       append([]MediaInput(nil), cleanMedia...),
		Skills:      append([]SkillInput(nil), cleanSkills...),
		Mentions:    append([]MentionInput(nil), cleanMentions...),
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	itemCopy := steeredItem
	s.emitEvent(SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    steeredItem.ID,
		Phase:     "steer",
		Text:      opts.Prompt,
		Status:    "user",
		Item:      &itemCopy,
	})
	// Emit scheduler interjection notice AFTER the user steer bubble so the
	// reminder card renders directly underneath the sent message.
	s.resetSchedulerLoopCount(sess.ID)
	s.NotifyUserInterjection(sess.ID, opts.Prompt)

	if latest, _, ok := s.store.FindSession(sess.ID); ok {
		sess = latest
	}
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	return sess, turnID, true, nil
}

func shouldFallbackSteerToStart(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) {
		msg := strings.ToLower(rpcErr.Message())
		if isInactiveTurnMessage(msg) {
			return true
		}
	}
	return isInactiveTurnMessage(strings.ToLower(err.Error()))
}

func isInactiveTurnMessage(msg string) bool {
	for _, needle := range []string{
		"inactive",
		"no active turn",
		"not running",
		"not in progress",
		"already completed",
		"already finished",
		"already ended",
		"turn finished",
		"turn completed",
		"expectedturnid",
		"expected turn",
		"turn mismatch",
		"turn not found",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func (s *Service) beginProjectFileSearch(projectID string, cancel context.CancelFunc) (string, uint64) {
	seq := searchSeq.Add(1)
	s.bgSearch.searchMu.Lock()
	if prev := s.bgSearch.searchInFlight[projectID]; prev != nil && prev.cancel != nil {
		prev.cancel()
	}
	s.bgSearch.searchInFlight[projectID] = &inFlightFileSearch{seq: seq, cancel: cancel}
	s.bgSearch.searchMu.Unlock()
	return "search:" + projectID, seq
}

func (s *Service) endProjectFileSearch(projectID string, seq uint64) {
	s.bgSearch.searchMu.Lock()
	if cur := s.bgSearch.searchInFlight[projectID]; cur != nil && cur.seq == seq {
		delete(s.bgSearch.searchInFlight, projectID)
	}
	s.bgSearch.searchMu.Unlock()
}

// SearchFiles searches files in projectID via Codex fuzzy file search, with shallow empty-query fallback.
func (s *Service) SearchFiles(ctx context.Context, projectID, query string, limit int) ([]FuzzyFileHit, error) {
	proj, ok := s.store.FindProject(projectID)
	if !ok {
		return nil, ErrProjectNotFound
	}
	if limit <= 0 {
		limit = defaultFileSearchLimit
	} else if limit > maxFileSearchLimit {
		limit = maxFileSearchLimit
	}

	searchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	token, seq := s.beginProjectFileSearch(proj.ID, cancel)
	defer s.endProjectFileSearch(proj.ID, seq)

	proc, _, err := s.ensureProcess(searchCtx)
	if err != nil {
		if searchCtx.Err() != nil {
			return nil, searchCtx.Err()
		}
		return fuzzySearchWorkspaceFilesLocal(proj.RootPath, query, limit), nil
	}

	rpcCtx, rpcCancel := context.WithTimeout(searchCtx, fuzzySearchWaitTimeout)
	resp, err := proc.Client.FuzzyFileSearch.Search(rpcCtx, protocol.FuzzyFileSearchParams{
		Query:             query,
		Roots:             []string{proj.RootPath},
		CancellationToken: protocol.Ptr(token),
	})
	rpcCancel()
	if err != nil {
		if searchCtx.Err() != nil {
			return nil, searchCtx.Err()
		}
		return nil, err
	}

	hits := make([]FuzzyFileHit, 0, min(len(resp.Files), limit))
	for _, f := range resp.Files {
		if len(hits) >= limit {
			break
		}
		root := f.Root
		if root == "" {
			root = proj.RootPath
		}
		fileName := f.FileName
		if fileName == "" {
			fileName = filepath.Base(f.Path)
		}
		var indices []int
		if f.Indices != nil && len(*f.Indices) > 0 {
			indices = make([]int, len(*f.Indices))
			for i, idx := range *f.Indices {
				indices[i] = int(idx)
			}
		}
		hits = append(hits, FuzzyFileHit{
			Root:     root,
			Path:     f.Path,
			FileName: fileName,
			Score:    int32(f.Score),
			Indices:  indices,
		})
	}

	if len(hits) == 0 && strings.TrimSpace(query) == "" {
		hits = listShallowWorkspaceFiles(proj.RootPath, limit)
	}
	if hits == nil {
		return []FuzzyFileHit{}, nil
	}
	return hits, nil
}

func listShallowWorkspaceFiles(rootPath string, limit int) []FuzzyFileHit {
	if limit <= 0 || rootPath == "" {
		return []FuzzyFileHit{}
	}
	type dirFrame struct {
		rel   string
		depth int
	}
	queue := []dirFrame{{rel: "", depth: 0}}
	visitedDirs := 0
	hits := make([]FuzzyFileHit, 0, limit)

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
			hits = append(hits, FuzzyFileHit{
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
func (s *Service) ListSkills(ctx context.Context, projectID string, forceReload bool) ([]SkillMeta, error) {
	return s.ListSkillsForEngine(ctx, projectID, "", forceReload)
}

// ListSkillsForEngine returns skills actually available to `engine` in `projectID`
// (or the legacy cross-engine union when `engine == ""`), backed by a cache keyed by `(rootPath, engine)`.
func (s *Service) ListSkillsForEngine(ctx context.Context, projectID, engine string, forceReload bool) ([]SkillMeta, error) {
	proj, ok := s.store.FindProject(projectID)
	if !ok {
		return nil, ErrProjectNotFound
	}
	normEng := ""
	if strings.TrimSpace(engine) != "" {
		normEng = NormalizeEngine(engine)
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

	storeAndReturn := func(list []SkillMeta) ([]SkillMeta, error) {
		s.skills.Put(cacheKey, list)
		return list, nil
	}

	if normEng != "" {
		if normEng == EngineCodex && forceReload {
			skills, err := s.listCodexSkillsForProject(ctx, proj, true)
			if err != nil {
				return nil, err
			}
			return storeAndReturn(skills)
		}
		skills, err := s.ProviderSkills(ctx, normEng, "", proj.RootPath)
		if err != nil {
			return nil, err
		}
		return storeAndReturn(skills)
	}

	skills, err := s.listUnionSkillsForProject(ctx, proj, forceReload)
	if err != nil {
		return nil, err
	}
	return storeAndReturn(skills)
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
			s.emitEvent(SessionEvent{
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
			return cd.CompactSession(ctx, sess, proj)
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
}

func userInputsMediaAndSkills(inputs []protocol.UserInput) ([]MediaInput, []string, []SkillInput) {
	var media []MediaInput
	var skills []SkillInput
	for _, raw := range inputs {
		switch in := raw.(type) {
		case *protocol.LocalImageUserInput:
			if in != nil && strings.TrimSpace(in.Path) != "" {
				m := MediaInput{
					Kind: MediaKindLocalImage,
					Path: filepath.Clean(strings.TrimSpace(in.Path)),
				}
				if in.Detail != nil {
					m.Detail = NormalizeImageDetail(string(*in.Detail))
				}
				media = append(media, m)
			}
		case *protocol.ImageUserInput:
			if in != nil {
				u := strings.TrimSpace(derefString(in.URL))
				fid := strings.TrimSpace(derefString(in.FileID))
				if u != "" || fid != "" {
					m := MediaInput{
						Kind:   MediaKindImage,
						URL:    u,
						FileID: fid,
					}
					if in.Detail != nil {
						m.Detail = NormalizeImageDetail(string(*in.Detail))
					}
					media = append(media, m)
				}
			}
		case *protocol.LocalAudioUserInput:
			if in != nil && strings.TrimSpace(in.Path) != "" {
				media = append(media, MediaInput{
					Kind: MediaKindLocalAudio,
					Path: filepath.Clean(strings.TrimSpace(in.Path)),
				})
			}
		case *protocol.AudioUserInput:
			if in != nil {
				u := strings.TrimSpace(derefString(in.URL))
				fid := strings.TrimSpace(derefString(in.FileID))
				if u != "" || fid != "" {
					media = append(media, MediaInput{
						Kind:   MediaKindAudio,
						URL:    u,
						FileID: fid,
					})
				}
			}
		case *protocol.MentionUserInput:
			if in != nil {
				pth := cleanPathPreservingURI(in.Path)
				name := strings.TrimSpace(in.Name)
				if !isSchemeURI(pth) && (pth != "" || name != "") {
					media = append(media, MediaInput{
						Kind: MediaKindFile,
						Path: pth,
						Name: name,
					})
				}
			}
		case *protocol.SkillUserInput:
			if in != nil && (in.Name != "" || in.Path != "") {
				skills = append(skills, SkillInput{Name: in.Name, Path: in.Path})
			}
		}
	}
	return media, syncAttachmentsFromMedia(media), skills
}

func extractUserInputMentions(inputs []protocol.UserInput) []MentionInput {
	var mentions []MentionInput
	for _, raw := range inputs {
		if in, ok := raw.(*protocol.MentionUserInput); ok && in != nil {
			pth := cleanPathPreservingURI(in.Path)
			name := strings.TrimSpace(in.Name)
			if name == "" && pth != "" {
				name = baseNamePreservingURI(pth)
			}
			if name != "" || pth != "" {
				mentions = append(mentions, MentionInput{Name: name, Path: pth})
			}
		}
	}
	return mentions
}

// Compile-time guard verifying *appserver.Process remains aligned with composer operations.
var _ = (*appserver.Process)(nil)
