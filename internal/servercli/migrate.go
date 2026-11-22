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
	agentlegacy "kong/internal/agentsvc/legacy"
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

type v1StoreDisk struct {
	Version           int                   `json:"version"`
	Revision          uint64                `json:"revision"`
	Projects          []agentsvc.Project    `json:"projects"`
	Sessions          []agentlegacy.Session `json:"sessions"`
	DismissedWarnings []string              `json:"dismissed_warnings,omitempty"`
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
		sessions = append(sessions, agentsvc.ConvertLegacyV1Session(old))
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
