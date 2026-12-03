//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxExtensionDeliveriesPerMinute = 6
	maxExtensionDedupEntries        = 256
	extensionWakeRetry              = "retry"
	extensionWakeDeferred           = "deferred"
)

// ExtensionSkillDirSpec describes an enabled extension's skill root directory for a project.
type ExtensionSkillDirSpec struct {
	PluginID     string   `json:"plugin_id"`
	Dir          string   `json:"dir"`
	Scope        string   `json:"scope"`
	IncludeNames []string `json:"include_names,omitempty"` // empty or ["*"] means all skills in Dir
}

// ExtensionContextBlock represents one bounded context block returned by an extension hook
// before turn start, wrapped in untrusted boundary tags and recorded in Wire Trace.
type ExtensionContextBlock struct {
	PluginID   string `json:"plugin_id"`
	Label      string `json:"label"`
	Content    string `json:"content"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}

// ExtensionBeforeTurnInput passes turn metadata to ExtensionRuntimeBridge.RunBeforeTurnStart.
type ExtensionBeforeTurnInput struct {
	SessionID       string
	ProjectID       string
	ProjectRoot     string
	Cwd             string
	Engine          string
	UserPrompt      string
	IsSchedulerTurn bool
	IsFirstTurn     bool
}

// ExtensionStepInput passes a live tool/file step summary to warm extension observers.
type ExtensionStepInput struct {
	SessionID   string
	ProjectID   string
	ProjectRoot string
	Cwd         string
	Engine      string
	Step        StepEvent
}

// ExtensionApprovalInput passes a read-only approval observation to warm extension observers.
type ExtensionApprovalInput struct {
	SessionID   string
	ProjectID   string
	ProjectRoot string
	Cwd         string
	Engine      string
	Request     ApprovalRequest
}

// ExtensionSettledInput notifies active extensions when a turn finishes.
type ExtensionSettledInput struct {
	SessionID   string
	ProjectID   string
	ProjectRoot string
	Cwd         string
	Engine      string
	Outcome     TurnOutcome
}

// ExtensionRuntimeBridge decouples package agentsvc from concrete extension management in internal/kongd.
// When nil or when HasActiveExtensions() is false, all session hot paths execute zero extension work.
type ExtensionRuntimeBridge interface {
	HasActiveExtensions() bool
	EnabledSkillDirs(projectID, projectRoot string) []ExtensionSkillDirSpec
	ClaudePluginViewDirs(projectID, projectRoot string) []string
	RunBeforeTurnStart(ctx context.Context, in ExtensionBeforeTurnInput) ([]ExtensionContextBlock, error)
	NotifyStepObserved(in ExtensionStepInput)
	NotifyApprovalRequest(in ExtensionApprovalInput)
	NotifyTurnSettled(in ExtensionSettledInput)
	EnsureSessionMonitors(sessionID, projectID, projectRoot string)
}

type extDeliveryRateState struct {
	windowStart      time.Time
	countInWindow    int
	lastAutoWakeAt   time.Time
	rapidConsecutive int
	dedup            map[string]time.Time
}

type skillRootsSyncGate struct {
	mu sync.Mutex
}

type queuedExtWakeBinding struct {
	sessionID      string
	durableItemID  string
	bufferedItemID string
}

type extensionSessionInbox struct {
	mu             sync.Mutex
	bySess         map[string][]agentproto.ExtensionInboxItem
	rates          map[string]*extDeliveryRateState // key: pluginID + "\x00" + sessionID
	extMu          sync.RWMutex
	skillRootsSync skillRootsSyncGate
	bridge         ExtensionRuntimeBridge
	receiptWakes   map[string]map[string]bool // event item ID -> wake accepted, or false while in flight
	queuedWakes    map[string]queuedExtWakeBinding
}

func newExtensionSessionInbox() *extensionSessionInbox {
	return &extensionSessionInbox{
		bySess:       make(map[string][]agentproto.ExtensionInboxItem),
		rates:        make(map[string]*extDeliveryRateState),
		receiptWakes: make(map[string]map[string]bool),
		queuedWakes:  make(map[string]queuedExtWakeBinding),
	}
}

// SetExtensionBridge attaches the daemon's ExtensionRuntimeBridge to Service.
func (s *Service) SetExtensionBridge(b ExtensionRuntimeBridge) {
	if s.extInbox == nil {
		return
	}
	s.extInbox.extMu.Lock()
	s.extInbox.bridge = b
	s.extInbox.extMu.Unlock()
	s.InvalidateAllExtensionCaches()
}

type extensionAgentEnvProvider interface {
	ExtensionAgentEnv() map[string]string
}

func (s *Service) extensionAgentEnv() map[string]string {
	b := s.ExtensionBridge()
	if b == nil || !b.HasActiveExtensions() {
		return nil
	}
	provider, ok := b.(extensionAgentEnvProvider)
	if !ok {
		return nil
	}
	return provider.ExtensionAgentEnv()
}

// ExtensionBridge returns the attached ExtensionRuntimeBridge, if any.
func (s *Service) ExtensionBridge() ExtensionRuntimeBridge {
	if s.extInbox == nil {
		return nil
	}
	s.extInbox.extMu.RLock()
	b := s.extInbox.bridge
	s.extInbox.extMu.RUnlock()
	return b
}

// MergedRuntimePath returns Kong's merged shell PATH string for probing runtimes such as Node.js.
func (s *Service) MergedRuntimePath(ctx context.Context) string {
	_, merged := s.buildBaseEnvironment(ctx)
	return merged
}

// InvalidateAllExtensionCaches clears cached skill lists, refreshes Antigravity/Codex
// extension skill projections, invalidates Claude capability probe TTLs, and recycles
// idle warm Claude processes so extension changes take effect immediately.
func (s *Service) InvalidateAllExtensionCaches() {
	s.invalidateSkillsCache()
	s.syncAntigravitySkillConfig(false)
	s.InvalidateDriverProbeCaches()
	go s.SyncCodexExtensionSkillRoots(context.Background(), "")
	if drv, ok := s.Driver(agentproto.DriverClaude); ok {
		if recycler, ok := drv.(interface{ RecycleIdleSessions() }); ok {
			recycler.RecycleIdleSessions()
		}
	}
}

// ExtensionSkillsForProject enumerates skills exposed by active extensions for (projectID, projectRoot).
func (s *Service) ExtensionSkillsForProject(projectID, projectRoot string) []agentproto.SkillMeta {
	b := s.ExtensionBridge()
	if b == nil || !b.HasActiveExtensions() {
		return nil
	}
	specs := b.EnabledSkillDirs(projectID, projectRoot)
	if len(specs) == 0 {
		return nil
	}
	var out []agentproto.SkillMeta
	seen := make(map[string]bool)
	for _, sp := range specs {
		includeAll := len(sp.IncludeNames) == 0 || slices.Contains(sp.IncludeNames, "*")
		for _, sk := range listSkillDirectory(sp.Dir, sp.Scope) {
			folderName := filepath.Base(filepath.Dir(sk.Path))
			if !includeAll && !slices.Contains(sp.IncludeNames, sk.Name) && !slices.Contains(sp.IncludeNames, folderName) {
				continue
			}
			key := strings.ToLower(sk.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, sk)
		}
	}
	return out
}

// ExtensionSkillsForCwd resolves projectID from cwd (if registered) and returns active extension skills.
func (s *Service) ExtensionSkillsForCwd(cwd string) []agentproto.SkillMeta {
	b := s.ExtensionBridge()
	if b == nil || !b.HasActiveExtensions() {
		return nil
	}
	projID, projRoot := s.matchProjectForCwd(cwd)
	return s.ExtensionSkillsForProject(projID, projRoot)
}

// ClaudeExtensionPluginDirs returns synthesized skill-only --plugin-dir paths for Claude sessions in cwd.
func (s *Service) ClaudeExtensionPluginDirs(cwd string) []string {
	b := s.ExtensionBridge()
	if b == nil || !b.HasActiveExtensions() {
		return nil
	}
	projID, projRoot := s.matchProjectForCwd(cwd)
	return b.ClaudePluginViewDirs(projID, projRoot)
}

func (s *Service) matchProjectForCwd(cwd string) (projectID string, projectRoot string) {
	cleanCwd := filepath.Clean(strings.TrimSpace(cwd))
	if cleanCwd == "" || cleanCwd == "." {
		return "", ""
	}
	if resolved, err := filepath.EvalSymlinks(cleanCwd); err == nil && resolved != "" {
		cleanCwd = filepath.Clean(resolved)
	}
	snap := s.store.Snapshot()
	var best *agentproto.Project
	var bestRootLen int
	for i := range snap.Projects {
		p := &snap.Projects[i]
		if p.ArchivedAt != nil {
			continue
		}
		root := filepath.Clean(p.RootPath)
		if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != "" {
			root = filepath.Clean(resolved)
		}
		if cleanCwd == root || strings.HasPrefix(cleanCwd, root+string(filepath.Separator)) {
			if best == nil || len(root) > bestRootLen {
				best = p
				bestRootLen = len(root)
			}
		}
	}
	if best != nil {
		return best.ID, best.RootPath
	}
	// Fall back to active session worktrees stored outside the project's primary root.
	var bestWtProj *agentproto.Project
	var bestWtLen int
	for _, sess := range snap.Sessions {
		if sess.ArchivedAt != nil || strings.TrimSpace(sess.WorktreePath) == "" {
			continue
		}
		wt := filepath.Clean(sess.WorktreePath)
		if resolved, err := filepath.EvalSymlinks(wt); err == nil && resolved != "" {
			wt = filepath.Clean(resolved)
		}
		if cleanCwd == wt || strings.HasPrefix(cleanCwd, wt+string(filepath.Separator)) {
			if len(wt) > bestWtLen {
				for i := range snap.Projects {
					if snap.Projects[i].ID == sess.ProjectID && snap.Projects[i].ArchivedAt == nil {
						bestWtProj = &snap.Projects[i]
						bestWtLen = len(wt)
						break
					}
				}
			}
		}
	}
	if bestWtProj != nil {
		return bestWtProj.ID, bestWtProj.RootPath
	}
	return "", cleanCwd
}

// ResolveSessionContextForCwd resolves an unambiguous active session for cwd, refusing silently
// guessing when >=2 concurrent sessions are running in cwd.
func (s *Service) ResolveSessionContextForCwd(cwd string) agentproto.ResolveSessionContextOutput {
	cleanCwd := filepath.Clean(strings.TrimSpace(cwd))
	if cleanCwd == "" {
		return agentproto.ResolveSessionContextOutput{}
	}
	snap := s.withPendingCounts(s.store.Snapshot())
	var matchedProj *agentproto.Project
	for i := range snap.Projects {
		p := &snap.Projects[i]
		if p.ArchivedAt != nil {
			continue
		}
		root := filepath.Clean(p.RootPath)
		if cleanCwd == root || strings.HasPrefix(cleanCwd, root+string(filepath.Separator)) {
			if matchedProj == nil || len(root) > len(filepath.Clean(matchedProj.RootPath)) {
				matchedProj = p
			}
		}
	}
	if matchedProj == nil {
		return agentproto.ResolveSessionContextOutput{}
	}

	var runningIDs []string
	var recentIdleID string
	var recentUpdated int64
	for _, sess := range snap.Sessions {
		if sess.ProjectID != matchedProj.ID || sess.ArchivedAt != nil || sess.IsHiddenChild() {
			continue
		}
		if sess.HasActiveWork() {
			runningIDs = append(runningIDs, sess.ID)
		} else if sess.UpdatedAt > recentUpdated {
			recentUpdated = sess.UpdatedAt
			recentIdleID = sess.ID
		}
	}

	if len(runningIDs) == 1 {
		return agentproto.ResolveSessionContextOutput{
			Resolved:    true,
			SessionID:   runningIDs[0],
			ProjectID:   matchedProj.ID,
			ProjectRoot: matchedProj.RootPath,
		}
	}
	if len(runningIDs) > 1 {
		return agentproto.ResolveSessionContextOutput{
			Ambiguous:         true,
			ProjectID:         matchedProj.ID,
			ProjectRoot:       matchedProj.RootPath,
			CandidateSessions: runningIDs,
		}
	}
	if recentIdleID != "" {
		return agentproto.ResolveSessionContextOutput{
			Resolved:    true,
			SessionID:   recentIdleID,
			ProjectID:   matchedProj.ID,
			ProjectRoot: matchedProj.RootPath,
		}
	}
	return agentproto.ResolveSessionContextOutput{
		ProjectID:   matchedProj.ID,
		ProjectRoot: matchedProj.RootPath,
	}
}

// ResolveVisibleSessionByThreadID resolves a native provider thread/conversation ID
// (including hidden subagent child threads) to its owning non-archived visible Session.
func (s *Service) ResolveVisibleSessionByThreadID(threadID string) (agentproto.Session, agentproto.Project, bool) {
	sess, proj, ok := s.resolveSessionByThreadID(threadID)
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	for depth := 0; depth < 8 && sess.IsHiddenChild() && strings.TrimSpace(sess.Lineage.ParentSessionID) != ""; depth++ {
		parentSess, parentProj, found := s.store.FindSession(strings.TrimSpace(sess.Lineage.ParentSessionID))
		if !found {
			break
		}
		sess, proj = parentSess, parentProj
	}
	if sess.ArchivedAt != nil || sess.Status == "archived" {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return sess, proj, true
}

// HasSessionForThreadID reports whether threadID belongs to any known session (active or archived) in this Kong store.
func (s *Service) HasSessionForThreadID(threadID string) bool {
	tid := strings.TrimSpace(threadID)
	if tid == "" || s == nil {
		return false
	}
	if _, _, ok := s.store.FindSessionByThreadIDAny(tid); ok {
		return true
	}
	_, _, ok := s.resolveSessionByThreadID(tid)
	return ok
}
