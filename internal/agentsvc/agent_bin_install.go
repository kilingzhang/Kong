//go:build !ios && !android

package agentsvc

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/binmgr"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (s *Service) runManagedInstallWorker(
	opCtx context.Context,
	opID string,
	channel string,
	opts agentproto.ProviderInstallOptions,
	preAsset *agentproto.ProviderReleaseAsset,
	managedRoot string,
	minVersion string,
) {
	defer func() {
		s.codex.bin.mu.Lock()
		s.codex.bin.op.ClearCancelIfCurrent(opID)
		s.codex.bin.mu.Unlock()
	}()

	failOrCancel := func(err error) {
		ctxErr := opCtx.Err()
		errKind := "install_failed"
		errDetail := err.Error()
		var opErr *BinaryOpError
		if errors.As(err, &opErr) {
			errKind = opErr.Kind
			errDetail = opErr.Detail
		}
		s.codex.bin.mu.Lock()
		if !s.codex.bin.op.FinishErr(opID, BinaryOpErrSpec{
			CtxErr:       ctxErr,
			Err:          err,
			CancelDetail: "Installation cancelled. The previous runtime is unchanged.",
			ErrKind:      errKind,
			ErrDetail:    errDetail,
		}) {
			s.codex.bin.mu.Unlock()
			return
		}
		st := s.buildBinaryStateLocked(context.Background())
		s.codex.bin.mu.Unlock()
		s.maybeBroadcastBinaryState(st)
	}

	asset := preAsset
	if asset == nil || (opts.Version != "" && asset.Version != opts.Version) {
		fetched, err := s.fetchLatestCodexRelease(opCtx, channel)
		if err != nil {
			failOrCancel(err)
			return
		}
		asset = fetched
	}

	if err := validateVersionString(asset.Version); err != nil {
		failOrCancel(newBinaryOpError("verify_failed", fmt.Sprintf("Invalid release version %q.", asset.Version), err))
		return
	}
	if minVersion != "" && compareSemverStrings(asset.Version, minVersion) < 0 {
		failOrCancel(newBinaryOpError("check_failed", fmt.Sprintf("Could not fetch a Codex release newer than v%s (got v%s).", minVersion, asset.Version), nil))
		return
	}

	s.codex.bin.mu.Lock()
	if s.codex.bin.op.OperationID == opID {
		s.codex.bin.op.TargetVersion = asset.Version
		s.codex.bin.op.TotalBytes = asset.ArchiveBytes
		s.codex.bin.cachedLatest = asset.Version
		cp := *asset
		s.codex.bin.cachedAsset = &cp
	}
	s.codex.bin.mu.Unlock()
	s.broadcastCurrentBinaryState(context.Background())

	if err := os.MkdirAll(managedRoot, 0700); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Create managed Codex directory: %v", err), err))
		return
	}

	baseEnv, _ := s.buildBaseEnvironment(opCtx)
	destDir := filepath.Join(managedRoot, asset.Version)

	// Fast path: if exact release already exists on disk and !opts.Reinstall, verify and activate it.
	if !opts.Reinstall {
		if _, statErr := os.Stat(destDir); statErr == nil {
			if existing, err := s.verifyCompleteManagedRelease(opCtx, destDir, asset.Version, asset.Target, asset.SHA256, baseEnv); err == nil && existing.Valid {
				if err := atomicWriteActiveVersion(managedRoot, asset.Version); err != nil {
					failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Activate Codex %s: %v", asset.Version, err), err))
					return
				}
				s.finishManagedInstallSuccess(opID, asset, managedRoot, baseEnv)
				return
			}
		}
	}

	stagingDir, err := os.MkdirTemp(managedRoot, ".install-*")
	if err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Create staging directory: %v", err), err))
		return
	}
	defer os.RemoveAll(stagingDir)

	archivePath := filepath.Join(stagingDir, "download.tar.gz")
	runtimeDir := filepath.Join(stagingDir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Create runtime directory: %v", err), err))
		return
	}

	if err := s.downloadAndVerifyAsset(opCtx, opID, asset, archivePath); err != nil {
		failOrCancel(err)
		return
	}

	s.setBinaryPhase(opID, agentproto.BinaryPhaseExtracting, "")
	if err := extractCodexArchive(opCtx, archivePath, runtimeDir); err != nil {
		failOrCancel(err)
		return
	}

	s.setBinaryPhase(opID, agentproto.BinaryPhaseVerifying, "")
	verified, err := s.verifyUnpackedPackage(opCtx, runtimeDir, asset.Version, asset.Target, baseEnv)
	if err != nil {
		failOrCancel(err)
		return
	}
	if !verified.Valid {
		failOrCancel(newBinaryOpError("verify_failed", verified.ErrorDetail, nil))
		return
	}

	completeData, err := json.MarshalIndent(managedCompleteRecord{
		Version: asset.Version,
		Target:  asset.Target,
		SHA256:  asset.SHA256,
	}, "", "  ")
	if err != nil {
		failOrCancel(err)
		return
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, codexManagedCompleteFile), append(completeData, '\n'), 0600); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Write install marker: %v", err), err))
		return
	}

	// Atomically move verified runtimeDir into destDir, backing up any existing copy of the same version.
	if err := binmgr.AtomicReplaceDir(managedRoot, runtimeDir, destDir); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Promote version %s: %v", asset.Version, err), err))
		return
	}

	if err := atomicWriteActiveVersion(managedRoot, asset.Version); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Activate Codex %s: %v", asset.Version, err), err))
		return
	}

	s.finishManagedInstallSuccess(opID, asset, managedRoot, baseEnv)
}

func (s *Service) finishManagedInstallSuccess(opID string, asset *agentproto.ProviderReleaseAsset, managedRoot string, baseEnv []string) {
	s.invalidateProbeCacheUnder(managedRoot)

	s.codex.bin.mu.Lock()
	mode := s.codex.bin.cfg.Mode
	if s.codex.bin.op.OperationID == opID {
		s.codex.bin.cachedLatest = asset.Version
		cp := *asset
		s.codex.bin.cachedAsset = &cp
		if s.codex.bin.lastCheckedAt == 0 {
			s.codex.bin.lastCheckedAt = time.Now().UnixMilli()
		}
		_ = s.saveBinaryConfigLocked()
	}
	s.codex.bin.mu.Unlock()

	// If active mode resolves to managed (or auto), recycle idle daemon so next session uses new version.
	if mode == agentproto.BinaryModeAuto || mode == agentproto.BinaryModeManaged {
		_, _, _ = s.resolveAndSyncDaemonWithForce(context.Background(), true)
	}

	s.codex.bin.mu.Lock()
	if !s.codex.bin.op.FinishSuccess(opID, asset.ArchiveBytes) {
		s.codex.bin.mu.Unlock()
		return
	}
	st := s.buildBinaryStateLocked(context.Background())
	s.codex.bin.mu.Unlock()

	s.maybeBroadcastBinaryState(st)
	_ = baseEnv
}

func (s *Service) runPackageUpdateWorker(
	opCtx context.Context,
	opID string,
	binPath string,
	args []string,
	desc string,
	env []string,
	expectedBinPath string,
) {
	RunPackageUpdateOp(PackageUpdateRunSpec{
		Ctx:     opCtx,
		BinPath: binPath,
		Args:    args,
		Env:     env,
		OnClearCancel: func() {
			s.codex.bin.mu.Lock()
			s.codex.bin.op.ClearCancelIfCurrent(opID)
			s.codex.bin.mu.Unlock()
		},
		OnProgress: func(line string) {
			s.setBinaryPhase(opID, agentproto.BinaryPhaseUpdating, line)
		},
		OnError: func(err error) {
			s.finishPackageUpdateErr(opCtx, opID, desc, err)
		},
		OnSuccess: func() {
			// Clear cached probes so the upgraded binary version is re-read cleanly.
			s.invalidateAllProbeCache()
			bgCtx := context.Background()
			baseEnv, mergedPath := s.buildBaseEnvironment(bgCtx)

			var verifyErr error
			if expectedBinPath != "" && isExecutableRegularFile(expectedBinPath) {
				realExpected := expectedBinPath
				if r, rErr := filepath.EvalSymlinks(expectedBinPath); rErr == nil {
					realExpected = filepath.Clean(r)
				}
				probeEnv := s.adaptivePackageEnv(baseEnv, expectedBinPath, realExpected)
				if _, err := probeCodexVersion(bgCtx, expectedBinPath, probeEnv, defaultCodexProbeTimeout()); err != nil {
					verifyErr = err
				}
			}

			s.codex.bin.mu.Lock()
			if s.codex.bin.op.OperationID != opID || s.codex.bin.op.Phase == agentproto.BinaryPhaseCancelled {
				s.codex.bin.mu.Unlock()
				return
			}
			cfg := s.codex.bin.cfg
			s.codex.bin.mu.Unlock()

			if verifyErr == nil {
				managedCand := s.resolveManagedCandidate(bgCtx, baseEnv, false)
				localCand := s.resolveLocalCandidate(bgCtx, mergedPath, baseEnv, false)
				customCand := s.customCandidate(bgCtx, cfg.CustomBinaryPath, baseEnv, false)
				active := pickActiveCandidate(cfg, managedCand, localCand, customCand)
				if !active.Valid {
					if active.ErrorDetail != "" {
						verifyErr = errors.New(active.ErrorDetail)
					} else {
						verifyErr = errors.New("Codex CLI executable could not be verified on PATH")
					}
				}
			}

			if verifyErr != nil {
				s.codex.bin.mu.Lock()
				if s.codex.bin.op.OperationID == opID && s.codex.bin.op.Phase != agentproto.BinaryPhaseCancelled {
					s.codex.bin.op.Fail("verify_failed", fmt.Sprintf("%s finished, but Codex failed self-check: %v", desc, verifyErr))
					st := s.buildBinaryStateLocked(bgCtx)
					s.codex.bin.mu.Unlock()
					s.maybeBroadcastBinaryState(st)
					return
				}
				s.codex.bin.mu.Unlock()
				return
			}

			_, _, _ = s.resolveAndSyncDaemonWithForce(bgCtx, true)

			s.codex.bin.mu.Lock()
			if s.codex.bin.op.FinishSuccess(opID, 0) {
				st := s.buildBinaryStateLocked(bgCtx)
				s.codex.bin.mu.Unlock()
				s.maybeBroadcastBinaryState(st)
				return
			}
			s.codex.bin.mu.Unlock()
		},
	})
}

func (s *Service) finishPackageUpdateErr(opCtx context.Context, opID, desc string, err error) {
	ctxErr := opCtx.Err()
	s.codex.bin.mu.Lock()
	if !s.codex.bin.op.FinishErr(opID, BinaryOpErrSpec{
		CtxErr:       ctxErr,
		Err:          err,
		CancelDetail: "Update cancelled.",
		ErrKind:      "update_command_failed",
		ErrDetail:    fmt.Sprintf("Failed running %q: %v", desc, err),
	}) {
		s.codex.bin.mu.Unlock()
		return
	}
	st := s.buildBinaryStateLocked(context.Background())
	s.codex.bin.mu.Unlock()
	s.maybeBroadcastBinaryState(st)
}

func cleanTerminalProgressLine(raw string) string {
	stripped := ansiEscapeRegexp.ReplaceAllString(raw, "")
	fields := strings.Fields(strings.TrimSpace(stripped))
	if len(fields) == 0 {
		return ""
	}
	out := strings.Join(fields, " ")
	if len(out) > 180 {
		return out[:179] + "…"
	}
	return out
}

func (s *Service) setBinaryPhase(opID, phase, progressLine string) {
	s.codex.bin.mu.Lock()
	if !s.codex.bin.op.UpdatePhase(opID, phase, progressLine) {
		s.codex.bin.mu.Unlock()
		return
	}
	st := s.buildBinaryStateLocked(context.Background())
	s.codex.bin.mu.Unlock()
	s.maybeBroadcastBinaryState(st)
}

func (s *Service) downloadAndVerifyAsset(ctx context.Context, opID string, asset *agentproto.ProviderReleaseAsset, archivePath string) error {
	return binmgr.DownloadAndVerify(ctx, binmgr.DownloadSpec{
		Label:            "Codex",
		URL:              asset.URL,
		UserAgent:        "kong/" + s.version,
		DestPath:         archivePath,
		HTTPClient:       s.httpClientOrDefault(),
		ExpectedBytes:    asset.ArchiveBytes,
		SHA256:           asset.SHA256,
		ProgressThrottle: agentProgressThrottle,
		OnTotalResolved: func(totalBytes int64) {
			s.codex.bin.mu.Lock()
			s.codex.bin.op.UpdateTotalBytes(opID, totalBytes)
			s.codex.bin.mu.Unlock()
		},
		OnProgress: func(downloaded, totalBytes int64) {
			s.codex.bin.mu.Lock()
			if s.codex.bin.op.UpdateDownloadProgress(opID, downloaded, totalBytes) {
				st := s.buildBinaryStateLocked(context.Background())
				s.codex.bin.mu.Unlock()
				s.maybeBroadcastBinaryState(st)
			} else {
				s.codex.bin.mu.Unlock()
			}
		},
	})
}

func extractCodexArchive(ctx context.Context, archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return newBinaryOpError("extract_failed", fmt.Sprintf("Open archive: %v", err), err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return newBinaryOpError("extract_failed", fmt.Sprintf("Invalid gzip stream: %v", err), err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	cleanRoot := filepath.Clean(destDir)
	var entries int
	var totalWritten int64

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Read tar entry: %v", err), err)
		}
		entries++
		if entries > codexMaxArchiveEntries {
			return newBinaryOpError("extract_failed", "The Codex archive exceeds the maximum allowed entry count.", nil)
		}

		// Only regular files and directories are allowed; reject symlinks, hardlinks, and special nodes.
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeDir {
			return newBinaryOpError("extract_failed", fmt.Sprintf("The Codex archive contains an unsupported entry type (%q) at %q.", hdr.Typeflag, hdr.Name), nil)
		}

		cleanRel, ok := sanitizeTarRelPath(hdr.Name)
		if !ok {
			return newBinaryOpError("extract_failed", fmt.Sprintf("The Codex archive contains an unsafe path %q.", hdr.Name), nil)
		}
		if cleanRel == "." {
			continue
		}

		targetPath := filepath.Join(cleanRoot, filepath.FromSlash(cleanRel))
		if !isPathInsideDir(targetPath, cleanRoot) {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Archive path escapes target directory: %q.", hdr.Name), nil)
		}

		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return newBinaryOpError("extract_failed", fmt.Sprintf("Create directory %q: %v", cleanRel, err), err)
			}
			continue
		}

		if hdr.Size < 0 || totalWritten+hdr.Size > codexMaxArchiveUnpackedSize {
			return newBinaryOpError("extract_failed", "The Codex archive exceeds the maximum allowed unpacked size.", nil)
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Create parent dir for %q: %v", cleanRel, err), err)
		}

		mode := os.FileMode(hdr.Mode) & 0o777
		if mode == 0 {
			mode = 0644
		}
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Create file %q: %v", cleanRel, err), err)
		}
		written, copyErr := io.CopyN(out, tr, hdr.Size)
		closeErr := out.Close()
		if copyErr != nil && copyErr != io.EOF {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Extract file %q: %v", cleanRel, copyErr), copyErr)
		}
		if written != hdr.Size {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Truncated tar entry %q.", cleanRel), nil)
		}
		if closeErr != nil {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Close file %q: %v", cleanRel, closeErr), closeErr)
		}
		totalWritten += written
	}
	if entries == 0 {
		return newBinaryOpError("extract_failed", "The downloaded Codex archive is empty.", nil)
	}
	return nil
}

func sanitizeTarRelPath(raw string) (string, bool) {
	if raw == "" || strings.Contains(raw, "\\") || strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") {
		return "", false
	}
	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" || trimmed == "." {
		return ".", true
	}
	trimmed = strings.TrimPrefix(trimmed, "./")
	parts := strings.Split(trimmed, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
	}
	return strings.Join(parts, "/"), true
}

func (s *Service) effectiveReleaseFeedURL() string {
	if strings.TrimSpace(s.codex.bin.releaseFeedURL) != "" {
		return strings.TrimSpace(s.codex.bin.releaseFeedURL)
	}
	return strings.TrimSpace(os.Getenv("KONG_CODEX_RELEASE_FEED_URL"))
}

type githubReleaseJSON struct {
	TagName    string `json:"tag_name"`
	Name       string `json:"name"`
	Prerelease bool   `json:"prerelease"`
	Draft      bool   `json:"draft"`
	Assets     []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

type customReleaseFeedJSON struct {
	Version    string                                     `json:"version"`
	Prerelease bool                                       `json:"prerelease"`
	Assets     map[string]agentproto.ProviderReleaseAsset `json:"assets"`
	Releases   []customReleaseFeedJSON                    `json:"releases,omitempty"`
}

func (s *Service) fetchLatestCodexRelease(ctx context.Context, channel string) (*agentproto.ProviderReleaseAsset, error) {
	target := agentHostTarget()
	if target == "" {
		return nil, newBinaryOpError("unsupported_platform", fmt.Sprintf("Unsupported OS/arch %s/%s.", runtime.GOOS, runtime.GOARCH), nil)
	}

	feedURL := s.effectiveReleaseFeedURL()
	customFeed := feedURL != ""
	if !customFeed {
		if channel == agentproto.BinaryChannelBeta {
			feedURL = codexGitHubReleasesURL
		} else {
			feedURL = codexGitHubLatestURL
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Invalid release feed URL: %v", err), err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "kong/"+s.version)

	resp, err := s.httpClientOrDefault().Do(req)
	if err != nil {
		if !customFeed {
			if fb, ok := pinnedFallbackAsset(target); ok {
				return &fb, nil
			}
		}
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Failed to check latest Codex release: %v", err), err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Read release feed response: %v", err), err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if !customFeed {
			if fb, ok := pinnedFallbackAsset(target); ok {
				return &fb, nil
			}
		}
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Release feed returned HTTP %d.", resp.StatusCode), nil)
	}

	if parsed, ok := parseReleaseFeedPayload(body, target, channel); ok {
		return parsed, nil
	}
	return nil, newBinaryOpError("check_failed", fmt.Sprintf("No matching Codex package asset found for %s.", target), nil)
}

func pinnedFallbackAsset(target string) (agentproto.ProviderReleaseAsset, bool) {
	asset, ok := pinnedAgentAssets[target]
	return asset, ok
}

func parseReleaseFeedPayload(body []byte, target, channel string) (*agentproto.ProviderReleaseAsset, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false
	}

	// 1. Custom test/mirror manifest format: single object or {"releases": [...]}.
	var customFeed customReleaseFeedJSON
	if json.Unmarshal(trimmed, &customFeed) == nil {
		if len(customFeed.Releases) > 0 {
			for _, rel := range customFeed.Releases {
				if channel != agentproto.BinaryChannelBeta && rel.Prerelease {
					continue
				}
				if asset, ok := assetFromCustomRelease(rel, target); ok {
					return asset, true
				}
			}
		}
		if asset, ok := assetFromCustomRelease(customFeed, target); ok {
			return asset, true
		}
	}

	// 2. GitHub releases array (e.g. channel == "beta").
	if trimmed[0] == '[' {
		var rels []githubReleaseJSON
		if json.Unmarshal(trimmed, &rels) == nil {
			for _, rel := range rels {
				if rel.Draft {
					continue
				}
				if channel != agentproto.BinaryChannelBeta && rel.Prerelease {
					continue
				}
				if asset, ok := assetFromGitHubRelease(rel, target); ok {
					return asset, true
				}
			}
		}
		return nil, false
	}

	// 3. Single GitHub release object (e.g. /releases/latest).
	var rel githubReleaseJSON
	if json.Unmarshal(trimmed, &rel) == nil {
		if !rel.Draft {
			if asset, ok := assetFromGitHubRelease(rel, target); ok {
				return asset, true
			}
		}
	}
	return nil, false
}

func assetFromCustomRelease(rel customReleaseFeedJSON, target string) (*agentproto.ProviderReleaseAsset, bool) {
	if asset, ok := rel.Assets[target]; ok && strings.TrimSpace(asset.URL) != "" {
		if asset.Version == "" {
			asset.Version = strings.TrimSpace(rel.Version)
		}
		if asset.Target == "" {
			asset.Target = target
		}
		return &asset, true
	}
	return nil, false
}

func assetFromGitHubRelease(rel githubReleaseJSON, target string) (*agentproto.ProviderReleaseAsset, bool) {
	ver := parseReleaseVersionFromTag(rel.TagName)
	if ver == "" {
		ver = parseReleaseVersionFromTag(rel.Name)
	}
	if ver == "" {
		return nil, false
	}
	wantName := "codex-package-" + target + ".tar.gz"
	for _, item := range rel.Assets {
		if item.Name != wantName || strings.TrimSpace(item.BrowserDownloadURL) == "" {
			continue
		}
		return &agentproto.ProviderReleaseAsset{
			Version:      ver,
			Target:       target,
			URL:          item.BrowserDownloadURL,
			SHA256:       strings.TrimPrefix(strings.TrimSpace(item.Digest), "sha256:"),
			ArchiveBytes: item.Size,
		}, true
	}
	return nil, false
}

func parseReleaseVersionFromTag(tag string) string {
	clean := strings.TrimSpace(tag)
	clean = strings.TrimPrefix(clean, "rust-v")
	clean = strings.TrimPrefix(clean, "v")
	clean = strings.TrimPrefix(clean, "V")
	if !versionTokenRx.MatchString(clean) {
		return ""
	}
	return clean
}

func validateVersionString(ver string) error {
	if !versionTokenRx.MatchString(strings.TrimSpace(ver)) {
		return fmt.Errorf("invalid version format %q", ver)
	}
	return nil
}

func atomicWriteActiveVersion(managedRoot, version string) error {
	stageDir, err := os.MkdirTemp(managedRoot, ".active-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	data, err := json.MarshalIndent(managedActiveRecord{Version: version}, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := filepath.Join(stageDir, codexManagedActiveFile)
	if err := os.WriteFile(tmpPath, append(data, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmpPath, filepath.Join(managedRoot, codexManagedActiveFile))
}

func (s *Service) verifyCompleteManagedRelease(
	ctx context.Context,
	versionDir string,
	expectedVersion string,
	expectedTarget string,
	expectedSHA string,
	env []string,
) (resolvedCandidate, error) {
	completeData, err := os.ReadFile(filepath.Join(versionDir, codexManagedCompleteFile))
	if err != nil {
		return resolvedCandidate{}, err
	}
	var rec managedCompleteRecord
	if err := json.Unmarshal(completeData, &rec); err != nil {
		return resolvedCandidate{}, err
	}
	if rec.Version != expectedVersion {
		return resolvedCandidate{}, errors.New("managed release version mismatch")
	}
	if expectedTarget != "" && rec.Target != "" && rec.Target != expectedTarget {
		return resolvedCandidate{}, errors.New("managed release target mismatch")
	}
	if expectedSHA != "" && rec.SHA256 != "" && !strings.EqualFold(strings.TrimPrefix(rec.SHA256, "sha256:"), strings.TrimPrefix(expectedSHA, "sha256:")) {
		return resolvedCandidate{}, errors.New("managed release sha256 mismatch")
	}
	cand, err := s.verifyUnpackedPackage(ctx, versionDir, rec.Version, rec.Target, env)
	if err != nil {
		return resolvedCandidate{}, err
	}
	cand.Source = agentproto.BinarySourceManaged
	return cand, nil
}

func (s *Service) verifyUnpackedPackage(
	ctx context.Context,
	pkgDir string,
	expectedVersion string,
	expectedTarget string,
	env []string,
) (resolvedCandidate, error) {
	manifestData, err := os.ReadFile(filepath.Join(pkgDir, codexPackageManifestFile))
	if err != nil {
		return resolvedCandidate{}, newBinaryOpError("verify_failed", "The Codex package is missing codex-package.json.", err)
	}
	var manifest codexPackageManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return resolvedCandidate{}, newBinaryOpError("verify_failed", "The Codex package manifest is malformed.", err)
	}
	exeName := codexExecutableFilename()
	wantEntrypoint := "bin/" + exeName
	if manifest.LayoutVersion != 1 ||
		manifest.Version != expectedVersion ||
		(expectedTarget != "" && manifest.Target != expectedTarget) ||
		manifest.Entrypoint != wantEntrypoint {
		return resolvedCandidate{}, newBinaryOpError("verify_failed", "The downloaded Codex package manifest does not match the expected release.", nil)
	}

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	requiredFiles := []string{
		filepath.Join("bin", exeName),
		filepath.Join("bin", "codex-code-mode-host"+ext),
		filepath.Join("codex-path", "rg"+ext),
	}
	for _, rel := range requiredFiles {
		full := filepath.Join(pkgDir, rel)
		if !isExecutableRegularFile(full) {
			return resolvedCandidate{}, newBinaryOpError("verify_failed", fmt.Sprintf("The downloaded Codex package is missing executable %s.", filepath.ToSlash(rel)), nil)
		}
	}

	binPath := filepath.Join(pkgDir, "bin", exeName)
	runEnv := s.adaptivePackageEnv(env, binPath)
	probe, ok, probeErr := s.probeBinaryCachedDetailed(ctx, binPath, runEnv, true, codexVerifyProbeTimeout)
	if !ok || !probe.Version.Known || !probe.HelpOK {
		detail := "The downloaded Codex runtime failed self-check (--version / app-server --help)."
		if probeErr != nil {
			detail = fmt.Sprintf("The downloaded Codex runtime failed self-check (--version / app-server --help): %v", probeErr)
		}
		return resolvedCandidate{}, newBinaryOpError("verify_failed", detail, probeErr)
	}
	if probe.Version.Raw != expectedVersion {
		return resolvedCandidate{}, newBinaryOpError("verify_failed", fmt.Sprintf("Downloaded Codex reported version %s instead of %s.", probe.Version.Raw, expectedVersion), nil)
	}
	compat, mode := classifyBinaryCompatibility(probe.Version)
	return resolvedCandidate{
		Valid:          true,
		ExecutablePath: binPath,
		RealPath:       probe.RealPath,
		PackageRoot:    pkgDir,
		Source:         agentproto.BinarySourceManaged,
		Version:        probe.Version,
		VersionRaw:     probe.Version.Raw,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}, nil
}
