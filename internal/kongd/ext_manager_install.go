//go:build !ios && !android

package kongd

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Install installs or upgrades an Extension Bundle atomically from the official catalog,
// a signed release archive/URL, or (when allowLocal is true) a local directory or archive.
func (m *ExtensionManager) Install(ctx context.Context, in PluginInstallInput) (PluginInstallOutput, error) {
	m.nodeProbe.lifecycleMu.Lock()
	defer m.nodeProbe.lifecycleMu.Unlock()
	if err := ctx.Err(); err != nil {
		return PluginInstallOutput{}, err
	}
	source := strings.TrimSpace(in.Source)
	targetID := strings.TrimSpace(in.ID)
	if source == "" {
		source = targetID
	}
	if source == "" {
		return PluginInstallOutput{}, errors.New("plugin id or source is required")
	}

	if err := os.MkdirAll(m.cfg.ExtensionsStagingDir(), 0700); err != nil {
		return PluginInstallOutput{}, err
	}
	stageDir, err := os.MkdirTemp(m.cfg.ExtensionsStagingDir(), "stage-*")
	if err != nil {
		return PluginInstallOutput{}, err
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	unpackDir := filepath.Join(stageDir, "bundle")
	if err := os.MkdirAll(unpackDir, 0755); err != nil {
		return PluginInstallOutput{}, err
	}

	var (
		mf         ExtensionManifest
		sourceKind string
		sourceURL  string
		trustTier  string
	)

	// Determine existing version if already installed (for downgrade check & permission diff).
	m.mu.RLock()
	var prevRec *ExtensionRecord
	if targetID != "" {
		if existing, ok := m.index.Items[targetID]; ok {
			cp := existing
			prevRec = &cp
		}
	}
	m.mu.RUnlock()
	if old := in.ryugi.ryugiPrevious; old != nil && (prevRec == nil || !prevRec.Enabled ||
		prevRec.Source != "official_catalog" || prevRec.CurrentVersion != old.CurrentVersion ||
		prevRec.RuntimeVersion != old.RuntimeVersion || !prevRec.UpdatedAt.Equal(old.UpdatedAt)) {
		return PluginInstallOutput{}, errRyugiUpdateSuperseded
	}

	switch {
	case source == "ryugi" || (targetID == "ryugi" && source == "ryugi"):
		bundleURL := strings.TrimSpace(os.Getenv("KONG_RYUGI_BUNDLE_URL"))
		if bundleURL != "" && !in.ryugi.automatic {
			mf, err = m.stageSignedArchiveSource(ctx, bundleURL, "ryugi", stageDir, unpackDir, prevRec, in.AllowDowngrade)
			if err != nil {
				return PluginInstallOutput{}, err
			}
			sourceKind = "release_url"
			sourceURL = bundleURL
			trustTier = ExtTrustOfficial
		} else {
			release := in.ryugi.ryugiRelease
			if release == nil {
				resolved, resolveErr := m.resolveRyugiRelease(ctx, strings.TrimSpace(in.Version))
				if resolveErr != nil {
					return PluginInstallOutput{}, resolveErr
				}
				release = &resolved
			}
			mf, sourceURL, err = m.stageOfficialRyugiFromGitHub(ctx, *release, stageDir, unpackDir)
			if err != nil {
				return PluginInstallOutput{}, err
			}
			sourceKind = "official_catalog"
			trustTier = ExtTrustOfficial
		}

	case strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://"):
		mf, err = m.stageSignedArchiveSource(ctx, source, targetID, stageDir, unpackDir, prevRec, in.AllowDowngrade)
		if err != nil {
			return PluginInstallOutput{}, err
		}
		sourceKind = "release_url"
		sourceURL = source
		trustTier = mf.Publisher.TrustTier
		if trustTier == "" {
			trustTier = ExtTrustThirdPartySigned
		}

	default:
		// Local file (.tar.gz) or local directory: check if signed .attestation.json exists alongside archive;
		// otherwise require AllowLocal.
		cleanSrc := filepath.Clean(source)
		info, stErr := os.Stat(cleanSrc)
		if stErr != nil {
			return PluginInstallOutput{}, fmt.Errorf("unknown catalog id or missing path %q: %w", source, stErr)
		}
		if !info.IsDir() && fileExists(cleanSrc+".attestation.json") && !in.AllowLocal {
			mf, err = m.stageLocalSignedArchive(cleanSrc, cleanSrc+".attestation.json", targetID, unpackDir, prevRec, in.AllowDowngrade)
			if err != nil {
				return PluginInstallOutput{}, err
			}
			sourceKind = "release_archive"
			sourceURL = cleanSrc
			trustTier = mf.Publisher.TrustTier
			if trustTier == "" {
				trustTier = ExtTrustOfficial
			}
		} else {
			if !in.AllowLocal {
				return PluginInstallOutput{}, errors.New("installing unsigned local bundles requires --allow-local")
			}
			if info.IsDir() {
				if err := copyBundleDirectorySafe(cleanSrc, unpackDir); err != nil {
					return PluginInstallOutput{}, err
				}
			} else {
				f, oErr := os.Open(cleanSrc)
				if oErr != nil {
					return PluginInstallOutput{}, oErr
				}
				err = extractTarGzSafe(f, unpackDir, false)
				_ = f.Close()
				if err != nil {
					return PluginInstallOutput{}, err
				}
			}
			// If installing a raw upstream ryugi checkout locally without plugin.json, apply the official overlay automatically.
			if !fileExists(filepath.Join(unpackDir, "plugin.json")) && fileExists(filepath.Join(unpackDir, "skills", "using-ryugi", "SKILL.md")) {
				if _, oErr := ApplyRyugiOverlay(unpackDir, in.Version); oErr != nil {
					return PluginInstallOutput{}, oErr
				}
			}
			mf, err = readAndValidateManifest(unpackDir)
			if err != nil {
				return PluginInstallOutput{}, err
			}
			sourceKind = "local_dev"
			sourceURL = cleanSrc
			trustTier = ExtTrustLocalDev
		}
	}

	if prevRec == nil {
		m.mu.RLock()
		if existing, ok := m.index.Items[mf.ID]; ok {
			cp := existing
			prevRec = &cp
		}
		m.mu.RUnlock()
	}
	if prevRec != nil && !in.AllowDowngrade && trustTier != ExtTrustLocalDev {
		if cmp, cErr := CompareExtensionVersions(mf.Version, prevRec.CurrentVersion); cErr == nil && cmp < 0 {
			return PluginInstallOutput{}, fmt.Errorf("refusing downgrade of %s from %s to %s without --allow-downgrade", mf.ID, prevRec.CurrentVersion, mf.Version)
		}
	}

	// Verify CLI command non-collision with other installed extensions.
	if err := m.checkCommandCollisions(mf); err != nil {
		return PluginInstallOutput{}, err
	}

	// Check runtime requirements (e.g. node >= 20.0.0).
	nodeBin, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	if reqNode, needsNode := mf.Compatibility.RuntimeRequirements["node"]; needsNode && reqNode != "" {
		if !nodeOK {
			return PluginInstallOutput{}, fmt.Errorf("%s requires Node.js (%s), which was not found on PATH", mf.Name, reqNode)
		}
	}

	// Check permission grants: on upgrade, if new permissions are added without AutoGrant/GrantPermissions, reject cleanly.
	grantedPerms := slices.Clone(mf.Permissions)
	if !in.AutoGrant && len(in.GrantPermissions) > 0 {
		for _, reqP := range mf.Permissions {
			if !slices.Contains(in.GrantPermissions, reqP) {
				return PluginInstallOutput{}, fmt.Errorf("required permission %q was not granted", reqP)
			}
		}
	} else if !in.AutoGrant && prevRec != nil {
		for _, reqP := range mf.Permissions {
			if !slices.Contains(prevRec.GrantedPermissions, reqP) {
				return PluginInstallOutput{}, fmt.Errorf("upgrade of %s requests new permission %q; re-confirm permissions to proceed", mf.ID, reqP)
			}
		}
	}

	managedRyugi := sourceKind == "official_catalog" && !in.SkipPrewarm
	prewarmed := false
	runtimeVersion := ""
	if managedRyugi {
		var installed bool
		mf, runtimeVersion, installed, err = m.prepareRyugiPair(ctx, mf, unpackDir, stageDir, nodeBin, prevRec, in)
		if err != nil {
			return PluginInstallOutput{}, err
		}
		if installed {
			status, err := m.Status(ctx, mf.ID)
			return PluginInstallOutput{Extension: status, Prewarmed: true}, err
		}
		if err := atomicWriteFile(filepath.Join(unpackDir, "kong", "upstream-source"), []byte(sourceURL+"\n"), 0600); err != nil {
			return PluginInstallOutput{}, err
		}
		prewarmed = true
	}
	if err := ctx.Err(); err != nil {
		return PluginInstallOutput{}, err
	}
	if managedRyugi && prevRec != nil {
		var acquired bool
		switch {
		case in.ryugi.ryugiForce:
			// Revoke active Ryugi view tickets so open previews stop re-acquiring
			// ryugiUseMu while we force-restart the runtime.
			m.revokeViewTicketsForPlugin(mf.ID)
			acquired = m.tryAcquireRyugiWriteLease(ctx, 3*time.Second)
			if !acquired && ctx.Err() == nil {
				// A wedged Ryugi Hub can keep a reverse-proxy reader holding ryugiUseMu;
				// force-stop managed Ryugi processes to unblock readers, then retry.
				m.mu.RLock()
				prevMF := m.manifests[mf.ID]
				m.mu.RUnlock()
				_, _ = m.stopExtensionProcessesMode(ctx, mf.ID, prevMF, true)
				acquired = m.tryAcquireRyugiWriteLease(ctx, 5*time.Second)
			}
		case in.ryugi.ryugiManual || !in.ryugi.automatic:
			acquired = m.tryAcquireRyugiWriteLease(ctx, 2*time.Second)
		default:
			acquired = m.tryAcquireIdleRyugi(m.agent)
		}
		if !acquired {
			return PluginInstallOutput{}, errRyugiUpdateBusy
		}
		defer m.ryugi.useMu.Unlock()
		if prevRec.RuntimeVersion == "" && prevRec.Source == "official_catalog" {
			if err := m.pinLegacyRyugi(*prevRec); err != nil {
				return PluginInstallOutput{}, err
			}
			prevRec.RuntimeVersion = ryugiBundleRuntimeVersion(m.currentBundleDir(mf.ID))
		}
	}

	// Commit the staged directory before stopping services or changing the active pointer.
	verDest := m.versionBundleDir(mf.ID, mf.Version)
	if err := os.MkdirAll(filepath.Dir(verDest), 0700); err != nil {
		return PluginInstallOutput{}, err
	}
	var savedDir string
	if _, err := os.Lstat(verDest); err == nil {
		savedDir = filepath.Join(stageDir, "replaced-bundle")
		if err := os.Rename(verDest, savedDir); err != nil {
			return PluginInstallOutput{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return PluginInstallOutput{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(verDest)
			if savedDir != "" {
				_ = os.Rename(savedDir, verDest)
			}
		}
	}()
	if err := os.Rename(unpackDir, verDest); err != nil {
		return PluginInstallOutput{}, fmt.Errorf("commit version directory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return PluginInstallOutput{}, err
	}
	if prevRec != nil {
		m.mu.RLock()
		previousManifest := m.manifests[mf.ID]
		m.mu.RUnlock()
		if _, stopErr := m.stopExtensionProcessesMode(ctx, mf.ID, previousManifest, in.ryugi.ryugiForce); stopErr != nil && managedRyugi {
			return PluginInstallOutput{}, stopErr
		}
	}
	if err := ctx.Err(); err != nil {
		return PluginInstallOutput{}, err
	}

	// Flip extensions/<id>/current -> versions/<version>.
	curLink := m.currentBundleDir(mf.ID)
	if err := atomicSymlink(filepath.Join("versions", mf.Version), curLink); err != nil {
		return PluginInstallOutput{}, fmt.Errorf("activate current symlink: %w", err)
	}

	now := time.Now().UTC()
	m.mu.Lock()
	settings := mf.DefaultSettingsMap()
	var projOverrides map[string]ExtensionProjectOverride
	installedAt := now
	var versions []string
	if prevRec != nil {
		installedAt = prevRec.InstalledAt
		for k, v := range prevRec.Settings {
			settings[k] = v
		}
		projOverrides = maps.Clone(prevRec.ProjectOverrides)
		versions = slices.Clone(prevRec.InstalledVersions)
	}
	if !slices.Contains(versions, mf.Version) {
		versions = append(versions, mf.Version)
	}
	retainedVersions := []string{mf.Version}

	rec := ExtensionRecord{
		ID:                 mf.ID,
		Mechanism:          "plugin",
		Runtime:            "bundle",
		Surfaces:           slices.Clone(mf.Surfaces),
		Name:               mf.Name,
		Description:        mf.Description,
		CurrentVersion:     mf.Version,
		UpstreamVersion:    mf.UpstreamVersion,
		RuntimeVersion:     runtimeVersion,
		InstalledVersions:  retainedVersions,
		Enabled:            true,
		State:              ExtStateActive,
		Source:             sourceKind,
		SourceURL:          sourceURL,
		TrustTier:          trustTier,
		Publisher:          mf.Publisher,
		GrantedPermissions: grantedPerms,
		Settings:           settings,
		ProjectOverrides:   projOverrides,
		InstalledAt:        installedAt,
		UpdatedAt:          now,
	}
	if prevRec != nil {
		rec.Enabled = prevRec.Enabled
		if !rec.Enabled {
			rec.State = ExtStateInstalledDisabled
		}
	}
	previousManifest := m.manifests[mf.ID]
	restore := func() {
		if prevRec == nil {
			delete(m.index.Items, mf.ID)
			delete(m.manifests, mf.ID)
			_ = os.Remove(curLink)
			m.removePluginShimsLocked(mf.ID, &mf)
		} else {
			m.index.Items[mf.ID] = *prevRec
			m.manifests[mf.ID] = previousManifest
			_ = atomicSymlink(filepath.Join("versions", prevRec.CurrentVersion), curLink)
			if prevRec.Enabled && previousManifest != nil {
				_ = m.materializeExtensionRuntimeLocked(mf.ID, *prevRec, *previousManifest)
			}
		}
		m.refreshActiveFlagLocked()
		_ = m.rebuildClaudeViewsLocked()
	}
	if err := m.materializeExtensionRuntimeLocked(mf.ID, rec, mf); err != nil {
		restore()
		m.mu.Unlock()
		return PluginInstallOutput{}, err
	}
	if !rec.Enabled {
		m.removePluginShimsLocked(mf.ID, &mf)
	}
	mfCopy := mf
	m.manifests[mf.ID] = &mfCopy
	m.index.Items[mf.ID] = rec
	m.refreshActiveFlagLocked()
	_ = m.rebuildClaudeViewsLocked()
	if err := m.saveIndexLocked(); err != nil {
		restore()
		m.mu.Unlock()
		return PluginInstallOutput{}, err
	}
	committed = true
	m.pruneOldVersionsLocked(mf.ID, retainedVersions, versions)
	statusInfo := m.statusInfoLocked(mf.ID, rec, nodeOK, nodeVer)
	m.mu.Unlock()

	// Optional prewarm: for Ryugi, run `ryugi.cjs --version --format json` inside isolated cache
	// so ryugi-artifacts is cached inside <StateDir>/extensions-data/ryugi/cache immediately.
	if !managedRyugi && !in.SkipPrewarm && mf.ID == "ryugi" && nodeBin != "" {
		if err := m.prewarmRyugiArtifacts(ctx, verDest, nodeBin); err == nil {
			prewarmed = true
		} else {
			m.logger.Printf("extmgr: ryugi prewarm note (will retry on first invocation): %v", err)
		}
	}

	m.notifyChanged(true)
	return PluginInstallOutput{
		Extension: statusInfo,
		Prewarmed: prewarmed,
	}, nil
}

func (m *ExtensionManager) prewarmRyugiArtifacts(ctx context.Context, bundleDir, nodeBin string) error {
	launcher := filepath.Join(bundleDir, "skills", "artifacts", "app", "ryugi.cjs")
	if !fileExists(launcher) {
		return nil
	}
	pCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, nodeBin, launcher, "--version", "--format", "json")
	hideCmdWindow(cmd)
	cmd.Env = m.isolatedExtensionEnv("ryugi", bundleDir, nodeBin, "", "", "timeline_card_only")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (m *ExtensionManager) pruneOldVersionsLocked(id string, keep, versions []string) {
	for _, v := range versions {
		if !slices.Contains(keep, v) {
			_ = os.RemoveAll(m.versionBundleDir(id, v))
		}
	}
}

func (m *ExtensionManager) checkCommandCollisions(cand ExtensionManifest) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wantCmds := make(map[string]bool)
	for _, c := range cand.CLI {
		wantCmds[strings.ToLower(c.Name)] = true
		for _, al := range c.Aliases {
			wantCmds[strings.ToLower(al)] = true
		}
	}
	for otherID, otherMF := range m.manifests {
		if otherID == cand.ID || otherMF == nil {
			continue
		}
		for _, oc := range otherMF.CLI {
			for _, name := range append([]string{oc.Name}, oc.Aliases...) {
				if wantCmds[strings.ToLower(name)] {
					return fmt.Errorf("CLI command %q conflicts with installed extension %q", name, otherID)
				}
			}
		}
	}
	return nil
}

func (m *ExtensionManager) stageSignedArchiveSource(
	ctx context.Context,
	archiveURL, wantID, stageDir, unpackDir string,
	prevRec *ExtensionRecord,
	allowDowngrade bool,
) (ExtensionManifest, error) {
	archPath := filepath.Join(stageDir, "bundle.tar.gz")
	if err := m.downloadBoundedFile(ctx, archiveURL, archPath, maxExtensionArchiveBytes); err != nil {
		return ExtensionManifest{}, fmt.Errorf("download extension archive: %w", err)
	}
	attPath := filepath.Join(stageDir, "bundle.attestation.json")
	if err := m.downloadBoundedFile(ctx, archiveURL+".attestation.json", attPath, 1<<20); err != nil {
		return ExtensionManifest{}, fmt.Errorf("download release-attestation.json: %w", err)
	}
	return m.stageLocalSignedArchive(archPath, attPath, wantID, unpackDir, prevRec, allowDowngrade)
}

func (m *ExtensionManager) stageLocalSignedArchive(
	archPath, attPath, wantID, unpackDir string,
	prevRec *ExtensionRecord,
	allowDowngrade bool,
) (ExtensionManifest, error) {
	attRaw, err := os.ReadFile(attPath)
	if err != nil {
		return ExtensionManifest{}, fmt.Errorf("read attestation: %w", err)
	}
	var att ReleaseAttestation
	if err := json.Unmarshal(attRaw, &att); err != nil {
		return ExtensionManifest{}, fmt.Errorf("decode attestation: %w", err)
	}
	st, err := os.Stat(archPath)
	if err != nil {
		return ExtensionManifest{}, err
	}
	sumHex, err := sha256FileHex(archPath)
	if err != nil {
		return ExtensionManifest{}, err
	}
	curVer := ""
	if prevRec != nil {
		curVer = prevRec.CurrentVersion
	}
	if err := VerifyReleaseAttestation(att, m.trustPolicy, wantID, runtime.GOOS, runtime.GOARCH, sumHex, st.Size(), curVer, allowDowngrade); err != nil {
		return ExtensionManifest{}, err
	}
	f, err := os.Open(archPath)
	if err != nil {
		return ExtensionManifest{}, err
	}
	err = extractTarGzSafe(f, unpackDir, false)
	_ = f.Close()
	if err != nil {
		return ExtensionManifest{}, err
	}
	mf, err := readAndValidateManifest(unpackDir)
	if err != nil {
		return ExtensionManifest{}, err
	}
	if mf.ID != att.PluginID || mf.Version != att.Version {
		return ExtensionManifest{}, fmt.Errorf("manifest (%s@%s) does not match signed attestation (%s@%s)", mf.ID, mf.Version, att.PluginID, att.Version)
	}
	return mf, nil
}

func (m *ExtensionManager) resolveRyugiRelease(ctx context.Context, wantVersion string) (ryugiRelease, error) {
	apiBase := strings.TrimRight(strings.TrimSpace(os.Getenv("KONG_RYUGI_UPSTREAM_API_URL")), "/")
	if apiBase == "" {
		apiBase = "https://api.github.com/repos/Innei/ryugi"
	}
	relEndpoint := apiBase + "/releases/latest"
	if wantVersion != "" {
		tag := wantVersion
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		relEndpoint = apiBase + "/releases/tags/" + tag
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, relEndpoint, nil)
	if err != nil {
		return ryugiRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Kong-ExtensionManager/1.0")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return ryugiRelease{}, fmt.Errorf("fetch upstream Innei/ryugi release metadata: %w", err)
	}
	body, rErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if rErr != nil {
		return ryugiRelease{}, rErr
	}
	if resp.StatusCode != http.StatusOK {
		return ryugiRelease{}, fmt.Errorf("upstream GitHub release lookup returned HTTP %d", resp.StatusCode)
	}
	var ghRel struct {
		TagName    string `json:"tag_name"`
		TarballURL string `json:"tarball_url"`
		Assets     []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &ghRel); err != nil || strings.TrimSpace(ghRel.TarballURL) == "" {
		return ryugiRelease{}, errors.New("invalid GitHub release metadata for Innei/ryugi")
	}

	upVer := strings.TrimPrefix(strings.TrimSpace(ghRel.TagName), "v")
	if !stableRyugiVersion.MatchString(upVer) {
		return ryugiRelease{}, fmt.Errorf("invalid upstream Ryugi stable version %q", upVer)
	}
	if wantVersion != "" && strings.TrimPrefix(wantVersion, "v") != upVer {
		return ryugiRelease{}, errors.New("upstream Ryugi release does not match requested version")
	}
	if apiBase == "https://api.github.com/repos/Innei/ryugi" &&
		ghRel.TarballURL != apiBase+"/tarball/v"+upVer {
		return ryugiRelease{}, errors.New("unexpected Ryugi tarball source")
	}
	release := ryugiRelease{Version: upVer, TarballURL: ghRel.TarballURL}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	hookName := "ryugi-hook-" + runtime.GOOS + "-" + arch
	for _, asset := range ghRel.Assets {
		if asset.Name == hookName {
			if apiBase == "https://api.github.com/repos/Innei/ryugi" &&
				asset.URL != "https://github.com/Innei/ryugi/releases/download/v"+upVer+"/"+hookName {
				return ryugiRelease{}, errors.New("unexpected Ryugi hook source")
			}
			release.HookURL, release.HookSHA256 = asset.URL, asset.Digest
			break
		}
	}
	return release, nil
}

func (m *ExtensionManager) stageOfficialRyugiFromGitHub(
	ctx context.Context, release ryugiRelease, stageDir, unpackDir string,
) (ExtensionManifest, string, error) {
	upVer := release.Version
	if minSafe := m.trustPolicy.MinSafeVersions["ryugi"]; minSafe != "" && upVer != "" {
		if cmp, cErr := CompareExtensionVersions(upVer, minSafe); cErr == nil && cmp < 0 {
			return ExtensionManifest{}, "", fmt.Errorf("upstream ryugi %s is below minimum safe version %s", upVer, minSafe)
		}
	}

	tarPath := filepath.Join(stageDir, "ryugi-upstream.tar.gz")
	if err := m.downloadBoundedFile(ctx, release.TarballURL, tarPath, maxExtensionArchiveBytes); err != nil {
		return ExtensionManifest{}, "", fmt.Errorf("download upstream Innei/ryugi tarball: %w", err)
	}
	tf, err := os.Open(tarPath)
	if err != nil {
		return ExtensionManifest{}, "", err
	}
	// GitHub tarballs wrap files inside a single top-level "<owner>-<repo>-<sha>/" directory.
	err = extractTarGzSafe(tf, unpackDir, true)
	_ = tf.Close()
	if err != nil {
		return ExtensionManifest{}, "", err
	}
	if upstreamRyugiBundleVersion(unpackDir) != upVer {
		return ExtensionManifest{}, "", errors.New("Ryugi source archive version does not match the release")
	}

	mf, err := ApplyRyugiOverlay(unpackDir, upVer)
	if err != nil {
		return ExtensionManifest{}, "", err
	}
	if fileExists(filepath.Join(unpackDir, "skills", "artifacts", "app", "hook-bin.sh")) {
		if err := m.stageRyugiNativeHook(ctx, release, unpackDir); err != nil {
			return ExtensionManifest{}, "", err
		}
		for i := range mf.Hooks.Subscriptions {
			sub := &mf.Hooks.Subscriptions[i]
			if sub.Event == "before_turn_start" {
				sub.Command = []string{ryugiNativeHookPath, "context"}
			}
		}
		if err := writeRyugiPairManifest(unpackDir, mf); err != nil {
			return ExtensionManifest{}, "", err
		}
	}

	return mf, release.TarballURL, nil
}

func (m *ExtensionManager) downloadBoundedFile(ctx context.Context, urlStr, destPath string, maxBytes int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Kong-ExtensionManager/1.0")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, urlStr)
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	n, cErr := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	_ = f.Close()
	if cErr != nil {
		_ = os.Remove(destPath)
		return cErr
	}
	if n > maxBytes {
		_ = os.Remove(destPath)
		return fmt.Errorf("archive exceeds %d byte limit", maxBytes)
	}
	return nil
}

// extractTarGzSafe extracts a .tar.gz stream into destDir while enforcing file count/size caps
// and rejecting path traversal, hardlinks, device nodes, setuid/setgid bits, and escaping symlinks.
func extractTarGzSafe(r io.Reader, destDir string, stripFirstComponent bool) error {
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	gzr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("gzip reader: %w", err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)

	var totalBytes int64
	fileCount := 0
	type pendingLink struct {
		linkPath string
		target   string
	}
	var links []pendingLink

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar entry: %w", err)
		}
		fileCount++
		if fileCount > maxExtractedBundleFiles {
			return fmt.Errorf("archive exceeds %d file limit", maxExtractedBundleFiles)
		}

		rawName := strings.TrimLeft(filepath.ToSlash(hdr.Name), "/")
		if rawName == "" || rawName == "." {
			continue
		}
		if stripFirstComponent {
			idx := strings.IndexByte(rawName, '/')
			if idx < 0 {
				continue
			}
			rawName = strings.TrimLeft(rawName[idx+1:], "/")
			if rawName == "" {
				continue
			}
		}
		for _, part := range strings.Split(rawName, "/") {
			if part == ".." {
				return fmt.Errorf("unsafe path traversal in archive entry %q", hdr.Name)
			}
		}
		targetPath := filepath.Join(absDest, filepath.FromSlash(rawName))
		if !isSubpathOrEqual(absDest, targetPath) {
			return fmt.Errorf("archive entry %q escapes destination", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			continue
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || totalBytes+hdr.Size > maxExtractedBundleBytes {
				return fmt.Errorf("extracted archive exceeds %d byte limit", maxExtractedBundleBytes)
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
				return err
			}
			perm := os.FileMode(hdr.Mode) & 0777
			if perm == 0 {
				perm = 0644
			}
			if perm&0111 != 0 {
				perm = 0755
			} else {
				perm = 0644
			}
			out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return err
			}
			n, cErr := io.Copy(out, io.LimitReader(tr, hdr.Size+1))
			_ = out.Close()
			if cErr != nil {
				return cErr
			}
			if n > hdr.Size {
				return fmt.Errorf("tar entry %q exceeded declared size", hdr.Name)
			}
			totalBytes += n
		case tar.TypeSymlink:
			linkTgt := hdr.Linkname
			if filepath.IsAbs(linkTgt) {
				return fmt.Errorf("absolute symlink %q -> %q rejected", hdr.Name, linkTgt)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(targetPath), filepath.FromSlash(linkTgt)))
			if !isSubpathOrEqual(absDest, resolved) {
				return fmt.Errorf("symlink %q -> %q escapes bundle root", hdr.Name, linkTgt)
			}
			links = append(links, pendingLink{linkPath: targetPath, target: linkTgt})
		default:
			return fmt.Errorf("unsupported tar entry type %d for %q", hdr.Typeflag, hdr.Name)
		}
	}

	for _, lk := range links {
		if err := os.MkdirAll(filepath.Dir(lk.linkPath), 0755); err != nil {
			return err
		}
		_ = os.Remove(lk.linkPath)
		if err := os.Symlink(lk.target, lk.linkPath); err != nil {
			return err
		}
	}
	return nil
}

func copyBundleDirectorySafe(srcDir, dstDir string) error {
	absSrc, err := filepath.Abs(srcDir)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dstDir)
	if err != nil {
		return err
	}
	return filepath.WalkDir(absSrc, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(absSrc, path)
		if err != nil || rel == "." {
			return err
		}
		if rel == ".git" || strings.HasPrefix(rel, ".git"+string(os.PathSeparator)) ||
			rel == "node_modules" || strings.HasPrefix(rel, "node_modules"+string(os.PathSeparator)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(absDst, rel)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			lt, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if filepath.IsAbs(lt) {
				return fmt.Errorf("absolute symlink %s rejected", rel)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), lt))
			if !isSubpathOrEqual(absDst, resolved) {
				return fmt.Errorf("escaping symlink %s -> %s rejected", rel, lt)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			return os.Symlink(lt, target)
		}
		if info.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if info.Mode().IsRegular() {
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			perm := os.FileMode(0644)
			if info.Mode()&0111 != 0 {
				perm = 0755
			}
			return os.WriteFile(target, raw, perm)
		}
		return nil
	})
}

func isSubpathOrEqual(root, cand string) bool {
	cleanRoot := filepath.Clean(root)
	cleanCand := filepath.Clean(cand)
	if cleanRoot == cleanCand {
		return true
	}
	return strings.HasPrefix(cleanCand, cleanRoot+string(os.PathSeparator))
}
