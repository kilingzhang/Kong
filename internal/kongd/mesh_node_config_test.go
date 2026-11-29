//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestMeshProfileAndNodeConfigRPCAuthDirtyCheckAndSecrets(t *testing.T) {
	ctx := context.Background()
	srv, cli := startIsolatedKongdForConfigTest(t, daemonctl.Config{})

	// Anonymous callers must be refused on all config/draft/layout endpoints.
	anon := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}
	for _, method := range []string{
		"config.mesh.get", "config.mesh.set",
		"config.node.get", "config.node.set",
		"workspace.layout.get", "workspace.layout.put",
		"draft.list", "draft.get", "draft.put", "draft.delete",
	} {
		if _, apiErr := srv.goMethods[method].handler(ctx, anon, json.RawMessage(`{}`)); apiErr == nil || apiErr.Status != 403 {
			t.Fatalf("anonymous %s = %+v, want 403", method, apiErr)
		}
	}

	events := make(chan kongrpc.SequencedEvent, 32)
	subCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint: srv.cfg.Endpoint,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			select {
			case events <- ev:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("connect subscriber: %v", err)
	}
	defer subCli.Close(ctx)

	// 1. MeshProfile update + dirty-check + live locale/archive side effects.
	var initial kongproto.MeshProfile
	if _, err := cli.Call(ctx, "config.mesh.get", nil, &initial); err != nil {
		t.Fatalf("config.mesh.get: %v", err)
	}
	updated := initial
	updated.Interface.Scheme = 2
	updated.Interface.Language = "zh-Hans"
	updated.Interface.OnboardingCompleted = true
	updated.Interface.FavoriteModels = []string{"codex:should-not-replicate"}
	updated.Archive.AutoArchiveSettledAfter = "7d"
	updated.Translation.ReadingMode = "chinese"
	updated.Themes.Custom = []kongproto.MeshCustomTheme{
		{ID: "my-custom", Data: json.RawMessage(`{"id":"my-custom","name":"My Custom"}`)},
	}

	var saved1 kongproto.MeshProfile
	if _, err := cli.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: updated}, &saved1); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	if saved1.Revision != initial.Revision+1 {
		t.Fatalf("revision = %d, want %d", saved1.Revision, initial.Revision+1)
	}
	if saved1.OriginHostID != srv.hostID {
		t.Fatalf("origin_host_id = %q, want %q", saved1.OriginHostID, srv.hostID)
	}
	if got := srv.currentLocale(); got != "zh-Hans" {
		t.Fatalf("currentLocale() = %q, want zh-Hans", got)
	}

	// Expect mesh_profile_changed broadcast.
	waitForEventType(t, events, "mesh_profile_changed")

	// Identical update must be a no-op (no revision bump, no broadcast).
	var saved2 kongproto.MeshProfile
	if _, err := cli.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: saved1}, &saved2); err != nil {
		t.Fatalf("no-op config.mesh.set: %v", err)
	}
	if saved2.Revision != saved1.Revision {
		t.Fatalf("no-op bumped revision from %d to %d", saved1.Revision, saved2.Revision)
	}

	// Verify mesh_profile row in kong.db contains NO base_url, api_key, binary paths, or per-device onboarding state.
	meshDisk, hasMesh, err := readConfigValueFromDB(srv.cfg.StateDir, meshProfileConfigKey)
	if err != nil || !hasMesh {
		t.Fatalf("read mesh_profile from kong.db: has=%v err=%v", hasMesh, err)
	}
	for _, forbidden := range []string{"base_url", "api_key", "codex_binary_path", "127.0.0.1:3425", "onboarding_completed", "favorite_models"} {
		if strings.Contains(meshDisk, forbidden) {
			t.Fatalf("mesh_profile leaked node-local field %q", forbidden)
		}
	}

	// 2. NodeConfig update + secret redaction + per-device onboarding persistence.
	var nodeInit kongproto.NodeConfig
	if _, err := cli.Call(ctx, "config.node.get", nil, &nodeInit); err != nil {
		t.Fatalf("config.node.get: %v", err)
	}
	nodeNext := nodeInit
	nodeNext.OnboardingCompleted = true
	nodeNext.Integrations.CodexBinaryPath = "/opt/homebrew/bin/codex"
	nodeNext.Integrations.FavoriteModels = []string{"codex:gpt-5.4", " CODEX:GPT-5.4 ", ""}
	nodeNext.Translation.Enabled = true
	nodeNext.Translation.BaseURL = "http://127.0.0.1:3425/v1"
	nodeNext.Translation.Model = "qwen-local"
	nodeNext.Translation.APIKey = "sk-super-secret-value"
	nodeNext.Translation.AllowMeshBorrow = true

	var nodeSaved kongproto.NodeConfig
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nodeNext}, &nodeSaved); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}
	if len(nodeSaved.Integrations.FavoriteModels) != 1 || nodeSaved.Integrations.FavoriteModels[0] != "codex:gpt-5.4" {
		t.Fatalf("Integrations.FavoriteModels = %+v, want [codex:gpt-5.4]", nodeSaved.Integrations.FavoriteModels)
	}
	if nodeSaved.Translation.APIKey != "" {
		t.Fatalf("APIKey leaked over wire: %q", nodeSaved.Translation.APIKey)
	}
	if !nodeSaved.Translation.HasAPIKey {
		t.Fatalf("HasAPIKey = false, want true")
	}
	if got := srv.TranslationAPIKey(); got != "sk-super-secret-value" {
		t.Fatalf("TranslationAPIKey() = %q, want secret", got)
	}
	nodeDisk, hasNode, err := readConfigValueFromDB(srv.cfg.StateDir, nodeConfigKey)
	if err != nil || !hasNode {
		t.Fatalf("read node_config from kong.db: has=%v err=%v", hasNode, err)
	}
	if strings.Contains(nodeDisk, "sk-super-secret-value") {
		t.Fatalf("plaintext API key leaked into node_config row")
	}
	dbInfo, err := os.Stat(filepath.Join(srv.cfg.StateDir, "kong.db"))
	if err != nil {
		t.Fatalf("stat kong.db: %v", err)
	}
	if dbInfo.Mode().Perm() != 0o600 {
		t.Fatalf("kong.db mode = %o, want 0600", dbInfo.Mode().Perm())
	}

	// ClearAPIKey clears secret cleanly while keeping local OnboardingCompleted monotonic
	// even if a partial/older caller omits OnboardingCompleted.
	nodeClear := nodeSaved
	nodeClear.OnboardingCompleted = false
	nodeClear.Translation.ClearAPIKey = true
	var nodeCleared kongproto.NodeConfig
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nodeClear}, &nodeCleared); err != nil {
		t.Fatalf("clear api key: %v", err)
	}
	if nodeCleared.Translation.HasAPIKey || srv.TranslationAPIKey() != "" {
		t.Fatalf("expected API key cleared, got has=%v val=%q", nodeCleared.Translation.HasAPIKey, srv.TranslationAPIKey())
	}
	if !nodeCleared.OnboardingCompleted {
		t.Fatalf("expected local OnboardingCompleted to remain true across partial config.node.set updates")
	}
	if len(nodeCleared.Integrations.FavoriteModels) != 1 || nodeCleared.Integrations.FavoriteModels[0] != "codex:gpt-5.4" {
		t.Fatalf("expected FavoriteModels preserved across partial config.node.set updates, got %v", nodeCleared.Integrations.FavoriteModels)
	}

	// 3. Server-side drafts + workspace layout + bootstrap delivery.
	var putOut DraftPutOutput
	if _, err := cli.Call(ctx, "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{
			Key:       "sess:s-1",
			SessionID: "s-1",
			Draft:     "hello from server draft",
		},
	}, &putOut); err != nil {
		t.Fatalf("draft.put: %v", err)
	}
	if !putOut.Changed {
		t.Fatalf("expected first draft.put changed=true")
	}
	waitForEventType(t, events, "draft_changed")

	// No-op draft.put reports changed=false.
	var putNoop DraftPutOutput
	if _, err := cli.Call(ctx, "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{
			Key:       "sess:s-1",
			SessionID: "s-1",
			Draft:     "hello from server draft",
		},
	}, &putNoop); err != nil {
		t.Fatalf("no-op draft.put: %v", err)
	}
	if putNoop.Changed {
		t.Fatalf("expected identical draft.put changed=false")
	}

	var layoutSaved kongproto.WorkspaceLayoutDocument
	if _, err := cli.Call(ctx, "workspace.layout.put", kongproto.WorkspaceLayoutPutInput{
		Layout: json.RawMessage(`{"activeWindowID":"w-1","windows":[{"id":"w-1"}]}`),
	}, &layoutSaved); err != nil {
		t.Fatalf("workspace.layout.put: %v", err)
	}
	if layoutSaved.Revision != 1 {
		t.Fatalf("layout revision = %d, want 1", layoutSaved.Revision)
	}

	// Bootstrap must include MeshProfile, NodeConfig, WorkspaceLayout, and Drafts.
	var boot kongrpc.BootstrapOutput
	if _, err := cli.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{}, &boot); err != nil {
		t.Fatalf("server.bootstrap: %v", err)
	}
	if boot.MeshProfile == nil || boot.MeshProfile.Interface.Language != "zh-Hans" {
		t.Fatalf("bootstrap missing MeshProfile: %+v", boot.MeshProfile)
	}
	if boot.NodeConfig == nil || boot.NodeConfig.Integrations.CodexBinaryPath != "/opt/homebrew/bin/codex" {
		t.Fatalf("bootstrap missing NodeConfig: %+v", boot.NodeConfig)
	}
	if boot.WorkspaceLayout == nil || boot.WorkspaceLayout.Revision != 1 {
		t.Fatalf("bootstrap missing WorkspaceLayout: %+v", boot.WorkspaceLayout)
	}
	if d, ok := boot.Drafts["sess:s-1"]; !ok || d.Draft != "hello from server draft" {
		t.Fatalf("bootstrap missing Drafts: %+v", boot.Drafts)
	}
}

func TestMergeMeshProfilesDeterministicLWWAndThemeUnion(t *testing.T) {
	a := kongproto.DefaultMeshProfile()
	a.Revision = 2
	a.UpdatedAtUnixMs = 1000
	a.OriginHostID = "host-a"
	a.Interface.Scheme = 1
	a.Themes.Custom = []kongproto.MeshCustomTheme{
		{ID: "theme-a", Data: json.RawMessage(`{"id":"theme-a"}`)},
		{ID: "theme-del", Data: json.RawMessage(`{"id":"theme-del"}`)},
	}

	b := kongproto.DefaultMeshProfile()
	b.Revision = 3
	b.UpdatedAtUnixMs = 2000
	b.OriginHostID = "host-b"
	b.Interface.Scheme = 2
	b.Themes.Custom = []kongproto.MeshCustomTheme{
		{ID: "theme-b", Data: json.RawMessage(`{"id":"theme-b"}`)},
	}
	b.Themes.DeletedIDs = map[string]int64{"theme-del": 1900}

	merged, changed := kongrpc.MergeMeshProfiles(a, b)
	if !changed {
		t.Fatalf("expected changed=true")
	}
	if merged.Interface.Scheme != 2 || merged.Revision != 3 {
		t.Fatalf("expected higher revision b to win, got rev=%d scheme=%d", merged.Revision, merged.Interface.Scheme)
	}
	ids := make(map[string]bool)
	for _, th := range merged.Themes.Custom {
		ids[th.ID] = true
	}
	if !ids["theme-a"] || !ids["theme-b"] || ids["theme-del"] {
		t.Fatalf("unexpected merged custom themes: %+v", ids)
	}

	// A peer with an older timestamp MUST NOT overwrite a newer local edit even if the
	// peer accumulated a higher local Revision counter while disconnected.
	newerLocal := kongproto.DefaultMeshProfile()
	newerLocal.Revision = 12
	newerLocal.UpdatedAtUnixMs = 5000
	newerLocal.OriginHostID = "host-a"
	newerLocal.Translation.Enabled = true
	newerLocal.Translation.SessionOverrides = map[string]bool{"sess-1": true}

	staleHighRevPeer := kongproto.DefaultMeshProfile()
	staleHighRevPeer.Revision = 250
	staleHighRevPeer.UpdatedAtUnixMs = 3000
	staleHighRevPeer.OriginHostID = "host-b"
	staleHighRevPeer.Translation.Enabled = true // previously synced without session_overrides

	merged2, changed2 := kongrpc.MergeMeshProfiles(newerLocal, staleHighRevPeer)
	if !changed2 {
		t.Fatal("expected changed2=true when advancing Lamport revision ceiling")
	}
	if !merged2.Translation.Enabled || !merged2.Translation.SessionOverrides["sess-1"] {
		t.Fatalf("stale high-revision peer overwrote newer local session_overrides: %+v", merged2.Translation)
	}
	if merged2.Revision != 250 || merged2.UpdatedAtUnixMs != 5000 {
		t.Fatalf("expected Lamport revision=250 and updatedAt=5000, got rev=%d ts=%d", merged2.Revision, merged2.UpdatedAtUnixMs)
	}
}

func TestConfigMeshSetReconcilesStaleClientWithoutResettingTranslation(t *testing.T) {
	ctx := context.Background()
	srv, cli := startIsolatedKongdForConfigTest(t, daemonctl.Config{})

	var base kongproto.MeshProfile
	if _, err := cli.Call(ctx, "config.mesh.get", nil, &base); err != nil {
		t.Fatalf("config.mesh.get: %v", err)
	}

	// Device A enables translation and sets a session override.
	fromDeviceA := base
	fromDeviceA.Translation.Enabled = true
	fromDeviceA.Translation.AgentOverrides = map[string]bool{"claude": true}
	fromDeviceA.Translation.SessionOverrides = map[string]bool{"sess-keep": true}
	var afterA kongproto.MeshProfile
	if _, err := cli.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: fromDeviceA, Base: &base}, &afterA); err != nil {
		t.Fatalf("Device A config.mesh.set: %v", err)
	}

	// Device B wakes up still holding `base` (where Translation was off) and changes only Composer.LastProjectID.
	fromDeviceB := base
	fromDeviceB.Composer.LastProjectID = "proj-mobile"
	var afterB kongproto.MeshProfile
	if _, err := cli.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: fromDeviceB, Base: &base}, &afterB); err != nil {
		t.Fatalf("Device B config.mesh.set: %v", err)
	}
	if !afterB.Translation.Enabled || !afterB.Translation.AgentOverrides["claude"] || !afterB.Translation.SessionOverrides["sess-keep"] {
		t.Fatalf("stale Device B wiped Device A translation settings: %+v", afterB.Translation)
	}
	if afterB.Composer.LastProjectID != "proj-mobile" {
		t.Fatalf("Device B composer update lost: %+v", afterB.Composer)
	}
	if snap := srv.MeshProfileSnapshot(); !snap.Translation.Enabled || snap.Composer.LastProjectID != "proj-mobile" {
		t.Fatalf("persisted snapshot mismatch: %+v", snap)
	}
}

func TestSingleSQLiteDatabaseCreatesZeroScatteredStateFiles(t *testing.T) {
	stateDir := t.TempDir()
	srv, err := NewServer(daemonctl.Config{
		StateDir:       stateDir,
		DisableMCPHTTP: true,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	mp := srv.MeshProfileSnapshot()
	mp.Interface.Language = "zh-Hans"
	mp.Revision = 2
	srv.docs.configMu.Lock()
	_ = srv.saveMeshProfileLocked(mp)
	srv.docs.configMu.Unlock()
	_ = srv.SetTranslationAPIKey("secret-key")
	_, _, _ = srv.agent.PutDraft(agentproto.ComposerDraft{Key: "session:s1", Draft: "hello"})
	_ = srv.agent.Close()
	if srv.db != nil {
		_ = srv.db.Close()
	}

	// Verify kong.db exists and NO scattered .json or .toml files were written under StateDir.
	if _, err := os.Stat(filepath.Join(stateDir, "kong.db")); err != nil {
		t.Fatalf("expected kong.db in stateDir: %v", err)
	}
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".toml") || name == "host_id" {
			t.Fatalf("unexpected scattered state file %q in StateDir", name)
		}
	}

	// Reboot against the same StateDir and confirm full state recovery from kong.db.
	srv2, err := NewServer(daemonctl.Config{
		StateDir:       stateDir,
		DisableMCPHTTP: true,
	}, nil)
	if err != nil {
		t.Fatalf("second NewServer: %v", err)
	}
	defer func() {
		_ = srv2.agent.Close()
		if srv2.db != nil {
			_ = srv2.db.Close()
		}
	}()
	if got := srv2.MeshProfileSnapshot().Interface.Language; got != "zh-Hans" {
		t.Fatalf("reloaded MeshProfile language = %q, want zh-Hans", got)
	}
	if got := srv2.TranslationAPIKey(); got != "secret-key" {
		t.Fatalf("reloaded TranslationAPIKey = %q, want secret-key", got)
	}
	if d, ok := srv2.agent.GetDraft("session:s1"); !ok || d.Draft != "hello" {
		t.Fatalf("reloaded draft = (%+v, %v), want hello", d, ok)
	}
}

func TestNodeConfigOneTimeOnboardingMigrationRespectsHostOwnership(t *testing.T) {
	// 1. Legacy mesh_profile authored by THIS host adopts OnboardingCompleted=true into local NodeConfig.
	stateOwn := t.TempDir()
	srvOwn, err := NewServer(daemonctl.Config{StateDir: stateOwn, DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatalf("NewServer own: %v", err)
	}
	ownHostID := srvOwn.hostID
	legacyOwn := kongproto.DefaultMeshProfile()
	legacyOwn.Revision = 5
	legacyOwn.OriginHostID = ownHostID
	legacyOwn.Interface.OnboardingCompleted = true
	legacyOwn.Interface.FavoriteModels = []string{"codex:local-owned-model"}
	if err := srvOwn.db.PutConfigJSON(meshProfileConfigKey, 5, ownHostID, time.Now().UnixMilli(), legacyOwn); err != nil {
		t.Fatalf("seed legacy own mesh_profile: %v", err)
	}
	srvOwn.docs.configMu.Lock()
	srvOwn.docs.nodeConfigLoaded = false
	srvOwn.docs.configMu.Unlock()
	ownNC := srvOwn.RedactedNodeConfig()
	if !ownNC.OnboardingCompleted {
		t.Fatalf("expected local NodeConfig to adopt OnboardingCompleted from self-authored legacy mesh_profile")
	}
	if len(ownNC.Integrations.FavoriteModels) != 1 || ownNC.Integrations.FavoriteModels[0] != "codex:local-owned-model" {
		t.Fatalf("expected local NodeConfig to adopt FavoriteModels from self-authored legacy mesh_profile, got %v", ownNC.Integrations.FavoriteModels)
	}
	_ = srvOwn.agent.Close()
	_ = srvOwn.db.Close()

	// 2. Legacy mesh_profile authored by ANOTHER peer must NOT mark this host onboarded or adopt peer favorites.
	statePeer := t.TempDir()
	srvPeer, err := NewServer(daemonctl.Config{StateDir: statePeer, DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatalf("NewServer peer: %v", err)
	}
	legacyPeer := kongproto.DefaultMeshProfile()
	legacyPeer.Revision = 9
	legacyPeer.OriginHostID = "hostid:some-other-device"
	legacyPeer.Interface.OnboardingCompleted = true
	legacyPeer.Interface.FavoriteModels = []string{"antigravity:peer-only-model"}
	if err := srvPeer.db.PutConfigJSON(meshProfileConfigKey, 9, legacyPeer.OriginHostID, time.Now().UnixMilli(), legacyPeer); err != nil {
		t.Fatalf("seed legacy peer mesh_profile: %v", err)
	}
	srvPeer.docs.configMu.Lock()
	srvPeer.docs.nodeConfigLoaded = false
	srvPeer.docs.configMu.Unlock()
	peerNC := srvPeer.RedactedNodeConfig()
	if peerNC.OnboardingCompleted {
		t.Fatalf("local NodeConfig must NOT adopt OnboardingCompleted from another peer's legacy mesh_profile")
	}
	if len(peerNC.Integrations.FavoriteModels) != 0 {
		t.Fatalf("local NodeConfig must NOT adopt FavoriteModels from another peer's legacy mesh_profile, got %v", peerNC.Integrations.FavoriteModels)
	}
	_ = srvPeer.agent.Close()
	_ = srvPeer.db.Close()
}

func startIsolatedKongdForConfigTest(t *testing.T, extra daemonctl.Config) (*Server, *kongrpc.Client) {
	t.Helper()
	srv, _, dir := startPhase1TestServer(t, extra)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dir,
			SocketPath: filepath.Join(dir, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
		},
	})
	if err != nil {
		t.Fatalf("failed to connect to isolated kongd: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	return srv, cli
}

func waitForEventType(t *testing.T, ch <-chan kongrpc.SequencedEvent, want string) kongrpc.SequencedEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type == want {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for event %q", want)
		}
	}
}
