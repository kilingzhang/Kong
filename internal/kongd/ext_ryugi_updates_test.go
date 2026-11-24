//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

func TestRyugiUpdatePairSelection(t *testing.T) {
	t.Parallel()
	rec := ExtensionRecord{
		UpstreamVersion:          "1.102.9",
		CurrentVersion:           "1.102.9-kong.1",
		RuntimeVersion:           "1.25.0",
		RolledBackVersion:        "1.103.0",
		RolledBackRuntimeVersion: "1.26.0",
	}
	for _, tc := range []struct {
		name    string
		bundle  string
		runtime string
		manual  bool
		want    bool
	}{
		{name: "same pair", bundle: "1.102.9", runtime: "1.25.0"},
		{name: "runtime upgrade", bundle: "1.102.9", runtime: "1.26.0", want: true},
		{name: "bundle upgrade", bundle: "1.103.0", runtime: "1.25.0", want: true},
		{name: "runtime downgrade", bundle: "1.103.0", runtime: "1.24.0"},
		{name: "bundle downgrade", bundle: "1.102.8", runtime: "1.26.0"},
		{name: "rejected automatic pair", bundle: "1.103.0", runtime: "1.26.0"},
		{name: "retry rejected pair manually", bundle: "1.103.0", runtime: "1.26.0", manual: true, want: true},
		{name: "release after rejected pair", bundle: "1.103.0", runtime: "1.26.1", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := shouldUpdateRyugi(rec, tc.bundle, tc.runtime, tc.manual)
			if err != nil || got != tc.want {
				t.Fatalf("shouldUpdateRyugi = %t, %v, want %t", got, err, tc.want)
			}
		})
	}
	rec.RuntimeVersion = ""
	if update, err := shouldUpdateRyugi(rec, "1.102.9", "1.25.0", false); err != nil || !update {
		t.Fatalf("unpinned Ryugi runtime update = %t, %v", update, err)
	}
}

func TestRyugiUpdateSkipsIneligibleInstallations(t *testing.T) {
	var requests atomic.Int32
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}))
	t.Cleanup(metadata.Close)
	t.Setenv("KONG_RYUGI_UPSTREAM_API_URL", metadata.URL)
	for _, rec := range []ExtensionRecord{
		{},
		{ID: "ryugi", State: ExtStateActive, Source: "official_catalog"},
		{ID: "ryugi", State: ExtStateFailed, Enabled: true, Source: "official_catalog"},
		{ID: "ryugi", State: ExtStateActive, Enabled: true, Source: "local_dev"},
		{ID: "ryugi", State: ExtStateActive, Enabled: true, Source: "release_url"},
	} {
		m := &ExtensionManager{
			index:      ExtensionsIndex{Items: map[string]ExtensionRecord{"ryugi": rec}},
			httpClient: metadata.Client(),
		}
		if m.checkRyugiUpdate(context.Background(), nil, false) {
			t.Fatalf("ineligible record scheduled idle retry: %+v", rec)
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("ineligible records issued %d requests", got)
	}
}

func TestRyugiUpdateDefersForLiveView(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("requires Node.js")
	}
	const initialVersion = "1.105.2"
	const nextVersion = "1.105.4"
	source := buildMockUpstreamRyugiTarball(t, "1.105.3")
	initial := buildRyugiRuntimeFixture(t, initialVersion)
	next := buildRyugiRuntimeFixture(t, nextVersion)
	var nextRelease atomic.Bool
	var sourceDownloads atomic.Int32
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":"v1.105.3","tarball_url":%q}`, base+"/source")
		case "/source":
			sourceDownloads.Add(1)
			_, _ = w.Write(source)
		case "/ryugi-artifacts/latest":
			version, data := initialVersion, initial
			if nextRelease.Load() {
				version, data = nextVersion, next
			}
			fmt.Fprintf(w, `{"name":"ryugi-artifacts","version":%q,"dist":{"tarball":%q,"integrity":%q}}`,
				version, base+"/runtime/"+version, ryugiFixtureIntegrity(data))
		case "/runtime/" + initialVersion:
			_, _ = w.Write(initial)
		case "/runtime/" + nextVersion:
			_, _ = w.Write(next)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(registry.Close)
	t.Setenv("KONG_RYUGI_UPSTREAM_API_URL", registry.URL)
	t.Setenv("KONG_RYUGI_NPM_REGISTRY_URL", registry.URL)
	t.Setenv("KONG_RYUGI_BUNDLE_URL", "")
	m, err := NewExtensionManager(ExtensionManagerOptions{Config: Config{StateDir: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := m.Install(ctx, PluginInstallInput{ID: "ryugi", AutoGrant: true}); err != nil {
		t.Fatal(err)
	}
	ticket, err := m.IssueViewTicket(PluginIssueViewTicketInput{PluginID: "ryugi"}, Principal{})
	if err != nil {
		t.Fatal(err)
	}
	nextRelease.Store(true)
	if !m.checkRyugiUpdate(ctx, nil, false) {
		t.Fatal("live preview should schedule an idle retry")
	}
	assertUpdateStatus := func(state, runtime string) {
		t.Helper()
		status, err := m.Status(ctx, "ryugi")
		if err != nil {
			t.Fatal(err)
		}
		if status.UpdateState != state || status.RuntimeVersion != runtime {
			t.Fatalf("Ryugi state %q, runtime %q, detail %q, want %q and %q", status.UpdateState, status.RuntimeVersion, status.UpdateError, state, runtime)
		}
	}
	assertUpdateStatus("waiting_for_idle", initialVersion)
	if got := sourceDownloads.Load(); got != 1 {
		t.Fatalf("source downloaded %d times, want the initial install only", got)
	}
	m.ticketMu.Lock()
	entry := m.tickets[ticket.Ticket]
	entry.expiresAt = time.Now().Add(-time.Minute)
	m.tickets[ticket.Ticket] = entry
	m.ticketMu.Unlock()
	if m.checkRyugiUpdate(ctx, nil, false) {
		t.Fatal("expired preview should permit activation")
	}
	assertUpdateStatus("updated", nextVersion)
}
