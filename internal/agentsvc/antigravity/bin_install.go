//go:build !ios && !android

package antigravity

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/binmgr"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type agyInstallStageSpec struct {
	opID        string
	asset       *agentproto.AntigravityReleaseAsset
	stageParent string
	stagingDir  string
	baseEnv     []string
}

func (d *Driver) runAntigravityInstallWorker(
	opCtx context.Context,
	opID string,
	opts agentproto.ProviderInstallOptions,
	preAsset *agentproto.AntigravityReleaseAsset,
	managedRoot string,
	inPlaceRealPath string,
	inPlaceExecPath string,
) {
	defer func() {
		d.agy.bin.mu.Lock()
		if d.agy.bin.operationID == opID {
			d.agy.bin.opCancel = nil
		}
		d.agy.bin.mu.Unlock()
	}()

	asset, err := d.prepareAntigravityInstallAsset(opCtx, opID, opts, preAsset)
	if err != nil {
		d.failAntigravityInstallWorker(opCtx, opID, err)
		return
	}

	baseEnv, _ := d.svc.BuildBaseEnvironment(opCtx)

	// Fast path for managed install when exact release already exists on disk.
	if inPlaceRealPath == "" && !opts.Reinstall {
		activated, fastErr := d.tryActivateExistingAntigravityRelease(opCtx, opID, asset, managedRoot, baseEnv)
		if fastErr != nil {
			d.failAntigravityInstallWorker(opCtx, opID, fastErr)
			return
		}
		if activated {
			return
		}
	}

	stageParent := managedRoot
	if inPlaceRealPath != "" {
		stageParent = antigravityStagingRootDir(d.svc.StateDir())
	}
	if err := os.MkdirAll(stageParent, 0700); err != nil {
		d.failAntigravityInstallWorker(opCtx, opID, agentsvc.NewBinaryOpError("install_failed", fmt.Sprintf("Create staging root: %v", err), err))
		return
	}
	if inPlaceRealPath != "" {
		defer func() {
			_ = os.Remove(stageParent)
		}()
	}

	stagingDir, err := os.MkdirTemp(stageParent, ".install-*")
	if err != nil {
		d.failAntigravityInstallWorker(opCtx, opID, agentsvc.NewBinaryOpError("install_failed", fmt.Sprintf("Create staging directory: %v", err), err))
		return
	}
	defer os.RemoveAll(stagingDir)

	extractedExe, runtimeDir, exeBytes, err := d.stageAndVerifyAntigravityRelease(opCtx, agyInstallStageSpec{
		opID:        opID,
		asset:       asset,
		stageParent: stageParent,
		stagingDir:  stagingDir,
		baseEnv:     baseEnv,
	})
	if err != nil {
		d.failAntigravityInstallWorker(opCtx, opID, err)
		return
	}

	// Single-copy in-place update over an adopted standalone PATH binary (such as ~/.local/bin/agy).
	if inPlaceRealPath != "" {
		if err := d.commitInPlaceAntigravityInstall(opID, asset, extractedExe, inPlaceRealPath, inPlaceExecPath); err != nil {
			d.failAntigravityInstallWorker(opCtx, opID, err)
		}
		return
	}

	if err := d.promoteManagedAntigravityRelease(opID, asset, extractedExe, runtimeDir, managedRoot, exeBytes); err != nil {
		d.failAntigravityInstallWorker(opCtx, opID, err)
	}
}

func (d *Driver) failAntigravityInstallWorker(opCtx context.Context, opID string, err error) {
	ctxErr := opCtx.Err()
	d.agy.bin.mu.Lock()
	if d.agy.bin.operationID != opID {
		d.agy.bin.mu.Unlock()
		return
	}
	if ctxErr != nil || errors.Is(err, context.Canceled) {
		d.agy.bin.phase = agentproto.BinaryPhaseCancelled
		d.agy.bin.errorKind = "cancelled"
		d.agy.bin.errorDetail = "Installation cancelled. The previous runtime is unchanged."
	} else {
		d.agy.bin.phase = agentproto.BinaryPhaseFailed
		var opErr *agentsvc.BinaryOpError
		if errors.As(err, &opErr) {
			d.agy.bin.errorKind = opErr.Kind
			d.agy.bin.errorDetail = opErr.Detail
		} else {
			d.agy.bin.errorKind = "install_failed"
			d.agy.bin.errorDetail = err.Error()
		}
	}
	d.agy.bin.progressLine = ""
	st := d.buildAntigravityBinaryStateLocked(context.Background())
	d.agy.bin.mu.Unlock()
	d.maybeBroadcastAntigravityBinaryState(st)
}

func (d *Driver) prepareAntigravityInstallAsset(opCtx context.Context, opID string, opts agentproto.ProviderInstallOptions, preAsset *agentproto.AntigravityReleaseAsset) (*agentproto.AntigravityReleaseAsset, error) {
	asset := preAsset
	if asset == nil || (opts.Version != "" && asset.Version != opts.Version) {
		fetched, err := d.fetchLatestAntigravityRelease(opCtx)
		if err != nil {
			return nil, err
		}
		asset = fetched
	}
	if err := agentsvc.ValidateVersionString(asset.Version); err != nil {
		return nil, agentsvc.NewBinaryOpError("verify_failed", fmt.Sprintf("Invalid Antigravity release version %q.", asset.Version), err)
	}

	d.agy.bin.mu.Lock()
	if d.agy.bin.operationID == opID {
		d.agy.bin.targetVersion = asset.Version
		d.agy.bin.totalBytes = asset.ArchiveBytes
		d.agy.bin.cachedLatest = asset.Version
		cp := *asset
		d.agy.bin.cachedAsset = &cp
	}
	d.agy.bin.mu.Unlock()
	d.broadcastCurrentAntigravityBinaryState(context.Background())
	return asset, nil
}

func (d *Driver) tryActivateExistingAntigravityRelease(opCtx context.Context, opID string, asset *agentproto.AntigravityReleaseAsset, managedRoot string, baseEnv []string) (bool, error) {
	destDir := filepath.Join(managedRoot, asset.Version)
	if _, statErr := os.Stat(destDir); statErr != nil {
		return false, nil
	}
	existing, err := d.verifyCompleteAntigravityManagedRelease(opCtx, destDir, asset.Version, asset.SHA512, asset.SHA256, baseEnv)
	if err != nil || !existing.Valid {
		return false, nil
	}
	if err := agentsvc.AtomicWriteActiveVersion(managedRoot, asset.Version); err != nil {
		return false, agentsvc.NewBinaryOpError("install_failed", fmt.Sprintf("Activate Antigravity %s: %v", asset.Version, err), err)
	}
	d.pruneSupersededAntigravityVersions(managedRoot, asset.Version)
	d.finishAntigravityInstallSuccess(opID, asset, managedRoot)
	return true, nil
}

func (d *Driver) stageAndVerifyAntigravityRelease(opCtx context.Context, in agyInstallStageSpec) (extractedExe, runtimeDir string, exeBytes int64, err error) {
	// Disk free-space check (1.25 GiB for full production CLI, scaled down for small test fixtures).
	requiredBytes := uint64(antigravityDefaultRequiredDiskBytes)
	if in.asset.ArchiveBytes > 0 && in.asset.ArchiveBytes < 64*1024*1024 {
		requiredBytes = uint64(in.asset.ArchiveBytes)*2 + 16*1024*1024
	}
	if os.Getenv("KONG_SKIP_DISK_SPACE_CHECK") != "1" {
		if avail, ok := agentsvc.AvailableDiskBytes(in.stageParent); ok && avail < requiredBytes {
			needMiB := (requiredBytes + 1024*1024 - 1) / (1024 * 1024)
			return "", "", 0, agentsvc.NewBinaryOpError("download_failed", fmt.Sprintf("Antigravity needs at least %d MiB of free disk space to install.", needMiB), nil)
		}
	}

	archivePath := filepath.Join(in.stagingDir, "download.pkg")
	runtimeDir = filepath.Join(in.stagingDir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		return "", "", 0, agentsvc.NewBinaryOpError("install_failed", fmt.Sprintf("Create runtime directory: %v", err), err)
	}

	if err := d.downloadAndVerifyAntigravityAsset(opCtx, in.opID, in.asset, archivePath); err != nil {
		return "", "", 0, err
	}

	d.setAntigravityBinaryPhase(in.opID, agentproto.BinaryPhaseExtracting, "")
	exeName := in.asset.ExecutableName
	if exeName == "" {
		if runtime.GOOS == "windows" {
			exeName = "agy.exe"
		} else {
			exeName = "antigravity"
		}
	}
	extractedExe, exeBytes, err = extractAntigravityArchive(opCtx, archivePath, runtimeDir, in.asset.Format, exeName)
	if err != nil {
		return "", "", 0, err
	}
	_ = os.Remove(archivePath)

	d.setAntigravityBinaryPhase(in.opID, agentproto.BinaryPhaseVerifying, "")
	if err := verifyAntigravityACP(opCtx, extractedExe, "", in.asset.Version, d.svc.ServiceVersion(), in.baseEnv); err != nil {
		return "", "", 0, err
	}
	return extractedExe, runtimeDir, exeBytes, nil
}

func (d *Driver) commitInPlaceAntigravityInstall(opID string, asset *agentproto.AntigravityReleaseAsset, extractedExe, inPlaceRealPath, inPlaceExecPath string) error {
	if err := atomicReplaceExecutableFile(extractedExe, inPlaceRealPath); err != nil {
		return agentsvc.NewBinaryOpError("install_failed", fmt.Sprintf("Update %s in place: %v", inPlaceRealPath, err), err)
	}
	d.invalidateAgyProbeCacheUnder(inPlaceRealPath)
	if inPlaceExecPath != "" {
		d.invalidateAgyProbeCacheUnder(inPlaceExecPath)
	}
	probeTarget := inPlaceExecPath
	if probeTarget == "" {
		probeTarget = inPlaceRealPath
	}
	d.recordVerifiedAgyProbe(probeTarget, inPlaceRealPath, asset.Version)
	d.finishAntigravityInstallSuccess(opID, asset, "")
	return nil
}

func (d *Driver) promoteManagedAntigravityRelease(opID string, asset *agentproto.AntigravityReleaseAsset, extractedExe, runtimeDir, managedRoot string, exeBytes int64) error {
	completeData, err := json.MarshalIndent(agyManagedCompleteRecord{
		Version:         asset.Version,
		Target:          asset.Target,
		SHA512:          asset.SHA512,
		SHA256:          asset.SHA256,
		ExecutableName:  filepath.Base(extractedExe),
		ExecutableBytes: exeBytes,
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, antigravityManagedCompleteFile), append(completeData, '\n'), 0600); err != nil {
		return agentsvc.NewBinaryOpError("install_failed", fmt.Sprintf("Write install marker: %v", err), err)
	}

	destDir := filepath.Join(managedRoot, asset.Version)
	var backupDir string
	if _, statErr := os.Stat(destDir); statErr == nil {
		tmpBackup, bErr := os.MkdirTemp(managedRoot, ".backup-*")
		if bErr != nil {
			return bErr
		}
		_ = os.RemoveAll(tmpBackup)
		if rErr := os.Rename(destDir, tmpBackup); rErr != nil {
			return agentsvc.NewBinaryOpError("install_failed", fmt.Sprintf("Replace existing version %s: %v", asset.Version, rErr), rErr)
		}
		backupDir = tmpBackup
	}

	if err := os.Rename(runtimeDir, destDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, destDir)
		}
		return agentsvc.NewBinaryOpError("install_failed", fmt.Sprintf("Promote version %s: %v", asset.Version, err), err)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}

	if err := agentsvc.AtomicWriteActiveVersion(managedRoot, asset.Version); err != nil {
		return agentsvc.NewBinaryOpError("install_failed", fmt.Sprintf("Activate Antigravity %s: %v", asset.Version, err), err)
	}

	d.pruneSupersededAntigravityVersions(managedRoot, asset.Version)
	d.finishAntigravityInstallSuccess(opID, asset, managedRoot)
	return nil
}

func atomicReplaceExecutableFile(srcExe, dstPath string) error {
	perm := os.FileMode(0755)
	if info, err := os.Stat(dstPath); err == nil && !info.IsDir() {
		if m := info.Mode().Perm(); m&0o111 != 0 {
			perm = m
		}
	}
	dir := filepath.Dir(dstPath)
	tmpFile, err := os.CreateTemp(dir, ".agy-update-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	in, err := os.Open(srcExe)
	if err != nil {
		_ = tmpFile.Close()
		return err
	}
	_, copyErr := io.Copy(tmpFile, in)
	_ = in.Close()
	if copyErr != nil {
		_ = tmpFile.Close()
		return copyErr
	}
	if err := tmpFile.Chmod(perm); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, dstPath)
}

func isDirectoryWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".kong-agy-writecheck-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func (d *Driver) pruneSupersededAntigravityVersions(managedRoot, keepVersion string) {
	entries, err := os.ReadDir(managedRoot)
	if err != nil {
		return
	}
	d.agy.bin.mu.Lock()
	leased := make(map[string]bool, len(d.agy.bin.leases))
	for dir, n := range d.agy.bin.leases {
		if n > 0 {
			leased[filepath.Clean(dir)] = true
		}
	}
	d.agy.bin.mu.Unlock()

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == keepVersion || strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Clean(filepath.Join(managedRoot, name))
		if leased[full] {
			continue
		}
		_ = os.RemoveAll(full)
	}
}

func (d *Driver) finishAntigravityInstallSuccess(opID string, asset *agentproto.AntigravityReleaseAsset, managedRoot string) {
	if managedRoot != "" {
		d.invalidateAgyProbeCacheUnder(managedRoot)
	}

	d.agy.bin.mu.Lock()
	if d.agy.bin.operationID != opID || d.agy.bin.phase == agentproto.BinaryPhaseCancelled {
		d.agy.bin.mu.Unlock()
		return
	}
	d.agy.bin.cachedLatest = asset.Version
	cp := *asset
	d.agy.bin.cachedAsset = &cp
	if d.agy.bin.lastCheckedAt == 0 {
		d.agy.bin.lastCheckedAt = time.Now().UnixMilli()
	}
	d.agy.bin.phase = agentproto.BinaryPhaseSucceeded
	d.agy.bin.progressLine = ""
	d.agy.bin.errorKind = ""
	d.agy.bin.errorDetail = ""
	if asset.ArchiveBytes > 0 {
		d.agy.bin.downloaded = asset.ArchiveBytes
		d.agy.bin.totalBytes = asset.ArchiveBytes
	}
	_ = d.saveAntigravityBinaryConfigLocked()
	st := d.buildAntigravityBinaryStateLocked(context.Background())
	d.agy.bin.mu.Unlock()

	d.maybeBroadcastAntigravityBinaryState(st)
}

func (d *Driver) runAntigravityPackageUpdateWorker(
	opCtx context.Context,
	opID string,
	binPath string,
	args []string,
	desc string,
	env []string,
) {
	defer func() {
		d.agy.bin.mu.Lock()
		if d.agy.bin.operationID == opID {
			d.agy.bin.opCancel = nil
		}
		d.agy.bin.mu.Unlock()
	}()

	if err := agentsvc.RunStreamingCLICommand(agentsvc.StreamingCLICommandOpts{
		Ctx:      opCtx,
		BinPath:  binPath,
		Args:     args,
		Env:      env,
		Throttle: agentsvc.BinaryProgressThrottle(),
		OnProgress: func(line string) {
			d.setAntigravityBinaryPhase(opID, agentproto.BinaryPhaseUpdating, line)
		},
	}); err != nil {
		d.finishAntigravityPackageUpdateErr(opCtx, opID, desc, err)
		return
	}

	d.invalidateAllAgyProbeCache()

	d.agy.bin.mu.Lock()
	if d.agy.bin.operationID == opID {
		d.agy.bin.phase = agentproto.BinaryPhaseSucceeded
		d.agy.bin.progressLine = ""
		d.agy.bin.errorKind = ""
		d.agy.bin.errorDetail = ""
		st := d.buildAntigravityBinaryStateLocked(context.Background())
		_ = d.saveAntigravityBinaryConfigLocked()
		d.agy.bin.mu.Unlock()
		d.maybeBroadcastAntigravityBinaryState(st)
		return
	}
	d.agy.bin.mu.Unlock()
}

func (d *Driver) finishAntigravityPackageUpdateErr(opCtx context.Context, opID, desc string, err error) {
	ctxErr := opCtx.Err()
	d.agy.bin.mu.Lock()
	if d.agy.bin.operationID != opID || d.agy.bin.phase == agentproto.BinaryPhaseCancelled {
		d.agy.bin.mu.Unlock()
		return
	}
	if ctxErr != nil || errors.Is(err, context.Canceled) {
		d.agy.bin.phase = agentproto.BinaryPhaseCancelled
		d.agy.bin.errorKind = "cancelled"
		d.agy.bin.errorDetail = "Update cancelled."
	} else {
		d.agy.bin.phase = agentproto.BinaryPhaseFailed
		d.agy.bin.errorKind = "update_command_failed"
		d.agy.bin.errorDetail = fmt.Sprintf("Failed running %q: %v", desc, err)
	}
	d.agy.bin.progressLine = ""
	st := d.buildAntigravityBinaryStateLocked(context.Background())
	d.agy.bin.mu.Unlock()
	d.maybeBroadcastAntigravityBinaryState(st)
}

func (d *Driver) setAntigravityBinaryPhase(opID, phase, progressLine string) {
	d.agy.bin.mu.Lock()
	if d.agy.bin.operationID != opID || d.agy.bin.phase == agentproto.BinaryPhaseCancelled {
		d.agy.bin.mu.Unlock()
		return
	}
	d.agy.bin.phase = phase
	if progressLine != "" {
		d.agy.bin.progressLine = progressLine
	}
	st := d.buildAntigravityBinaryStateLocked(context.Background())
	d.agy.bin.mu.Unlock()
	d.maybeBroadcastAntigravityBinaryState(st)
}

func (d *Driver) downloadAndVerifyAntigravityAsset(ctx context.Context, opID string, asset *agentproto.AntigravityReleaseAsset, archivePath string) error {
	err := binmgr.DownloadAndVerify(ctx, binmgr.DownloadSpec{
		Label:            "Antigravity CLI",
		URL:              asset.URL,
		UserAgent:        "kong/" + d.svc.ServiceVersion(),
		DestPath:         archivePath,
		HTTPClient:       d.svc.HTTPClientOrDefault(),
		ExpectedBytes:    asset.ArchiveBytes,
		MaxBytes:         antigravityMaxDownloadBytes,
		SHA512:           asset.SHA512,
		SHA256:           asset.SHA256,
		RequireDigest:    true,
		ProgressThrottle: agentsvc.BinaryProgressThrottle(),
		OnTotalResolved: func(totalBytes int64) {
			d.agy.bin.mu.Lock()
			if d.agy.bin.operationID == opID {
				d.agy.bin.totalBytes = totalBytes
			}
			d.agy.bin.mu.Unlock()
		},
		OnProgress: func(downloaded, totalBytes int64) {
			d.agy.bin.mu.Lock()
			if d.agy.bin.operationID == opID && d.isAgyPhaseActiveLocked() {
				d.agy.bin.downloaded = downloaded
				if totalBytes > 0 {
					d.agy.bin.totalBytes = totalBytes
				}
				st := d.buildAntigravityBinaryStateLocked(context.Background())
				d.agy.bin.mu.Unlock()
				d.maybeBroadcastAntigravityBinaryState(st)
			} else {
				d.agy.bin.mu.Unlock()
			}
		},
	})
	var bErr *binmgr.OpError
	if errors.As(err, &bErr) {
		return agentsvc.NewBinaryOpError(bErr.Kind, bErr.Detail, bErr.Cause)
	}
	return err
}

func extractAntigravityArchive(ctx context.Context, archivePath, destDir, format, expectedExeName string) (string, int64, error) {
	if format == "executable" {
		targetPath := filepath.Join(destDir, expectedExeName)
		in, err := os.Open(archivePath)
		if err != nil {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Open executable download: %v", err), err)
		}
		defer in.Close()
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0755)
		if err != nil {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Create executable file: %v", err), err)
		}
		written, copyErr := io.Copy(out, io.LimitReader(in, antigravityMaxExecutableBytes+1))
		closeErr := out.Close()
		if copyErr != nil {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Write executable file: %v", copyErr), copyErr)
		}
		if closeErr != nil {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Close executable file: %v", closeErr), closeErr)
		}
		if written <= 0 || written > antigravityMaxExecutableBytes {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", "The Antigravity executable exceeded its size limit.", nil)
		}
		return targetPath, written, nil
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Open archive: %v", err), err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Invalid gzip stream: %v", err), err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	var extractedPath string
	var extractedBytes int64
	var regCount int

	for {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Read tar entry: %v", err), err)
		}
		cleanRel, ok := agentsvc.SanitizeTarRelPath(hdr.Name)
		if !ok {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("The Antigravity archive contains an unsafe path %q.", hdr.Name), nil)
		}
		if cleanRel == "." && hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", "The Antigravity archive must contain one regular executable.", nil)
		}
		regCount++
		if regCount > 1 || cleanRel != expectedExeName {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("The Antigravity archive must contain solely %q (got %q).", expectedExeName, cleanRel), nil)
		}
		if hdr.Size <= 0 || hdr.Size > antigravityMaxExecutableBytes {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", "The Antigravity executable exceeded its size limit.", nil)
		}

		targetPath := filepath.Join(destDir, expectedExeName)
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0755)
		if err != nil {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Create executable: %v", err), err)
		}
		written, copyErr := io.CopyN(out, tr, hdr.Size)
		closeErr := out.Close()
		if copyErr != nil && copyErr != io.EOF {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Extract executable: %v", copyErr), copyErr)
		}
		if written != hdr.Size {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", "Truncated Antigravity executable in archive.", nil)
		}
		if closeErr != nil {
			return "", 0, agentsvc.NewBinaryOpError("extract_failed", fmt.Sprintf("Close executable: %v", closeErr), closeErr)
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(targetPath, 0755)
		}
		extractedPath = targetPath
		extractedBytes = written
	}

	if regCount != 1 || extractedPath == "" {
		return "", 0, agentsvc.NewBinaryOpError("extract_failed", "The Antigravity archive must contain one regular executable.", nil)
	}
	return extractedPath, extractedBytes, nil
}

func resolveLinuxCABundlePath(baseEnv []string) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	var nixCert string
	for _, kv := range baseEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "SSL_CERT_FILE", "SSL_CERT_DIR":
			if strings.TrimSpace(v) != "" {
				return ""
			}
		case "NIX_SSL_CERT_FILE":
			nixCert = strings.TrimSpace(v)
		}
	}
	for _, cand := range []string{
		nixCert,
		"/etc/ssl/certs/ca-bundle.crt",
		"/etc/ssl/certs/ca-certificates.crt",
		"/etc/pki/tls/certs/ca-bundle.crt",
		"/etc/ssl/cert.pem",
	} {
		if cand != "" && filepath.IsAbs(cand) {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return ""
}

func buildIsolatedAntigravityEnv(baseEnv []string, geminiHome, tmpDir, harnessPath string) []string {
	out := make([]string, 0, len(baseEnv)+9)
	for _, kv := range baseEnv {
		k, _, _ := strings.Cut(kv, "=")
		if scrubbedAntigravityEnvKeys[strings.ToUpper(k)] {
			continue
		}
		out = append(out, kv)
	}
	browserSuppress := "/usr/bin/true"
	if runtime.GOOS == "windows" {
		browserSuppress = "cmd /c exit 0"
	} else if _, err := os.Stat(browserSuppress); err != nil {
		browserSuppress = "true"
	}
	if caBundle := resolveLinuxCABundlePath(baseEnv); caBundle != "" {
		out = append(out, "SSL_CERT_FILE="+caBundle)
	}
	out = append(out,
		"GEMINI_HOME="+geminiHome,
		"AGY_ACP_FORCE_FILE_STORAGE=1",
		"AGY_CLI_DISABLE_AUTO_UPDATE=true",
		"BROWSER="+browserSuppress,
		"PYTHONUNBUFFERED=1",
		"ELECTRON_RUN_AS_NODE=1",
	)
	if runtime.GOOS == "windows" {
		out = agentsvc.ReplaceOrSetEnv(out, "TEMP", tmpDir)
		out = agentsvc.ReplaceOrSetEnv(out, "TMP", tmpDir)
	} else {
		out = agentsvc.ReplaceOrSetEnv(out, "TMPDIR", tmpDir)
	}
	if harnessPath != "" {
		out = append(out, "ANTIGRAVITY_HARNESS_PATH="+harnessPath)
	}
	return out
}

type agyACPInitResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Error   *map[string]any `json:"error,omitempty"`
	Result  *struct {
		ProtocolVersion   int `json:"protocolVersion"`
		AgentCapabilities struct {
			LoadSession         bool `json:"loadSession"`
			SessionCapabilities struct {
				Resume map[string]any `json:"resume"`
			} `json:"sessionCapabilities"`
			Auth *struct {
				Logout map[string]any `json:"logout"`
			} `json:"auth,omitempty"`
		} `json:"agentCapabilities"`
		AgentInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"agentInfo"`
		AuthMethods []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
	} `json:"result,omitempty"`
}

func runAntigravityACPInitialize(ctx context.Context, exePath, harnessPath, clientVersion string, baseEnv []string) (response *agyACPInitResponse, stderrText string, err error) {
	verifyDir, err := os.MkdirTemp("", "kong-agy-acp-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(verifyDir)

	geminiHome := filepath.Join(verifyDir, "gemini")
	acpDir := filepath.Join(geminiHome, "antigravity-acp")
	tmpDir := filepath.Join(verifyDir, "tmp")
	for _, d := range []string{geminiHome, acpDir, tmpDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return nil, "", err
		}
	}

	var args []string
	if harnessPath == "" {
		args = []string{"acp", "--gemini-dir", geminiHome, "--app-data-dir", "antigravity-acp"}
	} else if runtime.GOOS == "linux" {
		args = []string{"--uid="}
	}

	cmd := exec.CommandContext(ctx, exePath, args...)
	agentsvc.HideExecCmdWindow(cmd)
	cmd.Dir = verifyDir
	cmd.Env = buildIsolatedAntigravityEnv(baseEnv, geminiHome, tmpDir, harnessPath)
	// A runtime child can inherit stderr and keep its copy goroutine alive.
	cmd.WaitDelay = time.Second

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", err
	}
	stderrBuf := agentsvc.NewStderrTail(64 * 1024)
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	waited := false
	finishCmd := func(kill bool) {
		if waited {
			return
		}
		waited = true
		if kill && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}
	defer finishCmd(true)

	clientInfo := antigravityClientInfo(clientVersion)
	initReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": 2,
			"info":            clientInfo,
			"capabilities":    map[string]any{},
			"clientCapabilities": map[string]any{
				"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
				"terminal": false,
				"session":  map[string]any{"notices": map[string]any{}, "compaction": map[string]any{}},
			},
			"clientInfo": clientInfo,
		},
	}
	reqBytes, _ := json.Marshal(initReq)
	if _, err := stdinPipe.Write(append(reqBytes, '\n')); err != nil {
		_ = stdinPipe.Close()
		finishCmd(true)
		return nil, stderrBuf.Tail(), err
	}

	type readResult struct {
		resp *agyACPInitResponse
		err  error
	}
	resCh := make(chan readResult, 1)
	go func() {
		scanner := bufio.NewScanner(stdoutPipe)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 || line[0] != '{' {
				continue
			}
			var msg agyACPInitResponse
			if json.Unmarshal(line, &msg) == nil && msg.Result != nil {
				resCh <- readResult{resp: &msg}
				return
			}
		}
		if err := scanner.Err(); err != nil {
			resCh <- readResult{err: err}
			return
		}
		resCh <- readResult{err: io.EOF}
	}()

	select {
	case <-ctx.Done():
		_ = stdinPipe.Close()
		finishCmd(true)
		return nil, stderrBuf.Tail(), ctx.Err()
	case r := <-resCh:
		_ = stdinPipe.Close()
		// When stdout hit EOF/error, let cmd.Wait flush os/exec's stderr copy goroutine
		// before reading stderrBuf.Tail() (bounded by CommandContext's deadline).
		finishCmd(r.err == nil)
		return r.resp, stderrBuf.Tail(), r.err
	}
}

func verifyAntigravityACP(ctx context.Context, exePath, harnessPath, expectedVersion, clientVersion string, baseEnv []string) error {
	vCtx, cancel := context.WithTimeout(ctx, antigravityACPVerifyTimeout)
	defer cancel()

	resp, stderrText, err := runAntigravityACPInitialize(vCtx, exePath, harnessPath, clientVersion, baseEnv)
	if err != nil || resp == nil || resp.Error != nil || resp.Result == nil {
		if strings.Contains(stderrText, "AF_INET6") || strings.Contains(stderrText, "enforce_kernel_ipv6_support") {
			return agentsvc.NewBinaryOpError("ipv6_required", "Antigravity requires IPv6 socket support. Enable IPv6 in this environment (on WSL, remove ipv6.disable=1 from .wslconfig and run wsl --shutdown).", err)
		}
		if strings.Contains(stderrText, "page-size.cc") || strings.Contains(stderrText, "Compile-time page size does not match") {
			return agentsvc.NewBinaryOpError("large_page_kernel", "Google's linux-arm64 Antigravity runtime requires a kernel with 4 KiB memory pages; this kernel uses larger pages (such as Asahi Linux or Raspberry Pi 5).", err)
		}
		return agentsvc.NewBinaryOpError("verify_failed", "The downloaded Antigravity runtime could not start or answer ACP initialize.", err)
	}
	res := resp.Result
	expectedName := "Antigravity ACP Server"
	if harnessPath != "" {
		expectedName = "antigravity-acp"
	}
	gotVer := normalizeAntigravityVersionString(res.AgentInfo.Version)
	hasOAuth := false
	for _, m := range res.AuthMethods {
		if m.ID == "oauth-personal" {
			hasOAuth = true
			break
		}
	}
	hasResume := res.AgentCapabilities.SessionCapabilities.Resume != nil
	hasLogout := res.AgentCapabilities.Auth != nil && res.AgentCapabilities.Auth.Logout != nil
	if res.AgentInfo.Name != expectedName ||
		(expectedVersion != "" && gotVer != expectedVersion) ||
		(res.ProtocolVersion != 1 && res.ProtocolVersion != 2) ||
		!res.AgentCapabilities.LoadSession ||
		!hasResume ||
		!hasLogout ||
		!hasOAuth {
		return agentsvc.NewBinaryOpError("verify_failed", fmt.Sprintf("The downloaded runtime did not identify as Google Antigravity %s (got %q %q).", expectedVersion, res.AgentInfo.Name, res.AgentInfo.Version), nil)
	}
	return nil
}
