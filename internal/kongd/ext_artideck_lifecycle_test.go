//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

func TestArtideckArtifactsProfileUpgradeCompactionBootstrapAndLifecycleEvents(t *testing.T) {
	stateDir := t.TempDir()
	projRoot := t.TempDir()

	// Build a minimal Artideck bundle containing artifacts, interface-craft, brainstorming, and using-ryugi.
	bundleVer := "1.108.7-kong.1"
	bundleDir := filepath.Join(stateDir, "extensions", "artideck", "versions", bundleVer)
	for _, sk := range []string{"artifacts", "interface-craft", "brainstorming", "using-ryugi"} {
		skDir := filepath.Join(bundleDir, "skills", sk)
		if err := os.MkdirAll(skDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skDir, "SKILL.md"), []byte("---\nname: "+sk+"\ndescription: "+sk+" skill\n---\nBody for "+sk+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "kong"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "kong", "kong-tools.md"), []byte("# Kong Tools\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "kong", "artideck-wrapper.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "LICENSE"), []byte("Artideck License 1.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Intentionally write a legacy manifest whose artifacts_only profile only had ["artifacts"].
	legacyMF := BuildArtideckOverlayManifest("1.108.7")
	artProf := legacyMF.Skills.Profiles["artifacts_only"]
	artProf.Include = []string{"artifacts"}
	legacyMF.Skills.Profiles["artifacts_only"] = artProf
	mfRaw, _ := json.MarshalIndent(legacyMF, "", "  ")
	if err := os.WriteFile(filepath.Join(bundleDir, "plugin.json"), mfRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("versions", bundleVer), filepath.Join(stateDir, "extensions", "artideck", "current")); err != nil {
		t.Fatal(err)
	}

	idxPath := filepath.Join(stateDir, "workshop", "extensions_index.json")
	if err := os.MkdirAll(filepath.Dir(idxPath), 0o700); err != nil {
		t.Fatal(err)
	}
	idx := kongrpc.ExtensionsIndex{
		SchemaVersion: kongrpc.ExtensionSchemaVersion,
		Items: map[string]kongrpc.ExtensionRecord{
			"artideck": {
				ID:                 "artideck",
				Mechanism:          "plugin",
				Runtime:            "bundle",
				Name:               "Artideck",
				CurrentVersion:     bundleVer,
				Enabled:            true,
				State:              kongrpc.ExtStateActive,
				GrantedPermissions: kongrpc.BuiltInExtensionCatalog()[0].RequestedPermissions,
				Settings: map[string]string{
					"skills_profile": "artifacts_only",
				},
			},
		},
	}
	idxRaw, _ := json.MarshalIndent(idx, "", "  ")
	if err := os.WriteFile(idxPath, idxRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(daemonctl.Config{StateDir: stateDir, DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	proj, _, err := srv.agent.AddProject("demo", projRoot)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Lifecycle test",
		Engine:    agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// 1. Legacy artifacts_only must auto-upgrade to include both artifacts and interface-craft.
	skills := srv.agent.ExtensionSkillsForProject(proj.ID, projRoot)
	var names []string
	for _, sk := range skills {
		names = append(names, sk.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"artifacts", "interface-craft"}) {
		t.Fatalf("expected upgraded artifacts_only skills [artifacts interface-craft], got %v", names)
	}
	viewDirs := srv.extMgr.SkillViewDirs(proj.ID, projRoot)
	if len(viewDirs) != 1 || !strings.HasSuffix(viewDirs[0], filepath.Join("artideck-artifacts_only", "skills")) {
		t.Fatalf("unexpected SkillViewDirs: %v", viewDirs)
	}
	if _, err := os.Stat(filepath.Join(viewDirs[0], "interface-craft", "SKILL.md")); err != nil {
		t.Fatalf("expected interface-craft symlink in artifacts_only skill view: %v", err)
	}

	// 2. Compaction must clear bootstrap state so full_workflow re-injects using-ryugi after compaction.
	if _, err := srv.extMgr.Configure(context.Background(), kongrpc.PluginConfigureInput{
		ID:       "artideck",
		Settings: map[string]string{"skills_profile": "full_workflow"},
	}); err != nil {
		t.Fatalf("Configure full_workflow: %v", err)
	}
	b1, err := srv.extMgr.RunBeforeTurnStart(context.Background(), agentsvc.ExtensionBeforeTurnInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projRoot,
		Cwd:         projRoot,
		Engine:      agentproto.EngineAntigravity,
		IsFirstTurn: true,
	})
	if err != nil || len(b1) != 1 || b1[0].Label != "session_bootstrap" {
		t.Fatalf("expected initial session_bootstrap, got %+v err=%v", b1, err)
	}
	// Second turn before compaction -> deduplicated.
	b2, _ := srv.extMgr.RunBeforeTurnStart(context.Background(), agentsvc.ExtensionBeforeTurnInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projRoot,
		Cwd:         projRoot,
		Engine:      agentproto.EngineAntigravity,
	})
	if len(b2) != 0 {
		t.Fatalf("expected no duplicate bootstrap before compaction, got %+v", b2)
	}
	// Compaction step resets bootstrap -> next turn re-injects using-ryugi!
	srv.extMgr.NotifyStepObserved(agentsvc.ExtensionStepInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projRoot,
		Step:        agentsvc.StepEvent{Kind: agentsvc.StepKindCompaction},
	})
	b3, err := srv.extMgr.RunBeforeTurnStart(context.Background(), agentsvc.ExtensionBeforeTurnInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projRoot,
		Cwd:         projRoot,
		Engine:      agentproto.EngineAntigravity,
	})
	if err != nil || len(b3) != 1 || b3[0].Label != "session_bootstrap" {
		t.Fatalf("expected session_bootstrap to re-inject after compaction, got %+v err=%v", b3, err)
	}

	// 3. Verify HTTP lifecycle events: UserPromptSubmit, Interrupt, and SessionEnd for artifact-owning session.
	var mu sync.Mutex
	var events []string
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agent-event" {
			var body struct {
				Event string `json:"event"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			events = append(events, body.Event)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer hubSrv.Close()

	stateInfoDir := filepath.Join(projRoot, ".ryugi", "artifacts", ".state")
	if err := os.MkdirAll(stateInfoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	infoBytes, _ := json.Marshal(map[string]any{"url": hubSrv.URL + "/?key=k1"})
	if err := os.WriteFile(filepath.Join(stateInfoDir, "server-info"), infoBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.agent.NotifyExtensionArtifact(context.Background(), agentproto.NotifyArtifactInput{
		PluginID:    "artideck",
		SessionID:   sess.ID,
		ProjectRoot: projRoot,
		Artifact: agentproto.ArtifactCardMeta{
			PluginID:    "artideck",
			Kind:        "document",
			Slug:        "spec",
			Title:       "Spec",
			ProjectRoot: projRoot,
		},
	}, "timeline_card_only"); err != nil {
		t.Fatalf("NotifyExtensionArtifact: %v", err)
	}

	_, _ = srv.extMgr.RunBeforeTurnStart(context.Background(), agentsvc.ExtensionBeforeTurnInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projRoot,
		Cwd:         projRoot,
		Engine:      agentproto.EngineCodex,
		UserPrompt:  "continue",
	})
	srv.extMgr.NotifyTurnSettled(agentsvc.ExtensionSettledInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projRoot,
		Outcome:     agentsvc.TurnOutcome{Status: "interrupted"},
	})
	srv.extMgr.StopSessionMonitors(sess.ID)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		hasUPS := slices.Contains(events, "UserPromptSubmit")
		hasInt := slices.Contains(events, "Interrupt")
		hasEnd := slices.Contains(events, "SessionEnd")
		mu.Unlock()
		if hasUPS && hasInt && hasEnd {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Fatalf("expected UserPromptSubmit, Interrupt, and SessionEnd events, got %v", events)
}

func TestArtideckReconcileMigratesLegacyRyugiInstall(t *testing.T) {
	stateDir := t.TempDir()
	upVer := "1.111.4"
	bundleVer := "1.111.4-kong.1+artifacts.1.111.4"
	bundleDir := filepath.Join(stateDir, "extensions", "ryugi", "versions", bundleVer)
	for _, sk := range []string{"using-ryugi", "artifacts"} {
		skDir := filepath.Join(bundleDir, "skills", sk)
		if err := os.MkdirAll(skDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skDir, "SKILL.md"), []byte("---\nname: "+sk+"\ndescription: test\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "kong"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "kong", "ryugi-wrapper.sh"), []byte("#!/bin/sh\n# Kong Official Integration Wrapper for Ryugi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "LICENSE"), []byte("Ryugi License 1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyMF := BuildArtideckOverlayManifest(upVer)
	legacyMF.ID = "ryugi"
	legacyMF.Name = "Ryugi"
	legacyMF.Version = bundleVer
	mfRaw, _ := json.MarshalIndent(legacyMF, "", "  ")
	if err := os.WriteFile(filepath.Join(bundleDir, "plugin.json"), mfRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("versions", bundleVer), filepath.Join(stateDir, "extensions", "ryugi", "current")); err != nil {
		t.Fatal(err)
	}

	oldDataFile := filepath.Join(stateDir, "extensions-data", "ryugi", "server", "projects.json")
	if err := os.MkdirAll(filepath.Dir(oldDataFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldDataFile, []byte(`{"projects":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(stateDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "__kong_ryugi_hook"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "ryugi"), []byte("#!/bin/sh\n"+extShimMarkerPrefix+"ryugi\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	idxPath := filepath.Join(stateDir, "workshop", "extensions_index.json")
	if err := os.MkdirAll(filepath.Dir(idxPath), 0o700); err != nil {
		t.Fatal(err)
	}
	idx := kongrpc.ExtensionsIndex{
		SchemaVersion: kongrpc.ExtensionSchemaVersion,
		Items: map[string]kongrpc.ExtensionRecord{
			"ryugi": {
				ID:                 "ryugi",
				Mechanism:          "plugin",
				Runtime:            "bundle",
				Name:               "Ryugi",
				CurrentVersion:     bundleVer,
				UpstreamVersion:    upVer,
				RuntimeVersion:     upVer,
				Source:             "official_catalog",
				Enabled:            true,
				State:              kongrpc.ExtStateActive,
				GrantedPermissions: kongrpc.BuiltInExtensionCatalog()[0].RequestedPermissions,
				Settings: map[string]string{
					"open_mode":      "right_panel",
					"skills_profile": "artifacts_only",
				},
			},
		},
	}
	idxRaw, _ := json.MarshalIndent(idx, "", "  ")
	if err := os.WriteFile(idxPath, idxRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(daemonctl.Config{StateDir: stateDir, DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	if _, err := srv.extMgr.Status(context.Background(), "ryugi"); err == nil {
		t.Fatal("expected legacy 'ryugi' extension record to be removed after migration")
	}
	st, err := srv.extMgr.Status(context.Background(), "artideck")
	if err != nil {
		t.Fatalf("expected migrated 'artideck' status, got %v", err)
	}
	if st.Record.Name != "Artideck" || st.Record.Settings["open_mode"] != "right_panel" || st.Record.Settings["skills_profile"] != "artifacts_only" {
		t.Fatalf("unexpected migrated record: %+v", st.Record)
	}
	if !fileExists(filepath.Join(stateDir, "extensions-data", "artideck", "server", "projects.json")) {
		t.Fatal("expected extensions-data/ryugi migrated to extensions-data/artideck")
	}
	if fileExists(filepath.Join(binDir, "__kong_ryugi_hook")) || !fileExists(filepath.Join(binDir, "__kong_artideck_hook")) {
		t.Fatal("expected hook helper migrated from __kong_ryugi_hook to __kong_artideck_hook")
	}
	for _, shimName := range []string{"artideck", "adeck", "ryugi"} {
		raw, err := os.ReadFile(filepath.Join(binDir, shimName))
		if err != nil || !strings.Contains(string(raw), extShimMarkerPrefix+"artideck") {
			t.Fatalf("expected %s shim owned by artideck, got %q (err=%v)", shimName, string(raw), err)
		}
	}
}
