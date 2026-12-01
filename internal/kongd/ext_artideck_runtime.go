//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	artideckNativeHookPath        = "hook/target/release/ryugi-hook"
	artideckNativeDaemonPath      = "kong/adeck-daemon"
	artideckRuntimePackage        = "artideck"
	artideckOfficialGitHubAPIBase = "https://api.github.com/repos/Innei/artideck"
	artideckLegacyGitHubAPIBase   = "https://api.github.com/repos/Innei/ryugi"
	artideckOfficialGitHubWebBase = "https://github.com/Innei/artideck"
	artideckLegacyGitHubWebBase   = "https://github.com/Innei/ryugi"
)

var (
	stableArtideckVersion       = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	errArtideckUpdateBusy       = errors.New("Artideck is in use")
	errArtideckUpdateSuperseded = errors.New("Artideck changed while checking for updates")
)

func isOfficialArtideckGitHubAPIBase(apiBase string) bool {
	return apiBase == artideckOfficialGitHubAPIBase || apiBase == artideckLegacyGitHubAPIBase
}

func isAllowedOfficialArtideckTarballURL(tarballURL, upVer string) bool {
	suffix := "/tarball/v" + upVer
	return tarballURL == artideckOfficialGitHubAPIBase+suffix ||
		tarballURL == artideckLegacyGitHubAPIBase+suffix
}

func isAllowedOfficialArtideckAssetURL(assetURL, upVer, assetName string) bool {
	suffix := "/releases/download/v" + upVer + "/" + assetName
	return assetURL == artideckOfficialGitHubWebBase+suffix ||
		assetURL == artideckLegacyGitHubWebBase+suffix
}

func artideckPlatformAsset(assets []artideckBinaryAsset, kind, platform string) artideckBinaryAsset {
	name := "adeck-" + kind + "-" + platform
	for _, asset := range assets {
		if asset.Name == name {
			return asset
		}
	}
	return artideckBinaryAsset{}
}

func artideckDaemonBin(bundleDir string) string {
	path := filepath.Join(bundleDir, artideckNativeDaemonPath)
	if fileExists(path) {
		return path
	}
	return ""
}

func (m *ExtensionManager) latestArtideckRuntime(ctx context.Context) (artideckRuntimeRelease, error) {
	const officialRegistry = "https://registry.npmjs.org"
	registry := strings.TrimRight(strings.TrimSpace(os.Getenv("KONG_ARTIDECK_NPM_REGISTRY_URL")), "/")
	if registry == "" {
		registry = officialRegistry
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, registry+"/"+artideckRuntimePackage+"/latest", nil)
	if err != nil {
		return artideckRuntimeRelease{}, err
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return artideckRuntimeRelease{}, fmt.Errorf("look up %s: %w", artideckRuntimePackage, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return artideckRuntimeRelease{}, fmt.Errorf("%s registry returned HTTP %d", artideckRuntimePackage, resp.StatusCode)
	}
	var release struct {
		Name    string
		Version string
		Dist    struct {
			Tarball   string
			Integrity string
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release); err != nil {
		return artideckRuntimeRelease{}, fmt.Errorf("read %s release: %w", artideckRuntimePackage, err)
	}
	if release.Name != artideckRuntimePackage || !stableArtideckVersion.MatchString(release.Version) {
		return artideckRuntimeRelease{}, fmt.Errorf("invalid %s release metadata", artideckRuntimePackage)
	}
	if registry == officialRegistry && release.Dist.Tarball != registry+"/"+artideckRuntimePackage+"/-/"+artideckRuntimePackage+"-"+release.Version+".tgz" {
		return artideckRuntimeRelease{}, fmt.Errorf("unexpected %s tarball source", artideckRuntimePackage)
	}
	if _, err := artideckRuntimeDigest(release.Dist.Integrity); err != nil {
		return artideckRuntimeRelease{}, err
	}
	return artideckRuntimeRelease{
		Version:    release.Version,
		Integrity:  release.Dist.Integrity,
		TarballURL: release.Dist.Tarball,
	}, nil
}

func artideckRuntimeDigest(integrity string) ([]byte, error) {
	encoded, ok := strings.CutPrefix(integrity, "sha512-")
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil || len(raw) != sha512.Size {
		return nil, errors.New("invalid Artideck runtime SHA-512 integrity")
	}
	return raw, nil
}

func artideckBundleRuntimeVersion(bundleDir string) string {
	raw, err := os.ReadFile(filepath.Join(bundleDir, "kong", "runtime-version"))
	version := strings.TrimSpace(string(raw))
	if err != nil || !stableArtideckVersion.MatchString(version) {
		return ""
	}
	return version
}

func (m *ExtensionManager) pinLegacyArtideck(old kongrpc.ExtensionRecord) error {
	bundleDir := m.versionBundleDir(old.ID, old.CurrentVersion)
	if artideckBundleRuntimeVersion(bundleDir) != "" {
		return nil
	}
	releases := filepath.Join(m.pluginDataDir(old.ID), "cache", "ryugi", "artifacts")
	var latest struct{ Version string }
	if data, err := os.ReadFile(filepath.Join(releases, "latest.json")); err == nil {
		_ = json.Unmarshal(data, &latest)
	}
	if !stableArtideckVersion.MatchString(latest.Version) {
		return nil // Older installs without a known runtime cannot roll back as a pair.
	}
	version := latest.Version
	var source string
	for _, pkgName := range []string{artideckRuntimePackage, "ryugi-artifacts"} {
		cand := filepath.Join(releases, version, "node_modules", pkgName)
		var pkg struct{ Name, Version string }
		raw, err := os.ReadFile(filepath.Join(cand, "package.json"))
		if err == nil && json.Unmarshal(raw, &pkg) == nil && pkg.Name == pkgName &&
			pkg.Version == version && fileExists(filepath.Join(cand, "dist", "cli.cjs")) {
			source = cand
			break
		}
	}
	if source == "" {
		return nil
	}
	staged, err := os.MkdirTemp(filepath.Join(bundleDir, "kong"), "runtime-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	if err := os.CopyFS(staged, os.DirFS(source)); err != nil {
		return fmt.Errorf("preserve the previous Artideck runtime: %w", err)
	}
	target := filepath.Join(bundleDir, "kong", "runtime")
	if err := os.Rename(staged, target); err != nil {
		return err
	}
	if err := pinArtideckRuntime(bundleDir, target, version); err != nil {
		_ = os.RemoveAll(target)
		return err
	}
	return atomicWriteFile(filepath.Join(bundleDir, "kong", "upstream-source"), []byte(old.SourceURL+"\n"), 0600)
}

// Materialize the exact npm package next to the upstream launcher. The launcher
// supports a sibling CLI for local development and bypasses npm when it exists.
func pinArtideckRuntime(bundleDir, runtimeDir, version string) error {
	if !fileExists(filepath.Join(runtimeDir, "dist", "cli.cjs")) {
		return errors.New("Artideck runtime package is missing its CLI")
	}
	launcherDir := filepath.Join(bundleDir, "skills", "artifacts", "app")
	if !fileExists(filepath.Join(launcherDir, "ryugi.cjs")) {
		return errors.New("Artideck bundle is missing its upstream launcher")
	}
	link := filepath.Join(launcherDir, "cli.cjs")
	target, err := filepath.Rel(launcherDir, filepath.Join(runtimeDir, "dist", "cli.cjs"))
	if err != nil {
		return err
	}
	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		return errors.New("upstream Artideck bundle already ships an embedded CLI")
	}
	if err := os.Symlink(target, link); err != nil {
		return err
	}
	if err := atomicWriteFile(filepath.Join(bundleDir, "kong", "runtime-version"), []byte(version+"\n"), 0600); err != nil {
		_ = os.Remove(link)
		return err
	}
	return nil
}

func (m *ExtensionManager) prepareArtideckPair(ctx context.Context, mf kongrpc.ExtensionManifest, nodeBin string, req extInstallStageReq) (kongrpc.ExtensionManifest, string, bool, error) {
	bundleDir, old, in, artideckCtx := req.unpackDir, req.prevRec, req.in, req.artideck
	if !fileExists(filepath.Join(bundleDir, artideckNativeHookPath)) {
		for _, rel := range []string{"hooks/selection-context.cjs", "hooks/flush-artifacts.cjs", "skills/artifacts/app/cmd-comment-watch.cjs"} {
			if !fileExists(filepath.Join(bundleDir, filepath.FromSlash(rel))) {
				return mf, "", false, fmt.Errorf("Artideck release is missing %s", rel)
			}
		}
	}
	release := artideckCtx.artideckRuntime
	if release == nil {
		resolved, err := m.latestArtideckRuntime(ctx)
		if err != nil {
			return mf, "", false, err
		}
		release = &resolved
	}
	if old != nil && !in.AllowDowngrade && old.RuntimeVersion != "" {
		cmp, err := kongrpc.CompareExtensionVersions(release.Version, old.RuntimeVersion)
		if err != nil || cmp < 0 {
			return mf, "", false, fmt.Errorf("refusing Artideck runtime downgrade from %s to %s", old.RuntimeVersion, release.Version)
		}
	}
	mf.Version += "+artifacts." + release.Version
	if old != nil && old.CurrentVersion == mf.Version && old.RuntimeVersion == release.Version {
		return mf, release.Version, true, nil
	}

	m.setArtideckUpdateProgress("downloading_runtime", release.Version)
	if err := m.stageArtideckRuntime(ctx, *release, req); err != nil {
		return mf, "", false, err
	}
	m.setArtideckUpdateProgress("verifying", release.Version)
	if err := m.verifyArtideckPair(ctx, bundleDir, nodeBin, release.Version); err != nil {
		return mf, "", false, err
	}
	if err := writeArtideckPairManifest(bundleDir, mf); err != nil {
		return mf, "", false, err
	}
	return mf, release.Version, false, nil
}

func writeArtideckPairManifest(bundleDir string, mf kongrpc.ExtensionManifest) error {
	manifest, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(bundleDir, "plugin.json"), append(manifest, '\n'), 0644)
}

func (m *ExtensionManager) stageArtideckBinary(ctx context.Context, asset artideckBinaryAsset, path, component string) error {
	encoded, ok := strings.CutPrefix(asset.Digest, "sha256:")
	expected, err := hex.DecodeString(encoded)
	if asset.URL == "" || !ok || err != nil || len(expected) != sha256.Size {
		return fmt.Errorf("verified Artideck %s is unavailable for this platform", component)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("Artideck release already contains a %s at the installation path", component)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	if err := m.downloadBoundedFile(ctx, asset.URL, path, maxExtensionArchiveBytes); err != nil {
		return fmt.Errorf("download Artideck %s: %w", component, err)
	}
	sum, err := sha256FileHex(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(sum, encoded) {
		return fmt.Errorf("Artideck %s integrity check failed", component)
	}
	return os.Chmod(path, 0755)
}

func (m *ExtensionManager) stageArtideckRuntime(ctx context.Context, release artideckRuntimeRelease, req extInstallStageReq) error {
	bundleDir, stageDir := req.unpackDir, req.stageDir
	if !stableArtideckVersion.MatchString(release.Version) {
		return errors.New("invalid Artideck runtime version")
	}
	expected, err := artideckRuntimeDigest(release.Integrity)
	if err != nil {
		return err
	}
	path := filepath.Join(stageDir, "artideck-runtime.tgz")
	if err := m.downloadBoundedFile(ctx, release.TarballURL, path, maxExtensionArchiveBytes); err != nil {
		return fmt.Errorf("download Artideck runtime: %w", err)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha512.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if !slices.Equal(hash.Sum(nil), expected) {
		return errors.New("Artideck runtime tarball integrity check failed")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	runtimeDir := filepath.Join(bundleDir, "kong", "runtime")
	if err := extractTarGzSafe(file, runtimeDir, true); err != nil {
		return fmt.Errorf("extract Artideck runtime: %w", err)
	}
	var pkg struct{ Name, Version, DaemonSource string }
	raw, err := os.ReadFile(filepath.Join(runtimeDir, "package.json"))
	if err != nil || json.Unmarshal(raw, &pkg) != nil || pkg.Name != artideckRuntimePackage || pkg.Version != release.Version {
		return errors.New("Artideck runtime package metadata does not match the registry")
	}
	// Newer npm releases ship the JavaScript CLI but not the native canvas server.
	// Pin its verified GitHub asset with the matching runtime before activating the bundle.
	if pkg.DaemonSource != "" {
		source := req.artideck.artideckRelease
		if source == nil || source.Version != release.Version {
			resolved, err := m.resolveArtideckRelease(ctx, release.Version)
			if err != nil {
				return err
			}
			source = &resolved
		}
		if err := m.stageArtideckBinary(ctx, source.Daemon, filepath.Join(bundleDir, artideckNativeDaemonPath), "native daemon"); err != nil {
			return err
		}
	}
	return pinArtideckRuntime(bundleDir, runtimeDir, release.Version)
}

type artideckCLIResult struct {
	Schema  string
	Command string
	Outcome string
	Data    json.RawMessage
}

func (m *ExtensionManager) verifyArtideckPair(ctx context.Context, bundleDir, nodeBin, version string) error {
	// Use a short private path so the disposable hub's Unix socket fits on macOS.
	tempRoot, err := os.MkdirTemp("/tmp", "kong-artideck-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempRoot)
	probeCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	env := []string{
		"PATH=" + filepath.Dir(nodeBin) + ":/usr/bin:/bin",
		"HOME=" + tempRoot,
		"XDG_CONFIG_HOME=" + filepath.Join(tempRoot, "config"),
		"TMPDIR=" + tempRoot,
		"PLUGIN_ROOT=" + bundleDir,
		"PLUGIN_DATA=" + filepath.Join(tempRoot, "data"),
		"XDG_CACHE_HOME=" + filepath.Join(tempRoot, "cache"),
		"RYUGI_SERVER_HOME=" + filepath.Join(tempRoot, "server"),
		"RYUGI_RUNTIME_DIR=" + filepath.Join(tempRoot, "run"),
		"RYUGI_HOSTS_CONFIG=" + filepath.Join(tempRoot, "hosts.json"),
		"RYUGI_ARTIFACTS_VERSION=" + version, "RYUGI_NO_UPDATE_CHECK=1",
	}
	if hook := filepath.Join(bundleDir, artideckNativeHookPath); fileExists(hook) {
		cmd := exec.CommandContext(probeCtx, hook, "--version")
		daemonctl.HideCmdWindow(cmd)
		cmd.Dir, cmd.Env = tempRoot, env
		out, err := cmd.Output()
		if err != nil || !validArtideckNativeHookVersionOutput(string(out)) {
			return errors.New("Artideck candidate could not start the expected native hook")
		}
		env = append(env, "RYUGI_HOOK_BIN="+hook)
	}
	if daemon := artideckDaemonBin(bundleDir); daemon != "" {
		env = append(env, "RYUGI_DAEMON_BIN="+daemon)
	}
	launcher := filepath.Join(bundleDir, "skills", "artifacts", "app", "ryugi.cjs")
	run := func(commandCtx context.Context, command string, args ...string) (json.RawMessage, error) {
		cmd := exec.CommandContext(commandCtx, nodeBin, append([]string{launcher}, append(args, "--format", "json")...)...)
		daemonctl.HideCmdWindow(cmd)
		cmd.Dir = tempRoot
		cmd.Env = env
		raw, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("Artideck candidate failed %s: %w", command, err)
		}
		var result artideckCLIResult
		if err := json.Unmarshal(raw, &result); err != nil || result.Schema != "ryugi.cli/v1" || result.Command != command ||
			(result.Outcome != "success" && !(command == "start" && result.Outcome == "attention")) {
			return nil, fmt.Errorf("Artideck candidate returned an incompatible %s response", command)
		}
		return result.Data, nil
	}
	data, err := run(probeCtx, "version", "--version")
	if err != nil {
		return err
	}
	var cli struct {
		Version      string
		Capabilities []string
	}
	if json.Unmarshal(data, &cli) != nil || cli.Version != version || !slices.Contains(cli.Capabilities, "reviewBundlesV1") {
		return errors.New("Artideck candidate does not support the pinned CLI version and review protocol")
	}

	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer stopCancel()
		_, _ = run(stopCtx, "stop", "stop")
	}()
	const artifact = "document/kong-update-check"
	docPath := filepath.Join(tempRoot, ".artideck", "artifacts", "document", "kong-update-check", "doc.xml")
	if err := os.MkdirAll(filepath.Dir(docPath), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(docPath, []byte(`<doc><p id="kong-check">Kong runtime check</p></doc>`), 0600); err != nil {
		return err
	}
	// The active Hub can use any of Artideck's default ports during candidate verification.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	_ = listener.Close()
	data, err = run(probeCtx, "start", "start", "--background", "--no-open", "--port", port, "--artifact", artifact)
	if err != nil {
		return err
	}
	var started struct {
		CLIVersion, ServerVersion, Status string
	}
	if json.Unmarshal(data, &started) != nil || started.CLIVersion != version || started.ServerVersion != version || started.Status != "running" {
		return errors.New("Artideck candidate did not start the pinned canvas server")
	}
	const probe = "Kong Artideck runtime compatibility check"
	if _, err := run(probeCtx, "comment.add", "comment", "add", "--artifact", artifact, "--block", "kong-check", "--text", probe); err != nil {
		return err
	}
	data, err = run(probeCtx, "comment.list", "comment", "list", "--artifact", artifact, "--section", "threads", "--all", "--detail")
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), probe) {
		return errors.New("Artideck candidate did not return the probe's review comment")
	}
	return nil
}

// Upstream may reuse the same hook binary across releases, so its reported
// version can be older than the source bundle even after the digest is verified.
func validArtideckNativeHookVersionOutput(raw string) bool {
	version, ok := strings.CutPrefix(strings.TrimSpace(raw), "adeck-hook ")
	return ok && stableArtideckVersion.MatchString(version)
}
