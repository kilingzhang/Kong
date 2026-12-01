//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/kongrpc"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type extInstallStageReq struct {
	targetID  string
	source    string
	stageDir  string
	unpackDir string
	in        kongrpc.PluginInstallInput
	artideck  pluginArtideckInstallCtx
	prevRec   *kongrpc.ExtensionRecord
}

type extInstallStageResult struct {
	mf         kongrpc.ExtensionManifest
	sourceKind string
	sourceURL  string
	trustTier  string
	prevRec    *kongrpc.ExtensionRecord
}

type extInstallPrepared struct {
	grantedPerms    []string
	managedArtideck bool
	prewarmed       bool
	runtimeVersion  string
	nodeBin         string
	nodeVer         string
	nodeOK          bool
}

func (m *ExtensionManager) stageInstallSource(ctx context.Context, req extInstallStageReq) (extInstallStageResult, error) {
	in, targetID, source := req.in, req.targetID, req.source
	stageDir, unpackDir, prevRec := req.stageDir, req.unpackDir, req.prevRec
	var (
		mf         kongrpc.ExtensionManifest
		sourceKind string
		sourceURL  string
		trustTier  string
		err        error
	)

	switch {
	case source == "artideck" || source == "ryugi" || (targetID == "artideck" && (source == "artideck" || source == "ryugi")):
		bundleURL := strings.TrimSpace(os.Getenv("KONG_ARTIDECK_BUNDLE_URL"))
		if bundleURL != "" && !req.artideck.automatic {
			mf, err = m.stageSignedArchiveSource(ctx, bundleURL, "artideck", stageDir, unpackDir, prevRec, in.AllowDowngrade)
			if err != nil {
				return extInstallStageResult{}, err
			}
			sourceKind, sourceURL, trustTier = "release_url", bundleURL, kongrpc.ExtTrustOfficial
		} else {
			release := req.artideck.artideckRelease
			if release == nil {
				resolved, resolveErr := m.resolveArtideckRelease(ctx, strings.TrimSpace(in.Version))
				if resolveErr != nil {
					return extInstallStageResult{}, resolveErr
				}
				release = &resolved
			}
			mf, sourceURL, err = m.stageOfficialArtideckFromGitHub(ctx, *release, stageDir, unpackDir)
			if err != nil {
				return extInstallStageResult{}, err
			}
			sourceKind, trustTier = "official_catalog", kongrpc.ExtTrustOfficial
		}

	case strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://"):
		mf, err = m.stageSignedArchiveSource(ctx, source, targetID, stageDir, unpackDir, prevRec, in.AllowDowngrade)
		if err != nil {
			return extInstallStageResult{}, err
		}
		sourceKind, sourceURL = "release_url", source
		trustTier = mf.Publisher.TrustTier
		if trustTier == "" {
			trustTier = kongrpc.ExtTrustThirdPartySigned
		}

	default:
		cleanSrc := filepath.Clean(source)
		info, stErr := os.Stat(cleanSrc)
		if stErr != nil {
			return extInstallStageResult{}, fmt.Errorf("unknown catalog id or missing path %q: %w", source, stErr)
		}
		if !info.IsDir() && fileExists(cleanSrc+".attestation.json") && !in.AllowLocal {
			mf, err = m.stageLocalSignedArchive(cleanSrc, cleanSrc+".attestation.json", targetID, unpackDir, prevRec, in.AllowDowngrade)
			if err != nil {
				return extInstallStageResult{}, err
			}
			sourceKind, sourceURL = "release_archive", cleanSrc
			trustTier = mf.Publisher.TrustTier
			if trustTier == "" {
				trustTier = kongrpc.ExtTrustOfficial
			}
		} else {
			if !in.AllowLocal {
				return extInstallStageResult{}, errors.New("installing unsigned local bundles requires --allow-local")
			}
			if info.IsDir() {
				if err := copyBundleDirectorySafe(cleanSrc, unpackDir); err != nil {
					return extInstallStageResult{}, err
				}
			} else {
				f, oErr := os.Open(cleanSrc)
				if oErr != nil {
					return extInstallStageResult{}, oErr
				}
				err = extractTarGzSafe(f, unpackDir, false)
				_ = f.Close()
				if err != nil {
					return extInstallStageResult{}, err
				}
			}
			if !fileExists(filepath.Join(unpackDir, "plugin.json")) &&
				fileExists(filepath.Join(unpackDir, "skills", "artifacts", "app", "ryugi.cjs")) {
				if _, oErr := ApplyArtideckOverlay(unpackDir, in.Version); oErr != nil {
					return extInstallStageResult{}, oErr
				}
			}
			mf, err = readAndValidateManifest(unpackDir)
			if err != nil {
				return extInstallStageResult{}, err
			}
			sourceKind, sourceURL, trustTier = "local_dev", cleanSrc, kongrpc.ExtTrustLocalDev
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
	if prevRec != nil && !in.AllowDowngrade && trustTier != kongrpc.ExtTrustLocalDev {
		if cmp, cErr := kongrpc.CompareExtensionVersions(mf.Version, prevRec.CurrentVersion); cErr == nil && cmp < 0 {
			return extInstallStageResult{}, fmt.Errorf("refusing downgrade of %s from %s to %s without --allow-downgrade", mf.ID, prevRec.CurrentVersion, mf.Version)
		}
	}
	return extInstallStageResult{
		mf: mf, sourceKind: sourceKind, sourceURL: sourceURL, trustTier: trustTier, prevRec: prevRec,
	}, nil
}

func artideckUpdateSuperseded(old, cur *kongrpc.ExtensionRecord) bool {
	if old == nil {
		return false
	}
	return cur == nil || !cur.Enabled || cur.Source != "official_catalog" ||
		cur.CurrentVersion != old.CurrentVersion || cur.RuntimeVersion != old.RuntimeVersion ||
		!cur.InstalledAt.Equal(old.InstalledAt)
}

func validateInstallPermissions(in kongrpc.PluginInstallInput, mf kongrpc.ExtensionManifest, prevRec *kongrpc.ExtensionRecord) error {
	if !in.AutoGrant && len(in.GrantPermissions) > 0 {
		for _, reqP := range mf.Permissions {
			if !slices.Contains(in.GrantPermissions, reqP) {
				return fmt.Errorf("required permission %q was not granted", reqP)
			}
		}
	} else if !in.AutoGrant && prevRec != nil {
		for _, reqP := range mf.Permissions {
			if !slices.Contains(prevRec.GrantedPermissions, reqP) {
				return fmt.Errorf("upgrade of %s requests new permission %q; re-confirm permissions to proceed", mf.ID, reqP)
			}
		}
	}
	return nil
}

func (m *ExtensionManager) stageExtensionInstall(
	ctx context.Context,
	req extInstallStageReq,
	st *extInstallStageResult,
) (prep extInstallPrepared, early *kongrpc.PluginInstallOutput, err error) {
	mf, prevRec := st.mf, st.prevRec
	if err := m.checkCommandCollisions(mf); err != nil {
		return prep, nil, err
	}

	nodeBin, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	if reqNode, needsNode := mf.Compatibility.RuntimeRequirements["node"]; needsNode && reqNode != "" {
		if !nodeOK {
			return prep, nil, fmt.Errorf("%s requires Node.js (%s), which was not found on PATH", mf.Name, reqNode)
		}
	}

	grantedPerms := slices.Clone(mf.Permissions)
	if err := validateInstallPermissions(req.in, mf, prevRec); err != nil {
		return prep, nil, err
	}

	managedArtideck := st.sourceKind == "official_catalog" && !req.in.SkipPrewarm
	prewarmed := false
	runtimeVersion := ""
	if managedArtideck {
		var installed bool
		mf, runtimeVersion, installed, err = m.prepareArtideckPair(ctx, mf, nodeBin, req)
		if err != nil {
			return prep, nil, err
		}
		st.mf = mf
		if installed {
			status, stErr := m.Status(ctx, mf.ID)
			return prep, &kongrpc.PluginInstallOutput{Extension: status, Prewarmed: true}, stErr
		}
		if err := atomicWriteFile(filepath.Join(req.unpackDir, "kong", "upstream-source"), []byte(st.sourceURL+"\n"), 0600); err != nil {
			return prep, nil, err
		}
		prewarmed = true
	}
	if err := ctx.Err(); err != nil {
		return prep, nil, err
	}

	return extInstallPrepared{
		grantedPerms:    grantedPerms,
		managedArtideck: managedArtideck,
		prewarmed:       prewarmed,
		runtimeVersion:  runtimeVersion,
		nodeBin:         nodeBin,
		nodeVer:         nodeVer,
		nodeOK:          nodeOK,
	}, nil, nil
}

func (m *ExtensionManager) revalidateAndLockExtensionCommit(
	ctx context.Context,
	req *extInstallStageReq,
	st *extInstallStageResult,
	prep *extInstallPrepared,
) (early *kongrpc.PluginInstallOutput, release func(), err error) {
	mf := st.mf
	curRec := m.snapshotExtensionRecord(mf.ID)
	req.prevRec = curRec
	st.prevRec = curRec
	if artideckUpdateSuperseded(req.artideck.artideckPrevious, curRec) {
		return nil, nil, errArtideckUpdateSuperseded
	}
	if prep.managedArtideck && curRec != nil && curRec.CurrentVersion == mf.Version && curRec.RuntimeVersion == prep.runtimeVersion {
		status, stErr := m.Status(ctx, mf.ID)
		return &kongrpc.PluginInstallOutput{Extension: status, Prewarmed: true}, nil, stErr
	}
	if curRec != nil && !req.in.AllowDowngrade && st.trustTier != kongrpc.ExtTrustLocalDev {
		if cmp, cErr := kongrpc.CompareExtensionVersions(mf.Version, curRec.CurrentVersion); cErr == nil && cmp < 0 {
			return nil, nil, fmt.Errorf("refusing downgrade of %s from %s to %s without --allow-downgrade", mf.ID, curRec.CurrentVersion, mf.Version)
		}
		if prep.managedArtideck && curRec.RuntimeVersion != "" && prep.runtimeVersion != "" {
			if cmp, cErr := kongrpc.CompareExtensionVersions(prep.runtimeVersion, curRec.RuntimeVersion); cErr != nil || cmp < 0 {
				return nil, nil, fmt.Errorf("refusing Artideck runtime downgrade from %s to %s", curRec.RuntimeVersion, prep.runtimeVersion)
			}
		}
	}
	if err := m.checkCommandCollisions(mf); err != nil {
		return nil, nil, err
	}
	if err := validateInstallPermissions(req.in, mf, curRec); err != nil {
		return nil, nil, err
	}

	if prep.managedArtideck && curRec != nil {
		var acquired bool
		switch {
		case req.artideck.artideckForce:
			m.revokeViewTicketsForPlugin(mf.ID)
			acquired = m.tryAcquireArtideckWriteLease(ctx, 3*time.Second)
			if !acquired && ctx.Err() == nil {
				m.mu.RLock()
				prevMF := m.manifests[mf.ID]
				m.mu.RUnlock()
				_, _ = m.stopExtensionProcessesMode(ctx, mf.ID, prevMF, true)
				acquired = m.tryAcquireArtideckWriteLease(ctx, 5*time.Second)
			}
		case req.artideck.artideckManual || !req.artideck.automatic:
			acquired = m.tryAcquireArtideckWriteLease(ctx, 2*time.Second)
		default:
			acquired = m.tryAcquireIdleArtideck(m.agent)
		}
		if !acquired {
			return nil, nil, errArtideckUpdateBusy
		}
		release = func() { m.artideck.useMu.Unlock() }
		if curRec.RuntimeVersion == "" && curRec.Source == "official_catalog" {
			if err := m.pinLegacyArtideck(*curRec); err != nil {
				return nil, release, err
			}
			curRec.RuntimeVersion = artideckBundleRuntimeVersion(m.currentBundleDir(mf.ID))
		}
	}
	return nil, release, nil
}

func (m *ExtensionManager) commitAndPersistExtensionInstall(
	ctx context.Context,
	req extInstallStageReq,
	st extInstallStageResult,
	prep extInstallPrepared,
) (kongrpc.PluginInstallOutput, error) {
	mf, prevRec := st.mf, st.prevRec
	if mf.ID == "artideck" {
		m.setArtideckUpdateProgress("activating", prep.runtimeVersion)
	}
	verDest := m.versionBundleDir(mf.ID, mf.Version)
	if err := os.MkdirAll(filepath.Dir(verDest), 0700); err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}
	var savedDir string
	if _, err := os.Lstat(verDest); err == nil {
		savedDir = filepath.Join(req.stageDir, "replaced-bundle")
		if err := os.Rename(verDest, savedDir); err != nil {
			return kongrpc.PluginInstallOutput{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return kongrpc.PluginInstallOutput{}, err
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
	if err := os.Rename(req.unpackDir, verDest); err != nil {
		return kongrpc.PluginInstallOutput{}, fmt.Errorf("commit version directory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}
	if prevRec != nil {
		m.mu.RLock()
		previousManifest := m.manifests[mf.ID]
		m.mu.RUnlock()
		if _, stopErr := m.stopExtensionProcessesMode(ctx, mf.ID, previousManifest, req.artideck.artideckForce); stopErr != nil && prep.managedArtideck {
			return kongrpc.PluginInstallOutput{}, stopErr
		}
	}
	if err := ctx.Err(); err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}

	curLink := m.currentBundleDir(mf.ID)
	if err := atomicSymlink(filepath.Join("versions", mf.Version), curLink); err != nil {
		return kongrpc.PluginInstallOutput{}, fmt.Errorf("activate current symlink: %w", err)
	}

	now := time.Now().UTC()
	m.mu.Lock()
	settings := mf.DefaultSettingsMap()
	var projOverrides map[string]kongrpc.ExtensionProjectOverride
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

	rec := kongrpc.ExtensionRecord{
		ID:                 mf.ID,
		Mechanism:          "plugin",
		Runtime:            "bundle",
		Surfaces:           slices.Clone(mf.Surfaces),
		Name:               mf.Name,
		Description:        mf.Description,
		CurrentVersion:     mf.Version,
		UpstreamVersion:    mf.UpstreamVersion,
		RuntimeVersion:     prep.runtimeVersion,
		InstalledVersions:  retainedVersions,
		Enabled:            true,
		State:              kongrpc.ExtStateActive,
		Source:             st.sourceKind,
		SourceURL:          st.sourceURL,
		TrustTier:          st.trustTier,
		Publisher:          mf.Publisher,
		GrantedPermissions: prep.grantedPerms,
		Settings:           settings,
		ProjectOverrides:   projOverrides,
		InstalledAt:        installedAt,
		UpdatedAt:          now,
	}
	if prevRec != nil {
		rec.Enabled = prevRec.Enabled
		if mf.ID == "artideck" && rec.Source == "official_catalog" && prevRec.ArtideckLAN != nil {
			lanCopy := *prevRec.ArtideckLAN
			rec.ArtideckLAN = &lanCopy
		}
		if !rec.Enabled {
			rec.State = kongrpc.ExtStateInstalledDisabled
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
		return kongrpc.PluginInstallOutput{}, err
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
		return kongrpc.PluginInstallOutput{}, err
	}
	committed = true
	m.pruneOldVersionsLocked(mf.ID, retainedVersions, versions)
	if mf.ID == "artideck" {
		m.refreshArtideckLANLocked()
	}
	statusInfo := m.statusInfoLocked(mf.ID, rec, prep.nodeOK, prep.nodeVer)
	m.mu.Unlock()

	m.notifyChanged(true)
	return kongrpc.PluginInstallOutput{
		Extension: statusInfo,
		Prewarmed: prep.prewarmed,
	}, nil
}
