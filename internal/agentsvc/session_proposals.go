//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"strings"
	"sync"
)

var (
	// ErrSessionProposalNotFound is returned when a proposal_id does not exist.
	ErrSessionProposalNotFound = errors.New("session proposal not found")
	// ErrCapabilityDenied indicates a session capability call was refused by policy or user confirmation.
	ErrCapabilityDenied = errors.New("capability_denied")

	errCopyKeepsAgent = errors.New("a copy goes on with the agent of its chat, on the computer of that one")
)

type wakeQueueBinding struct {
	childSessionID  string
	parentSessionID string
}

type sessionProposalStore struct {
	mu                 sync.RWMutex
	hydrated           bool
	byID               map[string]agentproto.SessionProposalMeta
	bySessionID        map[string][]string
	starting           map[string]bool
	wakeByChild        map[string]sessionWakeTarget
	wakeInFlight       map[string]bool
	queuedWakeByTurnID map[string]wakeQueueBinding
	// ending counts, by session, the ends that are on their way to whoever
	// waits for them (holdEnding).
	ending map[string]int
}

func (s *Service) proposalStore() *sessionProposalStore {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if s.sched.proposals == nil {
		s.sched.proposals = &sessionProposalStore{
			byID:               make(map[string]agentproto.SessionProposalMeta),
			bySessionID:        make(map[string][]string),
			starting:           make(map[string]bool),
			wakeByChild:        make(map[string]sessionWakeTarget),
			wakeInFlight:       make(map[string]bool),
			queuedWakeByTurnID: make(map[string]wakeQueueBinding),
			ending:             make(map[string]int),
		}
	}
	return s.sched.proposals
}

func (s *Service) ensureProposalsHydrated() {
	ps := s.proposalStore()
	ps.mu.RLock()
	already := ps.hydrated
	ps.mu.RUnlock()
	if already {
		return
	}

	type recoveredProposal struct {
		callerID string
		turnID   string
		meta     agentproto.SessionProposalMeta
	}
	var recovered []recoveredProposal
	if s.store != nil {
		snap := s.store.Snapshot()
		all := make([]agentproto.Session, 0, len(snap.Sessions)+len(snap.ArchivedSessions))
		all = append(all, snap.Sessions...)
		all = append(all, snap.ArchivedSessions...)
		for _, sess := range all {
			for _, rec := range s.loadPersistedSchedulerEvents(sess.ID) {
				if rec.Item == nil || rec.Item.SessionProposal == nil {
					continue
				}
				cp := *rec.Item.SessionProposal.Clone()
				if strings.TrimSpace(cp.ProposalID) == "" {
					continue
				}
				if strings.TrimSpace(cp.CallerSessionID) == "" {
					cp.CallerSessionID = sess.ID
				}
				if strings.TrimSpace(cp.TurnID) == "" {
					cp.TurnID = strings.TrimSpace(firstNonEmptyString(rec.TurnID, rec.Meta.TargetTurnID))
				}
				recovered = append(recovered, recoveredProposal{
					callerID: sess.ID,
					turnID:   cp.TurnID,
					meta:     cp,
				})
			}
		}
	}

	ps.mu.Lock()
	if !ps.hydrated {
		for _, item := range recovered {
			m := item.meta
			if _, exists := ps.byID[m.ProposalID]; !exists {
				ps.byID[m.ProposalID] = m
				if m.CallerSessionID != "" {
					ps.bySessionID[m.CallerSessionID] = append(ps.bySessionID[m.CallerSessionID], m.ProposalID)
				}
			}
		}
		ps.hydrated = true
	}
	ps.mu.Unlock()
}

func generateProposalID() string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return "prop-" + hex.EncodeToString(raw[:])
}

type preconfirmedCapKey struct{}

// WithPreconfirmedCapability marks ctx as already explicitly confirmed by an operator (e.g. CLI --yes or interactive y/N).
func WithPreconfirmedCapability(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, preconfirmedCapKey{}, true)
}

// IsCapabilityPreconfirmed reports whether ctx carries an explicit capability confirmation marker.
func IsCapabilityPreconfirmed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	ok, _ := ctx.Value(preconfirmedCapKey{}).(bool)
	return ok
}

// RequestCapabilityConfirmation pauses an active MCP session tool call behind Kong's standard
// PendingRequestPermissions approval card until the user explicitly approves or declines.
// CLI callers (empty callerSessionID or preconfirmed ctx) skip duplicate GUI confirmation prompts.
func (s *Service) RequestCapabilityConfirmation(ctx context.Context, callerSessionID, toolName, reason, argsSummary string) (bool, error) {
	if IsCapabilityPreconfirmed(ctx) {
		return true, nil
	}
	if from := callFromElsewhere(ctx); from != nil && from.Session != nil {
		// The user is asked in the caller's chat, on its computer.
		return false, fmt.Errorf("%w: the user has not agreed to this yet", ErrCapabilityDenied)
	}
	sid := strings.TrimSpace(callerSessionID)
	if sid == "" {
		return true, nil
	}
	sess, _, ok := s.store.FindSessionAny(sid)
	if !ok {
		return false, ErrSessionNotFound
	}
	req := agentproto.PendingRequest{
		Kind:              agentproto.PendingRequestPermissions,
		SessionID:         sess.ID,
		ThreadID:          sess.ActiveNativeThreadID(),
		Reason:            strings.TrimSpace(reason),
		ServerName:        "kong-ctrlmcp",
		ToolName:          strings.TrimSpace(toolName),
		ToolNamespace:     "kong-ctrlmcp",
		ToolArguments:     strings.TrimSpace(argsSummary),
		AllowSessionScope: false,
	}
	resp, err := s.waitPendingRequest(ctx, req, false, func(dec agentproto.RequestDecision) (any, string, error) {
		switch strings.ToLower(strings.TrimSpace(dec.Action)) {
		case "accept", "acceptforsession", "allow", "approve", "approved":
			return true, "approved", nil
		}
		if why := strings.Join(dec.Answers["reason"], "\n"); why != "" {
			return errors.New(why), "declined", nil
		}
		return false, "declined", nil
	})
	if err != nil {
		return false, err
	}
	if why, ok := resp.(error); ok {
		return false, why
	}
	approved, _ := resp.(bool)
	return approved, nil
}

// CreateSessionProposal records a pending proposed session card and emits a timeline item on callerSessionID.
func (s *Service) CreateSessionProposal(callerSessionID string, meta agentproto.SessionProposalMeta) (agentproto.SessionProposalMeta, error) {
	s.ensureProposalsHydrated()
	nowMs := s.currentTime().UnixMilli()
	if strings.TrimSpace(meta.ProposalID) == "" {
		meta.ProposalID = generateProposalID()
	}
	meta.CallerSessionID = strings.TrimSpace(callerSessionID)
	if strings.TrimSpace(meta.TurnID) == "" && meta.CallerSessionID != "" {
		meta.TurnID = s.activeTurnIDForSession(meta.CallerSessionID)
	}
	meta.Title = strings.TrimSpace(meta.Title)
	meta.TLDR = strings.TrimSpace(meta.TLDR)
	meta.Prompt = strings.TrimSpace(meta.Prompt)
	meta.DeviceRequirements = agentproto.CloneDeviceRequirements(meta.DeviceRequirements)
	if meta.Offer {
		if meta.Title == "" && meta.Prompt == "" {
			return agentproto.SessionProposalMeta{}, errors.New("title is required for a session offer")
		}
	} else if meta.Prompt == "" {
		return agentproto.SessionProposalMeta{}, errors.New("prompt is required for a session proposal")
	}
	if meta.Title == "" {
		firstLine := strings.TrimSpace(strings.Split(meta.Prompt, "\n")[0])
		// The derived title is display text: it names a referenced session
		// instead of showing its wire payload.
		firstLine = citation.PromptDisplayText(firstLine)
		if titleRunes := []rune(firstLine); len(titleRunes) > 60 {
			firstLine = string(titleRunes[:60])
		}
		meta.Title = firstLine
	}
	if meta.ProjectID != "" && meta.ProjectRoot == "" {
		if proj, ok := s.store.FindProject(meta.ProjectID); ok {
			meta.ProjectRoot = proj.RootPath
		}
	}
	meta.Status = agentproto.SessionProposalPending
	meta.CreatedAtMs = nowMs
	meta.UpdatedAtMs = nowMs

	ps := s.proposalStore()
	ps.mu.Lock()
	ps.byID[meta.ProposalID] = meta
	if meta.CallerSessionID != "" {
		ps.bySessionID[meta.CallerSessionID] = append(ps.bySessionID[meta.CallerSessionID], meta.ProposalID)
	}
	ps.mu.Unlock()

	s.emitSessionProposalItem(meta, false)
	return meta, nil
}

// ProposalsForSession returns all recorded session proposals created by sessionID in chronological order.
func (s *Service) ProposalsForSession(sessionID string) []agentproto.SessionProposalMeta {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	s.ensureProposalsHydrated()
	ps := s.proposalStore()
	ps.mu.RLock()
	ids := ps.bySessionID[sid]
	out := make([]agentproto.SessionProposalMeta, 0, len(ids))
	for _, id := range ids {
		if m, ok := ps.byID[id]; ok {
			out = append(out, m)
		}
	}
	ps.mu.RUnlock()
	return out
}

// LookupSessionProposal returns a proposal by ID.
func (s *Service) LookupSessionProposal(proposalID string) (agentproto.SessionProposalMeta, bool) {
	id := strings.TrimSpace(proposalID)
	if id == "" {
		return agentproto.SessionProposalMeta{}, false
	}
	s.ensureProposalsHydrated()
	ps := s.proposalStore()
	ps.mu.RLock()
	m, ok := ps.byID[id]
	ps.mu.RUnlock()
	return m, ok
}

// StartSessionProposal launches a proposed session that the person pressed Start
// on, and updates its timeline card to started. A choice is who they want it to
// run with instead, nil where that is as proposed.
func (s *Service) StartSessionProposal(ctx context.Context, proposalID string, choice *agentproto.SessionProposalChoice) (agentproto.SessionProposalMeta, agentproto.Session, error) {
	return s.startSessionProposal(ctx, proposalID, proposalStart{byPerson: true, choice: choice})
}

// proposalStart is how a pending proposal or accepted offer is started.
type proposalStart struct {
	// prompt replaces the proposed one, where it says anything.
	prompt string
	// byPerson says that the person pressed Start, and not the agent that has
	// their word for it.
	byPerson bool
	choice   *agentproto.SessionProposalChoice
}

func (s *Service) startSessionProposal(ctx context.Context, proposalID string, start proposalStart) (agentproto.SessionProposalMeta, agentproto.Session, error) {
	id := strings.TrimSpace(proposalID)
	if id == "" {
		return agentproto.SessionProposalMeta{}, agentproto.Session{}, ErrSessionProposalNotFound
	}
	s.ensureProposalsHydrated()
	ps := s.proposalStore()
	ps.mu.Lock()
	meta, ok := ps.byID[id]
	if !ok {
		ps.mu.Unlock()
		return agentproto.SessionProposalMeta{}, agentproto.Session{}, ErrSessionProposalNotFound
	}
	if meta.Status == agentproto.SessionProposalStarted && meta.CreatedSessionID != "" {
		ps.mu.Unlock()
		if existing, _, found := s.store.FindSessionAny(meta.CreatedSessionID); found {
			return meta, existing, nil
		}
		return meta, agentproto.Session{ID: meta.CreatedSessionID, ProjectID: meta.ProjectID, Title: meta.Title}, nil
	}
	if meta.Status == agentproto.SessionProposalDismissed {
		ps.mu.Unlock()
		return agentproto.SessionProposalMeta{}, agentproto.Session{}, errors.New("session proposal was dismissed")
	}
	if ps.starting[id] {
		ps.mu.Unlock()
		return agentproto.SessionProposalMeta{}, agentproto.Session{}, errors.New("session proposal is already starting")
	}
	if ps.starting == nil {
		ps.starting = make(map[string]bool)
	}
	ps.starting[id] = true
	ps.mu.Unlock()
	defer func() {
		ps.mu.Lock()
		delete(ps.starting, id)
		ps.mu.Unlock()
	}()

	if start.choice != nil {
		if meta.IsCopy() {
			return agentproto.SessionProposalMeta{}, agentproto.Session{}, errCopyKeepsAgent
		}
		meta.Take(*start.choice)
	}
	effectivePrompt := strings.TrimSpace(start.prompt)
	if effectivePrompt == "" {
		effectivePrompt = strings.TrimSpace(meta.Prompt)
	}
	if effectivePrompt == "" {
		title := strings.TrimSpace(meta.Title)
		tldr := strings.TrimSpace(meta.TLDR)
		if title != "" && tldr != "" {
			effectivePrompt = title + "\n\n" + tldr
		} else {
			effectivePrompt = firstNonEmptyString(title, tldr)
		}
	}

	startedBy, agentBy := "", ""
	if start.byPerson {
		startedBy = startedByPerson
	}
	if start.choice != nil {
		agentBy = startedByPerson
	}
	created, err := s.executeSessionStart(ctx, meta.CallerSessionID, sessionStartMCPInput{
		Prompt:             effectivePrompt,
		Title:              meta.Title,
		ProjectID:          meta.ProjectID,
		Context:            meta.Context,
		SourceSessionID:    meta.SourceSessionID,
		Background:         meta.Background,
		Agent:              meta.Agent,
		Model:              meta.Model,
		ReasoningEffort:    meta.ReasoningEffort,
		ServiceTier:        meta.ServiceTier,
		AgentBy:            agentBy,
		RuntimeMode:        meta.RuntimeMode,
		UseWorktree:        meta.UseWorktree,
		SourceBranch:       meta.SourceBranch,
		BranchName:         meta.BranchName,
		ServerID:           meta.ServerID,
		DeviceRequirements: meta.DeviceRequirements,
		WakeWhenDone:       meta.WakeWhenDone,
		StartedBy:          startedBy,
	})
	if err != nil {
		return agentproto.SessionProposalMeta{}, agentproto.Session{}, err
	}

	if start.choice == nil {
		// The card goes on saying what it ran with after the chat that
		// proposed it changes its agent.
		meta.Agent, meta.Model, meta.ReasoningEffort = agentproto.StartsWith(s.selectionOf(meta.CallerSessionID), meta.Agent, meta.Model, meta.ReasoningEffort)
	}
	ps.mu.Lock()
	if strings.TrimSpace(meta.Prompt) == "" {
		meta.Prompt = effectivePrompt
	}
	meta.Status = agentproto.SessionProposalStarted
	meta.CreatedSessionID = created.ID
	if created.device != "" {
		meta.ServerID = created.device
	}
	meta.UpdatedAtMs = s.currentTime().UnixMilli()
	ps.byID[id] = meta
	ps.mu.Unlock()

	s.emitSessionProposalItem(meta, true)
	return meta, created.Session, nil
}

// selectionOf is the agent a chat works with, nil where there is no such chat.
func (s *Service) selectionOf(sessionID string) *agentproto.ExecutionProfile {
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return nil
	}
	sel := sess.EffectiveUserSelection()
	return &sel
}

// DismissSessionProposal marks a pending proposal dismissed and updates its timeline card.
func (s *Service) DismissSessionProposal(proposalID string) (agentproto.SessionProposalMeta, error) {
	return s.DismissSessionProposalWithReason(proposalID, "")
}

// DismissSessionProposalWithReason marks a pending proposal dismissed with an optional reason.
func (s *Service) DismissSessionProposalWithReason(proposalID, reason string) (agentproto.SessionProposalMeta, error) {
	id := strings.TrimSpace(proposalID)
	if id == "" {
		return agentproto.SessionProposalMeta{}, ErrSessionProposalNotFound
	}
	s.ensureProposalsHydrated()
	ps := s.proposalStore()
	ps.mu.Lock()
	meta, ok := ps.byID[id]
	if !ok {
		ps.mu.Unlock()
		return agentproto.SessionProposalMeta{}, ErrSessionProposalNotFound
	}
	if meta.Status == agentproto.SessionProposalStarted {
		ps.mu.Unlock()
		return meta, nil
	}
	meta.Status = agentproto.SessionProposalDismissed
	if r := strings.TrimSpace(reason); r != "" {
		meta.DismissReason = r
	}
	meta.UpdatedAtMs = s.currentTime().UnixMilli()
	ps.byID[id] = meta
	ps.mu.Unlock()

	s.emitSessionProposalItem(meta, true)
	return meta, nil
}

func (s *Service) activeTurnIDForSession(sessionID string) string {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil && strings.TrimSpace(tr.turnID) != "" {
		return strings.TrimSpace(tr.turnID)
	}
	return ""
}

func (s *Service) persistSessionProposalItem(sessionID, turnID string, item agentproto.TurnItem) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cp := item
	cp.SessionProposal = item.SessionProposal.Clone()
	rec := persistedSchedulerEvent{
		ID:     cp.ID,
		TurnID: turnID,
		Meta: agentproto.SchedulerEventMeta{
			Module:       "session",
			EventKind:    cp.Kind,
			Title:        cp.SessionProposal.Title,
			TargetTurnID: turnID,
			CreatedAtMs:  cp.StartedAtMs,
		},
		Item: &cp,
	}
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	prev := s.loadPersistedSchedulerEventsLocked(sessionID)
	list := append([]persistedSchedulerEvent(nil), prev...)
	replaced := false
	for i := range list {
		if list[i].ID == rec.ID {
			if prevTurn := strings.TrimSpace(list[i].TurnID); prevTurn != "" && !strings.HasPrefix(prevTurn, "proposal-") {
				rec.TurnID = prevTurn
				rec.Meta.TargetTurnID = prevTurn
			}
			list[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, rec)
	}
	_ = s.savePersistedSchedulerEventsLocked(sessionID, boundSchedulerEventHistory(list))
}

func (s *Service) emitSessionProposalItem(meta agentproto.SessionProposalMeta, isUpdate bool) {
	if meta.CallerSessionID == "" {
		return
	}
	cp := meta
	item := agentproto.TurnItem{
		ID:              agentproto.SessionProposalTurnItemID(meta.ProposalID),
		Kind:            agentproto.TurnItemKindSessionProposal,
		Status:          meta.Status,
		Text:            meta.TLDR,
		StartedAtMs:     meta.CreatedAtMs,
		CompletedAtMs:   meta.UpdatedAtMs,
		SessionProposal: &cp,
	}
	turnID := firstNonEmptyString(
		strings.TrimSpace(meta.TurnID),
		s.activeTurnIDForSession(meta.CallerSessionID),
		fmt.Sprintf("proposal-%s", meta.ProposalID),
	)
	s.persistSessionProposalItem(meta.CallerSessionID, turnID, item)
	s.emitEvent(agentproto.SessionEvent{
		Type:      agentproto.SessionEventSessionProposal,
		SessionID: meta.CallerSessionID,
		TurnID:    turnID,
		ItemID:    item.ID,
		Item:      &item,
	})
}
