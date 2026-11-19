package servercli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

// StateMigrateResult summarizes an execution of `kong state migrate`.
type StateMigrateResult struct {
	StateDir         string `json:"state_dir"`
	Status           string `json:"status"` // "migrated" | "already_v2" | "noop"
	SourceFile       string `json:"source_file,omitempty"`
	TargetFile       string `json:"target_file,omitempty"`
	BackupDir        string `json:"backup_dir,omitempty"`
	SchemaVersion    int    `json:"schema_version"`
	MigratedProjects int    `json:"migrated_projects"`
	MigratedSessions int    `json:"migrated_sessions"`
}

func dispatchStateGroup(args []string) int {
	if len(args) == 0 {
		printStateUsage(os.Stderr)
		return 2
	}
	switch args[0] {
	case "migrate":
		return runStateMigrateCommand(args[1:], os.Stdout, os.Stderr)
	case "-h", "--help", "help":
		printStateUsage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown state subcommand %q\n\n", args[0])
		printStateUsage(os.Stderr)
		return 2
	}
}

func printStateUsage(w io.Writer) {
	fmt.Fprintln(w, "Manage persistent Kong state files")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  Kong state migrate [--state-dir DIR] [--json]")
}

func runStateMigrateCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("state migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDirFlag := fs.String("state-dir", "", "persistent state directory")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "state migrate: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		printStateUsage(stderr)
		return 2
	}

	resolvedDir := strings.TrimSpace(*stateDirFlag)
	if resolvedDir != "" {
		abs, err := filepath.Abs(resolvedDir)
		if err != nil {
			fmt.Fprintf(stderr, "state migrate: resolve state-dir: %v\n", err)
			return 1
		}
		resolvedDir = abs
	} else {
		cfg, err := kongd.ResolveConfig(kongd.Config{})
		if err != nil {
			fmt.Fprintf(stderr, "state migrate: resolve default state-dir: %v\n", err)
			return 1
		}
		resolvedDir = cfg.StateDir
	}

	res, err := MigrateStateDir(resolvedDir, time.Now)
	if err != nil {
		fmt.Fprintf(stderr, "state migrate: %v\n", err)
		return 1
	}

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}

	switch res.Status {
	case "noop":
		fmt.Fprintf(stdout, "No legacy store found in %s (nothing to migrate).\n", res.StateDir)
	case "already_v2":
		fmt.Fprintf(stdout, "Store %s is already at schema_version=%d (%d projects, %d sessions).\n",
			res.TargetFile, res.SchemaVersion, res.MigratedProjects, res.MigratedSessions)
	default:
		fmt.Fprintf(stdout, "Migrated %s -> %s (schema_version=%d, %d projects, %d sessions; backup: %s).\n",
			res.SourceFile, res.TargetFile, res.SchemaVersion, res.MigratedProjects, res.MigratedSessions, res.BackupDir)
	}
	return 0
}

type storeHeaderProbe struct {
	SchemaVersion int `json:"schema_version"`
	Version       int `json:"version"`
}

type v1GoalSnapshot struct {
	Objective       string `json:"objective"`
	Status          string `json:"status"`
	TokensUsed      int64  `json:"tokensUsed"`
	TokenBudget     *int64 `json:"tokenBudget,omitempty"`
	TimeUsedSeconds int64  `json:"timeUsedSeconds"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
}

type v1SessionDisk struct {
	ID                       string          `json:"id"`
	ProjectID                string          `json:"project_id"`
	ThreadID                 string          `json:"thread_id,omitempty"`
	ForkedFromID             string          `json:"forked_from_id,omitempty"`
	ParentSessionID          string          `json:"parent_session_id,omitempty"`
	SideChat                 bool            `json:"side_chat,omitempty"`
	Subagent                 bool            `json:"subagent,omitempty"`
	SubagentOrigin           string          `json:"subagent_origin,omitempty"`
	SubagentStatus           string          `json:"subagent_status,omitempty"`
	SubagentID               string          `json:"subagent_id,omitempty"`
	SubagentPath             string          `json:"subagent_path,omitempty"`
	SubagentRole             string          `json:"subagent_role,omitempty"`
	ParentThreadID           string          `json:"parent_thread_id,omitempty"`
	ParentTurnID             string          `json:"parent_turn_id,omitempty"`
	SubagentPrompt           string          `json:"subagent_prompt,omitempty"`
	SubagentResult           string          `json:"subagent_result,omitempty"`
	WorktreePath             string          `json:"worktree_path,omitempty"`
	Branch                   string          `json:"branch,omitempty"`
	RemoteEnvironmentID      string          `json:"remote_environment_id,omitempty"`
	RemoteEnvironmentLabel   string          `json:"remote_environment_label,omitempty"`
	RemoteThreadID           string          `json:"remote_thread_id,omitempty"`
	SideChatRetained         bool            `json:"side_chat_retained,omitempty"`
	ForkPending              bool            `json:"fork_pending,omitempty"`
	SideChatForked           bool            `json:"side_chat_forked,omitempty"`
	SideChatOwnTurnIDs       []string        `json:"side_chat_own_turn_ids,omitempty"`
	SideChatCompletedTurnID  string          `json:"side_chat_completed_turn_id,omitempty"`
	ContextFraming           string          `json:"context_framing,omitempty"`
	ContextDigest            string          `json:"context_digest,omitempty"`
	ContextDelivered         bool            `json:"context_delivered,omitempty"`
	MessageCount             int             `json:"message_count,omitempty"`
	MergeBackPending         bool            `json:"merge_back_pending,omitempty"`
	MergeBackDigest          string          `json:"merge_back_digest,omitempty"`
	MergeBackSourceSessionID string          `json:"merge_back_source_session_id,omitempty"`
	MergeBackPrefix          string          `json:"merge_back_prefix,omitempty"`
	MergeBackPrefixes        []string        `json:"merge_back_prefixes,omitempty"`
	MergedBackAt             *int64          `json:"merged_back_at,omitempty"`
	Title                    string          `json:"title,omitempty"`
	TitleAuto                bool            `json:"title_auto,omitempty"`
	Model                    string          `json:"model,omitempty"`
	ReasoningEffort          string          `json:"reasoning_effort,omitempty"`
	SandboxMode              string          `json:"sandbox_mode,omitempty"`
	Engine                   string          `json:"engine,omitempty"`
	Role                     string          `json:"role,omitempty"`
	Status                   string          `json:"status"`
	HasUnread                bool            `json:"has_unread,omitempty"`
	LastUnreadKey            string          `json:"last_unread_key,omitempty"`
	AckedUnreadKey           string          `json:"acked_unread_key,omitempty"`
	Goal                     *v1GoalSnapshot `json:"goal,omitempty"`
	CreatedAt                int64           `json:"created_at"`
	UpdatedAt                int64           `json:"updated_at"`
	TurnStartedAt            *int64          `json:"turn_started_at,omitempty"`
	SubagentStartedAt        *int64          `json:"subagent_started_at,omitempty"`
	SubagentCompletedAt      *int64          `json:"subagent_completed_at,omitempty"`
	PinnedAt                 *int64          `json:"pinned_at,omitempty"`
	PinOrderKey              string          `json:"pin_order_key,omitempty"`
	SettledAt                *int64          `json:"settled_at,omitempty"`
	ArchivedAt               *int64          `json:"archived_at,omitempty"`
	LastError                string          `json:"last_error,omitempty"`
	PendingCount             int             `json:"pendingCount,omitempty"`
	PendingApprovalCount     int             `json:"pendingApprovalCount,omitempty"`
}

type v1StoreDisk struct {
	Version           int                 `json:"version"`
	Revision          uint64              `json:"revision"`
	Projects          []agentsvc.Project  `json:"projects"`
	Sessions          []v1SessionDisk     `json:"sessions"`
	DismissedWarnings []string            `json:"dismissed_warnings,omitempty"`
}

type v2StoreDisk struct {
	SchemaVersion     int                         `json:"schema_version"`
	Revision          uint64                      `json:"revision"`
	Projects          []agentsvc.Project          `json:"projects"`
	Sessions          []agentsvc.Session          `json:"sessions"`
	Profiles          []agentsvc.ExecutionProfile `json:"profiles,omitempty"`
	DismissedWarnings []string                    `json:"dismissed_warnings,omitempty"`
}

// MigrateStateDir idempotently upgrades a legacy `codex_store.json` or v1 `agent_store.json`
// inside stateDir to Schema v2 `agent_store.json`, creating a timestamped backup under `<stateDir>/backups/v1-<ts>/` first.
func MigrateStateDir(stateDir string, nowFn func() time.Time) (StateMigrateResult, error) {
	cleanDir := strings.TrimSpace(stateDir)
	if cleanDir == "" {
		return StateMigrateResult{}, errors.New("state directory is required")
	}
	if nowFn == nil {
		nowFn = time.Now
	}

	agentPath := filepath.Join(cleanDir, "agent_store.json")
	legacyCodexPath := filepath.Join(cleanDir, "codex_store.json")

	agentRaw, agentErr := os.ReadFile(agentPath)
	codexRaw, codexErr := os.ReadFile(legacyCodexPath)

	hasAgent := agentErr == nil
	hasCodex := codexErr == nil
	if agentErr != nil && !errors.Is(agentErr, os.ErrNotExist) {
		return StateMigrateResult{}, fmt.Errorf("read %s: %w", agentPath, agentErr)
	}
	if codexErr != nil && !errors.Is(codexErr, os.ErrNotExist) {
		return StateMigrateResult{}, fmt.Errorf("read %s: %w", legacyCodexPath, codexErr)
	}

	if !hasAgent && !hasCodex {
		return StateMigrateResult{
			StateDir:      cleanDir,
			Status:        "noop",
			SchemaVersion: agentsvc.StoreSchemaVersion,
		}, nil
	}

	if hasAgent {
		var hdr storeHeaderProbe
		if err := json.Unmarshal(agentRaw, &hdr); err != nil {
			return StateMigrateResult{}, fmt.Errorf("parse %s header: %w", agentPath, err)
		}
		if hdr.SchemaVersion == agentsvc.StoreSchemaVersion {
			var existing v2StoreDisk
			if err := json.Unmarshal(agentRaw, &existing); err != nil {
				return StateMigrateResult{}, fmt.Errorf("validate v2 %s: %w", agentPath, err)
			}
			// Verify Store accepts the file without mutating it on disk.
			if _, err := agentsvc.NewStore(agentPath); err != nil {
				return StateMigrateResult{}, fmt.Errorf("verify v2 store %s: %w", agentPath, err)
			}
			return StateMigrateResult{
				StateDir:         cleanDir,
				Status:           "already_v2",
				SourceFile:       agentPath,
				TargetFile:       agentPath,
				SchemaVersion:    agentsvc.StoreSchemaVersion,
				MigratedProjects: len(existing.Projects),
				MigratedSessions: len(existing.Sessions),
			}, nil
		}
		if hdr.SchemaVersion != 0 {
			return StateMigrateResult{}, fmt.Errorf("unsupported schema_version %d in %s", hdr.SchemaVersion, agentPath)
		}
	}

	srcPath := agentPath
	srcRaw := agentRaw
	if !hasAgent {
		srcPath = legacyCodexPath
		srcRaw = codexRaw
	}

	var v1 v1StoreDisk
	if err := json.Unmarshal(srcRaw, &v1); err != nil {
		return StateMigrateResult{}, fmt.Errorf("decode legacy v1 store %s: %w", srcPath, err)
	}
	if v1.Version != 0 && v1.Version != 1 {
		return StateMigrateResult{}, fmt.Errorf("unsupported legacy store version %d in %s", v1.Version, srcPath)
	}

	// 1. Write automatic timestamped backup BEFORE modifying stateDir/agent_store.json.
	ts := nowFn().UTC().Format("20060102T150405Z")
	backupDir := filepath.Join(cleanDir, "backups", "v1-"+ts)
	for suffix := 1; ; suffix++ {
		if _, statErr := os.Stat(backupDir); errors.Is(statErr, os.ErrNotExist) {
			break
		}
		backupDir = fmt.Sprintf("%s-%d", filepath.Join(cleanDir, "backups", "v1-"+ts), suffix)
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return StateMigrateResult{}, fmt.Errorf("create backup dir %s: %w", backupDir, err)
	}
	if hasAgent {
		if err := writeFileAtomic(filepath.Join(backupDir, "agent_store.json"), agentRaw); err != nil {
			return StateMigrateResult{}, fmt.Errorf("backup agent_store.json: %w", err)
		}
	}
	if hasCodex {
		if err := writeFileAtomic(filepath.Join(backupDir, "codex_store.json"), codexRaw); err != nil {
			return StateMigrateResult{}, fmt.Errorf("backup codex_store.json: %w", err)
		}
	}

	// 2. Convert projects and sessions losslessly to Schema v2.
	projects := v1.Projects
	if projects == nil {
		projects = []agentsvc.Project{}
	}
	sessions := make([]agentsvc.Session, 0, len(v1.Sessions))
	for _, old := range v1.Sessions {
		sessions = append(sessions, convertV1SessionToV2(old))
	}

	v2 := v2StoreDisk{
		SchemaVersion:     agentsvc.StoreSchemaVersion,
		Revision:          v1.Revision + 1,
		Projects:          projects,
		Sessions:          sessions,
		DismissedWarnings: slices.Clone(v1.DismissedWarnings),
	}
	encoded, err := json.MarshalIndent(v2, "", "  ")
	if err != nil {
		return StateMigrateResult{}, fmt.Errorf("encode v2 agent_store.json: %w", err)
	}
	encoded = append(encoded, '\n')

	if err := writeFileAtomic(agentPath, encoded); err != nil {
		return StateMigrateResult{}, fmt.Errorf("write v2 %s: %w", agentPath, err)
	}
	if !hasAgent && hasCodex {
		_ = os.Remove(legacyCodexPath)
	}

	// 3. Verify Schema v2 Store loads the migrated file cleanly.
	if _, err := agentsvc.NewStore(agentPath); err != nil {
		return StateMigrateResult{}, fmt.Errorf("post-migration verification failed: %w", err)
	}

	return StateMigrateResult{
		StateDir:         cleanDir,
		Status:           "migrated",
		SourceFile:       srcPath,
		TargetFile:       agentPath,
		BackupDir:        backupDir,
		SchemaVersion:    agentsvc.StoreSchemaVersion,
		MigratedProjects: len(projects),
		MigratedSessions: len(sessions),
	}, nil
}

func convertV1SessionToV2(old v1SessionDisk) agentsvc.Session {
	runtimeMode := migrateLegacySandboxMode(old.SandboxMode)
	sel := migrateLegacyProfile(old.Engine, old.Model, old.ReasoningEffort)

	kind := agentsvc.LineageKindRoot
	switch {
	case old.SideChat && old.SideChatRetained:
		kind = agentsvc.LineageKindSideChatRetained
	case old.SideChat:
		kind = agentsvc.LineageKindSideChatFleeting
	case old.Subagent:
		kind = agentsvc.LineageKindSubagent
	}

	lineage := agentsvc.SessionLineage{
		ParentSessionID: strings.TrimSpace(old.ParentSessionID),
		ForkedFromID:    strings.TrimSpace(old.ForkedFromID),
		Kind:            kind,
		Role:            strings.TrimSpace(old.Role),
	}

	var sideChat *agentsvc.SideChatState
	if old.SideChat ||
		old.ForkPending ||
		old.SideChatForked ||
		len(old.SideChatOwnTurnIDs) > 0 ||
		old.SideChatCompletedTurnID != "" ||
		old.ContextFraming != "" ||
		old.ContextDigest != "" ||
		old.ContextDelivered ||
		old.MergeBackPending ||
		old.MergeBackDigest != "" ||
		old.MergeBackSourceSessionID != "" ||
		old.MergeBackPrefix != "" ||
		len(old.MergeBackPrefixes) > 0 ||
		old.MergedBackAt != nil {
		sideChat = &agentsvc.SideChatState{
			ForkPending:              old.ForkPending,
			ForkedFromParent:         old.SideChatForked,
			OwnTurnIDs:               slices.Clone(old.SideChatOwnTurnIDs),
			CompletedTurnID:          old.SideChatCompletedTurnID,
			ContextFraming:           old.ContextFraming,
			ContextDigest:            old.ContextDigest,
			ContextDelivered:         old.ContextDelivered,
			MergeBackPending:         old.MergeBackPending,
			MergeBackDigest:          old.MergeBackDigest,
			MergeBackSourceSessionID: old.MergeBackSourceSessionID,
			MergeBackPrefix:          old.MergeBackPrefix,
			MergeBackPrefixes:        slices.Clone(old.MergeBackPrefixes),
			MergedBackAt:             old.MergedBackAt,
		}
	}

	var subagent *agentsvc.ProviderSubagentMeta
	if old.Subagent {
		origin := strings.TrimSpace(old.SubagentOrigin)
		if origin == "" {
			origin = agentsvc.SubagentOriginProviderNative
		}
		subagent = &agentsvc.ProviderSubagentMeta{
			Origin:                 origin,
			Status:                 strings.TrimSpace(old.SubagentStatus),
			SubagentID:             strings.TrimSpace(old.SubagentID),
			AgentPath:              strings.TrimSpace(old.SubagentPath),
			Role:                   strings.TrimSpace(old.SubagentRole),
			ParentThreadID:         strings.TrimSpace(old.ParentThreadID),
			ParentTurn:             strings.TrimSpace(old.ParentTurnID),
			Prompt:                 old.SubagentPrompt,
			Result:                 old.SubagentResult,
			StartedAt:              old.SubagentStartedAt,
			CompletedAt:            old.SubagentCompletedAt,
			WorktreePath:           strings.TrimSpace(old.WorktreePath),
			Branch:                 strings.TrimSpace(old.Branch),
			RemoteEnvironmentID:    strings.TrimSpace(old.RemoteEnvironmentID),
			RemoteEnvironmentLabel: strings.TrimSpace(old.RemoteEnvironmentLabel),
			RemoteThreadID:         strings.TrimSpace(old.RemoteThreadID),
		}
	}

	var schedulers agentsvc.SessionSchedulers
	if old.Goal != nil && (strings.TrimSpace(old.Goal.Objective) != "" || strings.TrimSpace(old.Goal.Status) != "") {
		var maxTokens int64
		if old.Goal.TokenBudget != nil && *old.Goal.TokenBudget > 0 {
			maxTokens = *old.Goal.TokenBudget
		}
		status := strings.TrimSpace(old.Goal.Status)
		if status == "" {
			status = "active"
		}
		schedulers.Goal = &agentsvc.GoalState{
			Status:          status,
			Objective:       old.Goal.Objective,
			MaxTokens:       maxTokens,
			UsedTokens:      old.Goal.TokensUsed,
			TimeUsedSeconds: old.Goal.TimeUsedSeconds,
			CreatedAt:       old.Goal.CreatedAt,
			UpdatedAt:       old.Goal.UpdatedAt,
		}
	}

	sessStatus := strings.TrimSpace(old.Status)
	if sessStatus == "" {
		sessStatus = "idle"
	}

	sess := agentsvc.Session{
		ID:                   old.ID,
		ProjectID:            old.ProjectID,
		Title:                old.Title,
		TitleAuto:            old.TitleAuto,
		Lineage:              lineage,
		SideChat:             sideChat,
		ProviderSubagent:     subagent,
		UserSelection:        sel,
		RuntimeMode:          runtimeMode,
		ProviderThreads:      []agentsvc.ProviderThreadBinding{},
		Schedulers:           schedulers,
		Status:               sessStatus,
		HasUnread:            old.HasUnread,
		LastUnreadKey:        old.LastUnreadKey,
		AckedUnreadKey:       old.AckedUnreadKey,
		MessageCount:         old.MessageCount,
		PendingCount:         old.PendingCount,
		PendingApprovalCount: old.PendingApprovalCount,
		PinnedAt:             old.PinnedAt,
		PinOrderKey:          old.PinOrderKey,
		TurnStartedAt:        old.TurnStartedAt,
		SettledAt:            old.SettledAt,
		CreatedAt:            old.CreatedAt,
		UpdatedAt:            old.UpdatedAt,
		ArchivedAt:           old.ArchivedAt,
		LastError:            old.LastError,
	}
	if tid := strings.TrimSpace(old.ThreadID); tid != "" {
		sess.BindProviderThread(sel.Driver, sel.ProviderInstanceID, sel.ServerID, tid, old.CreatedAt)
	}
	return sess
}

func migrateLegacySandboxMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case agentsvc.RuntimeModeWorkspaceWrite:
		return agentsvc.RuntimeModeWorkspaceWrite
	case agentsvc.RuntimeModeReadOnly:
		return agentsvc.RuntimeModeReadOnly
	case "danger-full-access", agentsvc.RuntimeModeFullAccess, "":
		return agentsvc.RuntimeModeFullAccess
	default:
		return agentsvc.NormalizeRuntimeMode(raw)
	}
}

func migrateLegacyProfile(engine, model, effort string) agentsvc.ExecutionProfile {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case agentsvc.EngineAntigravity:
		return agentsvc.NormalizeExecutionProfile(agentsvc.ExecutionProfile{
			ID:                 agentsvc.ProfileSlotInherit,
			ProviderInstanceID: "acp:antigravity",
			Driver:             agentsvc.DriverACP,
			Model:              strings.TrimSpace(model),
			Effort:             strings.TrimSpace(effort),
		})
	case agentsvc.DriverClaude:
		return agentsvc.NormalizeExecutionProfile(agentsvc.ExecutionProfile{
			ID:                 agentsvc.ProfileSlotInherit,
			ProviderInstanceID: "claude:default",
			Driver:             agentsvc.DriverClaude,
			Model:              strings.TrimSpace(model),
			Effort:             strings.TrimSpace(effort),
		})
	default:
		return agentsvc.NormalizeExecutionProfile(agentsvc.ExecutionProfile{
			ID:                 agentsvc.ProfileSlotInherit,
			ProviderInstanceID: "codex:default",
			Driver:             agentsvc.DriverCodex,
			Model:              strings.TrimSpace(model),
			Effort:             strings.TrimSpace(effort),
		})
	}
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
