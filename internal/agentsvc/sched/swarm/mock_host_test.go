//go:build !ios && !android

package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"sync"
	"sync/atomic"

	"kong/internal/agentsvc"
)

type wakeCall struct {
	SessionID string
	Prompt    string
	Override  *agentproto.ExecutionProfile
	Handoff   *agentproto.HandoffBundle
}

type mockWorktreeManager struct {
	mu       sync.Mutex
	seq      int
	leases   map[string]agentsvc.WorktreeLease
	dirty    map[string]bool
	released map[string]bool
}

func newMockWorktreeManager() *mockWorktreeManager {
	return &mockWorktreeManager{
		leases:   make(map[string]agentsvc.WorktreeLease),
		dirty:    make(map[string]bool),
		released: make(map[string]bool),
	}
}

func (w *mockWorktreeManager) Acquire(ctx context.Context, opts agentsvc.WorktreeAcquireOptions) (agentsvc.WorktreeLease, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	id := fmt.Sprintf("wt-%d-%s", w.seq, opts.MemberName)
	lease := agentsvc.WorktreeLease{
		ID:          id,
		ProjectID:   opts.ProjectID,
		ProjectRoot: opts.ProjectRoot,
		SessionID:   opts.SessionID,
		MemberName:  opts.MemberName,
		Path:        "/tmp/mock-worktrees/" + id,
		Branch:      opts.Branch,
	}
	w.leases[id] = lease
	return lease, nil
}

func (w *mockWorktreeManager) Get(leaseID string) (agentsvc.WorktreeLease, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	l, ok := w.leases[leaseID]
	return l, ok
}

func (w *mockWorktreeManager) ListByProject(projectID string) []agentsvc.WorktreeLease {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []agentsvc.WorktreeLease
	for _, l := range w.leases {
		if l.ProjectID == projectID {
			out = append(out, l)
		}
	}
	return out
}

func (w *mockWorktreeManager) SampleStatuses(ctx context.Context, projectID string) (map[string]agentsvc.WorktreeStatus, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make(map[string]agentsvc.WorktreeStatus, len(w.leases))
	for id, l := range w.leases {
		if projectID != "" && l.ProjectID != projectID {
			continue
		}
		out[id] = agentsvc.WorktreeStatus{
			LeaseID: id,
			Path:    l.Path,
			Branch:  l.Branch,
			Dirty:   w.dirty[id],
		}
	}
	return out, nil
}

func (w *mockWorktreeManager) Release(ctx context.Context, leaseID string, force bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dirty[leaseID] && !force {
		return fmt.Errorf("worktree %s has uncommitted changes", leaseID)
	}
	w.released[leaseID] = true
	delete(w.leases, leaseID)
	return nil
}

func (w *mockWorktreeManager) ReclaimOrphans(ctx context.Context, activeLeaseIDs map[string]bool) ([]string, error) {
	return nil, nil
}

func (w *mockWorktreeManager) SetDirty(leaseID string, dirty bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dirty[leaseID] = dirty
}

func (w *mockWorktreeManager) IsReleased(leaseID string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.released[leaseID]
}

type mockMCPGateway struct {
	mu           sync.Mutex
	toolsChanged []string
	revoked      []string
}

func newMockMCPGateway() *mockMCPGateway {
	return &mockMCPGateway{}
}

func (g *mockMCPGateway) AttachSession(sess *agentproto.Session) (string, string, error) {
	return "http://127.0.0.1:0/mcp", "mock-token", nil
}

func (g *mockMCPGateway) RevokeSession(sessionID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revoked = append(g.revoked, sessionID)
}

func (g *mockMCPGateway) VisibleTools(sess *agentproto.Session) []agentproto.ToolDescriptor {
	return ToolDescriptors()
}

func (g *mockMCPGateway) GateToolsUntil(sessionID string, allowedTools []string) {}
func (g *mockMCPGateway) ClearToolGate(sessionID string)                         {}

func (g *mockMCPGateway) NotifyToolsChanged(sessionID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.toolsChanged = append(g.toolsChanged, sessionID)
}

func (g *mockMCPGateway) IsToolGated(sessionID, toolName string) (bool, string) { return false, "" }

func (g *mockMCPGateway) CallTool(ctx context.Context, callerSessionID, toolName string, args json.RawMessage) (json.RawMessage, error) {
	return nil, nil
}

func (g *mockMCPGateway) NotifyCount(sessionID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, id := range g.toolsChanged {
		if id == sessionID {
			n++
		}
	}
	return n
}

type mockSchedulerHost struct {
	stateDir  string
	profiles  *agentsvc.ProfileRegistry
	worktrees *mockWorktreeManager
	gateway   *mockMCPGateway

	childSeq atomic.Uint64

	mu          sync.Mutex
	projects    map[string]agentproto.Project
	sessions    map[string]agentproto.Session
	archived    map[string]agentproto.Session
	activeWork  map[string]bool
	diffs       map[string]string
	cmds        map[string][]agentproto.CommandSummary
	files       map[string][]string
	wakes       []wakeCall
	onWake      func(sessionID, prompt string)
	wakeErrFn   func(sessionID, prompt string) error
	interrupts  []string
	closed      []string
	schedEvents map[string][]agentproto.SchedulerEventMeta
	deltas      map[string][]agentproto.SwarmBoardDelta
}

func newMockSchedulerHost(stateDir string) *mockSchedulerHost {
	proj := agentproto.Project{
		ID:       "proj-1",
		Name:     "Kong",
		RootPath: stateDir,
	}
	return &mockSchedulerHost{
		stateDir:    stateDir,
		profiles:    agentsvc.NewProfileRegistry(),
		worktrees:   newMockWorktreeManager(),
		gateway:     newMockMCPGateway(),
		projects:    map[string]agentproto.Project{proj.ID: proj},
		sessions:    make(map[string]agentproto.Session),
		archived:    make(map[string]agentproto.Session),
		activeWork:  make(map[string]bool),
		diffs:       make(map[string]string),
		cmds:        make(map[string][]agentproto.CommandSummary),
		files:       make(map[string][]string),
		schedEvents: make(map[string][]agentproto.SchedulerEventMeta),
		deltas:      make(map[string][]agentproto.SwarmBoardDelta),
	}
}

func (h *mockSchedulerHost) AddRootSession(id string, profile agentproto.ExecutionProfile) agentproto.Session {
	sess := agentproto.Session{
		ID:            id,
		ProjectID:     "proj-1",
		Title:         "Root Session",
		Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		UserSelection: agentproto.NormalizeExecutionProfile(profile),
		RuntimeMode:   agentproto.RuntimeModeFullAccess,
		Status:        "idle",
	}
	h.mu.Lock()
	h.sessions[id] = cloneTestSession(sess)
	h.mu.Unlock()
	return sess
}

func (h *mockSchedulerHost) StateDir() string { return h.stateDir }

// SessionHasActiveWork makes the mock satisfy agentsvc.SessionWorkHost.
func (h *mockSchedulerHost) SessionHasActiveWork(sessionID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.activeWork[sessionID]
}

func (h *mockSchedulerHost) SetSessionActiveWork(sessionID string, active bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if active {
		h.activeWork[sessionID] = true
		return
	}
	delete(h.activeWork, sessionID)
}

func (h *mockSchedulerHost) FindSession(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	sess, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return cloneTestSession(sess), h.projects[sess.ProjectID], true
}

func (h *mockSchedulerHost) FindSessionAny(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sess, ok := h.sessions[sessionID]; ok {
		return cloneTestSession(sess), h.projects[sess.ProjectID], true
	}
	if sess, ok := h.archived[sessionID]; ok {
		return cloneTestSession(sess), h.projects[sess.ProjectID], true
	}
	return agentproto.Session{}, agentproto.Project{}, false
}

func (h *mockSchedulerHost) ChildSessions(parentSessionID string) []agentproto.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []agentproto.Session
	for _, s := range h.sessions {
		if s.Lineage.ParentSessionID == parentSessionID {
			out = append(out, cloneTestSession(s))
		}
	}
	return out
}

func (h *mockSchedulerHost) UpdateSession(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	sess, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentsvc.ErrSessionNotFound
	}
	cp := cloneTestSession(sess)
	fn(&cp)
	h.sessions[sessionID] = cloneTestSession(cp)
	return cp, nil
}

func (h *mockSchedulerHost) ResolveProfile(slotOrID string, parent agentproto.Session, author *agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error) {
	return h.profiles.Resolve(slotOrID, parent, author)
}

func (h *mockSchedulerHost) SpawnChildSession(ctx context.Context, opts agentsvc.SpawnChildSessionOptions) (agentproto.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	parent, ok := h.sessions[opts.ParentSessionID]
	if !ok {
		return agentproto.Session{}, agentsvc.ErrSessionNotFound
	}
	n := h.childSeq.Add(1)
	id := fmt.Sprintf("sess-child-%d-%s", n, opts.MemberName)
	child := agentproto.Session{
		ID:        id,
		ProjectID: parent.ProjectID,
		Title:     opts.Title,
		Lineage: agentproto.SessionLineage{
			ParentSessionID: parent.ID,
			ForkedFromID:    opts.ForkFromSessionID,
			Kind:            agentproto.LineageKindSwarmChild,
			SwarmID:         opts.SwarmID,
			Role:            opts.Role,
		},
		UserSelection:   agentproto.NormalizeExecutionProfile(opts.Profile),
		RuntimeMode:     agentproto.NormalizeRuntimeMode(parent.RuntimeMode),
		WorktreeLeaseID: opts.WorktreeLeaseID,
		Schedulers:      opts.InitialSchedulers.Clone(),
		Status:          "idle",
	}
	h.sessions[id] = cloneTestSession(child)
	return cloneTestSession(child), nil
}

func (h *mockSchedulerHost) WakeSession(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) error {
	h.mu.Lock()
	errFn := h.wakeErrFn
	h.mu.Unlock()
	if errFn != nil {
		if err := errFn(sessionID, prompt); err != nil {
			return err
		}
	}
	h.mu.Lock()
	var ovCopy *agentproto.ExecutionProfile
	if override != nil {
		cp := override.Clone()
		ovCopy = &cp
	}
	var hbCopy *agentproto.HandoffBundle
	if handoff != nil {
		cp := *handoff
		cp.RecentCommands = slices.Clone(handoff.RecentCommands)
		cp.TouchedFiles = slices.Clone(handoff.TouchedFiles)
		hbCopy = &cp
	}
	h.wakes = append(h.wakes, wakeCall{
		SessionID: sessionID,
		Prompt:    prompt,
		Override:  ovCopy,
		Handoff:   hbCopy,
	})
	cb := h.onWake
	h.mu.Unlock()
	if cb != nil {
		cb(sessionID, prompt)
	}
	return nil
}

func (h *mockSchedulerHost) InterruptSession(ctx context.Context, sessionID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.interrupts = append(h.interrupts, sessionID)
	return nil
}

func (h *mockSchedulerHost) CloseChildSession(ctx context.Context, sessionID string, deleteRecord bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = append(h.closed, sessionID)
	h.gateway.RevokeSession(sessionID)
	if sess, ok := h.sessions[sessionID]; ok {
		delete(h.sessions, sessionID)
		if !deleteRecord {
			sess.Status = "archived"
			h.archived[sessionID] = sess
		}
	}
	return nil
}

func (h *mockSchedulerHost) SessionDiffAndCommands(sessionID string) (string, []agentproto.CommandSummary, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.diffs[sessionID], slices.Clone(h.cmds[sessionID]), slices.Clone(h.files[sessionID])
}

func (h *mockSchedulerHost) EmitSchedulerEvent(sessionID string, ev agentproto.SchedulerEventMeta) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.schedEvents[sessionID] = append(h.schedEvents[sessionID], ev)
}

func (h *mockSchedulerHost) EmitSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.deltas[sessionID] = append(h.deltas[sessionID], delta)
}

func (h *mockSchedulerHost) Gateway() agentsvc.MCPGateway        { return h.gateway }
func (h *mockSchedulerHost) Worktrees() agentsvc.WorktreeManager { return h.worktrees }

func (h *mockSchedulerHost) WakesFor(sessionID string) []wakeCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []wakeCall
	for _, w := range h.wakes {
		if w.SessionID == sessionID {
			out = append(out, w)
		}
	}
	return out
}

func (h *mockSchedulerHost) ClearWakes() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.wakes = nil
}

func (h *mockSchedulerHost) EventsFor(sessionID string) []agentproto.SchedulerEventMeta {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.schedEvents[sessionID])
}

func (h *mockSchedulerHost) DeltasFor(sessionID string) []agentproto.SwarmBoardDelta {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.deltas[sessionID])
}

func cloneTestSession(s agentproto.Session) agentproto.Session {
	s.UserSelection = s.UserSelection.Clone()
	s.Schedulers = s.Schedulers.Clone()
	s.SideChat = s.SideChat.Clone()
	s.ProviderSubagent = s.ProviderSubagent.Clone()
	s.ProviderThreads = slices.Clone(s.ProviderThreads)
	return s
}
