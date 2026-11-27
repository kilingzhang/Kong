// Package creation manages Creation Mode workspaces, patch stacks, gates, and slot promotion.
// Active spec: docs/specs/creation-and-observability.md
package creation

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// HostKeyService identifies the per-bundle signing HMAC key stored in Login Keychain.
	HostKeyService = "com.kong.creation.hostkey"

	// RootDirName is the user- and agent-visible Creation Mode state root.
	RootDirName = "creation"

	SlotFactory = "factory"
	SlotA       = "slot-a"
	SlotB       = "slot-b"
	SlotPending = "pending"

	FeatureStatusActive          = "active"
	FeatureStatusDisabled        = "disabled"
	FeatureStatusNeedsAdaptation = "needs_adaptation"
	FeatureStatusUpstreamed      = "upstreamed"
)

// Manifest is written alongside libKongCore.dylib in builds/<slot>/manifest.json
// and verified in constant time by cmd/kong-host before dlopen.
type Manifest struct {
	V           int    `json:"v"`
	Slot        string `json:"slot"`
	BuildID     string `json:"build_id"`
	BaseVersion string `json:"base_version"`
	SrcSHA256   string `json:"src_sha256"`
	DylibSHA256 string `json:"dylib_sha256"`
	DylibCDHash string `json:"dylib_cdhash"`
	ServerSHA   string `json:"server_sha256"`
	BundleID    string `json:"bundle_id"`
	TeamID      string `json:"team_id"`
	HMACSHA256  string `json:"hmac_sha256"`
}

// ActiveSlotState persists which verified core slot kong-host boots by default.
type ActiveSlotState struct {
	ActiveSlot       string `json:"active_slot"`
	Reason           string `json:"reason,omitempty"`
	UpgradedFromSlot string `json:"upgraded_from_slot,omitempty"`
	BuildID          string `json:"build_id,omitempty"`
	VersionID        string `json:"version_id,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

// BootSentinel detects crash loops during startup before GUI ready fires.
type BootSentinel struct {
	Slot     string `json:"slot"`
	Attempts int    `json:"attempts"`
}

// GateStepStatus summarizes one verification gate during creation build.
type GateStepStatus struct {
	Name       string `json:"name"`
	Passed     bool   `json:"passed"`
	DurationMS int64  `json:"duration_ms"`
	Summary    string `json:"summary,omitempty"`
}

// GateReceipt is the unsigned artifact produced by `kong creation` in builds/pending/.
// Only the trusted Kong.app process reads Keychain K_host to sign Manifest from this receipt.
type GateReceipt struct {
	V             int              `json:"v"`
	BuildID       string           `json:"build_id"`
	BaseVersion   string           `json:"base_version"`
	SrcSHA256     string           `json:"src_sha256"`
	DylibSHA256   string           `json:"dylib_sha256"`
	DylibCDHash   string           `json:"dylib_cdhash"`
	ServerSHA     string           `json:"server_sha256"`
	ServerChanged bool             `json:"server_changed"`
	BundleID      string           `json:"bundle_id"`
	TeamID        string           `json:"team_id"`
	ChangedFiles  []string         `json:"changed_files"`
	Steps         []GateStepStatus `json:"steps"`
	BuiltAt       string           `json:"built_at"`
}

// ConflictHunk captures a structural 3-way merge conflict without dirtying files on disk.
type ConflictHunk struct {
	BaseStartLine int      `json:"base_start_line"`
	BaseLines     []string `json:"base_lines,omitempty"`
	OursLines     []string `json:"ours_lines,omitempty"`
	TheirsLines   []string `json:"theirs_lines,omitempty"`
}

// FileDelta describes one changed file within a FeaturePatch.
type FileDelta struct {
	Path         string         `json:"path"`
	BaseSHA256   string         `json:"base_sha256,omitempty"`
	TargetSHA256 string         `json:"target_sha256,omitempty"`
	Mode         uint32         `json:"mode"`
	Deleted      bool           `json:"deleted,omitempty"`
	Binary       bool           `json:"binary,omitempty"`
	Diff         string         `json:"diff,omitempty"`
	Conflicts    []ConflictHunk `json:"conflicts,omitempty"`
}

// FeaturePatch represents one self-contained user customization stacked atop Factory.
type FeaturePatch struct {
	ID                  string       `json:"id"`
	Slug                string       `json:"slug"`
	Title               string       `json:"title"`
	PromptSummary       string       `json:"prompt_summary,omitempty"`
	BaseVersion         string       `json:"base_version"`
	BaseSrcSHA256       string       `json:"base_src_sha256"`
	Enabled             bool         `json:"enabled"`
	Status              string       `json:"status"`
	UpstreamedInVersion string       `json:"upstreamed_in_version,omitempty"`
	PatchID             string       `json:"patch_id"`
	Files               []FileDelta  `json:"files"`
	GateReceipt         *GateReceipt `json:"gate_receipt,omitempty"`
	CreatedAt           string       `json:"created_at"`
	UpdatedAt           string       `json:"updated_at"`
}

// FeatureIndex persists ordering and summary metadata of FeaturePatches.
type FeatureIndex struct {
	V      int      `json:"v"`
	Order  []string `json:"order"`
	Base   string   `json:"base_version"`
	SrcSHA string   `json:"base_src_sha256"`
}

// BaselineFileEntry describes a tracked file in an official baseline snapshot.
type BaselineFileEntry struct {
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}

// Baseline describes an immutable official Kong source archive unpacked into objects/.
type Baseline struct {
	Version   string                       `json:"version"`
	SrcSHA256 string                       `json:"src_sha256"`
	Files     map[string]BaselineFileEntry `json:"files"`
	CreatedAt string                       `json:"created_at"`
}

// MigrationReport summarizes per-feature replay across an official upgrade.
type MigrationReport struct {
	OldVersion  string   `json:"old_version"`
	NewVersion  string   `json:"new_version"`
	CleanIDs    []string `json:"clean_ids,omitempty"`
	UpstreamIDs []string `json:"upstreamed_ids,omitempty"`
	ConflictIDs []string `json:"conflict_ids,omitempty"`
	MigratedAt  string   `json:"migrated_at"`
}

// ExportResult describes a generated upstream contribution patch bundle.
type ExportResult struct {
	FeatureID   string `json:"feature_id"`
	PatchPath   string `json:"patch_path"`
	ReceiptPath string `json:"receipt_path"`
	DiffText    string `json:"diff_text,omitempty"`
}

// CollectionItem records one enabled Workshop Item snapshot inside a saved Collection.
type CollectionItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// SavedVersion stores a user-named Collection snapshot alongside its baseline diff, item list, and cached binaries.
type SavedVersion struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Description    string           `json:"description,omitempty"`
	BuildID        string           `json:"build_id,omitempty"`
	BaseVersion    string           `json:"base_version"`
	BaseSrcSHA256  string           `json:"base_src_sha256,omitempty"`
	Items          []CollectionItem `json:"items,omitempty"`
	Files          []FileDelta      `json:"files,omitempty"`
	ServerChanged  bool             `json:"server_changed,omitempty"`
	ArtifactCached bool             `json:"artifact_cached,omitempty"`
	NeedsRebuild   bool             `json:"needs_rebuild,omitempty"`
	Receipt        *GateReceipt     `json:"receipt,omitempty"`
	CreatedAt      string           `json:"created_at"`
	UpdatedAt      string           `json:"updated_at"`
}

// SavedVersionIndex tracks ordered SavedVersions and which version currently anchors creation/repo.
type SavedVersionIndex struct {
	V                int      `json:"v"`
	Order            []string `json:"order"`
	WorkingVersionID string   `json:"working_version_id,omitempty"`
}

// StatusSnapshot is served over kongd creation.* RPCs and "creation_changed" events.
//
//archlint:allow ARCH-STATE flat JSON-RPC creation status wire payload
type StatusSnapshot struct {
	ActiveSlot            string         `json:"active_slot"`
	CoreBuildID           string         `json:"core_build_id,omitempty"`
	ActiveVersionID       string         `json:"active_version_id,omitempty"`
	ActiveVersionName     string         `json:"active_version_name,omitempty"`
	WorkingVersionID      string         `json:"working_version_id,omitempty"`
	WorkingVersionName    string         `json:"working_version_name,omitempty"`
	WorktreeDirty         bool           `json:"worktree_dirty,omitempty"`
	BundleVersion         string         `json:"bundle_version,omitempty"`
	BundleSrcSHA256       string         `json:"bundle_src_sha256,omitempty"`
	BundleArchiveSHA256   string         `json:"bundle_archive_sha256,omitempty"`
	BaselineVersion       string         `json:"baseline_version,omitempty"`
	BaselineSHA256        string         `json:"baseline_sha256,omitempty"`
	SourceURL             string         `json:"source_url,omitempty"`
	SourceUpdateNeeded    bool           `json:"source_update_needed,omitempty"`
	SourceInstalling      bool           `json:"source_installing,omitempty"`
	SourceStage           string         `json:"source_stage,omitempty"`
	SourceProgress        float64        `json:"source_progress,omitempty"`
	SourceError           string         `json:"source_error,omitempty"`
	RepoReady             bool           `json:"repo_ready"`
	RepoDir               string         `json:"repo_dir"`
	ToolchainReady        bool           `json:"toolchain_ready"`
	ToolchainInstalling   bool           `json:"toolchain_installing,omitempty"`
	ToolchainStage        string         `json:"toolchain_stage,omitempty"`
	ToolchainProgress     float64        `json:"toolchain_progress,omitempty"`
	ToolchainError        string         `json:"toolchain_error,omitempty"`
	BuildRunning          bool           `json:"build_running,omitempty"`
	BuildStage            string         `json:"build_stage,omitempty"`
	BuildProgress         float64        `json:"build_progress,omitempty"`
	BuildDetail           string         `json:"build_detail,omitempty"`
	BuildError            string         `json:"build_error,omitempty"`
	BuildLog              string         `json:"build_log,omitempty"`
	PendingReady          bool           `json:"pending_ready,omitempty"`
	PendingServerChanged  bool           `json:"pending_server_changed,omitempty"`
	LastReceipt           *GateReceipt   `json:"last_receipt,omitempty"`
	UpgradeFallbackReason string         `json:"upgrade_fallback_reason,omitempty"`
	UpgradedFromSlot      string         `json:"upgraded_from_slot,omitempty"`
	NeedsAdaptationCount  int            `json:"needs_adaptation_count,omitempty"`
	Features              []FeaturePatch `json:"features,omitempty"`
	Versions              []SavedVersion `json:"versions,omitempty"`
}

// RootDir returns the Creation Mode state root.
func RootDir(stateDir string) string {
	return filepath.Join(filepath.Clean(stateDir), RootDirName)
}

func ActivePath(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "active.json")
}

func BootSentinelPath(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "boot_sentinel.json")
}

func UISnapshotPath(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "ui_snapshot.json")
}

func ToolchainDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "toolchain")
}

func ObjectsDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "objects")
}

func BaselinesDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "baselines")
}

func BaselinePath(stateDir, version string) string {
	return filepath.Join(BaselinesDir(stateDir), sanitizeComponent(version)+".json")
}

func FeaturesDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "features")
}

func FeaturesIndexPath(stateDir string) string {
	return filepath.Join(FeaturesDir(stateDir), "index.json")
}

func FeaturePath(stateDir, id string) string {
	return filepath.Join(FeaturesDir(stateDir), sanitizeComponent(id)+".json")
}

func RepoDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "repo")
}

func BuildsDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "builds")
}

func SlotDir(stateDir, slot string) string {
	return filepath.Join(BuildsDir(stateDir), sanitizeComponent(slot))
}

func ExportsDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "exports")
}

func VersionsDir(stateDir string) string {
	return filepath.Join(RootDir(stateDir), "versions")
}

func VersionsIndexPath(stateDir string) string {
	return filepath.Join(VersionsDir(stateDir), "index.json")
}

func VersionDir(stateDir, id string) string {
	return filepath.Join(VersionsDir(stateDir), sanitizeComponent(id))
}

func VersionMetaPath(stateDir, id string) string {
	return filepath.Join(VersionDir(stateDir, id), "version.json")
}

func SlotSourceDeltasPath(stateDir, slot string) string {
	return filepath.Join(SlotDir(stateDir, slot), "source_deltas.json")
}

func InactiveSlot(active string) string {
	if active == SlotA {
		return SlotB
	}
	return SlotA
}

func IsValidTargetSlot(slot string) bool {
	return slot == SlotFactory || slot == SlotA || slot == SlotB
}

func sanitizeComponent(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "default"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "default"
	}
	return out
}

// ComputeManifestCanonical returns the exact canonical payload verified by cmd/kong-host.
func ComputeManifestCanonical(m Manifest) string {
	return fmt.Sprintf("%d\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s",
		m.V, m.Slot, m.BuildID, m.BaseVersion, m.SrcSHA256,
		m.DylibSHA256, m.DylibCDHash, m.ServerSHA, m.BundleID, m.TeamID)
}

// SignManifest computes the HMAC-SHA256 tag over canonical manifest fields.
func SignManifest(key []byte, m *Manifest) error {
	if len(key) != 32 {
		return fmt.Errorf("invalid host key length %d", len(key))
	}
	m.V = 1
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(ComputeManifestCanonical(*m)))
	m.HMACSHA256 = hex.EncodeToString(mac.Sum(nil))
	return nil
}

// VerifyManifest verifies the manifest HMAC in constant time.
func VerifyManifest(key []byte, m Manifest) bool {
	if len(key) != 32 || m.V != 1 {
		return false
	}
	got, err := hex.DecodeString(m.HMACSHA256)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(ComputeManifestCanonical(m)))
	return hmac.Equal(got, mac.Sum(nil))
}

// EnsurePrivateDir creates dir and enforces 0700 owner-only permissions as required by kong-host.
func EnsurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.Chmod(dir, 0700)
}

func WriteBytesAtomic(path string, data []byte, perm os.FileMode) error {
	return writeBytesAtomic(path, data, perm, true)
}

// WriteBytesAtomicNoSync atomically replaces path via temp-file + rename without per-file fsync
// (safe for bulk object/repo materialization where directory durability isn't required per file).
func WriteBytesAtomicNoSync(path string, data []byte, perm os.FileMode) error {
	return writeBytesAtomic(path, data, perm, false)
}

func writeBytesAtomic(path string, data []byte, perm os.FileMode, syncFile bool) error {
	dir := filepath.Dir(path)
	if syncFile {
		if err := EnsurePrivateDir(dir); err != nil {
			return err
		}
	} else {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if syncFile {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func WriteJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteBytesAtomic(path, append(data, '\n'), 0600)
}

func ReadJSONFile(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func ReadActiveSlotState(stateDir string) (ActiveSlotState, error) {
	var st ActiveSlotState
	err := ReadJSONFile(ActivePath(stateDir), &st)
	if errors.Is(err, os.ErrNotExist) {
		return ActiveSlotState{ActiveSlot: SlotFactory}, nil
	}
	if err != nil {
		return ActiveSlotState{ActiveSlot: SlotFactory}, err
	}
	if st.ActiveSlot == "" {
		st.ActiveSlot = SlotFactory
	}
	return st, nil
}
