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
	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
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
func (m *ExtensionManager) Install(ctx context.Context, in kongrpc.PluginInstallInput) (kongrpc.PluginInstallOutput, error) {
	return m.installWithArtideck(ctx, in, pluginArtideckInstallCtx{})
}

func (m *ExtensionManager) installWithArtideck(ctx context.Context, in kongrpc.PluginInstallInput, artideckCtx pluginArtideckInstallCtx) (kongrpc.PluginInstallOutput, error) {
	if err := ctx.Err(); err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}
	source := strings.TrimSpace(in.Source)
	targetID := agentproto.CanonicalArtideckPluginID(strings.TrimSpace(in.ID))
	if source == "" {
		source = targetID
	}
	if source == "" {
		return kongrpc.PluginInstallOutput{}, errors.New("plugin id or source is required")
	}

	if err := os.MkdirAll(m.cfg.ExtensionsStagingDir(), 0700); err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}
	stageDir, err := os.MkdirTemp(m.cfg.ExtensionsStagingDir(), "stage-*")
	if err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	unpackDir := filepath.Join(stageDir, "bundle")
	if err := os.MkdirAll(unpackDir, 0755); err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}

	// Stage downloads and candidate verification in the isolated staging directory
	// without holding lifecycleMu so concurrent Configure/Enable/LAN calls stay responsive.
	prevRec := m.snapshotExtensionRecord(targetID)
	if artideckUpdateSuperseded(artideckCtx.artideckPrevious, prevRec) {
		return kongrpc.PluginInstallOutput{}, errArtideckUpdateSuperseded
	}

	req := extInstallStageReq{
		targetID: targetID, source: source, stageDir: stageDir, unpackDir: unpackDir, in: in, artideck: artideckCtx, prevRec: prevRec,
	}
	staged, err := m.stageInstallSource(ctx, req)
	if err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}
	req.prevRec = staged.prevRec

	prep, early, err := m.stageExtensionInstall(ctx, req, &staged)
	if err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}
	if early != nil {
		return *early, nil
	}

	out, verDest, err := m.lockAndCommitExtensionInstall(ctx, req, staged, prep)
	if err != nil {
		return kongrpc.PluginInstallOutput{}, err
	}
	if verDest != "" && !prep.managedArtideck && !req.in.SkipPrewarm && staged.mf.ID == "artideck" && prep.nodeBin != "" {
		if err := m.prewarmArtideckArtifacts(ctx, verDest, prep.nodeBin); err == nil {
			out.Prewarmed = true
		} else {
			m.logger.Printf("extmgr: artideck prewarm note (will retry on first invocation): %v", err)
		}
	}
	return out, nil
}

func (m *ExtensionManager) snapshotExtensionRecord(id string) *kongrpc.ExtensionRecord {
	if id == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if existing, ok := m.index.Items[id]; ok {
		cp := existing
		return &cp
	}
	return nil
}

func (m *ExtensionManager) lockAndCommitExtensionInstall(
	ctx context.Context,
	req extInstallStageReq,
	staged extInstallStageResult,
	prep extInstallPrepared,
) (kongrpc.PluginInstallOutput, string, error) {
	if err := m.nodeProbe.lifecycleMu.LockContext(ctx); err != nil {
		return kongrpc.PluginInstallOutput{}, "", err
	}
	defer m.nodeProbe.lifecycleMu.Unlock()

	early, release, err := m.revalidateAndLockExtensionCommit(ctx, &req, &staged, &prep)
	if release != nil {
		defer release()
	}
	if err != nil {
		return kongrpc.PluginInstallOutput{}, "", err
	}
	if early != nil {
		return *early, "", nil
	}
	out, err := m.commitAndPersistExtensionInstall(ctx, req, staged, prep)
	if err != nil {
		return kongrpc.PluginInstallOutput{}, "", err
	}
	return out, m.versionBundleDir(staged.mf.ID, staged.mf.Version), nil
}

func (m *ExtensionManager) prewarmArtideckArtifacts(ctx context.Context, bundleDir, nodeBin string) error {
	launcher := filepath.Join(bundleDir, "skills", "artifacts", "app", "ryugi.cjs")
	if !fileExists(launcher) {
		return nil
	}
	pCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, nodeBin, launcher, "--version", "--format", "json")
	daemonctl.HideCmdWindow(cmd)
	cmd.Env = m.isolatedExtensionEnv("artideck", bundleDir, nodeBin, "", "", "timeline_card_only")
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

func (m *ExtensionManager) checkCommandCollisions(cand kongrpc.ExtensionManifest) error {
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
	prevRec *kongrpc.ExtensionRecord,
	allowDowngrade bool,
) (kongrpc.ExtensionManifest, error) {
	archPath := filepath.Join(stageDir, "bundle.tar.gz")
	if err := m.downloadBoundedFile(ctx, archiveURL, archPath, maxExtensionArchiveBytes); err != nil {
		return kongrpc.ExtensionManifest{}, fmt.Errorf("download extension archive: %w", err)
	}
	attPath := filepath.Join(stageDir, "bundle.attestation.json")
	if err := m.downloadBoundedFile(ctx, archiveURL+".attestation.json", attPath, 1<<20); err != nil {
		return kongrpc.ExtensionManifest{}, fmt.Errorf("download release-attestation.json: %w", err)
	}
	return m.stageLocalSignedArchive(archPath, attPath, wantID, unpackDir, prevRec, allowDowngrade)
}

func (m *ExtensionManager) stageLocalSignedArchive(
	archPath, attPath, wantID, unpackDir string,
	prevRec *kongrpc.ExtensionRecord,
	allowDowngrade bool,
) (kongrpc.ExtensionManifest, error) {
	attRaw, err := os.ReadFile(attPath)
	if err != nil {
		return kongrpc.ExtensionManifest{}, fmt.Errorf("read attestation: %w", err)
	}
	var att kongrpc.ReleaseAttestation
	if err := json.Unmarshal(attRaw, &att); err != nil {
		return kongrpc.ExtensionManifest{}, fmt.Errorf("decode attestation: %w", err)
	}
	st, err := os.Stat(archPath)
	if err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	sumHex, err := sha256FileHex(archPath)
	if err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	curVer := ""
	if prevRec != nil {
		curVer = prevRec.CurrentVersion
	}
	if err := kongrpc.VerifyReleaseAttestation(kongrpc.ReleaseAttestationVerifyInput{
		Attestation:    att,
		Policy:         m.trustPolicy,
		WantPluginID:   wantID,
		WantOS:         runtime.GOOS,
		WantArch:       runtime.GOARCH,
		ActualSHA256:   sumHex,
		ActualSize:     st.Size(),
		CurrentVersion: curVer,
		AllowDowngrade: allowDowngrade,
	}); err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	f, err := os.Open(archPath)
	if err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	err = extractTarGzSafe(f, unpackDir, false)
	_ = f.Close()
	if err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	mf, err := readAndValidateManifest(unpackDir)
	if err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	if mf.ID != att.PluginID || mf.Version != att.Version {
		return kongrpc.ExtensionManifest{}, fmt.Errorf("manifest (%s@%s) does not match signed attestation (%s@%s)", mf.ID, mf.Version, att.PluginID, att.Version)
	}
	return mf, nil
}

func (m *ExtensionManager) resolveArtideckRelease(ctx context.Context, wantVersion string) (artideckRelease, error) {
	apiBase := strings.TrimRight(strings.TrimSpace(os.Getenv("KONG_ARTIDECK_UPSTREAM_API_URL")), "/")
	if apiBase == "" {
		apiBase = artideckOfficialGitHubAPIBase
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
		return artideckRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Kong-ExtensionManager/1.0")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return artideckRelease{}, fmt.Errorf("fetch upstream Innei/artideck release metadata: %w", err)
	}
	body, rErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if rErr != nil {
		return artideckRelease{}, rErr
	}
	if resp.StatusCode != http.StatusOK {
		return artideckRelease{}, fmt.Errorf("upstream GitHub release lookup returned HTTP %d", resp.StatusCode)
	}
	var ghRel struct {
		TagName    string                `json:"tag_name"`
		TarballURL string                `json:"tarball_url"`
		Assets     []artideckBinaryAsset `json:"assets"`
	}
	if err := json.Unmarshal(body, &ghRel); err != nil || strings.TrimSpace(ghRel.TarballURL) == "" {
		return artideckRelease{}, errors.New("invalid GitHub release metadata for Innei/artideck")
	}

	upVer := strings.TrimPrefix(strings.TrimSpace(ghRel.TagName), "v")
	if !stableArtideckVersion.MatchString(upVer) {
		return artideckRelease{}, fmt.Errorf("invalid upstream Artideck stable version %q", upVer)
	}
	if wantVersion != "" && strings.TrimPrefix(wantVersion, "v") != upVer {
		return artideckRelease{}, errors.New("upstream Artideck release does not match requested version")
	}
	if isOfficialArtideckGitHubAPIBase(apiBase) &&
		!isAllowedOfficialArtideckTarballURL(ghRel.TarballURL, upVer) {
		return artideckRelease{}, errors.New("unexpected Artideck tarball source")
	}
	release := artideckRelease{Version: upVer, TarballURL: ghRel.TarballURL}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	platform := runtime.GOOS + "-" + arch
	release.Hook = artideckPlatformAsset(ghRel.Assets, "hook", platform)
	release.Daemon = artideckPlatformAsset(ghRel.Assets, "daemon", platform)
	if isOfficialArtideckGitHubAPIBase(apiBase) {
		for _, asset := range []artideckBinaryAsset{release.Hook, release.Daemon} {
			if asset.Name != "" && !isAllowedOfficialArtideckAssetURL(asset.URL, upVer, asset.Name) {
				return artideckRelease{}, fmt.Errorf("unexpected Artideck asset source for %s", asset.Name)
			}
		}
	}
	return release, nil
}

func (m *ExtensionManager) stageOfficialArtideckFromGitHub(
	ctx context.Context, release artideckRelease, stageDir, unpackDir string,
) (kongrpc.ExtensionManifest, string, error) {
	upVer := release.Version
	if minSafe := m.trustPolicy.MinSafeVersions["artideck"]; minSafe != "" && upVer != "" {
		if cmp, cErr := kongrpc.CompareExtensionVersions(upVer, minSafe); cErr == nil && cmp < 0 {
			return kongrpc.ExtensionManifest{}, "", fmt.Errorf("upstream artideck %s is below minimum safe version %s", upVer, minSafe)
		}
	}

	tarPath := filepath.Join(stageDir, "artideck-upstream.tar.gz")
	if err := m.downloadBoundedFile(ctx, release.TarballURL, tarPath, maxExtensionArchiveBytes); err != nil {
		return kongrpc.ExtensionManifest{}, "", fmt.Errorf("download upstream Innei/artideck tarball: %w", err)
	}
	tf, err := os.Open(tarPath)
	if err != nil {
		return kongrpc.ExtensionManifest{}, "", err
	}
	// GitHub tarballs wrap files inside a single top-level "<owner>-<repo>-<sha>/" directory.
	err = extractTarGzSafe(tf, unpackDir, true)
	_ = tf.Close()
	if err != nil {
		return kongrpc.ExtensionManifest{}, "", err
	}
	if upstreamArtideckBundleVersion(unpackDir) != upVer {
		return kongrpc.ExtensionManifest{}, "", errors.New("Artideck source archive version does not match the release")
	}

	mf, err := ApplyArtideckOverlay(unpackDir, upVer)
	if err != nil {
		return kongrpc.ExtensionManifest{}, "", err
	}
	if fileExists(filepath.Join(unpackDir, "skills", "artifacts", "app", "hook-bin.sh")) {
		if err := m.stageArtideckBinary(ctx, release.Hook, filepath.Join(unpackDir, artideckNativeHookPath), "native hook"); err != nil {
			return kongrpc.ExtensionManifest{}, "", err
		}
		for i := range mf.Hooks.Subscriptions {
			sub := &mf.Hooks.Subscriptions[i]
			if sub.Event == "before_turn_start" {
				sub.Command = []string{artideckNativeHookPath, "context"}
			}
		}
		if err := writeArtideckPairManifest(unpackDir, mf); err != nil {
			return kongrpc.ExtensionManifest{}, "", err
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
