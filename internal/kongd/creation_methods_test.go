package kongd

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/creation"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/workshopslot"
)

func writeMiniRepoFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCreationMethodsOpenToggleExportAndUpgradeMigration(t *testing.T) {
	tmp, err := os.MkdirTemp("", "kong-creation-rpc-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })

	stateDir := filepath.Join(tmp, "state")
	srcV1 := filepath.Join(tmp, "src-v1")
	srcV2 := filepath.Join(tmp, "src-v2")
	arcV1 := filepath.Join(tmp, "v1.tar.zst")
	arcV2 := filepath.Join(tmp, "v2.tar.zst")

	writeMiniRepoFiles(t, srcV1, map[string]string{
		"go.mod": "module kong\n\ngo 1.27.3\n",
		"ui.go":  "package main\n\nconst appLabel = \"Kong\"\nconst extra = \"old\"\n",
		"cfg.go": "package main\n\nconst a = 1\nconst b = 2\nconst c = 3\n",
	})
	sha1, err := creation.PackSourceTarZst(srcV1, arcV1)
	if err != nil {
		t.Fatal(err)
	}

	writeMiniRepoFiles(t, srcV2, map[string]string{
		"go.mod": "module kong\n\ngo 1.27.3\n",
		"ui.go":  "package main\n\nconst appLabel = \"Kong Pro\"\nconst extra = \"old\"\n",
		"cfg.go": "package main\n\nconst a = 10\nconst b = 2\nconst c = 3\n",
	})
	sha2, err := creation.PackSourceTarZst(srcV2, arcV2)
	if err != nil {
		t.Fatal(err)
	}

	tr := &stubCodexTransport{}

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir: stateDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cfg.SocketPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		evMu       sync.Mutex
		selfEvents []kongproto.StatusSnapshot
	)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "creation-test",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "creation_changed" {
				var snap kongproto.StatusSnapshot
				if json.Unmarshal(ev.Data, &snap) == nil {
					evMu.Lock()
					selfEvents = append(selfEvents, snap)
					evMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close(context.Background())

	// 1. Initial creation.status with v1 bundle info -> repo not yet unpacked.
	var st kongproto.StatusSnapshot
	if _, err := c.Call(ctx, "creation.status", map[string]any{
		"active_slot":       "factory",
		"core_build_id":     "factory",
		"archive_path":      arcV1,
		"bundle_version":    "1.0.0",
		"bundle_src_sha256": sha1,
	}, &st); err != nil {
		t.Fatalf("creation.status: %v", err)
	}
	if st.ActiveSlot != "factory" || st.RepoReady {
		t.Fatalf("expected factory & RepoReady=false before open_session, got %+v", st)
	}

	// 2. creation.open_session unpacks src.tar.zst and creates isolated creation session.
	var openRes struct {
		Project agentproto.Project       `json:"project"`
		Session agentproto.Session       `json:"session"`
		Status  kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.open_session", map[string]any{}, &openRes); err != nil {
		t.Fatalf("creation.open_session: %v", err)
	}
	if !openRes.Project.IsCreation() || openRes.Project.Name != agentproto.CreationProjectName || !openRes.Session.IsCreation() || !openRes.Status.RepoReady {
		t.Fatalf("unexpected open_session response: %+v", openRes)
	}

	// 3. Record a clean feature (cfg.go bottom line) + a conflicting feature (ui.go top line).
	_ = os.WriteFile(filepath.Join(workshopslot.RepoDir(stateDir), "cfg.go"),
		[]byte("package main\n\nconst a = 1\nconst b = 2\nconst c = 99\n"), 0o644)
	fClean, err := creation.RecordFeatureFromWorktree(stateDir, creation.RecordFeatureRequest{
		Title:   "Update c",
		Receipt: &kongproto.GateReceipt{V: 1, BuildID: "b1", BaseVersion: "1.0.0"},
	})
	if err != nil || fClean == nil {
		t.Fatalf("record fClean: %v", err)
	}

	_ = os.WriteFile(filepath.Join(workshopslot.RepoDir(stateDir), "ui.go"),
		[]byte("package main\n\nconst appLabel = \"Kong Custom\"\nconst extra = \"old\"\n"), 0o644)
	fConf, err := creation.RecordFeatureFromWorktree(stateDir, creation.RecordFeatureRequest{
		Title:         "Custom Label",
		PromptSummary: "Rename Kong inside " + stateDir,
		Receipt:       &kongproto.GateReceipt{V: 1, BuildID: "b2", BaseVersion: "1.0.0"},
	})
	if err != nil || fConf == nil {
		t.Fatalf("record fConf: %v", err)
	}

	// 4. Toggle fConf off & back on via RPC + export sanitized contribution patch.
	var toggleRes struct {
		Feature     kongproto.FeaturePatch   `json:"feature"`
		AllDisabled bool                     `json:"all_disabled"`
		Status      kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.feature.toggle", map[string]any{"feature_id": fConf.ID, "enabled": false}, &toggleRes); err != nil {
		t.Fatalf("toggle off: %v", err)
	}
	if toggleRes.Feature.Enabled || toggleRes.AllDisabled {
		t.Fatalf("unexpected toggle off state: %+v", toggleRes)
	}
	if _, err := c.Call(ctx, "creation.feature.toggle", map[string]any{"feature_id": fConf.ID, "enabled": true}, &toggleRes); err != nil {
		t.Fatalf("toggle on: %v", err)
	}

	var expRes kongproto.ExportResult
	if _, err := c.Call(ctx, "creation.feature.export_patch", map[string]any{"feature_id": fConf.ID}, &expRes); err != nil {
		t.Fatalf("export_patch: %v", err)
	}
	if strings.Contains(expRes.DiffText, stateDir) || !strings.Contains(expRes.DiffText, "<KONG_STATE_DIR>") {
		t.Fatalf("expected sanitized diff, got:\n%s", expRes.DiffText)
	}

	// 5. Simulate official upgrade (v1 -> v2) via creation.status.
	var upgSt kongproto.StatusSnapshot
	if _, err := c.Call(ctx, "creation.status", map[string]any{
		"active_slot":             "factory",
		"archive_path":            arcV2,
		"bundle_version":          "2.0.0",
		"bundle_src_sha256":       sha2,
		"upgraded_from_slot":      "slot-a",
		"upgrade_fallback_reason": "official_upgrade:1.0.0->2.0.0",
	}, &upgSt); err != nil {
		t.Fatalf("creation.status upgrade: %v", err)
	}
	if upgSt.BaselineVersion != "2.0.0" || upgSt.NeedsAdaptationCount != 1 {
		t.Fatalf("expected baseline 2.0.0 with 1 conflict, got %+v", upgSt)
	}

	// 6. Call creation.migration.adapt -> returns AI adaptation prompt + session.
	var adaptRes struct {
		Session agentproto.Session `json:"session"`
		Prompt  string             `json:"prompt"`
	}
	if _, err := c.Call(ctx, "creation.migration.adapt", map[string]any{"feature_id": fConf.ID}, &adaptRes); err != nil {
		t.Fatalf("creation.migration.adapt: %v", err)
	}
	if adaptRes.Session.ID != openRes.Session.ID || !strings.Contains(adaptRes.Prompt, "Custom Label") || !strings.Contains(adaptRes.Prompt, "ui.go") {
		t.Fatalf("unexpected migration.adapt response: %+v", adaptRes)
	}

	// 7. Verify "creation_changed" broadcast arrived at connected WS client.
	evMu.Lock()
	evCount := len(selfEvents)
	evMu.Unlock()
	if evCount == 0 {
		t.Fatalf("expected at least one creation_changed WS event")
	}
}

func TestCreationBundleInfoReanchorsMovedBundleAndOpenSessionBootstrapsDirectly(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	srcDir := filepath.Join(tmp, "src")
	arcPath := filepath.Join(tmp, "moved.tar.zst")
	writeMiniRepoFiles(t, srcDir, map[string]string{
		"go.mod":  "module kong\n\ngo 1.27.3\n",
		"main.go": "package main\nfunc main() {}\n",
	})
	sha, err := creation.PackSourceTarZst(srcDir, arcPath)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}

	// Simulate app previously running in ~/Downloads/Kong.app and later moved to /Applications/Kong.app.
	// When no embedded Resources/src.tar.zst exists on disk, ArchivePath remains empty while HelpersDir re-anchors.
	downloadsContents := filepath.Join(tmp, "Downloads", "Kong.app", "Contents")
	appsContents := filepath.Join(tmp, "Applications", "Kong.app", "Contents")
	first, changed := srv.updateCreationBundleInfo(creationBundleInfo{
		BundleContentsDir: downloadsContents,
	})
	if !changed ||
		first.ArchivePath != "" ||
		first.HelpersDir != filepath.Join(downloadsContents, "Helpers") {
		t.Fatalf("unexpected initial re-anchor: %+v", first)
	}
	moved, changed := srv.updateCreationBundleInfo(creationBundleInfo{
		BundleContentsDir: appsContents,
	})
	if !changed ||
		moved.ArchivePath != "" ||
		moved.HelpersDir != filepath.Join(appsContents, "Helpers") {
		t.Fatalf("expected paths to re-anchor when BundleContentsDir moved, got %+v", moved)
	}
	// If a local legacy bundle DOES carry Contents/Resources/src.tar.zst, ArchivePath follows it.
	legacyArc := filepath.Join(tmp, "LegacyKong.app", "Contents", "Resources", "src.tar.zst")
	if err := os.MkdirAll(filepath.Dir(legacyArc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyArc, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyInfo, changed := srv.updateCreationBundleInfo(creationBundleInfo{
		BundleContentsDir: filepath.Join(tmp, "LegacyKong.app", "Contents"),
	})
	if !changed || legacyInfo.ArchivePath != legacyArc {
		t.Fatalf("expected ArchivePath when Resources/src.tar.zst exists, got %+v", legacyInfo)
	}

	// Verify creation.open_session applies incoming creationBundleInfo without needing prior creation.status.
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cfg.SocketPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "open-direct-test", AutoStart: false})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close(context.Background())

	var openRes struct {
		Project agentproto.Project       `json:"project"`
		Session agentproto.Session       `json:"session"`
		Status  kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.open_session", map[string]any{
		"title":               "Creation Mode",
		"bundle_contents_dir": filepath.Join(tmp, "Kong.app", "Contents"),
		"archive_path":        arcPath,
		"bundle_version":      "1.0.0",
		"bundle_src_sha256":   sha,
	}, &openRes); err != nil {
		t.Fatalf("creation.open_session direct bootstrap failed: %v", err)
	}
	if !openRes.Status.RepoReady || !openRes.Project.IsCreation() || openRes.Project.Name != agentproto.CreationProjectName || !openRes.Session.IsCreation() {
		t.Fatalf("unexpected direct open_session result: %+v", openRes)
	}
}

func TestCreationOnDemandSourceDownloadAndNonBlockingOpen(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	srcDir := filepath.Join(tmp, "src")
	arcPath := filepath.Join(tmp, "kong-1.2.0-src.tar.zst")
	writeMiniRepoFiles(t, srcDir, map[string]string{
		"go.mod":  "module kong\n\ngo 1.27.3\n",
		"main.go": "package main\nfunc main() {}\n",
	})
	srcSHA, err := creation.PackSourceTarZst(srcDir, arcPath)
	if err != nil {
		t.Fatal(err)
	}
	archiveSHA, err := workshopslot.FileSHA256(arcPath)
	if err != nil {
		t.Fatal(err)
	}
	arcBytes, err := os.ReadFile(arcPath)
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kong-1.2.0-src.tar.zst":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(arcBytes)
		case "/tampered.tar.zst":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("not-a-valid-source-archive"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Run(srvCtx) }()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cfg.SocketPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "ondemand-src-test", AutoStart: false})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close(context.Background())

	// 1. Slim open_session without any bundled src.tar.zst must open immediately with RepoReady=false.
	var openRes struct {
		Project agentproto.Project       `json:"project"`
		Session agentproto.Session       `json:"session"`
		Status  kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.open_session", map[string]any{
		"title":                 "Creation Mode",
		"bundle_contents_dir":   filepath.Join(tmp, "SlimKong.app", "Contents"),
		"bundle_version":        "1.2.0",
		"bundle_src_sha256":     srcSHA,
		"bundle_archive_sha256": archiveSHA,
		"source_url":            ts.URL + "/kong-1.2.0-src.tar.zst",
	}, &openRes); err != nil {
		t.Fatalf("creation.open_session non-blocking failed: %v", err)
	}
	if openRes.Status.RepoReady || !openRes.Project.IsCreation() || !openRes.Session.IsCreation() {
		t.Fatalf("expected non-blocking open with RepoReady=false, got %+v", openRes)
	}

	waitSourceDone := func() kongproto.StatusSnapshot {
		dl := time.Now().Add(5 * time.Second)
		for time.Now().Before(dl) {
			var snap kongproto.StatusSnapshot
			if _, sErr := c.Call(ctx, "creation.status", map[string]any{}, &snap); sErr == nil && !snap.SourceInstalling {
				return snap
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("timed out waiting for creation.source.setup")
		return kongproto.StatusSnapshot{}
	}

	// 2. Tampered remote archive must be rejected via SHA-256 verification and leave RepoReady=false.
	if _, err := c.Call(ctx, "creation.source.setup", map[string]any{
		"source_url": ts.URL + "/tampered.tar.zst",
	}, nil); err != nil {
		t.Fatalf("creation.source.setup tampered: %v", err)
	}
	tamperSnap := waitSourceDone()
	if tamperSnap.RepoReady || tamperSnap.SourceError == "" {
		t.Fatalf("expected tampered archive error and RepoReady=false, got %+v", tamperSnap)
	}

	// 3. Valid remote archive downloads, verifies, and unpacks repo/go.mod cleanly.
	if _, err := c.Call(ctx, "creation.source.setup", map[string]any{
		"source_url": ts.URL + "/kong-1.2.0-src.tar.zst",
	}, nil); err != nil {
		t.Fatalf("creation.source.setup valid: %v", err)
	}
	okSnap := waitSourceDone()
	if !okSnap.RepoReady || okSnap.SourceError != "" || okSnap.BaselineVersion != "1.2.0" || okSnap.BaselineSHA256 != srcSHA {
		t.Fatalf("expected ready source workspace after on-demand download, got %+v", okSnap)
	}
	if _, err := os.Stat(filepath.Join(workshopslot.RepoDir(stateDir), "go.mod")); err != nil {
		t.Fatalf("expected unpacked repo/go.mod: %v", err)
	}

	// 4. Unpublished local dev build fallback: HTTP 404 falls back to verified KONG_CREATION_CACHE_DIR.
	stateDir2 := filepath.Join(tmp, "state2")
	cacheDir := filepath.Join(tmp, "cache")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "src-"+archiveSHA+".tar.zst"), arcBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CREATION_CACHE_DIR", cacheDir)
	base, _, err := creation.EnsureSourceBaseline(ctx, creation.SourceBootstrapOptions{
		StateDir:           stateDir2,
		BundleID:           "app.kong",
		BundleVersion:      "1.2.0",
		ExpectedSrcSHA:     srcSHA,
		ExpectedArchiveSHA: archiveSHA,
		SourceURL:          ts.URL + "/missing-release.tar.zst",
	})
	if err != nil {
		t.Fatalf("EnsureSourceBaseline local cache fallback failed: %v", err)
	}
	if base == nil || base.SrcSHA256 != srcSHA {
		t.Fatalf("unexpected fallback baseline: %+v", base)
	}
}

func TestCreationVersionSaveRenameCheckoutStageAndDeleteRPCs(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	srcV1 := filepath.Join(tmp, "src-v1")
	arcV1 := filepath.Join(tmp, "kong-1.0.0-src.tar.zst")
	writeMiniRepoFiles(t, srcV1, map[string]string{
		"go.mod": "module kong\n\ngo 1.27.3\n",
		"ui.go":  "package main\nconst mode = \"factory\"\n",
	})
	srcSHA, err := creation.PackSourceTarZst(srcV1, arcV1)
	if err != nil {
		t.Fatal(err)
	}

	tr := &stubCodexTransport{}
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir: stateDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Run(srvCtx) }()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cfg.SocketPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "versions-rpc-test", AutoStart: false})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close(context.Background())

	var openRes struct {
		Status kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.open_session", map[string]any{
		"archive_path":      arcV1,
		"bundle_version":    "1.0.0",
		"bundle_src_sha256": srcSHA,
	}, &openRes); err != nil {
		t.Fatalf("open_session: %v", err)
	}

	// Modify ui.go and populate pending slot artifacts.
	uiPath := filepath.Join(workshopslot.RepoDir(stateDir), "ui.go")
	if err := os.WriteFile(uiPath, []byte("package main\nconst mode = \"minimal\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pendingDir := workshopslot.SlotDir(stateDir, kongproto.SlotPending)
	if err := workshopslot.EnsurePrivateDir(pendingDir); err != nil {
		t.Fatal(err)
	}
	dylibBytes := []byte("pending-dylib-rpc")
	if err := workshopslot.WriteBytesAtomic(filepath.Join(pendingDir, "libKongCore.dylib"), dylibBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := &kongproto.GateReceipt{
		V:           1,
		BuildID:     "sd-rpc-1",
		BaseVersion: "1.0.0",
		SrcSHA256:   srcSHA,
		DylibCDHash: "0123456789abcdef0123456789abcdef01234567",
	}
	if dSha, dErr := workshopslot.FileSHA256(filepath.Join(pendingDir, "libKongCore.dylib")); dErr == nil {
		rec.DylibSHA256 = dSha
	}
	_ = workshopslot.WriteJSONAtomic(filepath.Join(pendingDir, "receipt.json"), rec)

	// 1. Save pending slot via creation.version.save.
	var saveOut struct {
		Version *kongproto.SavedVersion  `json:"version"`
		Status  kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.version.save", map[string]any{
		"source_slot": kongproto.SlotPending,
		"name":        "极简模式",
		"set_working": true,
	}, &saveOut); err != nil {
		t.Fatalf("creation.version.save: %v", err)
	}
	if saveOut.Version == nil || len(saveOut.Status.Versions) != 1 || saveOut.Status.WorkingVersionName != "极简模式" {
		t.Fatalf("unexpected saveOut: %+v", saveOut)
	}
	vID := saveOut.Version.ID

	// Simulate slot-a running this version.
	_ = workshopslot.SetActiveSlotWithVersion(stateDir, kongproto.SlotA, "creation", rec.BuildID, vID)
	var activeSnap kongproto.StatusSnapshot
	if _, err := c.Call(ctx, "creation.status", map[string]any{
		"active_slot":   kongproto.SlotA,
		"core_build_id": rec.BuildID,
	}, &activeSnap); err != nil {
		t.Fatalf("creation.status custom slot: %v", err)
	}
	if activeSnap.ActiveVersionID != vID || activeSnap.ActiveVersionName != "极简模式" {
		t.Fatalf("expected ActiveVersionName=极简模式, got %+v", activeSnap)
	}

	// 2. Rename via RPC.
	var renameOut struct {
		Status kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.version.rename", map[string]any{
		"version_id": vID,
		"name":       "极简侧边栏",
	}, &renameOut); err != nil {
		t.Fatalf("creation.version.rename: %v", err)
	}
	if renameOut.Status.ActiveVersionName != "极简侧边栏" || renameOut.Status.WorkingVersionName != "极简侧边栏" {
		t.Fatalf("expected renamed version reflected in status, got %+v", renameOut.Status)
	}

	// 3. Checkout Factory ("factory") via RPC -> resets repo while runtime remains slot-a.
	var checkoutOut struct {
		Session agentproto.Session       `json:"session"`
		Status  kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.version.checkout", map[string]any{
		"version_id":   kongproto.SlotFactory,
		"open_session": true,
	}, &checkoutOut); err != nil {
		t.Fatalf("creation.version.checkout factory: %v", err)
	}
	if checkoutOut.Session.ID == "" || checkoutOut.Status.WorkingVersionID != "" || checkoutOut.Status.WorktreeDirty || checkoutOut.Status.ActiveVersionName != "极简侧边栏" {
		t.Fatalf("unexpected factory checkout status: %+v", checkoutOut)
	}
	uiRaw, _ := os.ReadFile(uiPath)
	if !strings.Contains(string(uiRaw), `"factory"`) {
		t.Fatalf("expected factory ui.go after checkout, got %q", string(uiRaw))
	}

	// 4. Stage saved version back to pending/ via creation.version.stage_activate.
	var stageOut struct {
		ReadyForHotswap bool                     `json:"ready_for_hotswap"`
		Rebuilding      bool                     `json:"rebuilding"`
		Status          kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.version.stage_activate", map[string]any{
		"version_id": vID,
	}, &stageOut); err != nil {
		t.Fatalf("creation.version.stage_activate: %v", err)
	}
	if !stageOut.ReadyForHotswap || stageOut.Rebuilding || !stageOut.Status.PendingReady {
		t.Fatalf("expected ready_for_hotswap from cached version, got %+v", stageOut)
	}

	// 5. Delete via RPC.
	var delOut struct {
		Status kongproto.StatusSnapshot `json:"status"`
	}
	if _, err := c.Call(ctx, "creation.version.delete", map[string]any{
		"version_id": vID,
	}, &delOut); err != nil {
		t.Fatalf("creation.version.delete: %v", err)
	}
	if len(delOut.Status.Versions) != 0 || delOut.Status.ActiveVersionID != "" {
		t.Fatalf("expected version deleted cleanly, got %+v", delOut.Status)
	}
}

func TestCreationStatusRefreshesWorktreeDirtyViaFastCheck(t *testing.T) {
	tmp, err := os.MkdirTemp("", "kong-creation-dirty-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })

	stateDir := filepath.Join(tmp, "state")
	srcDir := filepath.Join(tmp, "src")
	arcPath := filepath.Join(tmp, "v1.tar.zst")
	writeMiniRepoFiles(t, srcDir, map[string]string{
		"go.mod": "module kong\n\ngo 1.27.3\n",
		"ui.go":  "package main\nconst label = \"factory\"\n",
	})
	sha, err := creation.PackSourceTarZst(srcDir, arcPath)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cfg.SocketPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "creation-dirty-test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close(context.Background())

	if _, err := c.Call(ctx, "creation.status", map[string]any{
		"archive_path":      arcPath,
		"bundle_version":    "1.0.0",
		"bundle_src_sha256": sha,
	}, nil); err != nil {
		t.Fatalf("creation.status init: %v", err)
	}
	if _, err := c.Call(ctx, "creation.open_session", map[string]any{}, nil); err != nil {
		t.Fatalf("creation.open_session: %v", err)
	}

	uiPath := filepath.Join(workshopslot.RepoDir(stateDir), "ui.go")
	orig, err := os.ReadFile(uiPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(uiPath, []byte("package main\nconst label = \"dirty\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var st kongproto.StatusSnapshot
	if _, err := c.Call(ctx, "creation.status", map[string]any{}, &st); err != nil {
		t.Fatalf("creation.status dirty: %v", err)
	}
	if !st.WorktreeDirty {
		t.Fatalf("expected WorktreeDirty=true after editing ui.go, got %+v", st)
	}

	if err := os.WriteFile(uiPath, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	var cleanSt kongproto.StatusSnapshot
	if _, err := c.Call(ctx, "creation.status", map[string]any{}, &cleanSt); err != nil {
		t.Fatalf("creation.status clean: %v", err)
	}
	if cleanSt.WorktreeDirty {
		t.Fatalf("expected WorktreeDirty=false after reverting ui.go, got %+v", cleanSt)
	}
}
