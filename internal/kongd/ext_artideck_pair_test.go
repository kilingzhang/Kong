//go:build !ios && !android

package kongd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestArtideckAtomicUpgradeAndIntegrityFailureRecovery(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node.js")
	}
	upstream := buildMockUpstreamArtideckTarball(t, "1.105.3")
	nativeUpstream := buildMockUpstreamArtideckTarball(t, "1.105.5", true)
	hook := []byte("#!/bin/sh\nprintf 'ryugi-hook 1.105.5\\n'\n")
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	hookName := "ryugi-hook-" + runtime.GOOS + "-" + arch
	packages := map[string][]byte{
		"1.105.2": buildArtideckRuntimeFixture(t, "1.105.2"),
		"1.105.4": buildArtideckRuntimeFixture(t, "1.105.4"),
		"1.105.5": buildArtideckRuntimeFixture(t, "1.105.5"),
	}
	var runtimeVersion atomic.Value
	runtimeVersion.Store("1.105.2")
	var corruptDownload atomic.Bool
	var native atomic.Bool
	var corruptHook atomic.Bool
	var registry *httptest.Server
	registry = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			if native.Load() {
				fmt.Fprintf(w, `{"tag_name":"v1.105.5","tarball_url":%q,"assets":[{"name":%q,"browser_download_url":%q,"digest":"sha256:%x"}]}`,
					registry.URL+"/native-source", hookName, registry.URL+"/hook", sha256.Sum256(hook))
				return
			}
			fmt.Fprintf(w, `{"tag_name":"v1.105.3","tarball_url":%q}`, registry.URL+"/source")
		case "/source":
			_, _ = w.Write(upstream)
		case "/native-source":
			_, _ = w.Write(nativeUpstream)
		case "/hook":
			_, _ = w.Write(hook)
			if corruptHook.Load() {
				_, _ = fmt.Fprint(w, "!")
			}
		case "/artideck/latest":
			version := runtimeVersion.Load().(string)
			fmt.Fprintf(w, `{"name":"artideck","version":%q,"dist":{"tarball":%q,"integrity":%q}}`,
				version, registry.URL+"/runtime/"+version, artideckFixtureIntegrity(packages[version]))
		default:
			data := packages[strings.TrimPrefix(r.URL.Path, "/runtime/")]
			if data == nil {
				http.NotFound(w, r)
				return
			}
			if corruptDownload.Load() {
				data = append(append([]byte(nil), data...), '!')
			}
			_, _ = w.Write(data)
		}
	}))
	t.Cleanup(registry.Close)
	t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", registry.URL)
	t.Setenv("KONG_ARTIDECK_NPM_REGISTRY_URL", registry.URL)
	t.Setenv("KONG_ARTIDECK_BUNDLE_URL", "")
	manager, err := NewExtensionManager(ExtensionManagerOptions{Config: daemonctl.Config{StateDir: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	install := kongrpc.PluginInstallInput{ID: "artideck", AutoGrant: true}
	assertVersion := func(want string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(manager.cfg.StateDir, "bin", "artideck"), "--version", "--format", "json")
		cmd.Dir = t.TempDir()
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("run active Artideck: %v\n%s", err, raw)
		}
		var envelope struct {
			Data struct{ Version string }
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Fatalf("invalid version response: %v\n%s", err, raw)
		}
		if got := envelope.Data.Version; got != want {
			t.Fatalf("active CLI version = %q, want %q", got, want)
		}
	}
	if _, err := manager.Install(ctx, install); err != nil {
		t.Fatal(err)
	}
	assertVersion("1.105.2")

	runtimeVersion.Store("1.105.4")
	corruptDownload.Store(true)
	if _, err := manager.Install(ctx, install); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("expected integrity failure, got %v", err)
	}
	assertVersion("1.105.2")
	corruptDownload.Store(false)
	if _, err := manager.Install(ctx, install); err != nil {
		t.Fatal(err)
	}
	assertVersion("1.105.4")
	stopped, err := os.ReadFile(filepath.Join(manager.pluginDataDir("artideck"), "test-stopped-version"))
	if err != nil || string(stopped) != "1.105.2" {
		t.Fatalf("previous runtime was not stopped before activation: %q, %v", stopped, err)
	}

	runtimeVersion.Store("1.105.5")
	native.Store(true)
	corruptHook.Store(true)
	if _, err := manager.Install(ctx, install); err == nil || !strings.Contains(err.Error(), "hook integrity") {
		t.Fatalf("expected native hook integrity failure, got %v", err)
	}
	assertVersion("1.105.4")
	corruptHook.Store(false)
	if _, err := manager.Install(ctx, install); err != nil {
		t.Fatal(err)
	}
	assertVersion("1.105.5")
	hookPath := filepath.Join(manager.currentBundleDir("artideck"), artideckNativeHookPath)
	if !fileExists(hookPath) {
		t.Fatal("the active version is missing the native hook")
	}
}

func TestArtideckReusedNativeHookVersion(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node.js")
	}
	upstream := buildMockUpstreamArtideckTarball(t, "1.108.5", true)
	runtimePkg := buildArtideckRuntimeFixture(t, "1.108.5")
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	hookName := "ryugi-hook-" + runtime.GOOS + "-" + arch

	// Upstream hook.yml reuses unchanged ryugi-hook binaries from earlier tags, so
	// v1.108.5 ships a binary whose --version still reports 1.108.2.
	var hookBody atomic.Value
	hookBody.Store([]byte("#!/bin/sh\nprintf 'ryugi-hook 1.108.2\\n'\n"))

	var registry *httptest.Server
	registry = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			hook := hookBody.Load().([]byte)
			fmt.Fprintf(w, `{"tag_name":"v1.108.5","tarball_url":%q,"assets":[{"name":%q,"browser_download_url":%q,"digest":"sha256:%x"}]}`,
				registry.URL+"/source", hookName, registry.URL+"/hook", sha256.Sum256(hook))
		case "/source":
			_, _ = w.Write(upstream)
		case "/hook":
			_, _ = w.Write(hookBody.Load().([]byte))
		case "/artideck/latest":
			fmt.Fprintf(w, `{"name":"artideck","version":"1.108.5","dist":{"tarball":%q,"integrity":%q}}`,
				registry.URL+"/runtime/1.108.5", artideckFixtureIntegrity(runtimePkg))
		case "/runtime/1.108.5":
			_, _ = w.Write(runtimePkg)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(registry.Close)
	t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", registry.URL)
	t.Setenv("KONG_ARTIDECK_NPM_REGISTRY_URL", registry.URL)
	t.Setenv("KONG_ARTIDECK_BUNDLE_URL", "")

	ctx := context.Background()
	install := kongrpc.PluginInstallInput{ID: "artideck", AutoGrant: true}

	for _, bad := range []struct {
		name   string
		script string
	}{
		{name: "wrong binary output", script: "#!/bin/sh\nprintf 'other-tool 1.108.2\\n'\n"},
		{name: "invalid version", script: "#!/bin/sh\nprintf 'ryugi-hook not-a-version\\n'\n"},
		{name: "non-zero exit", script: "#!/bin/sh\nexit 1\n"},
	} {
		t.Run(bad.name, func(t *testing.T) {
			hookBody.Store([]byte(bad.script))
			manager, err := NewExtensionManager(ExtensionManagerOptions{Config: daemonctl.Config{StateDir: t.TempDir()}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = manager.Install(ctx, install)
			if err == nil || !strings.Contains(err.Error(), "native hook") {
				t.Fatalf("expected native hook failure for %s, got %v", bad.name, err)
			}
		})
	}

	hookBody.Store([]byte("#!/bin/sh\nprintf 'ryugi-hook 1.108.2\\n'\n"))
	manager, err := NewExtensionManager(ExtensionManagerOptions{Config: daemonctl.Config{StateDir: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := manager.Install(ctx, install)
	if err != nil {
		t.Fatalf("install with reused native hook failed: %v", err)
	}
	if out.Extension.Record.UpstreamVersion != "1.108.5" || out.Extension.RuntimeVersion != "1.108.5" {
		t.Fatalf("unexpected versions: upstream=%q runtime=%q", out.Extension.Record.UpstreamVersion, out.Extension.RuntimeVersion)
	}
}

func artideckFixtureIntegrity(data []byte) string {
	digest := sha512.Sum512(data)
	return "sha512-" + base64.StdEncoding.EncodeToString(digest[:])
}

func buildArtideckRuntimeFixture(t *testing.T, version string) []byte {
	t.Helper()
	return buildArtideckRuntimeFixtureNamed(t, "artideck", version)
}

func buildArtideckRuntimeFixtureNamed(t *testing.T, pkgName, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzipWriter := gzip.NewWriter(&buf)
	writer := tar.NewWriter(gzipWriter)
	files := map[string]string{
		"package.json": fmt.Sprintf(`{"name":%q,"version":%q}`, pkgName, version),
		"dist/cli.cjs": fmt.Sprintf(`
const args = process.argv.slice(2);
const fs = require("node:fs");
const path = require("node:path");
const version = %q;
const command = args.includes("--version") ? "version" : args[0] === "comment" ? "comment." + args[1] : args[0];
if (command === "comment.add") fs.writeFileSync("probe-comment.txt", args[args.indexOf("--text") + 1]);
if (command === "stop" && process.env.KONG_EXT_DATA_DIR) {
  fs.writeFileSync(path.join(process.env.KONG_EXT_DATA_DIR, "test-stopped-version"), version);
}
const data = {
  version: {version, capabilities:["reviewBundlesV1"]},
  start: {cliVersion: version, serverVersion: version, status: "running"},
  "comment.add": {},
  "comment.list": command === "comment.list" ? {text: fs.readFileSync("probe-comment.txt", "utf8")} : null,
  stop: {}
}[command];
if (!data) process.exit(1);
console.log(JSON.stringify({schema:"ryugi.cli/v1",command,outcome:"success",data}));
`, version),
	}
	for name, content := range files {
		if err := writer.WriteHeader(&tar.Header{Name: "package/" + name, Mode: 0644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func artideckJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestResolveArtideckReleaseOfficialRepoRename(t *testing.T) {
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	hookName := "ryugi-hook-" + runtime.GOOS + "-" + arch
	const ver = "1.114.0"
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	tests := []struct {
		name       string
		apiBase    string
		wantReqURL string
		tarballURL string
		hookURL    string
		wantErr    string
	}{
		{
			name:       "default artideck repo",
			apiBase:    "",
			wantReqURL: "https://api.github.com/repos/Innei/artideck/releases/latest",
			tarballURL: "https://api.github.com/repos/Innei/artideck/tarball/v" + ver,
			hookURL:    "https://github.com/Innei/artideck/releases/download/v" + ver + "/" + hookName,
		},
		{
			name:       "legacy api base redirecting to artideck",
			apiBase:    "https://api.github.com/repos/Innei/ryugi",
			wantReqURL: "https://api.github.com/repos/Innei/ryugi/releases/latest",
			tarballURL: "https://api.github.com/repos/Innei/artideck/tarball/v" + ver,
			hookURL:    "https://github.com/Innei/artideck/releases/download/v" + ver + "/" + hookName,
		},
		{
			name:       "legacy api base with legacy tarball and hook urls",
			apiBase:    "https://api.github.com/repos/Innei/ryugi",
			wantReqURL: "https://api.github.com/repos/Innei/ryugi/releases/latest",
			tarballURL: "https://api.github.com/repos/Innei/ryugi/tarball/v" + ver,
			hookURL:    "https://github.com/Innei/ryugi/releases/download/v" + ver + "/" + hookName,
		},
		{
			name:       "spoofed tarball url",
			apiBase:    "",
			wantReqURL: "https://api.github.com/repos/Innei/artideck/releases/latest",
			tarballURL: "https://api.github.com/repos/evil/artideck/tarball/v" + ver,
			hookURL:    "https://github.com/Innei/artideck/releases/download/v" + ver + "/" + hookName,
			wantErr:    "unexpected Artideck tarball source",
		},
		{
			name:       "spoofed hook url",
			apiBase:    "",
			wantReqURL: "https://api.github.com/repos/Innei/artideck/releases/latest",
			tarballURL: "https://api.github.com/repos/Innei/artideck/tarball/v" + ver,
			hookURL:    "https://github.com/evil/artideck/releases/download/v" + ver + "/" + hookName,
			wantErr:    "unexpected Artideck hook source",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", tc.apiBase)
			var seenURL string
			m := &ExtensionManager{
				httpClient: &http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						seenURL = req.URL.String()
						payload := fmt.Sprintf(`{"tag_name":"v%s","tarball_url":%q,"assets":[{"name":%q,"browser_download_url":%q,"digest":%q}]}`,
							ver, tc.tarballURL, hookName, tc.hookURL, digest)
						return artideckJSONResponse(http.StatusOK, payload), nil
					}),
				},
			}
			rel, err := m.resolveArtideckRelease(context.Background(), "")
			if seenURL != tc.wantReqURL {
				t.Fatalf("requested URL = %q, want %q", seenURL, tc.wantReqURL)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("resolveArtideckRelease error = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveArtideckRelease unexpected error: %v", err)
			}
			if rel.Version != ver || rel.TarballURL != tc.tarballURL || rel.HookURL != tc.hookURL {
				t.Fatalf("unexpected release = %+v", rel)
			}
		})
	}
}

func TestLatestArtideckRuntimeAndFallback(t *testing.T) {
	integrity := artideckFixtureIntegrity([]byte("dummy"))

	t.Run("prefers artideck package", func(t *testing.T) {
		t.Setenv("KONG_ARTIDECK_NPM_REGISTRY_URL", "")
		var paths []string
		m := &ExtensionManager{
			httpClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					paths = append(paths, req.URL.String())
					return artideckJSONResponse(http.StatusOK, fmt.Sprintf(
						`{"name":"artideck","version":"1.114.0","dist":{"tarball":"https://registry.npmjs.org/artideck/-/artideck-1.114.0.tgz","integrity":%q}}`,
						integrity)), nil
				}),
			},
		}
		rel, err := m.latestArtideckRuntime(context.Background())
		if err != nil {
			t.Fatalf("latestArtideckRuntime error: %v", err)
		}
		if rel.PackageName != "artideck" || rel.Version != "1.114.0" {
			t.Fatalf("unexpected runtime release: %+v", rel)
		}
		if len(paths) != 1 || paths[0] != "https://registry.npmjs.org/artideck/latest" {
			t.Fatalf("unexpected registry requests: %v", paths)
		}
	})

	t.Run("falls back to ryugi-artifacts on 404", func(t *testing.T) {
		t.Setenv("KONG_ARTIDECK_NPM_REGISTRY_URL", "")
		var paths []string
		m := &ExtensionManager{
			httpClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					paths = append(paths, req.URL.Path)
					switch req.URL.Path {
					case "/artideck/latest":
						return artideckJSONResponse(http.StatusNotFound, `{"error":"Not found"}`), nil
					case "/ryugi-artifacts/latest":
						return artideckJSONResponse(http.StatusOK, fmt.Sprintf(
							`{"name":"ryugi-artifacts","version":"1.114.0","dist":{"tarball":"https://registry.npmjs.org/ryugi-artifacts/-/ryugi-artifacts-1.114.0.tgz","integrity":%q}}`,
							integrity)), nil
					default:
						return artideckJSONResponse(http.StatusNotFound, `{}`), nil
					}
				}),
			},
		}
		rel, err := m.latestArtideckRuntime(context.Background())
		if err != nil {
			t.Fatalf("latestArtideckRuntime fallback error: %v", err)
		}
		if rel.PackageName != "ryugi-artifacts" || rel.Version != "1.114.0" {
			t.Fatalf("unexpected fallback runtime release: %+v", rel)
		}
		if len(paths) != 2 || paths[0] != "/artideck/latest" || paths[1] != "/ryugi-artifacts/latest" {
			t.Fatalf("unexpected registry request sequence: %v", paths)
		}
	})

	t.Run("rejects spoofed artideck tarball url", func(t *testing.T) {
		t.Setenv("KONG_ARTIDECK_NPM_REGISTRY_URL", "")
		m := &ExtensionManager{
			httpClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					return artideckJSONResponse(http.StatusOK, fmt.Sprintf(
						`{"name":"artideck","version":"1.114.0","dist":{"tarball":"https://evil.example/artideck-1.114.0.tgz","integrity":%q}}`,
						integrity)), nil
				}),
			},
		}
		if _, err := m.latestArtideckRuntime(context.Background()); err == nil || !strings.Contains(err.Error(), "unexpected artideck tarball source") {
			t.Fatalf("expected unexpected artideck tarball source error, got %v", err)
		}
	})
}

func TestStageArtideckRuntimePackageNameValidation(t *testing.T) {
	goodPkg := buildArtideckRuntimeFixtureNamed(t, "artideck", "1.114.0")
	badPkg := buildArtideckRuntimeFixtureNamed(t, "other-pkg", "1.114.0")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/artideck.tgz":
			_, _ = w.Write(goodPkg)
		case "/other.tgz":
			_, _ = w.Write(badPkg)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	m := &ExtensionManager{httpClient: srv.Client()}

	bundleDir := t.TempDir()
	launcherDir := filepath.Join(bundleDir, "skills", "artifacts", "app")
	if err := os.MkdirAll(launcherDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(launcherDir, "ryugi.cjs"), []byte("// launcher\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "kong"), 0755); err != nil {
		t.Fatal(err)
	}
	err := m.stageArtideckRuntime(context.Background(), artideckRuntimeRelease{
		PackageName: "artideck",
		Version:     "1.114.0",
		Integrity:   artideckFixtureIntegrity(goodPkg),
		TarballURL:  srv.URL + "/artideck.tgz",
	}, bundleDir, t.TempDir())
	if err != nil {
		t.Fatalf("stageArtideckRuntime artideck failed: %v", err)
	}
	if !fileExists(filepath.Join(bundleDir, "kong", "runtime", "package.json")) || !fileExists(filepath.Join(launcherDir, "cli.cjs")) {
		t.Fatal("expected artideck runtime and cli.cjs symlink to be materialized")
	}

	badBundle := t.TempDir()
	badLauncher := filepath.Join(badBundle, "skills", "artifacts", "app")
	if err := os.MkdirAll(badLauncher, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badLauncher, "ryugi.cjs"), []byte("// launcher\n"), 0644); err != nil {
		t.Fatal(err)
	}
	err = m.stageArtideckRuntime(context.Background(), artideckRuntimeRelease{
		PackageName: "artideck",
		Version:     "1.114.0",
		Integrity:   artideckFixtureIntegrity(badPkg),
		TarballURL:  srv.URL + "/other.tgz",
	}, badBundle, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "metadata does not match") {
		t.Fatalf("expected package metadata mismatch error, got %v", err)
	}
}
