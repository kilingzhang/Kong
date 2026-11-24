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

func TestRyugiRuntimeTravelsWithRollback(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node.js")
	}
	upstream := buildMockUpstreamRyugiTarball(t, "1.105.3")
	nativeUpstream := buildMockUpstreamRyugiTarball(t, "1.105.5", true)
	hook := []byte("#!/bin/sh\nprintf 'ryugi-hook 1.105.5\\n'\n")
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	hookName := "ryugi-hook-" + runtime.GOOS + "-" + arch
	packages := map[string][]byte{
		"1.105.2": buildRyugiRuntimeFixture(t, "1.105.2"),
		"1.105.4": buildRyugiRuntimeFixture(t, "1.105.4"),
		"1.105.5": buildRyugiRuntimeFixture(t, "1.105.5"),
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
		case "/ryugi-artifacts/latest":
			version := runtimeVersion.Load().(string)
			fmt.Fprintf(w, `{"name":"ryugi-artifacts","version":%q,"dist":{"tarball":%q,"integrity":%q}}`,
				version, registry.URL+"/runtime/"+version, ryugiFixtureIntegrity(packages[version]))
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
	t.Setenv("KONG_RYUGI_UPSTREAM_API_URL", registry.URL)
	t.Setenv("KONG_RYUGI_NPM_REGISTRY_URL", registry.URL)
	t.Setenv("KONG_RYUGI_BUNDLE_URL", "")
	manager, err := NewExtensionManager(ExtensionManagerOptions{Config: Config{StateDir: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	install := PluginInstallInput{ID: "ryugi", AutoGrant: true}
	assertVersion := func(want string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(manager.cfg.StateDir, "bin", "ryugi"), "--version", "--format", "json")
		cmd.Dir = t.TempDir()
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("run active Ryugi: %v\n%s", err, raw)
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
	stopped, err := os.ReadFile(filepath.Join(manager.pluginDataDir("ryugi"), "test-stopped-version"))
	if err != nil || string(stopped) != "1.105.2" {
		t.Fatalf("previous runtime was not stopped before activation: %q, %v", stopped, err)
	}

	if _, err := manager.Rollback(ctx, "ryugi"); err != nil {
		t.Fatal(err)
	}
	assertVersion("1.105.2")
	runtimeVersion.Store("1.105.5")
	native.Store(true)
	corruptHook.Store(true)
	if _, err := manager.Install(ctx, install); err == nil || !strings.Contains(err.Error(), "hook integrity") {
		t.Fatalf("expected native hook integrity failure, got %v", err)
	}
	assertVersion("1.105.2")
	corruptHook.Store(false)
	if _, err := manager.Install(ctx, install); err != nil {
		t.Fatal(err)
	}
	assertVersion("1.105.5")
	hookPath := filepath.Join(manager.currentBundleDir("ryugi"), ryugiNativeHookPath)
	if !fileExists(hookPath) {
		t.Fatal("the active version is missing the native hook")
	}

	registry.Close()
	if _, err := manager.Rollback(ctx, "ryugi"); err != nil {
		t.Fatal(err)
	}
	assertVersion("1.105.2")
	if fileExists(hookPath) {
		t.Fatal("offline rollback retained the new native hook instead of restoring the previous group")
	}
}

func ryugiFixtureIntegrity(data []byte) string {
	digest := sha512.Sum512(data)
	return "sha512-" + base64.StdEncoding.EncodeToString(digest[:])
}

func buildRyugiRuntimeFixture(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzipWriter := gzip.NewWriter(&buf)
	writer := tar.NewWriter(gzipWriter)
	files := map[string]string{
		"package.json": fmt.Sprintf(`{"name":"ryugi-artifacts","version":%q}`, version),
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
