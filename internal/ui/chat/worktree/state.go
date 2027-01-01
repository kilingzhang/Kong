package worktree

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// LastChoice records the most recent worktree path and branch used for a project.
type LastChoice struct {
	Path   string
	Branch string
}

// ActionHooks overrides worktree RPC and session actions in UI tests.
type ActionHooks struct {
	OnCancel         func(sessionID string)
	OnWorkLocally    func(sessionID string)
	OnRetry          func(sessionID string)
	OnContinue       func(sessionID string)
	OnOpenTerminal   func(terminalID string)
	OnCheckoutPR     func(ref string)
	OnReuseWorktree  func(wtPath, branch string)
	OnDeleteSession  func(sessionID string)
	OnRemoveWorktree func(wtPath string, force bool)
	OnSettingsSaved  func(next agentproto.WorktreeSettings)
	OnRunCleanupNow  func(projectID string) agentproto.WorktreeCleanupReport
}

// OrphanWorktreeTarget identifies one orphaned worktree queued for optional cleanup.
type OrphanWorktreeTarget struct {
	SessionID    string
	ProjectID    string
	ProjectRoot  string
	WorktreePath string
	Branch       string
}

// OrphanConfirm holds confirmation dialog state when archiving/deleting a session family or last worktree occupant.
type OrphanConfirm struct {
	Open            bool
	Action          string // "archive" or "delete"
	SessionID       string
	SessionIDs      []string
	ChildCount      int
	RunningCount    int
	ProjectID       string
	ProjectRoot     string
	WorktreePath    string
	Branch          string
	OrphanWorktrees []OrphanWorktreeTarget
	Busy            bool
}

// PickerState holds per-pane composer worktree selector and setup disclosure state.
type PickerState struct {
	// ProjectID is the project the choices below were made for.
	ProjectID string
	Mode      string
	// Default is what an empty Mode stands for, "" for the project's folder.
	Default          string
	BaseBranch       string
	StartFromRemote  *bool
	ExistingPath     string
	ExistingBranch   string
	SelectedRepos    []string
	ReposQuery       string
	ActiveRepoPath   string
	BaseMenuOpen     bool
	baseMenu         baseMenuState
	ReposMenuOpen    bool
	CompactNarrow    bool
	SetupDetailsOpen bool
}

// DraftState holds app-level worktree setup snapshots, cached settings, and test hooks.
type DraftState struct {
	SetupBySession   map[string]*agentproto.WorktreeSetupSnapshot
	Settings         *agentproto.WorktreeSettings
	SettingsByServer map[string]*agentproto.WorktreeSettings
	LastByProject    map[string]LastChoice
	ActionHooks      *ActionHooks
}

// ControlsArgs configures composer worktree/branch selector rendering.
type ControlsArgs struct {
	Theme          *ui.Theme
	Palette        kit.Palette
	Tones          kit.AgentTones
	Surface        kit.AgentSurfaceSpec
	Tx             locales.Messages
	BlockID        string
	SessionID      string
	Picker         *PickerState
	Project        agentproto.Project
	CurrentBranch  func() string
	MetaCtrlH      func() float32
	AvailableWidth func() float32
	CompactDocked  func() bool
	SideChatRow    bool
	IconOnlyBranch bool
}

// PopoverCtrlArgs configures multi-repo selection and active repo switcher rendering.
type PopoverCtrlArgs struct {
	Palette        kit.Palette
	Tones          kit.AgentTones
	Surface        kit.AgentSurfaceSpec
	Tx             locales.Messages
	BlockID        string
	Picker         *PickerState
	Project        agentproto.Project
	IsGitContainer func() bool
	MetaCtrlH      func() float32
	RepoPaths      []string
}

// SetupCardArgs configures the 5-stage worktree setup progress card.
type SetupCardArgs struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tones   kit.AgentTones
	Surface kit.AgentSurfaceSpec
	Tx      locales.Messages
	BlockID string
	Picker  func() *PickerState
	Session func() agentproto.Session
	Snap    func() *agentproto.WorktreeSetupSnapshot
}

// UseProject drops the choices made for another project: its branches and
// worktrees mean nothing in this one.
func (ps *PickerState) UseProject(projectID string) {
	if ps == nil || projectID == "" || ps.ProjectID == projectID {
		return
	}
	if ps.ProjectID != "" {
		*ps = PickerState{CompactNarrow: ps.CompactNarrow, Default: ps.Default}
	}
	ps.ProjectID = projectID
}

// EffectiveStrategy resolves the session launch WorkspaceStrategy from pane picker state and settings.
func (ps *PickerState) EffectiveStrategy(resolved agentproto.ResolvedWorktreeSettings) agentproto.WorkspaceStrategy {
	if ps == nil {
		return agentproto.WorkspaceStrategy{Type: agentproto.WorkspaceStrategyLocal}
	}
	mode := strings.TrimSpace(ps.Mode)
	if mode == "" {
		mode = kit.FirstNonEmptyString(ps.Default, agentproto.WorkspaceStrategyLocal)
	}
	switch mode {
	case agentproto.WorkspaceStrategyWorktree:
		startRemote := resolved.NewWorktreesStartFromOrigin
		if ps.StartFromRemote != nil {
			startRemote = *ps.StartFromRemote
		}
		return agentproto.WorkspaceStrategy{
			Type:            agentproto.WorkspaceStrategyWorktree,
			BaseRef:         strings.TrimSpace(ps.BaseBranch),
			StartFromOrigin: startRemote,
			Repositories:    append([]string(nil), ps.SelectedRepos...),
		}
	case agentproto.WorkspaceStrategyExistingWorktree:
		return agentproto.WorkspaceStrategy{
			Type:         agentproto.WorkspaceStrategyExistingWorktree,
			WorktreePath: strings.TrimSpace(ps.ExistingPath),
			Branch:       strings.TrimSpace(ps.ExistingBranch),
		}
	default:
		return agentproto.WorkspaceStrategy{Type: agentproto.WorkspaceStrategyLocal}
	}
}

// SidebarSessionLabel formats a compact worktree/branch subtitle for sidebar session rows.
func SidebarSessionLabel(sess agentproto.Session) string {
	wt := strings.TrimSpace(sess.WorktreePath)
	if wt == "" {
		return ""
	}
	base := kit.RemotePathBase(wt)
	br := strings.TrimSpace(sess.Branch)
	if br != "" {
		return base + " · " + br
	}
	return base
}

// FormatElapsed formats a setup duration from epoch milliseconds.
func FormatElapsed(startedAtMs, finishedAtMs int64, now time.Time) string {
	if startedAtMs <= 0 {
		return "0s"
	}
	endMs := finishedAtMs
	if endMs <= 0 {
		endMs = now.UnixMilli()
	}
	d := time.Duration(max(int64(0), endMs-startedAtMs)) * time.Millisecond
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	mins := int(d / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%ds", mins, secs)
}

// SetupStageLabel translates a worktree setup stage ID to display copy.
func SetupStageLabel(tx locales.Messages, stageID string) string {
	switch stageID {
	case agentproto.WorktreeSetupStageFetch:
		return tx.WtSetupStageFetch()
	case agentproto.WorktreeSetupStageCheckout:
		return tx.WtSetupStageCheckout()
	case agentproto.WorktreeSetupStageSubmodules:
		return tx.WtSetupStageSubmodules()
	case agentproto.WorktreeSetupStageSetupScript:
		return tx.WtSetupStageScript()
	case agentproto.WorktreeSetupStageAgent:
		return tx.WtSetupStageAgent()
	default:
		return stageID
	}
}

// RecordLastForProject remembers the most recent worktree path and branch for projectID.
func (ctrl *Controller) RecordLastForProject(projectID, wtPath, branch string) {
	if ctrl == nil {
		return
	}
	ds := ctrl.host.DraftState()
	pid := strings.TrimSpace(projectID)
	p := strings.TrimSpace(wtPath)
	if ds == nil || pid == "" || p == "" {
		return
	}
	if ds.LastByProject == nil {
		ds.LastByProject = make(map[string]LastChoice)
	}
	ds.LastByProject[pid] = LastChoice{
		Path:   p,
		Branch: strings.TrimSpace(branch),
	}
}

// LastForProject returns the most recent worktree choice recorded for projectID.
func (ctrl *Controller) LastForProject(projectID string) (LastChoice, bool) {
	if ctrl == nil {
		return LastChoice{}, false
	}
	ds := ctrl.host.DraftState()
	if ds == nil || ds.LastByProject == nil {
		return LastChoice{}, false
	}
	ch, ok := ds.LastByProject[strings.TrimSpace(projectID)]
	if !ok || strings.TrimSpace(ch.Path) == "" {
		return LastChoice{}, false
	}
	return ch, true
}

// SetSetupSnapshot clones and stores or clears the worktree setup snapshot for sessionID.
func (ctrl *Controller) SetSetupSnapshot(sessionID string, snap *agentproto.WorktreeSetupSnapshot) {
	if ctrl == nil {
		return
	}
	ds := ctrl.host.DraftState()
	sid := strings.TrimSpace(sessionID)
	if ds == nil || sid == "" {
		return
	}
	if ds.SetupBySession == nil {
		ds.SetupBySession = make(map[string]*agentproto.WorktreeSetupSnapshot)
	}
	if snap == nil {
		delete(ds.SetupBySession, sid)
		return
	}
	cp := *snap
	cp.Stages = make([]agentproto.WorktreeSetupStage, len(snap.Stages))
	for i, st := range snap.Stages {
		st.Tail = append([]string(nil), st.Tail...)
		if st.Percent != nil {
			v := *st.Percent
			st.Percent = &v
		}
		cp.Stages[i] = st
	}
	if snap.SetupScript != nil {
		sc := *snap.SetupScript
		cp.SetupScript = &sc
	}
	ds.SetupBySession[sid] = &cp
	if cp.WorktreePath != "" {
		if sess, ok := ctrl.host.FindSession(sid); ok {
			ctrl.RecordLastForProject(sess.ProjectID, cp.WorktreePath, cp.Branch)
		}
	}
}

// SetupSnapshot returns the active worktree setup snapshot for sessionID, if any.
func (ctrl *Controller) SetupSnapshot(sessionID string) *agentproto.WorktreeSetupSnapshot {
	if ctrl == nil {
		return nil
	}
	ds := ctrl.host.DraftState()
	if ds == nil || ds.SetupBySession == nil {
		return nil
	}
	return ds.SetupBySession[strings.TrimSpace(sessionID)]
}

// ResolvedSettingsForProject merges global server worktree settings with per-project overrides.
func (ctrl *Controller) ResolvedSettingsForProject(projectID string) agentproto.ResolvedWorktreeSettings {
	base := agentproto.DefaultWorktreeSettings()
	var rawPID string
	if ctrl != nil {
		sid, raw := ctrl.host.SplitServerEntityID(projectID)
		rawPID = raw
		base = ctrl.CurrentSettingsForServer(sid)
	}
	res := agentproto.ResolvedWorktreeSettings{
		WorktreesDirectory:          base.WorktreesDirectory,
		FastCheckout:                base.FastCheckout,
		NewWorktreesStartFromOrigin: base.NewWorktreesStartFromOrigin,
		WorktreeSubmodules:          base.WorktreeSubmodules,
		BranchNamingMode:            base.BranchNamingMode,
		BranchNamePrefix:            base.BranchNamePrefix,
		BranchNameInstructions:      base.BranchNameInstructions,
		Cleanup:                     base.Cleanup,
	}
	if ov, ok := base.ProjectOverrides[rawPID]; ok {
		if ov.NewWorktreesStartFromOrigin != nil {
			res.NewWorktreesStartFromOrigin = *ov.NewWorktreesStartFromOrigin
		}
		if ov.WorktreeSubmodules != nil && *ov.WorktreeSubmodules != "" {
			res.WorktreeSubmodules = *ov.WorktreeSubmodules
		}
		if ov.BranchNamingMode != nil && *ov.BranchNamingMode != "" {
			res.BranchNamingMode = *ov.BranchNamingMode
		}
		if ov.BranchNamePrefix != nil {
			res.BranchNamePrefix = *ov.BranchNamePrefix
		}
		if ov.BranchNameInstructions != nil {
			res.BranchNameInstructions = *ov.BranchNameInstructions
		}
		switch ov.CleanupMode {
		case agentproto.WorktreeCleanupModeOff:
			res.Cleanup = agentproto.WorktreeCleanupRules{
				WorktreeKeepWhen: res.Cleanup.WorktreeKeepWhen,
			}
		case agentproto.WorktreeCleanupModeCustom:
			if ov.Cleanup != nil {
				res.Cleanup = *ov.Cleanup
			}
		}
	}
	return res
}

// CurrentSettingsForServer returns the cached WorktreeSettings for serverID, or defaults.
func (ctrl *Controller) CurrentSettingsForServer(serverID string) agentproto.WorktreeSettings {
	if ctrl == nil {
		return agentproto.DefaultWorktreeSettings()
	}
	target := strings.TrimSpace(serverID)
	localID := ctrl.host.LocalServerID()
	if target == "" {
		target = localID
	}
	ds := ctrl.host.DraftState()
	if ds == nil {
		return agentproto.DefaultWorktreeSettings()
	}
	if ds.SettingsByServer != nil {
		if s := ds.SettingsByServer[target]; s != nil {
			return *s
		}
	}
	if target == localID && ds.Settings != nil {
		return *ds.Settings
	}
	return agentproto.DefaultWorktreeSettings()
}

// ApplyServerSettings updates cached worktree settings for serverID from a live push event.
func (ctrl *Controller) ApplyServerSettings(serverID string, settings agentproto.WorktreeSettings) {
	if ctrl == nil {
		return
	}
	target := strings.TrimSpace(serverID)
	localID := ctrl.host.LocalServerID()
	if target == "" {
		target = localID
	}
	cp := settings
	ds := ctrl.host.DraftState()
	if ds != nil {
		if ds.SettingsByServer == nil {
			ds.SettingsByServer = make(map[string]*agentproto.WorktreeSettings)
		}
		ds.SettingsByServer[target] = &cp
		if target == localID {
			localCopy := cp
			ds.Settings = &localCopy
		}
	}
	ctrl.host.SyncHydratedWorktreeDraft(target, cp)
}

// SaveSettingsChangeForServer updates cached settings and persists them to the server.
func (ctrl *Controller) SaveSettingsChangeForServer(serverID string, next agentproto.WorktreeSettings) {
	if ctrl == nil {
		return
	}
	target := strings.TrimSpace(serverID)
	localID := ctrl.host.LocalServerID()
	if target == "" {
		target = localID
	}
	cp := next
	ds := ctrl.host.DraftState()
	if ds.SettingsByServer == nil {
		ds.SettingsByServer = make(map[string]*agentproto.WorktreeSettings)
	}
	var prevServer *agentproto.WorktreeSettings
	if cur := ds.SettingsByServer[target]; cur != nil {
		prevCopy := *cur
		prevServer = &prevCopy
	}
	var prevLocal *agentproto.WorktreeSettings
	if target == localID && ds.Settings != nil {
		prevCopy := *ds.Settings
		prevLocal = &prevCopy
	}
	ds.SettingsByServer[target] = &cp
	if target == localID {
		localCopy := cp
		ds.Settings = &localCopy
	}
	if ds.ActionHooks != nil && ds.ActionHooks.OnSettingsSaved != nil {
		ds.ActionHooks.OnSettingsSaved(cp)
		return
	}
	ctrl.UpdateSettingsForServer(target, cp, func(_ agentproto.WorktreeSettings, err error) {
		if err != nil {
			if prevServer != nil {
				ds.SettingsByServer[target] = prevServer
			} else {
				delete(ds.SettingsByServer, target)
			}
			if target == localID {
				ds.Settings = prevLocal
			}
			ctrl.host.QueueErrorToast(err)
		}
	})
}
