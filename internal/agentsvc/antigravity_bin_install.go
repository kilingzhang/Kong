//go:build !ios && !android

package agentsvc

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

func (s *Service) runAntigravityInstallWorker(
	opCtx context.Context,
	opID string,
	opts agentproto.ProviderInstallOptions,
	preAsset *agentproto.AntigravityReleaseAsset,
	managedRoot string,
	inPlaceRealPath string,
	inPlaceExecPath string,
) {
	defer func() {
		s.agy.bin.mu.Lock()
		if s.agy.bin.operationID == opID {
			s.agy.bin.opCancel = nil
		}
		s.agy.bin.mu.Unlock()
	}()

	asset, err := s.prepareAntigravityInstallAsset(opCtx, opID, opts, preAsset)
	if err != nil {
		s.failAntigravityInstallWorker(opCtx, opID, err)
		return
	}

	baseEnv, _ := s.buildBaseEnvironment(opCtx)

	// Fast path for managed install when exact release already exists on disk.
	if inPlaceRealPath == "" && !opts.Reinstall {
		activated, fastErr := s.tryActivateExistingAntigravityRelease(opCtx, opID, asset, managedRoot, baseEnv)
		if fastErr != nil {
			s.failAntigravityInstallWorker(opCtx, opID, fastErr)
			return
		}
		if activated {
			return
		}
	}

	stageParent := managedRoot
	if inPlaceRealPath != "" {
		stageParent = antigravityStagingRootDir(s.stateDir)
	}
	if err := os.MkdirAll(stageParent, 0700); err != nil {
		s.failAntigravityInstallWorker(opCtx, opID, newBinaryOpError("install_failed", fmt.Sprintf("Create staging root: %v", err), err))
		return
	}
	if inPlaceRealPath != "" {
		defer func() {
			_ = os.Remove(stageParent)
		}()
	}

	stagingDir, err := os.MkdirTemp(stageParent, ".install-*")
	if err != nil {
		s.failAntigravityInstallWorker(opCtx, opID, newBinaryOpError("install_failed", fmt.Sprintf("Create staging directory: %v", err), err))
		return
	}
	defer os.RemoveAll(stagingDir)

	extractedExe, runtimeDir, exeBytes, err := s.stageAndVerifyAntigravityRelease(opCtx, agyInstallStageSpec{
		opID:        opID,
		asset:       asset,
		stageParent: stageParent,
		stagingDir:  stagingDir,
		baseEnv:     baseEnv,
	})
	if err != nil {
		s.failAntigravityInstallWorker(opCtx, opID, err)
		return
	}

	// Single-copy in-place update over an adopted standalone PATH binary (such as ~/.local/bin/agy).
	if inPlaceRealPath != "" {
		if err := s.commitInPlaceAntigravityInstall(opID, asset, extractedExe, inPlaceRealPath, inPlaceExecPath); err != nil {
			s.failAntigravityInstallWorker(opCtx, opID, err)
		}
		return
	}

	if err := s.promoteManagedAntigravityRelease(opID, asset, extractedExe, runtimeDir, managedRoot, exeBytes); err != nil {
		s.failAntigravityInstallWorker(opCtx, opID, err)
	}
}

func (s *Service) failAntigravityInstallWorker(opCtx context.Context, opID string, err error) {
	ctxErr := opCtx.Err()
	s.agy.bin.mu.Lock()
	if s.agy.bin.operationID != opID {
		s.agy.bin.mu.Unlock()
		return
	}
	if ctxErr != nil || errors.Is(err, context.Canceled) {
		s.agy.bin.phase = agentproto.BinaryPhaseCancelled
		s.agy.bin.errorKind = "cancelled"
		s.agy.bin.errorDetail = "Installation cancelled. The previous runtime is unchanged."
	} else {
		s.agy.bin.phase = agentproto.BinaryPhaseFailed
		var opErr *BinaryOpError
		if errors.As(err, &opErr) {
			s.agy.bin.errorKind = opErr.Kind
			s.agy.bin.errorDetail = opErr.Detail
		} else {
			s.agy.bin.errorKind = "install_failed"
			s.agy.bin.errorDetail = err.Error()
		}
	}
	s.agy.bin.progressLine = ""
	st := s.buildAntigravityBinaryStateLocked(context.Background())
	s.agy.bin.mu.Unlock()
	s.maybeBroadcastAntigravityBinaryState(st)
}

func (s *Service) prepareAntigravityInstallAsset(opCtx context.Context, opID string, opts agentproto.ProviderInstallOptions, preAsset *agentproto.AntigravityReleaseAsset) (*agentproto.AntigravityReleaseAsset, error) {
	asset := preAsset
	if asset == nil || (opts.Version != "" && asset.Version != opts.Version) {
		fetched, err := s.fetchLatestAntigravityRelease(opCtx)
		if err != nil {
			return nil, err
		}
		asset = fetched
	}
	if err := validateVersionString(asset.Version); err != nil {
		return nil, newBinaryOpError("verify_failed", fmt.Sprintf("Invalid Antigravity release version %q.", asset.Version), err)
	}

	s.agy.bin.mu.Lock()
	if s.agy.bin.operationID == opID {
		s.agy.bin.targetVersion = asset.Version
		s.agy.bin.totalBytes = asset.ArchiveBytes
		s.agy.bin.cachedLatest = asset.Version
		cp := *asset
		s.agy.bin.cachedAsset = &cp
	}
	s.agy.bin.mu.Unlock()
	s.broadcastCurrentAntigravityBinaryState(context.Background())
	return asset, nil
}

func (s *Service) tryActivateExistingAntigravityRelease(opCtx context.Context, opID string, asset *agentproto.AntigravityReleaseAsset, managedRoot string, baseEnv []string) (bool, error) {
	destDir := filepath.Join(managedRoot, asset.Version)
	if _, statErr := os.Stat(destDir); statErr != nil {
		return false, nil
	}
	existing, err := s.verifyCompleteAntigravityManagedRelease(opCtx, destDir, asset.Version, asset.SHA512, asset.SHA256, baseEnv)
	if err != nil || !existing.Valid {
		return false, nil
	}
	if err := atomicWriteActiveVersion(managedRoot, asset.Version); err != nil {
		return false, newBinaryOpError("install_failed", fmt.Sprintf("Activate Antigravity %s: %v", asset.Version, err), err)
	}
	s.pruneSupersededAntigravityVersions(managedRoot, asset.Version)
	s.finishAntigravityInstallSuccess(opID, asset, managedRoot)
	return true, nil
}

func (s *Service) stageAndVerifyAntigravityRelease(opCtx context.Context, in agyInstallStageSpec) (extractedExe, runtimeDir string, exeBytes int64, err error) {
	// Disk free-space check (1.25 GiB for full production CLI, scaled down for small test fixtures).
	requiredBytes := uint64(antigravityDefaultRequiredDiskBytes)
	if in.asset.ArchiveBytes > 0 && in.asset.ArchiveBytes < 64*1024*1024 {
		requiredBytes = uint64(in.asset.ArchiveBytes)*2 + 16*1024*1024
	}
	if os.Getenv("KONG_SKIP_DISK_SPACE_CHECK") != "1" {
		if avail, ok := availableDiskBytes(in.stageParent); ok && avail < requiredBytes {
			needMiB := (requiredBytes + 1024*1024 - 1) / (1024 * 1024)
			return "", "", 0, newBinaryOpError("download_failed", fmt.Sprintf("Antigravity needs at least %d MiB of free disk space to install.", needMiB), nil)
		}
	}

	archivePath := filepath.Join(in.stagingDir, "download.pkg")
	runtimeDir = filepath.Join(in.stagingDir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		return "", "", 0, newBinaryOpError("install_failed", fmt.Sprintf("Create runtime directory: %v", err), err)
	}

	if err := s.downloadAndVerifyAntigravityAsset(opCtx, in.opID, in.asset, archivePath); err != nil {
		return "", "", 0, err
	}

	s.setAntigravityBinaryPhase(in.opID, agentproto.BinaryPhaseExtracting, "")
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

	s.setAntigravityBinaryPhase(in.opID, agentproto.BinaryPhaseVerifying, "")
	if err := verifyAntigravityACP(opCtx, extractedExe, "", in.asset.Version, s.version, in.baseEnv); err != nil {
		return "", "", 0, err
	}
	return extractedExe, runtimeDir, exeBytes, nil
}

func (s *Service) commitInPlaceAntigravityInstall(opID string, asset *agentproto.AntigravityReleaseAsset, extractedExe, inPlaceRealPath, inPlaceExecPath string) error {
	if err := atomicReplaceExecutableFile(extractedExe, inPlaceRealPath); err != nil {
		return newBinaryOpError("install_failed", fmt.Sprintf("Update %s in place: %v", inPlaceRealPath, err), err)
	}
	s.invalidateAgyProbeCacheUnder(inPlaceRealPath)
	if inPlaceExecPath != "" {
		s.invalidateAgyProbeCacheUnder(inPlaceExecPath)
	}
	probeTarget := inPlaceExecPath
	if probeTarget == "" {
		probeTarget = inPlaceRealPath
	}
	s.recordVerifiedAgyProbe(probeTarget, inPlaceRealPath, asset.Version)
	s.finishAntigravityInstallSuccess(opID, asset, "")
	return nil
}

func (s *Service) promoteManagedAntigravityRelease(opID string, asset *agentproto.AntigravityReleaseAsset, extractedExe, runtimeDir, managedRoot string, exeBytes int64) error {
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
		return newBinaryOpError("install_failed", fmt.Sprintf("Write install marker: %v", err), err)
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
			return newBinaryOpError("install_failed", fmt.Sprintf("Replace existing version %s: %v", asset.Version, rErr), rErr)
		}
		backupDir = tmpBackup
	}

	if err := os.Rename(runtimeDir, destDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, destDir)
		}
		return newBinaryOpError("install_failed", fmt.Sprintf("Promote version %s: %v", asset.Version, err), err)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}

	if err := atomicWriteActiveVersion(managedRoot, asset.Version); err != nil {
		return newBinaryOpError("install_failed", fmt.Sprintf("Activate Antigravity %s: %v", asset.Version, err), err)
	}

	s.pruneSupersededAntigravityVersions(managedRoot, asset.Version)
	s.finishAntigravityInstallSuccess(opID, asset, managedRoot)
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

func (s *Service) pruneSupersededAntigravityVersions(managedRoot, keepVersion string) {
	entries, err := os.ReadDir(managedRoot)
	if err != nil {
		return
	}
	s.agy.bin.mu.Lock()
	leased := make(map[string]bool, len(s.agy.bin.leases))
	for dir, n := range s.agy.bin.leases {
		if n > 0 {
			leased[filepath.Clean(dir)] = true
		}
	}
	s.agy.bin.mu.Unlock()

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

func (s *Service) finishAntigravityInstallSuccess(opID string, asset *agentproto.AntigravityReleaseAsset, managedRoot string) {
	if managedRoot != "" {
		s.invalidateAgyProbeCacheUnder(managedRoot)
	}

	s.agy.bin.mu.Lock()
	if s.agy.bin.operationID != opID || s.agy.bin.phase == agentproto.BinaryPhaseCancelled {
		s.agy.bin.mu.Unlock()
		return
	}
	s.agy.bin.cachedLatest = asset.Version
	cp := *asset
	s.agy.bin.cachedAsset = &cp
	if s.agy.bin.lastCheckedAt == 0 {
		s.agy.bin.lastCheckedAt = time.Now().UnixMilli()
	}
	s.agy.bin.phase = agentproto.BinaryPhaseSucceeded
	s.agy.bin.progressLine = ""
	s.agy.bin.errorKind = ""
	s.agy.bin.errorDetail = ""
	if asset.ArchiveBytes > 0 {
		s.agy.bin.downloaded = asset.ArchiveBytes
		s.agy.bin.totalBytes = asset.ArchiveBytes
	}
	_ = s.saveAntigravityBinaryConfigLocked()
	st := s.buildAntigravityBinaryStateLocked(context.Background())
	s.agy.bin.mu.Unlock()

	s.maybeBroadcastAntigravityBinaryState(st)
}

func (s *Service) runAntigravityPackageUpdateWorker(
	opCtx context.Context,
	opID string,
	binPath string,
	args []string,
	desc string,
	env []string,
) {
	defer func() {
		s.agy.bin.mu.Lock()
		if s.agy.bin.operationID == opID {
			s.agy.bin.opCancel = nil
		}
		s.agy.bin.mu.Unlock()
	}()

	if err := runStreamingCLICommand(streamingCLICommandOpts{
		Ctx:      opCtx,
		BinPath:  binPath,
		Args:     args,
		Env:      env,
		Throttle: agentProgressThrottle,
		OnProgress: func(line string) {
			s.setAntigravityBinaryPhase(opID, agentproto.BinaryPhaseUpdating, line)
		},
	}); err != nil {
		s.finishAntigravityPackageUpdateErr(opCtx, opID, desc, err)
		return
	}

	s.invalidateAllAgyProbeCache()

	s.agy.bin.mu.Lock()
	if s.agy.bin.operationID == opID {
		s.agy.bin.phase = agentproto.BinaryPhaseSucceeded
		s.agy.bin.progressLine = ""
		s.agy.bin.errorKind = ""
		s.agy.bin.errorDetail = ""
		st := s.buildAntigravityBinaryStateLocked(context.Background())
		_ = s.saveAntigravityBinaryConfigLocked()
		s.agy.bin.mu.Unlock()
		s.maybeBroadcastAntigravityBinaryState(st)
		return
	}
	s.agy.bin.mu.Unlock()
}

func (s *Service) finishAntigravityPackageUpdateErr(opCtx context.Context, opID, desc string, err error) {
	ctxErr := opCtx.Err()
	s.agy.bin.mu.Lock()
	if s.agy.bin.operationID != opID || s.agy.bin.phase == agentproto.BinaryPhaseCancelled {
		s.agy.bin.mu.Unlock()
		return
	}
	if ctxErr != nil || errors.Is(err, context.Canceled) {
		s.agy.bin.phase = agentproto.BinaryPhaseCancelled
		s.agy.bin.errorKind = "cancelled"
		s.agy.bin.errorDetail = "Update cancelled."
	} else {
		s.agy.bin.phase = agentproto.BinaryPhaseFailed
		s.agy.bin.errorKind = "update_command_failed"
		s.agy.bin.errorDetail = fmt.Sprintf("Failed running %q: %v", desc, err)
	}
	s.agy.bin.progressLine = ""
	st := s.buildAntigravityBinaryStateLocked(context.Background())
	s.agy.bin.mu.Unlock()
	s.maybeBroadcastAntigravityBinaryState(st)
}

func (s *Service) setAntigravityBinaryPhase(opID, phase, progressLine string) {
	s.agy.bin.mu.Lock()
	if s.agy.bin.operationID != opID || s.agy.bin.phase == agentproto.BinaryPhaseCancelled {
		s.agy.bin.mu.Unlock()
		return
	}
	s.agy.bin.phase = phase
	if progressLine != "" {
		s.agy.bin.progressLine = progressLine
	}
	st := s.buildAntigravityBinaryStateLocked(context.Background())
	s.agy.bin.mu.Unlock()
	s.maybeBroadcastAntigravityBinaryState(st)
}

func (s *Service) downloadAndVerifyAntigravityAsset(ctx context.Context, opID string, asset *agentproto.AntigravityReleaseAsset, archivePath string) error {
	err := binmgr.DownloadAndVerify(ctx, binmgr.DownloadSpec{
		Label:            "Antigravity CLI",
		URL:              asset.URL,
		UserAgent:        "kong/" + s.version,
		DestPath:         archivePath,
		HTTPClient:       s.httpClientOrDefault(),
		ExpectedBytes:    asset.ArchiveBytes,
		MaxBytes:         antigravityMaxDownloadBytes,
		SHA512:           asset.SHA512,
		SHA256:           asset.SHA256,
		RequireDigest:    true,
		ProgressThrottle: agentProgressThrottle,
		OnTotalResolved: func(totalBytes int64) {
			s.agy.bin.mu.Lock()
			if s.agy.bin.operationID == opID {
				s.agy.bin.totalBytes = totalBytes
			}
			s.agy.bin.mu.Unlock()
		},
		OnProgress: func(downloaded, totalBytes int64) {
			s.agy.bin.mu.Lock()
			if s.agy.bin.operationID == opID && s.isAgyPhaseActiveLocked() {
				s.agy.bin.downloaded = downloaded
				if totalBytes > 0 {
					s.agy.bin.totalBytes = totalBytes
				}
				st := s.buildAntigravityBinaryStateLocked(context.Background())
				s.agy.bin.mu.Unlock()
				s.maybeBroadcastAntigravityBinaryState(st)
			} else {
				s.agy.bin.mu.Unlock()
			}
		},
	})
	var bErr *binmgr.OpError
	if errors.As(err, &bErr) {
		return newBinaryOpError(bErr.Kind, bErr.Detail, bErr.Cause)
	}
	return err
}

func extractAntigravityArchive(ctx context.Context, archivePath, destDir, format, expectedExeName string) (string, int64, error) {
	if format == "executable" {
		targetPath := filepath.Join(destDir, expectedExeName)
		in, err := os.Open(archivePath)
		if err != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Open executable download: %v", err), err)
		}
		defer in.Close()
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0755)
		if err != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Create executable file: %v", err), err)
		}
		written, copyErr := io.Copy(out, io.LimitReader(in, antigravityMaxExecutableBytes+1))
		closeErr := out.Close()
		if copyErr != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Write executable file: %v", copyErr), copyErr)
		}
		if closeErr != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Close executable file: %v", closeErr), closeErr)
		}
		if written <= 0 || written > antigravityMaxExecutableBytes {
			return "", 0, newBinaryOpError("extract_failed", "The Antigravity executable exceeded its size limit.", nil)
		}
		return targetPath, written, nil
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Open archive: %v", err), err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Invalid gzip stream: %v", err), err)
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
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Read tar entry: %v", err), err)
		}
		cleanRel, ok := sanitizeTarRelPath(hdr.Name)
		if !ok {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("The Antigravity archive contains an unsafe path %q.", hdr.Name), nil)
		}
		if cleanRel == "." && hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return "", 0, newBinaryOpError("extract_failed", "The Antigravity archive must contain one regular executable.", nil)
		}
		regCount++
		if regCount > 1 || cleanRel != expectedExeName {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("The Antigravity archive must contain solely %q (got %q).", expectedExeName, cleanRel), nil)
		}
		if hdr.Size <= 0 || hdr.Size > antigravityMaxExecutableBytes {
			return "", 0, newBinaryOpError("extract_failed", "The Antigravity executable exceeded its size limit.", nil)
		}

		targetPath := filepath.Join(destDir, expectedExeName)
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0755)
		if err != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Create executable: %v", err), err)
		}
		written, copyErr := io.CopyN(out, tr, hdr.Size)
		closeErr := out.Close()
		if copyErr != nil && copyErr != io.EOF {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Extract executable: %v", copyErr), copyErr)
		}
		if written != hdr.Size {
			return "", 0, newBinaryOpError("extract_failed", "Truncated Antigravity executable in archive.", nil)
		}
		if closeErr != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Close executable: %v", closeErr), closeErr)
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(targetPath, 0755)
		}
		extractedPath = targetPath
		extractedBytes = written
	}

	if regCount != 1 || extractedPath == "" {
		return "", 0, newBinaryOpError("extract_failed", "The Antigravity archive must contain one regular executable.", nil)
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
		out = replaceOrSetEnv(out, "TEMP", tmpDir)
		out = replaceOrSetEnv(out, "TMP", tmpDir)
	} else {
		out = replaceOrSetEnv(out, "TMPDIR", tmpDir)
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
	hideCmdWindow(cmd)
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
	stderrBuf := newStderrTail(64 * 1024)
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
			return newBinaryOpError("ipv6_required", "Antigravity requires IPv6 socket support. Enable IPv6 in this environment (on WSL, remove ipv6.disable=1 from .wslconfig and run wsl --shutdown).", err)
		}
		if strings.Contains(stderrText, "page-size.cc") || strings.Contains(stderrText, "Compile-time page size does not match") {
			return newBinaryOpError("large_page_kernel", "Google's linux-arm64 Antigravity runtime requires a kernel with 4 KiB memory pages; this kernel uses larger pages (such as Asahi Linux or Raspberry Pi 5).", err)
		}
		return newBinaryOpError("verify_failed", "The downloaded Antigravity runtime could not start or answer ACP initialize.", err)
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
		return newBinaryOpError("verify_failed", fmt.Sprintf("The downloaded runtime did not identify as Google Antigravity %s (got %q %q).", expectedVersion, res.AgentInfo.Name, res.AgentInfo.Version), nil)
	}
	return nil
}
