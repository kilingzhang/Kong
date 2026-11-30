//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
)

func TestCreationPolicyDisabledActions(t *testing.T) {
	methods := []string{
		"creation.open_session", "creation.source.setup", "creation.toolchain.setup",
		"creation.build", "creation.feature.toggle", "creation.version.save",
		"creation.version.rename", "creation.version.delete", "creation.version.checkout",
		"creation.version.stage_activate", "creation.feature.export_patch", "creation.migration.adapt",
	}
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			stateDir := t.TempDir()
			server := &Server{cfg: daemonctl.Config{StateDir: stateDir}}
			server.creation.buildRunning = true
			server.creation.install.sourceInstalling = true
			server.creation.install.toolchainInstalling = true
			for _, payload := range []json.RawMessage{
				json.RawMessage(`{"bundle_version":"untrusted","feature_id":"missing","version_id":"missing","name":"changed","force":true}`),
				json.RawMessage(`{`),
			} {
				result, apiErr := server.dispatchCreationMethod(context.Background(), kongproto.Principal{Transport: "internal"}, method, payload)
				if result != nil || apiErr == nil || apiErr.Code != kongproto.ErrCodeRefused || apiErr.Status != 403 || apiErr.Message != "Enable Creation Mode in Settings to use this session." {
					t.Fatalf("result = %s, error = %v", result, apiErr)
				}
			}
			if server.creation.loaded || server.creation.lastBroadcastJSON != "" || server.creation.buildStage != "" || server.creation.install.sourceStage != "" || server.creation.install.toolchainStage != "" {
				t.Fatal("disabled action changed creation runtime")
			}
			entries, err := os.ReadDir(stateDir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("disabled action changed state directory: %v, %v", entries, err)
			}
		})
	}
}

func TestCreationPolicyDisabledStatusReadOnly(t *testing.T) {
	stateDir := t.TempDir()
	toolchainDir := filepath.Join(stateDir, "toolchain")
	t.Setenv("KONG_CREATION_TOOLCHAIN_DIR", toolchainDir)
	for _, path := range []string{
		filepath.Join(toolchainDir, "go", "bin", "go"),
		filepath.Join(toolchainDir, "zig", "zig-aarch64-macos-0.14.1", "zig"),
		filepath.Join(workshopslot.RepoDir(stateDir), "go.mod"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	server := &Server{cfg: daemonctl.Config{StateDir: stateDir}}
	server.creation.loaded = true
	server.creation.bundle.BundleVersion = "original"
	server.creation.worktreeDirty = true
	before := creationPolicyFiles(t, stateDir)
	for _, payload := range []json.RawMessage{nil, json.RawMessage(`{}`), json.RawMessage(`{"bundle_version":"untrusted","archive_path":"missing"}`), json.RawMessage(`{`)} {
		result, apiErr := server.dispatchCreationMethod(context.Background(), kongproto.Principal{Transport: "internal"}, "creation.status", payload)
		if apiErr != nil {
			t.Fatal(apiErr)
		}
		var status kongproto.StatusSnapshot
		if err := json.Unmarshal(result, &status); err != nil {
			t.Fatal(err)
		}
		if status.BundleVersion != "original" || !status.RepoReady || !status.WorktreeDirty {
			t.Fatalf("unexpected status: %+v", status)
		}
	}
	if after := creationPolicyFiles(t, stateDir); !reflect.DeepEqual(before, after) {
		t.Fatalf("disabled status changed files: before %v, after %v", before, after)
	}
	if server.creation.lastBroadcastJSON != "" || server.creation.migratedKey != "" || server.creation.dirtyChecking {
		t.Fatal("disabled status broadcast, migrated, or started dirty checking")
	}
	_, apiErr := server.dispatchCreationMethod(context.Background(), kongproto.Principal{Transport: "tcp"}, "creation.status", json.RawMessage(`{"bundle_version":"untrusted"}`))
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeRefused || apiErr.Status != 403 {
		t.Fatalf("remote metadata update error = %v", apiErr)
	}
	if _, apiErr := server.dispatchCreationMethod(context.Background(), kongproto.Principal{Transport: "tcp"}, "creation.status", nil); apiErr != nil {
		t.Fatal(apiErr)
	}
}

func creationPolicyFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		files[path] = "directory"
		if !entry.IsDir() {
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files[path] = string(content)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

func TestCreationPolicyPersistedAndLiveConfig(t *testing.T) {
	stateDir := t.TempDir()
	database, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if database != nil {
			_ = database.Close()
		}
	})
	server := &Server{cfg: daemonctl.Config{StateDir: stateDir}, db: database, settings: defaultServerSettings()}
	if server.creationModeEnabled() {
		t.Fatal("Creation Mode enabled by default")
	}
	for _, enabled := range []bool{true, false, true} {
		server.docs.configMu.Lock()
		config := server.loadNodeConfigLocked()
		server.docs.configMu.Unlock()
		config.CreationModeEnabled = enabled
		if _, apiErr := server.updateNodeConfig(context.Background(), config); apiErr != nil {
			t.Fatal(apiErr)
		}
		if server.creationModeEnabled() != enabled || (server.requireCreationMode() == nil) != enabled {
			t.Fatalf("live policy did not follow config %v", enabled)
		}
		if enabled {
			_, apiErr := server.dispatchCreationMethod(context.Background(), kongproto.Principal{Transport: "internal"}, "creation.open_session", nil)
			if apiErr == nil || apiErr.Code != kongproto.ErrCodeInternal {
				t.Fatalf("enabled action did not reach unavailable fake service: %v", apiErr)
			}
		}
		if err := database.Close(); err != nil {
			t.Fatal(err)
		}
		database, err = kongdb.OpenStateDir(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		server = &Server{cfg: daemonctl.Config{StateDir: stateDir}, db: database, settings: defaultServerSettings()}
		if server.creationModeEnabled() != enabled {
			t.Fatalf("restart policy did not load persisted config %v", enabled)
		}
	}
}

func TestCreationPolicyUsesCachedConfig(t *testing.T) {
	database, err := kongdb.OpenStateDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	server := &Server{db: database}
	if server.creationModeEnabled() {
		t.Fatal("Creation Mode enabled by default")
	}
	config := kongproto.DefaultNodeConfig(defaultServerSettings())
	config.CreationModeEnabled = true
	if err := database.PutConfigJSON(nodeConfigKey, 1, "test", 0, config); err != nil {
		t.Fatal(err)
	}
	if server.creationModeEnabled() {
		t.Fatal("policy bypassed cached config and reread the database")
	}
	restarted := &Server{db: database}
	if !restarted.creationModeEnabled() {
		t.Fatal("fresh server did not load persisted config")
	}
}

func TestCreationPolicyServiceReadsAuthoritativeNode(t *testing.T) {
	server := &Server{}
	options := server.buildAgentServiceOptions(nil, daemonctl.Config{StateDir: t.TempDir()}, "", nil)
	if options.CreationModeEnabled == nil || options.CreationModeEnabled() {
		t.Fatal("agent service must default to disabled")
	}
	for _, enabled := range []bool{true, false} {
		server.docs.configMu.Lock()
		config := server.loadNodeConfigLocked()
		config.CreationModeEnabled = enabled
		err := server.saveNodeConfigLocked(config)
		server.docs.configMu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if options.CreationModeEnabled() != enabled {
			t.Fatalf("agent service did not read live authoritative value %v", enabled)
		}
	}
	apiErr := mapAgentError(agentsvc.ErrCreationModeDisabled)
	if apiErr.Code != kongproto.ErrCodeRefused || apiErr.Status != 403 || apiErr.Message != agentsvc.ErrCreationModeDisabled.Error() {
		t.Fatalf("unexpected session policy RPC error: %v", apiErr)
	}
}
