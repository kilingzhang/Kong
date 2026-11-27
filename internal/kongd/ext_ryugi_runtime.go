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

const ryugiNativeHookPath = "hook/target/release/ryugi-hook"

var (
	stableRyugiVersion       = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	errRyugiUpdateBusy       = errors.New("Ryugi is in use")
	errRyugiUpdateSuperseded = errors.New("Ryugi changed while checking for updates")
)

func (m *ExtensionManager) latestRyugiRuntime(ctx context.Context) (ryugiRuntimeRelease, error) {
	const officialRegistry = "https://registry.npmjs.org"
	registry := strings.TrimRight(strings.TrimSpace(os.Getenv("KONG_RYUGI_NPM_REGISTRY_URL")), "/")
	if registry == "" {
		registry = officialRegistry
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, registry+"/ryugi-artifacts/latest", nil)
	if err != nil {
		return ryugiRuntimeRelease{}, err
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return ryugiRuntimeRelease{}, fmt.Errorf("look up ryugi-artifacts: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ryugiRuntimeRelease{}, fmt.Errorf("ryugi-artifacts registry returned HTTP %d", resp.StatusCode)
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
		return ryugiRuntimeRelease{}, fmt.Errorf("read ryugi-artifacts release: %w", err)
	}
	if release.Name != "ryugi-artifacts" || !stableRyugiVersion.MatchString(release.Version) {
		return ryugiRuntimeRelease{}, errors.New("invalid ryugi-artifacts release metadata")
	}
	if registry == officialRegistry && release.Dist.Tarball != registry+"/ryugi-artifacts/-/ryugi-artifacts-"+release.Version+".tgz" {
		return ryugiRuntimeRelease{}, errors.New("unexpected ryugi-artifacts tarball source")
	}
	if _, err := ryugiRuntimeDigest(release.Dist.Integrity); err != nil {
		return ryugiRuntimeRelease{}, err
	}
	return ryugiRuntimeRelease{Version: release.Version, Integrity: release.Dist.Integrity, TarballURL: release.Dist.Tarball}, nil
}

func ryugiRuntimeDigest(integrity string) ([]byte, error) {
	encoded, ok := strings.CutPrefix(integrity, "sha512-")
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil || len(raw) != sha512.Size {
		return nil, errors.New("invalid ryugi-artifacts SHA-512 integrity")
	}
	return raw, nil
}

func ryugiBundleRuntimeVersion(bundleDir string) string {
	raw, err := os.ReadFile(filepath.Join(bundleDir, "kong", "runtime-version"))
	version := strings.TrimSpace(string(raw))
	if err != nil || !stableRyugiVersion.MatchString(version) {
		return ""
	}
	return version
}

func (m *ExtensionManager) pinLegacyRyugi(old ExtensionRecord) error {
	bundleDir := m.versionBundleDir(old.ID, old.CurrentVersion)
	if ryugiBundleRuntimeVersion(bundleDir) != "" {
		return nil
	}
	releases := filepath.Join(m.pluginDataDir(old.ID), "cache", "ryugi", "artifacts")
	var latest struct{ Version string }
	if data, err := os.ReadFile(filepath.Join(releases, "latest.json")); err == nil {
		_ = json.Unmarshal(data, &latest)
	}
	if !stableRyugiVersion.MatchString(latest.Version) {
		return nil // Older installs without a known runtime cannot roll back as a pair.
	}
	version := latest.Version
	source := filepath.Join(releases, version, "node_modules", "ryugi-artifacts")
	var pkg struct{ Name, Version string }
	raw, err := os.ReadFile(filepath.Join(source, "package.json"))
	if err != nil || json.Unmarshal(raw, &pkg) != nil || pkg.Name != "ryugi-artifacts" ||
		pkg.Version != version || !fileExists(filepath.Join(source, "dist", "cli.cjs")) {
		return nil
	}
	staged, err := os.MkdirTemp(filepath.Join(bundleDir, "kong"), "runtime-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	if err := os.CopyFS(staged, os.DirFS(source)); err != nil {
		return fmt.Errorf("preserve the previous Ryugi runtime: %w", err)
	}
	target := filepath.Join(bundleDir, "kong", "runtime")
	if err := os.Rename(staged, target); err != nil {
		return err
	}
	if err := pinRyugiRuntime(bundleDir, target, version); err != nil {
		_ = os.RemoveAll(target)
		return err
	}
	return atomicWriteFile(filepath.Join(bundleDir, "kong", "upstream-source"), []byte(old.SourceURL+"\n"), 0600)
}

// Materialize the exact npm package next to the upstream launcher. The launcher
// supports a sibling CLI for local development and bypasses npm when it exists.
func pinRyugiRuntime(bundleDir, runtimeDir, version string) error {
	if !fileExists(filepath.Join(runtimeDir, "dist", "cli.cjs")) {
		return errors.New("ryugi-artifacts package is missing its CLI")
	}
	launcherDir := filepath.Join(bundleDir, "skills", "artifacts", "app")
	if !fileExists(filepath.Join(launcherDir, "ryugi.cjs")) {
		return errors.New("Ryugi bundle is missing its upstream launcher")
	}
	link := filepath.Join(launcherDir, "cli.cjs")
	target, err := filepath.Rel(launcherDir, filepath.Join(runtimeDir, "dist", "cli.cjs"))
	if err != nil {
		return err
	}
	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		return errors.New("upstream Ryugi bundle already ships an embedded CLI")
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

func (m *ExtensionManager) prepareRyugiPair(ctx context.Context, mf ExtensionManifest, bundleDir, stageDir, nodeBin string, old *ExtensionRecord, in PluginInstallInput) (ExtensionManifest, string, bool, error) {
	if !fileExists(filepath.Join(bundleDir, ryugiNativeHookPath)) {
		for _, rel := range []string{"hooks/selection-context.cjs", "hooks/flush-artifacts.cjs", "skills/artifacts/app/cmd-comment-watch.cjs"} {
			if !fileExists(filepath.Join(bundleDir, filepath.FromSlash(rel))) {
				return mf, "", false, fmt.Errorf("Ryugi release is missing %s", rel)
			}
		}
	}
	release := in.ryugi.ryugiRuntime
	if release == nil {
		resolved, err := m.latestRyugiRuntime(ctx)
		if err != nil {
			return mf, "", false, err
		}
		release = &resolved
	}
	if old != nil && !in.AllowDowngrade && old.RuntimeVersion != "" {
		cmp, err := CompareExtensionVersions(release.Version, old.RuntimeVersion)
		if err != nil || cmp < 0 {
			return mf, "", false, fmt.Errorf("refusing Ryugi runtime downgrade from %s to %s", old.RuntimeVersion, release.Version)
		}
	}
	mf.Version += "+artifacts." + release.Version
	if old != nil && old.CurrentVersion == mf.Version && old.RuntimeVersion == release.Version {
		return mf, release.Version, true, nil
	}

	if err := m.stageRyugiRuntime(ctx, *release, bundleDir, stageDir); err != nil {
		return mf, "", false, err
	}
	if err := m.verifyRyugiPair(ctx, bundleDir, nodeBin, release.Version); err != nil {
		return mf, "", false, err
	}
	if err := writeRyugiPairManifest(bundleDir, mf); err != nil {
		return mf, "", false, err
	}
	return mf, release.Version, false, nil
}

func writeRyugiPairManifest(bundleDir string, mf ExtensionManifest) error {
	manifest, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(bundleDir, "plugin.json"), append(manifest, '\n'), 0644)
}

func (m *ExtensionManager) stageRyugiNativeHook(ctx context.Context, release ryugiRelease, bundleDir string) error {
	encoded, ok := strings.CutPrefix(release.HookSHA256, "sha256:")
	expected, err := hex.DecodeString(encoded)
	if release.HookURL == "" || !ok || err != nil || len(expected) != sha256.Size {
		return errors.New("verified Ryugi native hook is unavailable for this platform")
	}
	path := filepath.Join(bundleDir, ryugiNativeHookPath)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return errors.New("Ryugi release already contains a native hook at the installation path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	if err := m.downloadBoundedFile(ctx, release.HookURL, path, maxExtensionArchiveBytes); err != nil {
		return fmt.Errorf("download Ryugi native hook: %w", err)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if !slices.Equal(hash.Sum(nil), expected) {
		return errors.New("Ryugi native hook integrity check failed")
	}
	return file.Chmod(0755)
}

func (m *ExtensionManager) stageRyugiRuntime(ctx context.Context, release ryugiRuntimeRelease, bundleDir, stageDir string) error {
	if !stableRyugiVersion.MatchString(release.Version) {
		return errors.New("invalid ryugi-artifacts version")
	}
	expected, err := ryugiRuntimeDigest(release.Integrity)
	if err != nil {
		return err
	}
	path := filepath.Join(stageDir, "ryugi-artifacts.tgz")
	if err := m.downloadBoundedFile(ctx, release.TarballURL, path, maxExtensionArchiveBytes); err != nil {
		return fmt.Errorf("download ryugi-artifacts: %w", err)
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
		return errors.New("ryugi-artifacts tarball integrity check failed")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	runtimeDir := filepath.Join(bundleDir, "kong", "runtime")
	if err := extractTarGzSafe(file, runtimeDir, true); err != nil {
		return fmt.Errorf("extract ryugi-artifacts: %w", err)
	}
	var pkg struct{ Name, Version string }
	raw, err := os.ReadFile(filepath.Join(runtimeDir, "package.json"))
	if err != nil || json.Unmarshal(raw, &pkg) != nil || pkg.Name != "ryugi-artifacts" || pkg.Version != release.Version {
		return errors.New("ryugi-artifacts package metadata does not match the registry")
	}
	return pinRyugiRuntime(bundleDir, runtimeDir, release.Version)
}

type ryugiCLIResult struct {
	Schema  string
	Command string
	Outcome string
	Data    json.RawMessage
}

func (m *ExtensionManager) verifyRyugiPair(ctx context.Context, bundleDir, nodeBin, version string) error {
	// Use a short private path so the disposable hub's Unix socket fits on macOS.
	tempRoot, err := os.MkdirTemp("/tmp", "kong-ryugi-check-")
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
	if hook := filepath.Join(bundleDir, ryugiNativeHookPath); fileExists(hook) {
		cmd := exec.CommandContext(probeCtx, hook, "--version")
		hideCmdWindow(cmd)
		cmd.Dir, cmd.Env = tempRoot, env
		out, err := cmd.Output()
		if err != nil || !validRyugiNativeHookVersionOutput(string(out)) {
			return errors.New("Ryugi candidate could not start the expected native hook")
		}
		env = append(env, "RYUGI_HOOK_BIN="+hook)
	}
	launcher := filepath.Join(bundleDir, "skills", "artifacts", "app", "ryugi.cjs")
	run := func(commandCtx context.Context, command string, args ...string) (json.RawMessage, error) {
		cmd := exec.CommandContext(commandCtx, nodeBin, append([]string{launcher}, append(args, "--format", "json")...)...)
		hideCmdWindow(cmd)
		cmd.Dir = tempRoot
		cmd.Env = env
		raw, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("Ryugi candidate failed %s: %w", command, err)
		}
		var result ryugiCLIResult
		if err := json.Unmarshal(raw, &result); err != nil || result.Schema != "ryugi.cli/v1" || result.Command != command ||
			(result.Outcome != "success" && !(command == "start" && result.Outcome == "attention")) {
			return nil, fmt.Errorf("Ryugi candidate returned an incompatible %s response", command)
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
		return errors.New("Ryugi candidate does not support the pinned CLI version and review protocol")
	}

	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer stopCancel()
		_, _ = run(stopCtx, "stop", "stop")
	}()
	const artifact = "document/kong-update-check"
	docPath := filepath.Join(tempRoot, ".ryugi", "artifacts", "document", "kong-update-check", "doc.xml")
	if err := os.MkdirAll(filepath.Dir(docPath), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(docPath, []byte(`<doc><p id="kong-check">Kong runtime check</p></doc>`), 0600); err != nil {
		return err
	}
	// The active Hub can use any of Ryugi's default ports during candidate verification.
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
		return errors.New("Ryugi candidate did not start the pinned canvas server")
	}
	const probe = "Kong Ryugi runtime compatibility check"
	if _, err := run(probeCtx, "comment.add", "comment", "add", "--artifact", artifact, "--block", "kong-check", "--text", probe); err != nil {
		return err
	}
	data, err = run(probeCtx, "comment.list", "comment", "list", "--artifact", artifact, "--section", "threads", "--all", "--detail")
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), probe) {
		return errors.New("Ryugi candidate did not return the probe's review comment")
	}
	return nil
}

// validRyugiNativeHookVersionOutput checks that ryugi-hook runs and prints a valid release version.
// Upstream releases reuse unchanged ryugi-hook binaries from earlier tags, so the compiled-in
// binary version may lag behind the Ryugi bundle version even for an official paired release.
func validRyugiNativeHookVersionOutput(raw string) bool {
	hookVer, ok := strings.CutPrefix(strings.TrimSpace(raw), "ryugi-hook ")
	return ok && stableRyugiVersion.MatchString(hookVer)
}
