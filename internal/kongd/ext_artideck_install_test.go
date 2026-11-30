//go:build !ios && !android

package kongd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStageOfficialArtideckRelease(t *testing.T) {
	const version = "1.120.0"
	const skillPath = "skills/route/SKILL.md"
	const skillBody = "# route\n"
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	archive := artideckArchiveFixture(t, "Innei-artideck-fixture", map[string]string{
		".claude-plugin/plugin.json":       fmt.Sprintf(`{"version":%q}`, version),
		"LICENSE":                          "license fixture\n",
		skillPath:                          skillBody,
		"skills/artifacts/app/hook-bin.sh": "# native hook required\n",
	})
	hookName := "adeck-hook-" + runtime.GOOS + "-" + arch
	hookData := []byte("adeck-hook " + version)
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":    "v" + version,
			"tarball_url": server.URL + "/source.tar.gz",
			"assets": []map[string]string{{
				"name":                 hookName,
				"browser_download_url": server.URL + "/" + hookName,
				"digest":               fmt.Sprintf("sha256:%x", sha256.Sum256(hookData)),
			}},
		})
	})
	mux.HandleFunc("/source.tar.gz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) })
	mux.HandleFunc("/"+hookName, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(hookData) })
	t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", server.URL)
	manager := &ExtensionManager{httpClient: server.Client()}
	candidate, err := manager.resolveArtideckRelease(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	stageDir := t.TempDir()
	bundleDir := filepath.Join(stageDir, "bundle")
	manifest, _, err := manager.stageOfficialArtideckFromGitHub(t.Context(), candidate, stageDir, bundleDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := manifest.Skills.BootstrapSkill; got != skillPath {
		t.Fatalf("bootstrap skill = %q, want %q", got, skillPath)
	}
	if text := manager.buildBootstrapText(bundleDir, manifest); !strings.Contains(text, skillBody) {
		t.Fatalf("bootstrap text is missing the upstream skill: %q", text)
	}
	gotHook, err := os.ReadFile(filepath.Join(bundleDir, artideckNativeHookPath))
	if err != nil || !bytes.Equal(gotHook, hookData) {
		t.Fatalf("staged hook = %q, err = %v, want %q", gotHook, err, hookData)
	}
	if !validArtideckNativeHookVersionOutput(string(hookData)) {
		t.Fatalf("version probe rejected %q", hookData)
	}
}

func TestArtideckBootstrapRequiresRouteSkill(t *testing.T) {
	bundleDir := t.TempDir()
	manifest := buildArtideckOverlayManifest("1.116.0")
	manifest.Skills.BootstrapSkill = "skills/using-adeck/SKILL.md"
	oldSkill := filepath.Join(bundleDir, manifest.Skills.BootstrapSkill)
	if err := os.MkdirAll(filepath.Dir(oldSkill), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldSkill, []byte("# old bootstrap"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyArtideckOverlay(bundleDir, manifest.UpstreamVersion); err == nil || !strings.Contains(err.Error(), "bootstrap skill is missing") {
		t.Fatalf("bundle without route skill: %v", err)
	}
	if text := (&ExtensionManager{}).buildBootstrapText(bundleDir, manifest); text != "" {
		t.Fatalf("injected bootstrap from old manifest: %q", text)
	}
}

func TestStageArtideckRuntimePinsMatchingDaemon(t *testing.T) {
	const version = "1.119.0"
	archive := artideckArchiveFixture(t, "package", map[string]string{
		"package.json": `{"name":"artideck","version":"` + version + `","daemonSource":"fixture"}`,
		"dist/cli.cjs": "// CLI fixture\n",
	})
	sum := sha512.Sum512(archive)
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	daemonName := "adeck-daemon-" + runtime.GOOS + "-" + arch
	daemonData := []byte("matching daemon fixture\n")
	for _, valid := range []bool{true, false} {
		t.Run(fmt.Sprintf("valid=%t", valid), func(t *testing.T) {
			mux := http.NewServeMux()
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			digestData := daemonData
			if !valid {
				digestData = []byte("another daemon\n")
			}
			mux.HandleFunc("/releases/tags/v"+version, func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "v" + version, "tarball_url": server.URL + "/source.tar.gz",
					"assets": []map[string]string{{
						"name": daemonName, "browser_download_url": server.URL + "/" + daemonName,
						"digest": fmt.Sprintf("sha256:%x", sha256.Sum256(digestData)),
					}},
				})
			})
			mux.HandleFunc("/"+daemonName, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(daemonData) })
			mux.HandleFunc("/runtime.tgz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) })
			t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", server.URL)
			manager := &ExtensionManager{httpClient: server.Client()}
			stageDir := t.TempDir()
			bundleDir := filepath.Join(stageDir, "bundle")
			launcherDir := filepath.Join(bundleDir, "skills", "artifacts", "app")
			if err := os.MkdirAll(launcherDir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(launcherDir, "ryugi.cjs"), nil, 0644); err != nil {
				t.Fatal(err)
			}
			err := manager.stageArtideckRuntime(t.Context(), artideckRuntimeRelease{
				Version:   version,
				Integrity: "sha512-" + base64.StdEncoding.EncodeToString(sum[:]), TarballURL: server.URL + "/runtime.tgz",
			}, extInstallStageReq{
				stageDir: stageDir, unpackDir: bundleDir,
				artideck: pluginArtideckInstallCtx{artideckRelease: &artideckRelease{Version: "1.118.4"}},
			})
			if !valid {
				if err == nil || !strings.Contains(err.Error(), "integrity check failed") || artideckBundleRuntimeVersion(bundleDir) != "" {
					t.Fatalf("unverified daemon accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(artideckDaemonBin(bundleDir))
			if err != nil || !bytes.Equal(got, daemonData) || artideckBundleRuntimeVersion(bundleDir) != version {
				t.Fatalf("matching runtime was not pinned: daemon=%q, err=%v", got, err)
			}
		})
	}
}

func artideckArchiveFixture(t *testing.T, root string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzipWriter := gzip.NewWriter(&buf)
	tarWriter := tar.NewWriter(gzipWriter)
	for name, body := range files {
		if err := tarWriter.WriteHeader(&tar.Header{
			Name: root + "/" + name, Mode: 0644, Size: int64(len(body)), Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarWriter.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
