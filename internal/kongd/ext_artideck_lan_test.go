//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

func TestArtideckLANNetworkSelection(t *testing.T) {
	wired := kongrpc.ArtideckLANNetwork{ID: "en0|192.168.1.10/24", Interface: "en0", IP: "192.168.1.10", Subnet: "192.168.1.0/24"}
	dhcp := kongrpc.ArtideckLANNetwork{ID: "en0|192.168.1.15/24", Interface: "en0", IP: "192.168.1.15", Subnet: wired.Subnet}
	other := kongrpc.ArtideckLANNetwork{ID: "en1|192.168.1.20/24", Interface: "en1", IP: "192.168.1.20", Subnet: wired.Subnet}
	alias := kongrpc.ArtideckLANNetwork{ID: "en0|192.168.1.30/24", Interface: "en0", IP: "192.168.1.30", Subnet: wired.Subnet}
	for _, tc := range []struct {
		name      string
		networks  []kongrpc.ArtideckLANNetwork
		selection string
		wantIP    string
		wantState kongrpc.ArtideckLANState
	}{
		{"no addresses", nil, wired.ID, "", kongrpc.ArtideckLANNoNetwork},
		{"one address", []kongrpc.ArtideckLANNetwork{wired}, "", wired.IP, kongrpc.ArtideckLANReady},
		{"two addresses need a choice", []kongrpc.ArtideckLANNetwork{wired, other}, "", "", kongrpc.ArtideckLANSelectNetwork},
		{"exact address", []kongrpc.ArtideckLANNetwork{wired, dhcp, other}, wired.ID, wired.IP, kongrpc.ArtideckLANReady},
		{"DHCP on same interface and subnet", []kongrpc.ArtideckLANNetwork{dhcp, other}, wired.ID, dhcp.IP, kongrpc.ArtideckLANReady},
		{"ambiguous replacement", []kongrpc.ArtideckLANNetwork{dhcp, alias}, wired.ID, "", kongrpc.ArtideckLANUnavailable},
		{"different interface on same subnet", []kongrpc.ArtideckLANNetwork{other}, wired.ID, "", kongrpc.ArtideckLANUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected, state := selectArtideckLANNetwork(tc.networks, tc.selection)
			if state != tc.wantState || selected.IP != tc.wantIP {
				t.Fatalf("selected %q (%s), want %q (%s)", selected.IP, state, tc.wantIP, tc.wantState)
			}
		})
	}
	in := kongrpc.PluginConfigureInput{ID: "artideck", ArtideckLAN: &kongrpc.ArtideckLANConfig{Enabled: true}}
	rec := artideckLANFixtureRecord()
	if cfg, err := validateArtideckLANConfig(in, rec, []kongrpc.ArtideckLANNetwork{wired}); err != nil || cfg.Network != wired.ID {
		t.Fatalf("single address configuration = %+v, %v", cfg, err)
	}
	if _, err := validateArtideckLANConfig(in, rec, []kongrpc.ArtideckLANNetwork{wired, other}); err == nil {
		t.Fatal("accepted multiple networks without a selection")
	}
	in.ProjectID = "a-project"
	if _, err := validateArtideckLANConfig(in, rec, []kongrpc.ArtideckLANNetwork{wired}); err == nil {
		t.Fatal("accepted a project-scoped LAN setting")
	}
	in.ProjectID, rec.Source = "", "local"
	if _, err := validateArtideckLANConfig(in, rec, []kongrpc.ArtideckLANNetwork{wired}); err == nil {
		t.Fatal("accepted LAN Access for a third-party bundle")
	}
}

func TestArtideckLANDefaultsOffAndPersists(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	m := srv.extMgr
	rec := artideckLANFixtureRecord()
	m.mu.Lock()
	m.index.Items[rec.ID] = rec // A legacy record has no LAN configuration.
	m.refreshArtideckLANLocked()
	initial := m.artideck.lan.status
	m.mu.Unlock()
	if initial.State != kongrpc.ArtideckLANOff || initial.Enabled || initial.URL != "" {
		t.Fatalf("legacy record enabled LAN: %+v", initial)
	}
	in := kongrpc.PluginConfigureInput{ID: rec.ID, ArtideckLAN: &kongrpc.ArtideckLANConfig{}}
	idxPath := m.cfg.WorkshopExtensionsIndexPath()
	if err := os.Rename(idxPath, idxPath+".before-test"); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(idxPath, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Configure(t.Context(), in); err == nil {
		t.Fatal("configuration succeeded even though the index could not be written")
	}
	m.mu.RLock()
	cfg := m.index.Items[rec.ID].ArtideckLAN
	m.mu.RUnlock()
	if cfg != nil {
		t.Fatalf("failed write changed LAN configuration: %+v", cfg)
	}
	if err := os.Remove(idxPath); err != nil {
		t.Fatal(err)
	}
	out, err := m.Configure(t.Context(), in)
	if err != nil || out.ArtideckLAN == nil || out.ArtideckLAN.State != kongrpc.ArtideckLANOff {
		t.Fatalf("disable returned %+v, %v", out.ArtideckLAN, err)
	}
	raw, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Items map[string]kongrpc.ExtensionRecord
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if persisted := saved.Items[rec.ID].ArtideckLAN; persisted == nil || persisted.Enabled {
		t.Fatalf("LAN configuration was not saved: %+v", persisted)
	}
}

func TestArtideckLANGrantExpiryAndSingleUse(t *testing.T) {
	var auth artideckLANAuth
	now := time.Now()
	first, err := auth.issue("/", now)
	if err != nil {
		t.Fatal(err)
	}
	if target, session := auth.redeem(first, now.Add(artideckLANGrantTTL)); target != "" || session.token != "" {
		t.Fatal("expired browser grant redeemed")
	}
	second, err := auth.issue("/document/a", now)
	if err != nil {
		t.Fatal(err)
	}
	if target, session := auth.redeem(second, now); target != "/document/a" || session.token == "" || !session.expiresAt.Equal(now.Add(artideckLANSessionTTL)) {
		t.Fatal("fresh grant did not start an expiring session")
	}
	if target, session := auth.redeem(second, now); target != "" || session.token != "" {
		t.Fatal("redeemed browser grant could be reused")
	}
}

func artideckLANFixtureRecord() kongrpc.ExtensionRecord {
	return kongrpc.ExtensionRecord{
		ID: "artideck", Source: "official_catalog", Enabled: true, State: kongrpc.ExtStateActive,
		GrantedPermissions: []string{kongrpc.ExtPermServiceLocalHTTP, kongrpc.ExtPermFSProjectDotDirPfx + ".artideck"},
	}
}

func TestArtideckLANConfigureNotBlockedByUpdateStaging(t *testing.T) {
	const nextVersion = "1.121.0"
	archive := artideckArchiveFixture(t, "Innei-artideck-fixture", map[string]string{
		".claude-plugin/plugin.json":        `{"version":"` + nextVersion + `"}`,
		"LICENSE":                           "license fixture\n",
		"skills/route/SKILL.md":             "# route\n",
		"skills/artifacts/app/ryugi.cjs":    "// launcher fixture\n",
		"hooks/selection-context.cjs":       "// hook fixture\n",
		"hooks/flush-artifacts.cjs":         "// hook fixture\n",
		"skills/artifacts/app/cmd-comment-watch.cjs": "// watcher fixture\n",
	})

	stagingStarted := make(chan struct{})
	releaseStaging := make(chan struct{})
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/source.tar.gz" {
			close(stagingStarted)
			select {
			case <-releaseStaging:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write(archive)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(httpSrv.Close)

	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	m := srv.extMgr
	m.httpClient = httpSrv.Client()

	now := time.Now().UTC().Add(-time.Minute)
	rec := artideckLANFixtureRecord()
	rec.CurrentVersion = "1.120.0-kong.1"
	rec.UpstreamVersion = "1.120.0"
	rec.RuntimeVersion = "1.120.0"
	rec.InstalledAt = now
	rec.UpdatedAt = now
	m.mu.Lock()
	m.index.Items[rec.ID] = rec
	m.mu.Unlock()

	type installResult struct {
		out kongrpc.PluginInstallOutput
		err error
	}
	installDone := make(chan installResult, 1)
	go func() {
		out, iErr := m.installWithArtideck(t.Context(), kongrpc.PluginInstallInput{
			ID:          "artideck",
			AutoGrant:   true,
			SkipPrewarm: true,
		}, pluginArtideckInstallCtx{
			automatic:        true,
			artideckManual:   true,
			artideckRelease:  &artideckRelease{Version: nextVersion, TarballURL: httpSrv.URL + "/source.tar.gz"},
			artideckPrevious: &rec,
		})
		installDone <- installResult{out: out, err: iErr}
	}()

	select {
	case <-stagingStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("background update did not enter staging")
	}

	cfgCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	out, err := m.Configure(cfgCtx, kongrpc.PluginConfigureInput{
		ID:          "artideck",
		ArtideckLAN: &kongrpc.ArtideckLANConfig{Enabled: false},
	})
	if err != nil {
		close(releaseStaging)
		t.Fatalf("Configure blocked during update staging: %v", err)
	}
	if out.ArtideckLAN == nil || out.ArtideckLAN.State != kongrpc.ArtideckLANOff {
		close(releaseStaging)
		t.Fatalf("unexpected LAN status: %+v", out.ArtideckLAN)
	}

	close(releaseStaging)
	res := <-installDone
	if res.err != nil {
		t.Fatalf("staged update failed after concurrent Configure: %v", res.err)
	}
	if res.out.Extension.Record.UpstreamVersion != nextVersion {
		t.Fatalf("updated version = %q, want %q", res.out.Extension.Record.UpstreamVersion, nextVersion)
	}
	m.mu.RLock()
	savedLAN := m.index.Items["artideck"].ArtideckLAN
	m.mu.RUnlock()
	if savedLAN == nil || savedLAN.Enabled {
		t.Fatalf("update did not preserve ArtideckLAN configured during staging: %+v", savedLAN)
	}
}

func TestArtideckLANConfigureRespectsContextDeadline(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	m := srv.extMgr
	rec := artideckLANFixtureRecord()
	m.mu.Lock()
	m.index.Items[rec.ID] = rec
	m.mu.Unlock()

	if err := m.nodeProbe.lifecycleMu.LockContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = m.Configure(ctx, kongrpc.PluginConfigureInput{
		ID:          rec.ID,
		ArtideckLAN: &kongrpc.ArtideckLANConfig{Enabled: false},
	})
	m.nodeProbe.lifecycleMu.Unlock()

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Configure error = %v, want %v", err, context.DeadlineExceeded)
	}
	m.mu.RLock()
	got := m.index.Items[rec.ID].ArtideckLAN
	m.mu.RUnlock()
	if got != nil {
		t.Fatalf("timed-out Configure still mutated ArtideckLAN: %+v", got)
	}
}

func TestArtideckWatchRegexMatchesAllArtifactKinds(t *testing.T) {
	for _, kind := range []string{"document", "artboard", "whiteboard", "slides", "storyboard", "preview", "verify", "html", "report"} {
		input := kind + "/demo-item"
		if !artideckWatchArtifactRef.MatchString(input) {
			t.Fatalf("artideckWatchArtifactRef did not match %q", input)
		}
	}
}

func TestArtideckViewTicketRevokeUnblocksIdle(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	m := srv.extMgr
	m.ticketMu.Lock()
	m.tickets["tok-active"] = extViewTicketEntry{
		pluginID:  "artideck",
		expiresAt: time.Now().Add(5 * time.Minute),
	}
	m.ticketMu.Unlock()
	if m.artideckIdle(nil) {
		t.Fatal("expected active view ticket to block artideckIdle")
	}
	if !m.RevokeViewTicket("artideck", "tok-active") {
		t.Fatal("expected RevokeViewTicket to return true for existing ticket")
	}
	if m.RevokeViewTicket("artideck", "tok-active") {
		t.Fatal("expected second RevokeViewTicket to return false")
	}
	if !m.artideckIdle(nil) {
		t.Fatal("expected artideckIdle to become true immediately after revoking ticket")
	}
}

func TestArtideckUpdateProgressSurfacesPhaseAndVersion(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	m := srv.extMgr
	rec := artideckLANFixtureRecord()
	rec.RuntimeVersion = "1.121.1"
	m.mu.Lock()
	m.index.Items[rec.ID] = rec
	m.mu.Unlock()

	m.setArtideckUpdateStatus("applying", "")
	m.setArtideckUpdateProgress("downloading_runtime", "1.122.0")
	m.mu.RLock()
	st := m.statusInfoLocked(rec.ID, rec, false, "")
	m.mu.RUnlock()
	if st.UpdateState != "applying" || st.UpdatePhase != "downloading_runtime" || st.UpdateTargetVersion != "1.122.0" {
		t.Fatalf("unexpected applying progress status: state=%q phase=%q target=%q", st.UpdateState, st.UpdatePhase, st.UpdateTargetVersion)
	}

	m.setArtideckUpdateStatus("installed", "")
	m.mu.RLock()
	st = m.statusInfoLocked(rec.ID, rec, false, "")
	m.mu.RUnlock()
	if st.UpdatePhase != "" || st.UpdateTargetVersion != "" {
		t.Fatalf("expected progress phase and target version to clear after update finishes, got phase=%q target=%q", st.UpdatePhase, st.UpdateTargetVersion)
	}
}
