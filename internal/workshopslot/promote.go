package workshopslot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/childproc"
	"kong/internal/kongproto"
)

const defaultCanaryTimeout = 25 * time.Second

// CanaryReport mirrors the JSON emitted by Kong --slot=pending --canary on clean startup.
type CanaryReport struct {
	OK             bool   `json:"ok"`
	Slot           string `json:"slot"`
	CoreBuildID    string `json:"core_build_id"`
	PID            int    `json:"pid"`
	Windows        int    `json:"windows"`
	FallbackReason string `json:"fallback_reason,omitempty"`
}

// PromoteOptions configures Gate 3 canary verification and atomic promotion into an A/B slot.
type PromoteOptions struct {
	StateDir      string
	HostKey       []byte
	HostBinary    string
	ActiveSlot    string
	BundleVersion string
	BundleSrcSHA  string
	BundleID      string
	TeamID        string
	ExtraHostEnv  []string
	CanaryTimeout time.Duration
	SkipCanary    bool
	CanaryRunner  func(ctx context.Context, opts PromoteOptions, receipt *kongproto.GateReceipt) (*CanaryReport, error)
}

// PendingReceipt returns builds/pending/receipt.json if a verified unsigned build is awaiting promotion.
func PendingReceipt(stateDir string) (*kongproto.GateReceipt, error) {
	p := filepath.Join(SlotDir(stateDir, kongproto.SlotPending), "receipt.json")
	var r kongproto.GateReceipt
	if err := ReadJSONFile(p, &r); err != nil {
		return nil, err
	}
	if r.BuildID == "" || r.DylibSHA256 == "" || r.DylibCDHash == "" {
		return nil, errors.New("incomplete pending gate receipt")
	}
	return &r, nil
}

// VerifyPendingArtifacts re-hashes pending binaries on disk against receipt to guard against TOCTOU.
func VerifyPendingArtifacts(stateDir string, receipt *kongproto.GateReceipt) error {
	if receipt == nil {
		return errors.New("nil pending receipt")
	}
	pendingDir := SlotDir(stateDir, kongproto.SlotPending)
	dylibPath := filepath.Join(pendingDir, "libKongCore.dylib")
	sha, err := FileSHA256(dylibPath)
	if err != nil {
		return fmt.Errorf("read pending dylib: %w", err)
	}
	if !strings.EqualFold(sha, receipt.DylibSHA256) {
		return fmt.Errorf("pending dylib digest mismatch: got %s want %s", sha, receipt.DylibSHA256)
	}
	cdhash, err := ExtractMachOCDHash(dylibPath)
	if err != nil {
		return fmt.Errorf("read pending dylib cdhash: %w", err)
	}
	if !strings.EqualFold(cdhash, receipt.DylibCDHash) {
		return fmt.Errorf("pending dylib cdhash mismatch: got %s want %s", cdhash, receipt.DylibCDHash)
	}
	if receipt.ServerChanged && receipt.ServerSHA != "" {
		srvPath := filepath.Join(pendingDir, "kong")
		sSHA, err := FileSHA256(srvPath)
		if err != nil {
			return fmt.Errorf("read pending kong: %w", err)
		}
		if !strings.EqualFold(sSHA, receipt.ServerSHA) {
			return fmt.Errorf("pending server digest mismatch: got %s want %s", sSHA, receipt.ServerSHA)
		}
	}
	return nil
}

func buildSignedSlotManifest(opts PromoteOptions, receipt *kongproto.GateReceipt, slot string) (kongproto.Manifest, error) {
	if len(opts.HostKey) != 32 {
		return kongproto.Manifest{}, fmt.Errorf("invalid host HMAC key length %d", len(opts.HostKey))
	}
	baseVer := firstNonEmpty(opts.BundleVersion, receipt.BaseVersion)
	srcSHA := firstNonEmpty(opts.BundleSrcSHA, receipt.SrcSHA256)
	bundleID := firstNonEmpty(opts.BundleID, receipt.BundleID)
	teamID := firstNonEmpty(opts.TeamID, receipt.TeamID)
	m := kongproto.Manifest{
		V:           1,
		Slot:        slot,
		BuildID:     receipt.BuildID,
		BaseVersion: baseVer,
		SrcSHA256:   srcSHA,
		DylibSHA256: receipt.DylibSHA256,
		DylibCDHash: receipt.DylibCDHash,
		ServerSHA:   receipt.ServerSHA,
		BundleID:    bundleID,
		TeamID:      teamID,
	}
	if err := SignManifest(opts.HostKey, &m); err != nil {
		return kongproto.Manifest{}, err
	}
	return m, nil
}

// SignPendingManifest verifies pending artifacts and signs builds/pending/manifest.json for Gate 3 canary boot.
func SignPendingManifest(opts PromoteOptions, receipt *kongproto.GateReceipt) (*kongproto.Manifest, error) {
	if err := VerifyPendingArtifacts(opts.StateDir, receipt); err != nil {
		return nil, err
	}
	pendingDir := SlotDir(opts.StateDir, kongproto.SlotPending)
	if err := EnsurePrivateDir(RootDir(opts.StateDir)); err != nil {
		return nil, err
	}
	if err := EnsurePrivateDir(BuildsDir(opts.StateDir)); err != nil {
		return nil, err
	}
	if err := EnsurePrivateDir(pendingDir); err != nil {
		return nil, err
	}
	m, err := buildSignedSlotManifest(opts, receipt, kongproto.SlotPending)
	if err != nil {
		return nil, err
	}
	if err := WriteJSONAtomic(filepath.Join(pendingDir, "manifest.json"), m); err != nil {
		return nil, err
	}
	return &m, nil
}

// RunCanaryGate launches Kong --slot=pending --canary in an isolated user-data dir and checks its startup report.
func RunCanaryGate(ctx context.Context, opts PromoteOptions, receipt *kongproto.GateReceipt) (*CanaryReport, error) {
	if opts.CanaryRunner != nil {
		return opts.CanaryRunner(ctx, opts, receipt)
	}
	if opts.SkipCanary {
		return &CanaryReport{
			OK:          true,
			Slot:        kongproto.SlotPending,
			CoreBuildID: receipt.BuildID,
			Windows:     1,
		}, nil
	}
	if strings.TrimSpace(opts.HostBinary) == "" {
		return nil, errors.New("host binary path is required for canary verification")
	}

	tmpUserData, err := os.MkdirTemp("", "kong-canary-userdata-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpUserData)

	outDir, err := os.MkdirTemp("", "kong-canary-out-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(outDir)
	outPath := filepath.Join(outDir, "canary.json")
	prefsPath := filepath.Join(outDir, "preferences.json")

	timeout := opts.CanaryTimeout
	if timeout <= 0 {
		timeout = defaultCanaryTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := childproc.Command(runCtx, opts.HostBinary,
		"--slot=pending",
		"--canary",
		"--canary-user-data", tmpUserData,
		"--canary-out", outPath,
	)
	cmd.Env = filteredHostEnv(opts.StateDir, prefsPath, opts.ExtraHostEnv)
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		return nil, fmt.Errorf("canary process failed: %w\n%s", runErr, strings.TrimSpace(string(out)))
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		return nil, fmt.Errorf("canary did not emit %s: %w\n%s", outPath, err, strings.TrimSpace(string(out)))
	}
	var report CanaryReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("invalid canary report JSON: %w", err)
	}
	if reason := strings.TrimSpace(report.FallbackReason); reason != "" {
		return nil, fmt.Errorf("canary fell back to %q (reason: %s)", report.Slot, reason)
	}
	if !report.OK || report.Slot != kongproto.SlotPending || report.CoreBuildID != receipt.BuildID {
		return nil, fmt.Errorf("canary mismatch: ok=%v slot=%q build=%q (want %q)",
			report.OK, report.Slot, report.CoreBuildID, receipt.BuildID)
	}
	if report.Windows < 1 {
		return nil, errors.New("canary did not open main window")
	}
	return &report, nil
}

// PromotePendingWithCanary runs Gate 3 signing + canary check on pending/, then atomically promotes
// pending/ into the inactive A/B slot and clears pending/ (leaving active.json untouched until switch time).
func PromotePendingWithCanary(ctx context.Context, opts PromoteOptions) (string, *kongproto.GateReceipt, error) {
	receipt, err := PendingReceipt(opts.StateDir)
	if err != nil {
		return "", nil, err
	}
	if _, err := SignPendingManifest(opts, receipt); err != nil {
		return "", receipt, err
	}
	if _, err := RunCanaryGate(ctx, opts, receipt); err != nil {
		return "", receipt, err
	}

	activeSlot := strings.TrimSpace(opts.ActiveSlot)
	if activeSlot == "" {
		if st, sErr := ReadActiveSlotState(opts.StateDir); sErr == nil {
			activeSlot = st.ActiveSlot
		}
	}
	targetSlot := InactiveSlot(activeSlot)
	buildsDir := BuildsDir(opts.StateDir)
	if err := EnsurePrivateDir(buildsDir); err != nil {
		return "", receipt, err
	}

	stagingDir := filepath.Join(buildsDir, "."+targetSlot+"-stage-"+RandomHex8())
	if err := EnsurePrivateDir(stagingDir); err != nil {
		return "", receipt, err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	pendingDir := SlotDir(opts.StateDir, kongproto.SlotPending)
	if err := copyFileExact(filepath.Join(pendingDir, "libKongCore.dylib"), filepath.Join(stagingDir, "libKongCore.dylib"), 0700); err != nil {
		return "", receipt, fmt.Errorf("stage dylib: %w", err)
	}
	if receipt.ServerChanged && receipt.ServerSHA != "" {
		if err := copyFileExact(filepath.Join(pendingDir, "kong"), filepath.Join(stagingDir, "kong"), 0700); err != nil {
			return "", receipt, fmt.Errorf("stage kong: %w", err)
		}
	}
	if err := WriteJSONAtomic(filepath.Join(stagingDir, "receipt.json"), receipt); err != nil {
		return "", receipt, fmt.Errorf("stage receipt: %w", err)
	}
	pendingDeltas := SlotSourceDeltasPath(opts.StateDir, kongproto.SlotPending)
	if _, statErr := os.Stat(pendingDeltas); statErr == nil {
		if err := copyFileExact(pendingDeltas, filepath.Join(stagingDir, "source_deltas.json"), 0600); err != nil {
			return "", receipt, fmt.Errorf("stage source deltas: %w", err)
		}
	}

	slotManifest, err := buildSignedSlotManifest(opts, receipt, targetSlot)
	if err != nil {
		return "", receipt, err
	}
	if err := WriteJSONAtomic(filepath.Join(stagingDir, "manifest.json"), slotManifest); err != nil {
		return "", receipt, fmt.Errorf("stage manifest: %w", err)
	}

	targetDir := SlotDir(opts.StateDir, targetSlot)
	backupDir := targetDir + ".bak-" + RandomHex8()
	hasExisting := false
	if _, statErr := os.Stat(targetDir); statErr == nil {
		hasExisting = true
		if err := os.Rename(targetDir, backupDir); err != nil {
			return "", receipt, fmt.Errorf("rotate old slot %s: %w", targetSlot, err)
		}
	}
	if err := os.Rename(stagingDir, targetDir); err != nil {
		if hasExisting {
			_ = os.Rename(backupDir, targetDir)
		}
		return "", receipt, fmt.Errorf("commit slot %s: %w", targetSlot, err)
	}
	cleanupStage = false
	if hasExisting {
		_ = os.RemoveAll(backupDir)
	}
	_ = os.RemoveAll(pendingDir)
	return targetSlot, receipt, nil
}

// SetActiveSlot atomically updates builds/active.json and removes stale boot_sentinel.json.
func SetActiveSlot(stateDir, slot, reason, buildID string) error {
	return SetActiveSlotWithVersion(stateDir, slot, reason, buildID, "")
}

// SetActiveSlotWithVersion atomically updates builds/active.json (including linked saved version ID).
func SetActiveSlotWithVersion(stateDir, slot, reason, buildID, versionID string) error {
	if !IsValidTargetSlot(slot) {
		return fmt.Errorf("invalid target slot %q", slot)
	}
	if slot == kongproto.SlotFactory {
		versionID = ""
	}
	st := kongproto.ActiveSlotState{
		ActiveSlot: slot,
		Reason:     reason,
		BuildID:    buildID,
		VersionID:  strings.TrimSpace(versionID),
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	if err := WriteJSONAtomic(ActivePath(stateDir), st); err != nil {
		return err
	}
	_ = os.Remove(BootSentinelPath(stateDir))
	return nil
}

func filteredHostEnv(stateDir, prefsPath string, extra []string) []string {
	drop := map[string]bool{
		"KONG_ACTIVE_SLOT":          true,
		"KONG_BOOT_FALLBACK_REASON": true,
		"KONG_UPGRADED_FROM_SLOT":   true,
		"KONG_SERVER_BIN":           true,
		"KONG_SERVER_SOCK":          true,
		"KONG_SERVER":               true,
		"KONG_SERVER_READY_PATH":    true,
		"KONG_DETACH_MODE":          true,
		"KONG_STATE_DIR":            true,
		"KONG_CLI_INSTALL_HOME":     true,
		"KONG_CLI_TARGET_BIN":       true,
		"KONG_PREFERENCES_PATH":     true,
		"KONG_RENDER_DIR":           true,
		"MYGO_AUTOMATION":           true,
		"MYGO_AUTOMATION_SESSION":   true,
	}
	var env []string
	for _, entry := range os.Environ() {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || drop[k] {
			continue
		}
		env = append(env, entry)
	}
	env = append(env,
		"KONG_STATE_DIR="+stateDir,
		"KONG_PREFERENCES_PATH="+prefsPath,
	)
	env = append(env, extra...)
	return env
}

func copyFileExact(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Chmod(mode); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
