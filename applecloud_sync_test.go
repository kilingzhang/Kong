package main

import (
	"context"
	"errors"
	"io"
	"iter"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/applecloud"
	"kong/internal/kongd"
	"kong/internal/kongd/relay"
	"kong/internal/remoteview"
)

type fakeCloudMeshBackend struct {
	mu            sync.Mutex
	status        applecloud.AccountStatus
	peers         []applecloud.CloudPeerHost
	watchCh       chan string
	extraWatchers []chan string
}

func (f *fakeCloudMeshBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	status := f.status
	if status.State == "available" && status.AccountScope == "" {
		status.AccountScope = "test-account"
	}
	return status, nil
}

func (f *fakeCloudMeshBackend) FetchPeerHosts(
	_ context.Context,
	_ string,
	requestedPeerIDs []string,
) ([]applecloud.CloudPeerHost, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]applecloud.CloudPeerHost, len(f.peers))
	copy(out, f.peers)
	requested := make(map[string]bool, len(requestedPeerIDs))
	for _, id := range requestedPeerIDs {
		requested[id] = true
	}
	for i := range out {
		if !requested[out[i].Card.HostID] {
			out[i].Token = ""
			out[i].RelayURL = ""
			out[i].CredentialVersion = ""
			out[i].CredentialIssuedAtUnix = 0
		}
	}
	return out, nil
}

func (f *fakeCloudMeshBackend) RequestPeerCredential(
	context.Context,
	string,
	string,
	string,
	string,
) error {
	return nil
}

func (f *fakeCloudMeshBackend) RevokePeerCredentialRequest(
	context.Context,
	string,
	string,
) error {
	return nil
}

func (f *fakeCloudMeshBackend) WatchNetwork(ctx context.Context) iter.Seq2[string, error] {
	ch := make(chan string, 16)
	f.mu.Lock()
	f.extraWatchers = append(f.extraWatchers, ch)
	primary := f.watchCh
	f.mu.Unlock()
	return func(yield func(string, error) bool) {
		for {
			select {
			case <-ctx.Done():
				return
			case sig, ok := <-ch:
				if !ok || !yield(sig, nil) {
					return
				}
			case sig, ok := <-primary:
				if !ok || !yield(sig, nil) {
					return
				}
			}
		}
	}
}

func TestAppleCloudSyncNotProvisionedDegradesCleanly(t *testing.T) {
	fake := &fakeCloudMeshBackend{
		status: applecloud.AccountStatus{State: "not_provisioned", ContainerID: "iCloud.app.kong"},
	}
	a := newApp()
	a.cloudMesh.backend = fake
	a.server.connected = true
	a.server.status.HostID = "self-host-id"
	a.server.status.Network.LANAddresses = []string{"https://192.168.1.10:8421"}

	a.syncAppleCloudOnce(context.Background())

	st, _, _, lastErr := a.appleCloudStatusSnapshot()
	if st.State != "not_provisioned" || lastErr != "" {
		t.Fatalf("expected clean not_provisioned state without error, got st=%+v err=%q", st, lastErr)
	}
}

func TestAppleCloudDiscoverySyncFiltersSelfAndNeverCreatesCredentials(t *testing.T) {
	dir := t.TempDir()
	srv, err := kongd.NewServer(kongd.Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	var cli *kongd.Client
	var boot kongd.BootstrapOutput
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{
			Config:    kongd.Config{StateDir: dir},
			AutoStart: false,
		})
		if cErr == nil {
			cli = c
			boot = b
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if cli == nil {
		t.Fatal("failed to connect to test local server")
	}
	defer cli.Close(ctx)

	fake := &fakeCloudMeshBackend{
		status: applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		peers: []applecloud.CloudPeerHost{
			{
				// Self host must be filtered out when pulling peers!
				Card: applecloud.CloudHostCard{
					SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
					HostID:             boot.ServerStatus.HostID,
					Label:              "Self Duplicate",
					Endpoints:          []string{"https://192.168.1.99:8421"},
					LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
				},
				Token: strings.Repeat("d", 64),
			},
			{
				Card: applecloud.CloudHostCard{
					SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
					HostID:             "remote-office-mac",
					Label:              "Studio Mac",
					Endpoints:          []string{"https://192.168.1.50:8421", "https://studio.tailnet.ts.net"},
					TLSFingerprint:     boot.ServerStatus.Network.TLSFingerprint,
					Platform:           "darwin",
					LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
				},
				Token: strings.Repeat("e", 64),
			},
		},
		watchCh: make(chan string, 2),
	}

	a := newApp()
	a.cloudMesh.backend = fake
	a.server.cfg = kongd.Config{StateDir: dir}
	a.server.client = cli
	a.server.connected = true
	a.server.status = boot.ServerStatus
	a.server.status.Settings.TailscaleMode = "tsnet"
	a.server.status.Network.State = "signed-out"
	defer a.shutdownRemoteHub()

	a.syncAppleCloudOnce(ctx)

	// Discovery belongs to the UI. Host registration and its credential belong
	// to the detached kongd process.
	pairedClients, err := cli.ListPairedClients(ctx)
	if err != nil || len(pairedClients) != 0 {
		t.Fatalf("UI discovery created credentials: err=%v list=%+v", err, pairedClients)
	}

	// 2. Discovery updates only the registry. Nothing is imported implicitly.
	listed, err := cli.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	if len(listed.Hosts) != 0 {
		t.Fatalf("expected discovery to leave the local host store empty, got %+v", listed.Hosts)
	}
	registry := a.cloudRegistrySnapshot()
	if len(registry) != 1 || registry[0].HostID != "remote-office-mac" {
		t.Fatalf("expected self to be filtered from the cloud registry, got %+v", registry)
	}
	if registry[0].Token != "" || registry[0].RelayURL != "" {
		t.Fatalf("public discovery unexpectedly loaded peer credentials: %+v", registry[0])
	}

	// 3. The device's own network settings remain untouched.
	st, syncing, lastSync, lastErr := a.appleCloudStatusSnapshot()
	if st.State != "available" || syncing || lastSync.IsZero() || lastErr != "" {
		t.Fatalf("unexpected cloud snapshot: st=%+v syncing=%v lastSync=%v err=%q", st, syncing, lastSync, lastErr)
	}
	if got := a.effectiveRelayURL(); got != "" {
		t.Fatalf("iCloud sync must not inject a relay URL, got %q", got)
	}
	if got := a.server.status.Settings.RelayURL; got != "" {
		t.Fatalf("local relay URL changed by iCloud sync: %q", got)
	}

	// 4. NWPathMonitor transition triggers failback timer + sync via WatchNetwork.
	beforeGen := a.hub.failbackGen
	a.startAppleCloudRuntime()
	defer a.stopAppleCloudRuntime()
	fake.watchCh <- "satisfied|en0:wifi"

	waitWatch := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitWatch) {
		a.hub.mu.RLock()
		g := a.hub.failbackGen
		a.hub.mu.RUnlock()
		if g > beforeGen {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("expected WatchNetwork path change to bump failbackGen via notifyNetworkPathChanged")
}

func TestAppleCloudSyncOnlyUpdatesExplicitRegistryImports(t *testing.T) {
	dir := t.TempDir()
	srv, err := kongd.NewServer(kongd.Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		cancelRun()
		<-done
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cli *kongd.Client
	var boot kongd.BootstrapOutput
	for i := 0; i < 80; i++ {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{
			Config:    kongd.Config{StateDir: dir},
			AutoStart: false,
		})
		if cErr == nil {
			cli, boot = c, b
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		t.Fatal("failed to connect to test local server")
	}
	defer cli.Close(context.Background())

	peerToken := strings.Repeat("e", 64)
	lanOne := "https://10.0.0.231:8421"
	lanTwo := "https://192.168.4.9:8421"
	seeded, err := cli.PutHost(ctx, kongd.HostRecord{
		HostID:    "peer-game",
		Label:     "game",
		Endpoints: []string{lanOne},
		Token:     peerToken,
		Source:    "icloud",
		Disabled:  true,
	})
	if err != nil {
		t.Fatalf("seed PutHost: %v", err)
	}

	fake := &fakeCloudMeshBackend{
		status: applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		peers: []applecloud.CloudPeerHost{{
			Card: applecloud.CloudHostCard{
				SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
				HostID:             "peer-game",
				Label:              "kong-game",
				Endpoints:          []string{lanOne, lanTwo, "https://game.tail.ts.net"},
				LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
			},
			Token: peerToken,
		}},
	}

	a := newApp()
	a.cloudMesh.backend = fake
	a.server.cfg = kongd.Config{StateDir: dir}
	a.server.client = cli
	a.server.connected = true
	a.server.status = boot.ServerStatus
	defer a.shutdownRemoteHub()

	if snap := a.remoteHostsSnapshot(); len(snap) != 0 {
		t.Fatalf("expected empty startup snapshot, got %+v", snap)
	}

	a.syncAppleCloudOnce(ctx)

	after, err := cli.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	if len(after.Hosts) != 1 {
		t.Fatalf("expected a single host record, got %+v", after.Hosts)
	}
	got := after.Hosts[0]
	if got.Label != "game" {
		t.Fatalf("startup sync reverted the custom label to %q", got.Label)
	}
	if !got.Disabled {
		t.Fatal("startup sync re-enabled a host the user disconnected")
	}
	if got.Source != "icloud" {
		t.Fatalf("startup sync changed the source to %q", got.Source)
	}
	if got := strings.Join(after.Hosts[0].Endpoints, ","); got != lanOne {
		t.Fatalf("a source label alone imported or changed the record: %s", got)
	}

	imported, err := cli.PutHost(ctx, kongd.HostRecord{
		ID:                  seeded.Host.ID,
		Label:               "game",
		Endpoints:           []string{lanOne},
		Token:               peerToken,
		Disabled:            true,
		RegistryManaged:     true,
		TransportSelections: []string{"lan"},
	})
	if err != nil {
		t.Fatalf("explicit registry import: %v", err)
	}
	if imported.Host.Label != "game" || !imported.Host.Disabled || imported.Host.Token != peerToken {
		t.Fatalf("explicit import lost local state: %+v", imported.Host)
	}
	a.syncAppleCloudOnce(ctx)
	after, err = cli.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts after import: %v", err)
	}
	wantEPs := strings.Join([]string{lanOne, lanTwo}, ",")
	if got := strings.Join(after.Hosts[0].Endpoints, ","); got != wantEPs {
		t.Fatalf("registry-managed LAN set = %s, want %s", got, wantEPs)
	}
	if after.Hosts[0].Label != "game" || !after.Hosts[0].Disabled || after.Hosts[0].Source != "icloud" {
		t.Fatalf("registry update changed local fields: %+v", after.Hosts[0])
	}

	before := after.Hosts[0].UpdatedAt
	a.syncAppleCloudOnce(ctx)
	again, err := cli.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts 2: %v", err)
	}
	if len(again.Hosts) != 1 || again.Hosts[0].UpdatedAt != before {
		t.Fatalf("expected no write on unchanged sync, before=%q after=%+v", before, again.Hosts)
	}

	fake.mu.Lock()
	fake.peers[0].Card.Endpoints = nil
	fake.mu.Unlock()
	a.syncAppleCloudOnce(ctx)
	withdrawn, err := cli.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts after route withdrawal: %v", err)
	}
	if len(withdrawn.Hosts) != 1 || len(withdrawn.Hosts[0].Endpoints) != 0 {
		t.Fatalf("withdrawing every registered route must stop dialing, got %+v", withdrawn.Hosts)
	}
	if registry := a.cloudRegistrySnapshot(); len(registry) != 1 || len(registry[0].Endpoints) != 0 {
		t.Fatalf("empty registry entry was dropped: %+v", registry)
	}

	fake.mu.Lock()
	fake.peers[0].Card.Endpoints = []string{lanOne, lanTwo}
	fake.mu.Unlock()
	a.syncAppleCloudOnce(ctx)
	restored, err := cli.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts after route restore: %v", err)
	}
	if len(restored.Hosts) != 1 || strings.Join(restored.Hosts[0].Endpoints, ",") != wantEPs {
		t.Fatalf("registry route restore = %+v, want %s", restored.Hosts, wantEPs)
	}
}

type recordingRemoteHostStore struct {
	hosts      []kongd.HostRecord
	putCount   int
	applyCount int
}

func (s *recordingRemoteHostStore) PutHost(_ context.Context, host kongd.HostRecord) (kongd.HostsPutOutput, error) {
	s.putCount++
	s.hosts = append(s.hosts, host)
	return kongd.HostsPutOutput{Host: host, Hosts: s.hosts}, nil
}

func (s *recordingRemoteHostStore) ListHosts(context.Context) (kongd.HostsListOutput, error) {
	return kongd.HostsListOutput{Hosts: s.hosts}, nil
}

func (s *recordingRemoteHostStore) RemoveHost(_ context.Context, id, label string) (kongd.HostsRemoveOutput, error) {
	id = strings.TrimSpace(id)
	label = strings.TrimSpace(label)
	next := make([]kongd.HostRecord, 0, len(s.hosts))
	removed := false
	for _, h := range s.hosts {
		if (id != "" && h.ID == id) || (label != "" && strings.EqualFold(h.Label, label)) {
			removed = true
			continue
		}
		next = append(next, h)
	}
	s.hosts = next
	return kongd.HostsRemoveOutput{
		Removed: removed,
		Hosts:   slices.Clone(s.hosts),
	}, nil
}

func (s *recordingRemoteHostStore) ApplyRegistryHost(_ context.Context, incoming kongd.HostRecord, _ bool) (kongd.HostsPutOutput, error) {
	s.applyCount++
	for i, existing := range s.hosts {
		if !existing.RegistryManaged || existing.HostID != incoming.HostID {
			continue
		}
		if incoming.ID != "" && existing.ID != incoming.ID {
			continue
		}
		changed := !reflect.DeepEqual(existing, incoming)
		s.hosts[i] = incoming
		return kongd.HostsPutOutput{
			Host:    incoming,
			Hosts:   slices.Clone(s.hosts),
			Changed: changed,
		}, nil
	}
	return kongd.HostsPutOutput{Hosts: slices.Clone(s.hosts)}, nil
}

func (s *recordingRemoteHostStore) PairHost(context.Context, kongd.HostsPairInput) (kongd.HostsPutOutput, error) {
	return kongd.HostsPutOutput{}, nil
}

func (s *recordingRemoteHostStore) DiscoverHosts(context.Context) (kongd.HostsDiscoverOutput, error) {
	return kongd.HostsDiscoverOutput{}, nil
}

func TestCloudRegistryNeverCreatesLocalImports(t *testing.T) {
	store := &recordingRemoteHostStore{}
	a := newApp()
	a.cloudMesh.accountScope = "account-a"
	a.cloudMesh.registry = []cloudRegistryHost{{
		HostID:    "hostid:peer",
		Label:     "Peer",
		Endpoints: []string{"https://10.0.0.8:8421"},
	}}

	latest, changed, err := a.applyCloudRegistryToImportedHosts(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if changed || store.applyCount != 0 || len(store.hosts) != 0 || len(latest.Hosts) != 0 {
		t.Fatalf("registry discovery created local imports: changed=%v applies=%d hosts=%+v latest=%+v", changed, store.applyCount, store.hosts, latest.Hosts)
	}
}

func TestCloudAccountTransitionClearsOnlyForeignAndUnknownSecrets(t *testing.T) {
	store := &recordingRemoteHostStore{hosts: []kongd.HostRecord{
		{
			ID:                             "host:current",
			HostID:                         "hostid:current",
			Label:                          "Current",
			RegistryManaged:                true,
			RegistryAccount:                "account-b",
			Token:                          "current-token",
			RelayURL:                       "kong-relay://current@relay.example:8443",
			RegistryCredentialVersion:      "v2",
			RegistryCredentialIssuedAtUnix: 200,
		},
		{
			ID:                             "host:foreign",
			HostID:                         "hostid:foreign",
			Label:                          "Foreign",
			RegistryManaged:                true,
			RegistryAccount:                "account-a",
			Token:                          "foreign-token",
			RelayURL:                       "kong-relay://foreign@relay.example:8443",
			RegistryCredentialVersion:      "v1",
			RegistryCredentialIssuedAtUnix: 100,
		},
		{
			ID:              "host:unknown",
			HostID:          "hostid:unknown",
			Label:           "Unknown",
			RegistryManaged: true,
			Token:           "unknown-token",
		},
	}}
	a := newApp()
	latest, changed, err := a.clearStaleCloudAccountCredentials(
		context.Background(),
		store,
		"account-b",
	)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || len(latest.Hosts) != 3 || len(store.hosts) != 3 {
		t.Fatalf("account cleanup changed=%v latest=%+v hosts=%+v", changed, latest.Hosts, store.hosts)
	}
	if store.hosts[0].Token != "current-token" ||
		store.hosts[0].RelayURL == "" ||
		store.hosts[0].RegistryAccount != "account-b" {
		t.Fatalf("same-account credential changed: %+v", store.hosts[0])
	}
	for _, index := range []int{1, 2} {
		record := store.hosts[index]
		if record.RegistryAccount != "account-b" ||
			record.Token != "" ||
			record.RelayURL != "" ||
			record.RegistryCredentialVersion != "" ||
			record.RegistryCredentialIssuedAtUnix != 0 {
			t.Fatalf("foreign or unknown account secret survived: %+v", record)
		}
	}
}

func TestNormalizeCloudRegistryStripsSecretsWithoutNonemptyFingerprint(t *testing.T) {
	for _, fingerprint := range []string{"", "not-a-fingerprint"} {
		t.Run(fingerprint, func(t *testing.T) {
			got := normalizeCloudRegistry([]cloudRegistryHost{{
				SchemaVersion:  applecloud.CurrentHostCardSchemaVersion,
				HostID:         "hostid:peer",
				Label:          "Peer",
				Endpoints:      []string{"https://10.0.0.8:8421"},
				TLSFingerprint: fingerprint,
				Token:          "must-not-be-used",
				RelayURL:       "kong-relay://secret@relay.example:8443",
			}}, "")
			if len(got) != 1 {
				t.Fatalf("normalized registry = %+v, want one host", got)
			}
			if got[0].TLSFingerprint != "" || got[0].Token != "" || got[0].RelayURL != "" {
				t.Fatalf("secrets retained without nonempty fingerprint: %+v", got[0])
			}
		})
	}
}

func TestCloudRegistryExcludesThisDevice(t *testing.T) {
	a := newApp()
	a.server.status.HostID = "hostid:self"
	futureLease := time.Now().Add(time.Hour).Unix()
	a.replaceCloudRegistry([]applecloud.CloudPeerHost{
		{Card: applecloud.CloudHostCard{SchemaVersion: applecloud.CurrentHostCardSchemaVersion, HostID: "hostid:self", Label: "This Mac", Endpoints: []string{"https://10.0.0.2:8421"}, LeaseExpiresAtUnix: futureLease}},
		{Card: applecloud.CloudHostCard{SchemaVersion: applecloud.CurrentHostCardSchemaVersion, HostID: "hostid:peer", Label: "Peer", Endpoints: []string{"https://10.0.0.8:8421"}, LeaseExpiresAtUnix: futureLease}},
	})
	registry := a.cloudRegistrySnapshot()
	if len(registry) != 1 || registry[0].HostID != "hostid:peer" {
		t.Fatalf("registry = %+v, want only the peer", registry)
	}
}

func TestCloudRegistryRejectsOldSchemaAndKeepsDistinctSameLabelHosts(t *testing.T) {
	a := newApp()
	futureLease := time.Now().Add(time.Hour).Unix()
	a.replaceCloudRegistry([]applecloud.CloudPeerHost{
		{Card: applecloud.CloudHostCard{HostID: "hostid:old", Label: "kong-dev-remote", Endpoints: []string{"https://10.0.0.2:8421"}}},
		{Card: applecloud.CloudHostCard{SchemaVersion: applecloud.CurrentHostCardSchemaVersion, HostID: "hostid:a", Label: "kong-dev-remote", Endpoints: []string{"https://10.0.0.3:8421"}, LeaseExpiresAtUnix: futureLease}},
		{Card: applecloud.CloudHostCard{SchemaVersion: applecloud.CurrentHostCardSchemaVersion, HostID: "hostid:b", Label: "kong-dev-remote", Endpoints: []string{"https://10.0.0.4:8421"}, LeaseExpiresAtUnix: futureLease}},
	})
	registry := a.cloudRegistrySnapshot()
	if len(registry) != 2 || registry[0].HostID != "hostid:a" || registry[1].HostID != "hostid:b" {
		t.Fatalf("current HostID registrations = %+v, want two same-label peers and no old schema", registry)
	}
}

func TestCloudRelayCapabilityRefreshesImportedRouteAndSecret(t *testing.T) {
	fingerprint := "sha256:" + strings.Repeat("a", 64)
	store := &recordingRemoteHostStore{hosts: []kongd.HostRecord{{
		ID:                  "host:peer",
		HostID:              "hostid:peer",
		Label:               "Peer",
		TLSFingerprint:      fingerprint,
		Source:              "icloud",
		RegistryManaged:     true,
		TransportSelections: []string{"relay"},
		Endpoints:           []string{"relay://peer"},
	}}}
	relayURL := "kong-relay://rotated-secret@relay.example:8443?fp=sha256:" + strings.Repeat("a", 64)
	a := newApp()
	a.cloudMesh.accountScope = "account-a"
	a.replaceCloudRegistry([]applecloud.CloudPeerHost{{
		Card: applecloud.CloudHostCard{
			SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
			HostID:             "hostid:peer",
			Label:              "Peer",
			Endpoints:          []string{},
			TLSFingerprint:     fingerprint,
			SupportsRelay:      true,
			LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
		},
		Token:    "relay-grant-token",
		RelayURL: relayURL,
	}})

	latest, changed, err := a.applyCloudRegistryToImportedHosts(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || store.applyCount != 1 || len(store.hosts) != 1 {
		t.Fatalf("relay capability did not refresh imported route: changed=%v applies=%d hosts=%+v", changed, store.applyCount, store.hosts)
	}
	if len(latest.Hosts) != 1 {
		t.Fatalf("relay refresh returned incomplete host list: %+v", latest.Hosts)
	}
	got := store.hosts[0]
	if !reflect.DeepEqual(got.Endpoints, []string{"relay://peer"}) || got.RelayURL != relayURL {
		t.Fatalf("relay route/secret = endpoints %v relay_url %q", got.Endpoints, got.RelayURL)
	}

	public := a.cloudRegistryDiscoveredHosts()
	if len(public) != 1 ||
		!reflect.DeepEqual(public[0].Endpoints, []string{"relay://peer"}) ||
		public[0].RelayURL != relayURL {
		t.Fatalf("discovery relay capability = %+v", public)
	}

	revokedStore := &recordingRemoteHostStore{hosts: []kongd.HostRecord{got}}
	a.replaceCloudRegistry([]applecloud.CloudPeerHost{{
		Card: applecloud.CloudHostCard{
			SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
			HostID:             "hostid:peer",
			Label:              "Peer",
			Endpoints:          []string{},
			TLSFingerprint:     fingerprint,
			LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
		},
	}})
	_, changed, err = a.applyCloudRegistryToImportedHosts(context.Background(), revokedStore)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || len(revokedStore.hosts) != 1 {
		t.Fatalf("revoked relay did not update imported host: changed=%v hosts=%+v", changed, revokedStore.hosts)
	}
	revoked := revokedStore.hosts[0]
	if len(revoked.Endpoints) != 0 || revoked.RelayURL != "" {
		t.Fatalf("revoked relay still has route/secret: %+v", revoked)
	}
}

func TestCloudRelayImportUpdatesWhenCredentialsArriveLater(t *testing.T) {
	store := &recordingRemoteHostStore{hosts: []kongd.HostRecord{{
		ID:                  "host:peer",
		HostID:              "hostid:peer",
		Label:               "Peer",
		Source:              "icloud",
		RegistryManaged:     true,
		TransportSelections: []string{"relay"},
	}}}
	a := newApp()
	a.cloudMesh.accountScope = "account-a"
	lease := time.Now().Add(time.Hour).Unix()
	fingerprint := "sha256:" + strings.Repeat("a", 64)
	a.replaceCloudRegistry([]applecloud.CloudPeerHost{{
		Card: applecloud.CloudHostCard{
			SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
			HostID:             "hostid:peer",
			Label:              "Peer",
			TLSFingerprint:     fingerprint,
			SupportsRelay:      true,
			LeaseExpiresAtUnix: lease,
		},
	}})

	if _, _, err := a.applyCloudRegistryToImportedHosts(context.Background(), store); err != nil {
		t.Fatal(err)
	}
	imported := store.hosts[len(store.hosts)-1]
	if !reflect.DeepEqual(imported.Endpoints, []string{"relay://peer"}) ||
		imported.TLSFingerprint != fingerprint ||
		imported.Token != "" || imported.RelayURL != "" {
		t.Fatalf("relay import before credential sync = %+v", imported)
	}

	const (
		token    = "mesh-token-from-keychain"
		relayURL = "kong-relay://relay-secret@relay.example:8443"
	)
	a.replaceCloudRegistry([]applecloud.CloudPeerHost{{
		Card: applecloud.CloudHostCard{
			SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
			HostID:             "hostid:peer",
			Label:              "Peer",
			TLSFingerprint:     fingerprint,
			SupportsRelay:      true,
			LeaseExpiresAtUnix: lease,
		},
		Token:    token,
		RelayURL: relayURL,
	}})
	latest, changed, err := a.applyCloudRegistryToImportedHosts(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || len(latest.Hosts) != 1 || len(store.hosts) != 1 {
		t.Fatalf("late credential did not update import: changed=%v latest=%+v", changed, latest.Hosts)
	}
	updated := store.hosts[0]
	if !reflect.DeepEqual(updated.Endpoints, []string{"relay://peer"}) ||
		updated.Token != token || updated.RelayURL != relayURL {
		t.Fatalf("late credential update = %+v", updated)
	}
}

func TestCloudRegistryCacheNeverStoresRelaySecret(t *testing.T) {
	dir := t.TempDir()
	a := newApp()
	a.server.cfg.StateDir = dir
	secretURL := "kong-relay://cache-secret@relay.example:8443"
	a.persistCloudRegistry([]cloudRegistryHost{{
		SchemaVersion: applecloud.CurrentHostCardSchemaVersion,
		HostID:        "hostid:peer",
		Label:         "Peer",
		Endpoints:     []string{"relay://peer"},
		SupportsRelay: true,
		RelayURL:      secretURL,
	}})
	data, err := os.ReadFile(filepath.Join(dir, "icloud-registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "cache-secret") || strings.Contains(string(data), secretURL) {
		t.Fatalf("public registry cache leaked relay secret: %s", data)
	}
}

func TestDiscoveryRefreshFetchesCurrentCloudRegistry(t *testing.T) {
	fake := &fakeCloudMeshBackend{
		status: applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		peers: []applecloud.CloudPeerHost{{
			Card: applecloud.CloudHostCard{
				SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
				HostID:             "hostid:peer",
				Label:              "kong-dev-remote",
				Endpoints:          []string{"https://100.64.0.3:8421"},
				LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
			},
		}},
	}
	a := newApp()
	a.cloudMesh.backend = fake

	_, changed, err := a.refreshCloudRegistryForDiscovery(context.Background(), &recordingRemoteHostStore{})
	if err != nil || changed {
		t.Fatalf("discovery refresh err=%v changed=%v", err, changed)
	}
	registry := a.cloudRegistrySnapshot()
	if len(registry) != 1 || registry[0].HostID != "hostid:peer" {
		t.Fatalf("scan did not fetch the latest registry: %+v", registry)
	}
}

func TestCloudDiscoveryUsesLeaseWithoutDroppingImportedHost(t *testing.T) {
	a := newApp()
	a.server.cfg.StateDir = t.TempDir()
	a.cloudMesh.accountScope = "account-a"
	now := time.Now()
	a.replaceCloudRegistry([]applecloud.CloudPeerHost{
		{Card: applecloud.CloudHostCard{
			SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
			HostID:             "hostid:live",
			Label:              "Live",
			Endpoints:          []string{"https://10.0.0.8:8421"},
			LeaseExpiresAtUnix: now.Add(time.Minute).Unix(),
		}},
		{Card: applecloud.CloudHostCard{
			SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
			HostID:             "hostid:expired",
			Label:              "Offline",
			Endpoints:          []string{"https://10.0.0.9:8421"},
			LeaseExpiresAtUnix: now.Add(-time.Minute).Unix(),
		}},
	})
	discovered := a.cloudRegistryDiscoveredHosts()
	if len(discovered) != 1 ||
		discovered[0].HostID != "hostid:live" ||
		!reflect.DeepEqual(discovered[0].Endpoints, []string{"https://10.0.0.8:8421"}) {
		t.Fatalf("lease-filtered discovery = %+v", discovered)
	}

	store := &recordingRemoteHostStore{hosts: []kongd.HostRecord{{
		ID:                  "host:expired",
		HostID:              "hostid:expired",
		Label:               "Offline",
		Source:              "icloud",
		RegistryManaged:     true,
		TransportSelections: []string{"lan"},
		Endpoints:           []string{"https://10.0.0.9:8421"},
		Token:               "saved-token",
	}}}
	latest, changed, err := a.applyCloudRegistryToImportedHosts(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if changed || store.applyCount != 0 || len(latest.Hosts) != 1 {
		t.Fatalf("expired cloud entry changed imported host: changed=%v applies=%d latest=%+v", changed, store.applyCount, latest.Hosts)
	}
	if got := latest.Hosts[0]; !reflect.DeepEqual(got.Endpoints, []string{"https://10.0.0.9:8421"}) || strings.TrimSpace(got.Token) == "" {
		t.Fatalf("imported host did not retain its last route and credential: %+v", got)
	}
}

func TestAppleCloudP2PRejectsLegacyNonIrohEndpoint(t *testing.T) {
	a := newApp()
	legacyEP := kongd.FormatP2PEndpoint("hostid:0123456789abcdef0123456789abcdef")
	_, err := a.dialP2PHost(t.Context(), kongd.HostRecord{
		ID:        "host:legacy",
		HostID:    "hostid:0123456789abcdef0123456789abcdef",
		Endpoints: []string{legacyEP},
		Token:     "paired-token",
	}, legacyEP)
	if err == nil || !strings.Contains(err.Error(), "Iroh P2P endpoint") {
		t.Fatalf("expected legacy non-Iroh endpoint rejection, got %v", err)
	}
}

func TestAppleCloudP2PDoesNotImplicitlyUseRelay(t *testing.T) {
	// 1. Start a self-hosted kong relay server.
	rs := relay.NewServer("device-local-relay-secret", nil)
	relayHTTP := httptest.NewServer(rs.Handler())
	defer relayHTTP.Close()
	relayURL := strings.Replace(relayHTTP.URL, "http://", "kong-relay://device-local-relay-secret@", 1) + "?insecure=1"

	// 2. Start Server B without reachable P2P/LAN ports and configure its own relay.
	dirB := t.TempDir()
	srvB, err := kongd.NewServer(kongd.Config{StateDir: dirB}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer B: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	doneB := make(chan error, 1)
	go func() { doneB <- srvB.Run(runCtx) }()
	t.Cleanup(func() {
		cancelRun()
		<-doneB
	})

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var cliB *kongd.Client
	var bootB kongd.BootstrapOutput
	for i := 0; i < 40; i++ {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{Config: kongd.Config{StateDir: dirB}})
		if cErr == nil {
			cliB, bootB = c, b
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cliB == nil {
		t.Fatal("failed to connect locally to Server B")
	}
	defer cliB.Close(context.Background())
	tokB, _, err := cliB.MintPairedClient(ctx, "iCloud Mesh")
	if err != nil {
		t.Fatalf("MintPairedClient: %v", err)
	}

	sharedCloud := &fakeCloudMeshBackend{
		status:  applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		watchCh: make(chan string, 16),
	}

	rec := kongd.HostRecord{
		ID:             "host:peer-b-relay",
		Label:          "Peer B Relay",
		HostID:         bootB.ServerStatus.HostID,
		TLSFingerprint: bootB.ServerStatus.Network.TLSFingerprint,
		Token:          tokB,
		RelayURL:       relayURL,
		Source:         "icloud",
	}

	appA := newApp()
	appA.cloudMesh.backend = sharedCloud
	appA.server.status.HostID = "hostid:22222222222222222222222222222222"

	// Configure the relay on Server B.
	settingsB := bootB.ServerStatus.Settings
	settingsB.RelayURL = relayURL
	if _, err := cliB.UpdateSettings(ctx, settingsB); err != nil {
		t.Fatalf("UpdateSettings B relay: %v", err)
	}
	for i := 0; i < 40; i++ {
		var st kongd.ServerStatus
		if _, sErr := cliB.Call(ctx, "server.status", nil, &st); sErr == nil && st.Network.RelayState == "connected" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	// App A configures the relay for itself and syncs iCloud: the sync must leave
	// its device-local relay untouched.
	appA.prefs.Network.RelaySource = relaySourceCustom
	appA.prefs.Network.RelayURL = relayURL
	appA.syncAppleCloudOnce(ctx)
	if got := appA.effectiveRelayURL(); got != relayURL {
		t.Fatalf("iCloud sync overwrote App A's device-local relay: got %q want %q", got, relayURL)
	}

	relayEP := kongd.FormatRelayEndpoint(bootB.ServerStatus.HostID)
	rec.Endpoints = []string{relayEP}
	remoteCli, remoteBoot, err := kongd.Connect(ctx, kongd.ClientOptions{
		Endpoint:       relayEP,
		TLSFingerprint: rec.TLSFingerprint,
		BearerToken:    rec.Token,
		P2PDial:        appA.hostTransportDialer(rec, relayEP),
	})
	if err != nil {
		t.Fatalf("explicit relay connection failed: %v", err)
	}
	defer remoteCli.Close(context.Background())

	if remoteCli.ResolvedTransport() != "relay" {
		t.Fatalf("expected ResolvedTransport=relay, got %q", remoteCli.ResolvedTransport())
	}
	if remoteBoot.ServerStatus.HostID != bootB.ServerStatus.HostID {
		t.Fatalf("host ID mismatch over relay: got %q want %q", remoteBoot.ServerStatus.HostID, bootB.ServerStatus.HostID)
	}
}

type testCloudRemoteHostBackend struct{}

func (testCloudRemoteHostBackend) Info(context.Context) (kongd.RemoteHostInfo, error) {
	return kongd.RemoteHostInfo{
		Platform: "darwin", BundleID: kongd.ServerBundleID, BundlePath: "/Applications/Kong Server.app",
		TeamID: "SD58V5WA54", CDHash: "abc", ProcessID: 424242,
	}, nil
}
func (testCloudRemoteHostBackend) Displays(context.Context) ([]kongd.RemoteHostDisplay, error) {
	return []kongd.RemoteHostDisplay{{ID: 1, Width: 1280, Height: 720, IsMain: true}}, nil
}
func (testCloudRemoteHostBackend) Windows(context.Context) ([]kongd.RemoteHostWindow, error) {
	return nil, nil
}
func (testCloudRemoteHostBackend) Capture(ctx context.Context, _ string, _ kongd.RemoteHostCaptureOptions) iter.Seq2[kongd.RemoteHostFrame, error] {
	return func(yield func(kongd.RemoteHostFrame, error) bool) {
		if !yield(kongd.RemoteHostFrame{
			Data: []byte{0xff, 0xd8, 0xff, 0xd9}, Codec: kongd.RemoteHostCodecJPEG,
			Keyframe: true, Width: 1280, Height: 720,
		}, nil) {
			return
		}
		<-ctx.Done()
	}
}
func (testCloudRemoteHostBackend) RequestKeyframe(context.Context, string) error { return nil }
func (testCloudRemoteHostBackend) SendInput(context.Context, []kongd.RemoteHostInputEvent) error {
	return nil
}
func (testCloudRemoteHostBackend) Close() error { return nil }

type testCloudRemoteHostPermissions struct{}

func (testCloudRemoteHostPermissions) Check(kongd.RemoteHostPermission) (kongd.RemoteHostPermissionState, error) {
	return kongd.RemoteHostPermissionGranted, nil
}
func (testCloudRemoteHostPermissions) Request(context.Context, kongd.RemoteHostPermission) (kongd.RemoteHostPermissionState, error) {
	return kongd.RemoteHostPermissionGranted, nil
}
func (testCloudRemoteHostPermissions) Guide(context.Context, kongd.RemoteHostPermission) (kongd.RemoteHostPermissionState, error) {
	return kongd.RemoteHostPermissionGranted, nil
}
func (testCloudRemoteHostPermissions) OpenSettings(kongd.RemoteHostPermission) error { return nil }

type testCloudRemoteHostIndicator struct{}

func (testCloudRemoteHostIndicator) Show(context.Context, kongd.RemoteHostIndicatorSummary) error {
	return nil
}
func (testCloudRemoteHostIndicator) Update(kongd.RemoteHostIndicatorSummary) {}
func (testCloudRemoteHostIndicator) Hide()                                {}

func shortTempDir(t *testing.T, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", prefix+"*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestAppleCloudMeshCredentialRequiresSeparateDesktopPairing(t *testing.T) {
	dirB := shortTempDir(t, "kic-b-")
	srvB, err := kongd.NewServer(kongd.Config{
		StateDir:         dirB,
		DirectListenAddr: "127.0.0.1:0",
		AppleCloudStatus: func(context.Context) (applecloud.AccountStatus, error) {
			return applecloud.AccountStatus{
				State:        "available",
				ContainerID:  "iCloud.app.kong",
				AccountScope: "test-account",
			}, nil
		},
		RemoteHostEnv: &kongd.RemoteHostEnvironment{
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Backend:      testCloudRemoteHostBackend{},
			Permissions:  testCloudRemoteHostPermissions{},
			Indicator:    testCloudRemoteHostIndicator{},
		},
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer B: %v", err)
	}
	srvB.SetRemoteHostIndicatorReady(true)
	ctx, cancel := context.WithCancel(context.Background())
	doneB := make(chan error, 1)
	go func() { doneB <- srvB.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-doneB
	})

	var cliB *kongd.Client
	var bootB kongd.BootstrapOutput
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{
			Config:    kongd.Config{StateDir: dirB},
			AutoStart: false,
		})
		if cErr == nil && len(b.ServerStatus.Network.LANAddresses) > 0 && b.ServerStatus.Network.TLSFingerprint != "" {
			cliB = c
			bootB = b
			break
		}
		if c != nil {
			c.Close(ctx)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cliB == nil {
		t.Fatal("failed to connect to host server B with active LAN listener")
	}
	defer cliB.Close(ctx)

	fakeB := &fakeCloudMeshBackend{
		status:  applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		watchCh: make(chan string, 1),
	}
	appB := newApp()
	appB.cloudMesh.backend = fakeB
	appB.server.cfg = kongd.Config{StateDir: dirB}
	appB.server.client = cliB
	appB.server.connected = true
	appB.server.status = bootB.ServerStatus
	defer appB.shutdownRemoteHub()

	appB.syncAppleCloudOnce(ctx)

	meshToken, _, err := cliB.EnsureICloudMeshClient(ctx, "")
	if err != nil {
		t.Fatalf("create iCloud Mesh credential: %v", err)
	}

	pairedB, err := cliB.ListPairedClients(ctx)
	if err != nil || len(pairedB) != 1 ||
		pairedB[0].Purpose != kongd.PairingPurposeGeneral ||
		pairedB[0].DesktopDeviceID != "" || !pairedB[0].HostScreenView || !pairedB[0].HostDesktopControl {
		t.Fatalf("expected same-account iCloud mesh credential with default RemoteView allowed, got err=%v list=%+v", err, pairedB)
	}

	// The base mesh credential starts with screen viewing and desktop control
	// disabled until the Mac user explicitly turns them on in Settings > Devices.
	dirA := shortTempDir(t, "kic-a-")
	appA := newApp()
	appA.server.cfg = kongd.Config{StateDir: dirA}
	appA.remoteDesktopState().newSvc = func() (remoteview.Service, error) {
		return &fakeRemoteViewService{}, nil
	}
	defer appA.closeRemoteDesktop(true)
	defer appA.shutdownRemoteHub()

	lanEP := bootB.ServerStatus.Network.LANAddresses[0]
	recICloud := kongd.HostRecord{
		ID:             "rec-icloud-b",
		HostID:         bootB.ServerStatus.HostID,
		Label:          bootB.ServerStatus.HostLabel,
		Endpoints:      []string{lanEP},
		TLSFingerprint: bootB.ServerStatus.Network.TLSFingerprint,
		Token:          meshToken,
		Source:         "icloud",
	}
	// Decision #3: same-account iCloud Mesh credentials default-allow RemoteView
	// screen view & desktop control, while remaining individually toggleable.
	appA.openRemoteDesktopHost(recICloud)

	waitDesktop := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitDesktop) {
		ph := appA.remoteDesktopState().phase
		if ph == remoteDesktopStreaming || ph == remoteDesktopConnecting {
			if ph == remoteDesktopStreaming {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if appA.remoteDesktopState().phase == remoteDesktopRemoteDisabled {
		t.Fatalf("expected same-account iCloud mesh credential to default-allow RemoteView, got remoteDesktopRemoteDisabled detail=%q",
			appA.remoteDesktopState().detail)
	}
}

type fakeDeviceRelaySecrets struct {
	mu     sync.Mutex
	values map[string]string
	getErr error
}

func (f *fakeDeviceRelaySecrets) Get(key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	v, ok := f.values[key]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return []byte(v), nil
}

func (f *fakeDeviceRelaySecrets) Set(key string, value []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.values == nil {
		f.values = make(map[string]string)
	}
	f.values[key] = string(value)
	return nil
}

func (f *fakeDeviceRelaySecrets) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.values, key)
	return nil
}

func (f *fakeDeviceRelaySecrets) value(key string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.values[key]
	return v, ok
}

// The relay URL is a per-device value: it is written to this device's keychain
// only, trimmed on save, and cleared by saving an empty value.
func TestDeviceRelaySecretIsDeviceLocalAndClearable(t *testing.T) {
	prev := deviceRelaySecrets
	fake := &fakeDeviceRelaySecrets{values: make(map[string]string)}
	deviceRelaySecrets = fake
	t.Cleanup(func() { deviceRelaySecrets = prev })

	a := newApp()
	if err := a.persistDeviceRelayURL("  kong-relay://secret@relay.example:8443  "); err != nil {
		t.Fatalf("persistDeviceRelayURL: %v", err)
	}
	if got, ok := fake.value(deviceRelaySecretKey); !ok || got != "kong-relay://secret@relay.example:8443" {
		t.Fatalf("stored relay = (%q, %v), want trimmed value", got, ok)
	}
	if url, errText := a.readDeviceRelayURL(); url != "kong-relay://secret@relay.example:8443" || errText != "" {
		t.Fatalf("readDeviceRelayURL = (%q, %q)", url, errText)
	}

	a.applyDeviceRelayURL("kong-relay://secret@relay.example:8443", "")
	if got := a.deviceRelayValue(); got != "kong-relay://secret@relay.example:8443" {
		t.Fatalf("deviceRelayValue = %q", got)
	}

	if err := a.persistDeviceRelayURL("   "); err != nil {
		t.Fatalf("clear persistDeviceRelayURL: %v", err)
	}
	if got, ok := fake.value(deviceRelaySecretKey); ok {
		t.Fatalf("expected empty save to delete the device relay, still have %q", got)
	}
	if url, errText := a.readDeviceRelayURL(); url != "" || errText != "" {
		t.Fatalf("read after clear = (%q, %q)", url, errText)
	}

	fake.getErr = errors.New("keychain locked")
	if url, errText := a.readDeviceRelayURL(); url != "" || errText != "keychain locked" {
		t.Fatalf("read with keychain error = (%q, %q)", url, errText)
	}
}

// iCloud sync owns only discovery. Device networking remains local.
func TestAppleCloudSyncLeavesDeviceNetworkSettingsUntouched(t *testing.T) {
	fake := &fakeCloudMeshBackend{
		status:  applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		watchCh: make(chan string, 1),
	}

	a := newApp()
	a.cloudMesh.backend = fake
	a.prefs.Network.RelaySource = relaySourceCustom
	a.prefs.Network.RelayURL = "kong-relay://mine@relay.local:8443"
	local := kongd.ServerSettings{
		RelayURL:         "kong-relay://mine@relay.local:8443",
		TailscaleMode:    "tsnet",
		TailscaleEnabled: true,
		AuthKey:          "tskey-mine",
		Hostname:         "this-device",
	}
	a.server.status.Settings = local

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a.syncAppleCloudOnce(ctx)

	if got := a.server.status.Settings; !got.Equal(local) {
		t.Fatalf("iCloud sync mutated device settings: got %+v want %+v", got, local)
	}
	if got := a.effectiveRelayURL(); got != a.prefs.Network.RelayURL {
		t.Fatalf("effectiveRelayURL = %q, want device-local %q", got, a.prefs.Network.RelayURL)
	}

	a.server.status.Settings.RelayURL = ""
	a.syncAppleCloudOnce(ctx)
	if got := a.effectiveRelayURL(); got != a.prefs.Network.RelayURL {
		t.Fatalf("iCloud sync changed the local relay: %q", got)
	}
}

func TestRelaySourceQueuesOnlyTheLocalKongdUpdate(t *testing.T) {
	dir := t.TempDir()
	srv, err := kongd.NewServer(kongd.Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	var cli *kongd.Client
	var boot kongd.BootstrapOutput
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{
			Config:    kongd.Config{StateDir: dir},
			AutoStart: false,
		})
		if cErr == nil {
			cli = c
			boot = b
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if cli == nil {
		t.Fatal("failed to connect to test local server")
	}
	defer cli.Close(ctx)

	const customURL = "kong-relay://custom@127.0.0.1:9"
	a := newApp()
	a.server.client = cli
	a.server.connected = true
	a.server.status = boot.ServerStatus
	a.server.status.Settings.RelayURL = "kong-relay://stale@127.0.0.1:9"
	a.server.draft = boot.ServerStatus.Settings
	a.server.draft.RelayURL = a.server.status.Settings.RelayURL
	a.server.draftReady = true
	// Keep the local submission queued instead of running the asynchronous
	// server operation; the assertion is that only this device's kongd is
	// selected as the write target.
	a.server.busy = true
	a.prefs.Network.RelaySource = relaySourceOff

	assertQueued := func(want string) {
		t.Helper()
		if !a.server.settingsQueued {
			t.Fatal("expected a queued local settings update")
		}
		if got := strings.TrimSpace(a.server.draft.RelayURL); got != want {
			t.Fatalf("queued local relay = %q, want %q", got, want)
		}
	}

	a.syncRelaySelectionIfNeeded()
	assertQueued("")

	a.prefs.Network.RelayURL = customURL
	a.setRelaySource(relaySourceCustom)
	assertQueued(customURL)

	a.setRelaySource(relaySourceOff)
	assertQueued("")
}

func TestMobileOutgoingRelayFollowsDeviceSource(t *testing.T) {
	const deviceURL = "kong-relay://mobile@relay.example:8443"
	a := newApp()
	a.applyDeviceRelayURL(deviceURL, "")
	a.prefs.Network.RelaySource = relaySourceOff
	if got := a.effectiveRelayURLFor(false); got != "" {
		t.Fatalf("mobile off relay = %q", got)
	}

	a.prefs.Network.RelaySource = relaySourceCustom
	a.prefs.Network.RelayURL = ""
	if got := a.effectiveRelayURLFor(false); got != deviceURL {
		t.Fatalf("mobile custom fallback = %q, want %q", got, deviceURL)
	}
	a.prefs.Network.RelayURL = "kong-relay://mobile-2@relay.example:8443"
	if got := a.effectiveRelayURLFor(false); got != "kong-relay://mobile-2@relay.example:8443" {
		t.Fatalf("mobile custom relay = %q", got)
	}
}

func TestAppleCloudSyncPopulatesDiscoveredHostsAndPreservesLAN(t *testing.T) {
	dir := t.TempDir()
	fp := "sha256:" + strings.Repeat("a", 64)
	fake := &fakeCloudMeshBackend{
		status: applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		peers: []applecloud.CloudPeerHost{
			{
				Card: applecloud.CloudHostCard{
					SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
					HostID:             "hostid:cloud-mac-1",
					Label:              "Mac Studio",
					Endpoints:          []string{"p2p://" + strings.Repeat("b", 64)},
					TLSFingerprint:     fp,
					Platform:           "macos",
					LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
				},
			},
		},
	}

	a := newApp()
	a.cloudMesh.backend = fake
	a.server.cfg = kongd.Config{StateDir: dir}
	a.remoteHostsUI.localDiscovered = []kongd.DiscoveredHost{
		{
			HostID:          "hostid:lan-mac-2",
			Label:           "LAN Mini",
			Endpoints:       []string{"https://192.168.1.20:8421"},
			Source:          "lan",
			RequiresPairing: true,
		},
	}

	// Background / KVS-triggered sync must surface iCloud peers into
	// remoteHostsUI.discovered without needing a manual Scan click.
	a.syncAppleCloudOnce(context.Background())

	if len(a.remoteHostsUI.discovered) != 2 {
		t.Fatalf("expected 2 discovered hosts (1 iCloud + 1 LAN), got %+v", a.remoteHostsUI.discovered)
	}
	var sawCloud, sawLAN bool
	for _, h := range a.remoteHostsUI.discovered {
		if h.HostID == "hostid:cloud-mac-1" && h.Source == "icloud" {
			sawCloud = true
		}
		if h.HostID == "hostid:lan-mac-2" && h.Source == "lan" {
			sawLAN = true
		}
	}
	if !sawCloud || !sawLAN {
		t.Fatalf("expected both cloud and LAN hosts in discovered list, got %+v", a.remoteHostsUI.discovered)
	}

	// Signing out of iCloud clears the iCloud peer from discovered while keeping LAN.
	fake.mu.Lock()
	fake.status = applecloud.AccountStatus{State: "signed_out", ContainerID: "iCloud.app.kong"}
	fake.mu.Unlock()
	a.syncAppleCloudOnce(context.Background())

	if len(a.remoteHostsUI.discovered) != 1 || a.remoteHostsUI.discovered[0].HostID != "hostid:lan-mac-2" {
		t.Fatalf("expected only LAN host after iCloud sign-out, got %+v", a.remoteHostsUI.discovered)
	}
}

func TestICloudImportedHostWaitsForCredentialWithoutBogusDialError(t *testing.T) {
	a := newApp()
	defer a.shutdownRemoteHub()

	pending := kongd.HostRecord{
		ID:              "host:pending-icloud",
		HostID:          "hostid:cloud-mac-pending",
		Label:           "Pending Mac",
		Endpoints:       []string{"p2p://" + strings.Repeat("c", 64)},
		Source:          "icloud",
		RegistryManaged: true,
		Token:           "",
	}
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{pending}, Hash: "h1"})

	a.hub.mu.RLock()
	st := a.hub.conns[pending.ID]
	a.hub.mu.RUnlock()
	if st == nil {
		t.Fatal("expected connection state entry for pending iCloud host")
	}
	if st.connecting || st.connected || st.lastErr != "" {
		t.Fatalf("expected pending iCloud host without token to wait silently, got connecting=%v connected=%v lastErr=%q", st.connecting, st.connected, st.lastErr)
	}
}

func TestPendingICloudCredentialRetriesUntilGrantArrivesThenStops(t *testing.T) {
	dir := t.TempDir()
	srv, err := kongd.NewServer(kongd.Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		cancelRun()
		<-done
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cli *kongd.Client
	var boot kongd.BootstrapOutput
	for i := 0; i < 80; i++ {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{
			Config:    kongd.Config{StateDir: dir},
			AutoStart: false,
		})
		if cErr == nil {
			cli, boot = c, b
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		t.Fatal("failed to connect to test local server")
	}
	defer cli.Close(context.Background())

	fp := "sha256:" + strings.Repeat("d", 64)
	hostID := "hostid:cloud-mac-retry"
	grantToken := strings.Repeat("e", 64)
	issuedAt := time.Now().Unix()

	putOut, err := cli.PutHost(ctx, kongd.HostRecord{
		HostID:          hostID,
		Label:           "Retry Mac",
		Endpoints:       []string{"p2p://" + strings.Repeat("f", 64)},
		TLSFingerprint:  fp,
		Source:          "icloud",
		RegistryManaged: true,
		Token:           "",
	})
	if err != nil {
		t.Fatalf("seed PutHost: %v", err)
	}

	fake := &fakeCloudMeshBackend{
		status: applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		peers: []applecloud.CloudPeerHost{
			{
				Card: applecloud.CloudHostCard{
					SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
					HostID:             hostID,
					Label:              "Retry Mac",
					Endpoints:          []string{"p2p://" + strings.Repeat("f", 64)},
					TLSFingerprint:     fp,
					Platform:           "macos",
					LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
				},
			},
		},
		watchCh: make(chan string, 1),
	}

	a := newApp()
	a.cloudMesh.backend = fake
	a.cloudMesh.started = true
	a.cloudMesh.pendingCredBackoff = func(int) time.Duration { return 15 * time.Millisecond }
	a.server.cfg = kongd.Config{StateDir: dir}
	a.server.client = cli
	a.server.connected = true
	a.server.status = boot.ServerStatus
	defer a.stopAppleCloudRuntime()
	defer a.shutdownRemoteHub()

	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: putOut.Hosts, Hash: putOut.Hash})
	a.syncAppleCloudOnce(ctx)

	a.cloudMesh.mu.Lock()
	armed := a.cloudMesh.pendingCredTimer != nil
	a.cloudMesh.mu.Unlock()
	if !armed {
		t.Fatal("expected pending credential retry timer to be armed while host waits for token")
	}

	// Simulate the Mac publishing the encrypted grant later without a KVS push notification.
	fake.mu.Lock()
	fake.peers[0].Token = grantToken
	fake.peers[0].CredentialVersion = "v1-grant"
	fake.peers[0].CredentialIssuedAtUnix = issuedAt
	fake.mu.Unlock()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hosts := a.remoteHostsSnapshot()
		a.cloudMesh.mu.Lock()
		settled := a.cloudMesh.pendingCredTimer == nil && a.cloudMesh.pendingCredAttempts == 0
		a.cloudMesh.mu.Unlock()
		if len(hosts) == 1 && hosts[0].Token == grantToken && settled {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	hosts := a.remoteHostsSnapshot()
	if len(hosts) != 1 || hosts[0].Token != grantToken {
		t.Fatalf("expected pending credential retry to pick up grant token, got %+v", hosts)
	}
	a.cloudMesh.mu.Lock()
	stillArmed := a.cloudMesh.pendingCredTimer != nil
	attempts := a.cloudMesh.pendingCredAttempts
	a.cloudMesh.mu.Unlock()
	if stillArmed || attempts != 0 {
		t.Fatalf("expected retry timer to stop and reset once paired, stillArmed=%v attempts=%d", stillArmed, attempts)
	}
}

func TestDialTimeoutForEndpointGivesTailscaleAndHTTPSRemoteBudget(t *testing.T) {
	cases := []struct {
		ep   string
		want time.Duration
	}{
		{"https://192.168.1.10:53497", directDialTimeout},
		{"https://mac.local:53497", directDialTimeout},
		{"https://kong-dev.ts.example.net", remoteHTTPSDialTimeout},
		{"https://host-a.tail123.ts.net", remoteHTTPSDialTimeout},
		{"https://100.64.0.16:53497", remoteHTTPSDialTimeout},
		{"https://api.example.com", remoteHTTPSDialTimeout},
		{"p2p://" + strings.Repeat("a", 64), p2pDialTimeout},
		{"relay://hostid:abc", relayDialTimeout},
		{"ssh://dev@example.com", sshDialTimeout},
	}
	for _, tc := range cases {
		if got := dialTimeoutForEndpoint(tc.ep); got != tc.want {
			t.Errorf("dialTimeoutForEndpoint(%q) = %s, want %s", tc.ep, got, tc.want)
		}
	}
}

func TestWaitingForICloudCredentialAllowsTokenFreeTailscaleServeOnly(t *testing.T) {
	p2pEP := "p2p://" + strings.Repeat("b", 64)
	rec := kongd.HostRecord{
		HostID:          "hostid:ts-serve-host",
		Label:           "kong-dev",
		Source:          "icloud",
		RegistryManaged: true,
		Token:           "",
		Endpoints: []string{
			"https://192.168.1.20:53497",
			"https://kong-dev.ts.example.net",
			"https://100.64.0.16:53497",
			"https://[fd7a:115c:a1e0::10]:53497",
			p2pEP,
		},
	}
	if !waitingForICloudCredential(rec) {
		t.Fatal("expected waitingForICloudCredential to be true without token")
	}
	got := dialableEndpointsForHost(rec)
	if !slices.Equal(got, []string{"https://kong-dev.ts.example.net"}) {
		t.Fatalf("dialableEndpointsForHost without token = %v, want only Tailscale Serve domain", got)
	}

	// P2P-only host waiting for iCloud key still has zero dialable endpoints.
	p2pOnly := rec
	p2pOnly.Endpoints = []string{p2pEP}
	if gotP2P := dialableEndpointsForHost(p2pOnly); len(gotP2P) != 0 {
		t.Fatalf("expected no dialable endpoints for P2P-only host without token, got %v", gotP2P)
	}

	// Once token arrives, all routes become dialable.
	rec.Token = strings.Repeat("c", 64)
	if gotAll := dialableEndpointsForHost(rec); len(gotAll) != len(rec.Endpoints) {
		t.Fatalf("expected all %d endpoints once token arrives, got %v", len(rec.Endpoints), gotAll)
	}
}

func TestPendingCloudCredentialBackoffCoversLongCellularDelay(t *testing.T) {
	var total time.Duration
	for i := 0; i < maxPendingCloudCredentialRetries; i++ {
		total += pendingCloudCredentialBackoff(i)
	}
	if total < 15*time.Minute {
		t.Fatalf("expected bounded pending credential retry window >= 15m for cellular KVS latency, got %s", total)
	}
	if total > 30*time.Minute {
		t.Fatalf("expected bounded pending credential retry window <= 30m, got %s", total)
	}
}

func TestFastResumeTimeoutForEndpointGivesP2PAndRemoteBudget(t *testing.T) {
	p2pEP := "p2p://" + strings.Repeat("a", 64)
	if got := fastResumeTimeoutForEndpoint(p2pEP); got < 15*time.Second {
		t.Fatalf("fastResumeTimeoutForEndpoint(p2p) = %v, want >= 15s", got)
	}
	if got := fastResumeTimeoutForEndpoint("relay://hostid:abc"); got < 12*time.Second {
		t.Fatalf("fastResumeTimeoutForEndpoint(relay) = %v, want >= 12s", got)
	}
	if got := fastResumeTimeoutForEndpoint("https://mac.tailnet.ts.net"); got < 12*time.Second {
		t.Fatalf("fastResumeTimeoutForEndpoint(tailscale) = %v, want >= 12s", got)
	}
	if got := fastResumeTimeoutForEndpoint("https://192.168.1.10:8421"); got != 5*time.Second {
		t.Fatalf("fastResumeTimeoutForEndpoint(lan) = %v, want 5s", got)
	}
}

type countingCloudMeshBackend struct {
	fakeCloudMeshBackend
	mu           sync.Mutex
	requestCalls int
	fetchCalls   int
	onFetch      func()
}

func (c *countingCloudMeshBackend) FetchPeerHosts(
	ctx context.Context,
	hostID string,
	requestedPeerIDs []string,
) ([]applecloud.CloudPeerHost, error) {
	c.mu.Lock()
	c.fetchCalls++
	cb := c.onFetch
	c.mu.Unlock()
	if cb != nil {
		cb()
	}
	return c.fakeCloudMeshBackend.FetchPeerHosts(ctx, hostID, requestedPeerIDs)
}

func (c *countingCloudMeshBackend) RequestPeerCredential(
	ctx context.Context,
	hostID string,
	targetHostID string,
	targetTLSFingerprint string,
	requesterLabel string,
) error {
	c.mu.Lock()
	c.requestCalls++
	c.mu.Unlock()
	return c.fakeCloudMeshBackend.RequestPeerCredential(ctx, hostID, targetHostID, targetTLSFingerprint, requesterLabel)
}

type ctxCheckingRemoteHostStore struct {
	recordingRemoteHostStore
	mu             sync.Mutex
	listCalls      int
	expiredCtxSeen int
}

func (s *ctxCheckingRemoteHostStore) ListHosts(ctx context.Context) (kongd.HostsListOutput, error) {
	s.mu.Lock()
	s.listCalls++
	if ctx.Err() != nil {
		s.expiredCtxSeen++
	}
	s.mu.Unlock()
	if ctx.Err() != nil {
		return kongd.HostsListOutput{}, ctx.Err()
	}
	return s.recordingRemoteHostStore.ListHosts(ctx)
}

func (s *ctxCheckingRemoteHostStore) ApplyRegistryHost(ctx context.Context, incoming kongd.HostRecord, supportsRelay bool) (kongd.HostsPutOutput, error) {
	s.mu.Lock()
	if ctx.Err() != nil {
		s.expiredCtxSeen++
	}
	s.mu.Unlock()
	if ctx.Err() != nil {
		return kongd.HostsPutOutput{}, ctx.Err()
	}
	// Mirror real kongd.ApplyRegistryHost: public card updates never wipe an existing token.
	for _, existing := range s.hosts {
		if existing.RegistryManaged && existing.HostID == incoming.HostID {
			if strings.TrimSpace(incoming.Token) == "" {
				incoming.Token = existing.Token
				incoming.RelayURL = existing.RelayURL
				incoming.RegistryCredentialVersion = existing.RegistryCredentialVersion
				incoming.RegistryCredentialIssuedAtUnix = existing.RegistryCredentialIssuedAtUnix
			}
			break
		}
	}
	return s.recordingRemoteHostStore.ApplyRegistryHost(ctx, incoming, supportsRelay)
}

func TestAppleCloudSyncSkipsRedundantCredentialRequestsAndIsolatesLocalStoreCtx(t *testing.T) {
	fp1 := "sha256:" + strings.Repeat("1", 64)
	fp2 := "sha256:" + strings.Repeat("2", 64)
	tok1 := strings.Repeat("a", 64)
	tok2 := strings.Repeat("b", 64)

	backend := &countingCloudMeshBackend{
		fakeCloudMeshBackend: fakeCloudMeshBackend{
			status: applecloud.AccountStatus{State: "available", AccountScope: "acct-1", ContainerID: "iCloud.app.kong"},
			peers: []applecloud.CloudPeerHost{
				{
					Card: applecloud.CloudHostCard{
						SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
						HostID:             "host-1",
						Label:              "Mac 1",
						Endpoints:          []string{"p2p://" + strings.Repeat("c", 64)},
						TLSFingerprint:     fp1,
						LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
					},
					Token: tok1,
				},
				{
					Card: applecloud.CloudHostCard{
						SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
						HostID:             "host-2",
						Label:              "Mac 2",
						Endpoints:          []string{"p2p://" + strings.Repeat("d", 64)},
						TLSFingerprint:     fp2,
						LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
					},
					Token: tok2,
				},
			},
		},
	}

	store := &ctxCheckingRemoteHostStore{
		recordingRemoteHostStore: recordingRemoteHostStore{
			hosts: []kongd.HostRecord{
				{ID: "h1", HostID: "host-1", Label: "Mac 1", TLSFingerprint: fp1, Token: tok1, Source: "icloud", RegistryManaged: true, RegistryAccount: "acct-1"},
				{ID: "h2", HostID: "host-2", Label: "Mac 2", TLSFingerprint: fp2, Token: tok2, Source: "icloud", RegistryManaged: true, RegistryAccount: "acct-1"},
			},
		},
	}

	a := newApp()
	a.cloudMesh.backend = backend
	a.cloudMesh.meshIdentity = "self-mesh-id"
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}

	// 1. First sync requests credentials once for each imported host and fetches grants.
	a.syncAppleCloudOnceWithStore(context.Background(), store)
	if backend.requestCalls != 2 {
		t.Fatalf("first sync RequestPeerCredential calls = %d, want 2", backend.requestCalls)
	}

	// 2. Second sync for already-tokenized hosts with unchanged fingerprints MUST NOT
	// spam RequestPeerCredential again, while still refreshing grants via FetchPeerHosts.
	beforeFetches := backend.fetchCalls
	a.syncAppleCloudOnceWithStore(context.Background(), store)
	if backend.requestCalls != 2 {
		t.Fatalf("second sync spammed RequestPeerCredential: got %d total calls, want 2", backend.requestCalls)
	}
	if backend.fetchCalls <= beforeFetches {
		t.Fatalf("second sync did not fetch peer hosts: before=%d after=%d", beforeFetches, backend.fetchCalls)
	}

	// 3. Even if the outer CloudKit context expires right after FetchPeerHosts returns,
	// local store persistence MUST NOT receive an already-expired context.
	cloudCtx, cancelCloud := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelCloud()
	backend.mu.Lock()
	backend.onFetch = func() {
		time.Sleep(35 * time.Millisecond)
	}
	backend.mu.Unlock()
	a.syncAppleCloudOnceWithStore(cloudCtx, store)

	store.mu.Lock()
	expired := store.expiredCtxSeen
	store.mu.Unlock()
	if expired != 0 {
		t.Fatalf("local store ListHosts received expired CloudKit context %d times", expired)
	}
}

type countingStatusCloudBackend struct {
	fakeCloudMeshBackend
	mu          sync.Mutex
	statusCalls int
	statusErr   error
	statusHit   chan struct{}
}

func (c *countingStatusCloudBackend) Status(ctx context.Context) (applecloud.AccountStatus, error) {
	c.mu.Lock()
	c.statusCalls++
	err := c.statusErr
	hit := c.statusHit
	c.mu.Unlock()
	if hit != nil {
		select {
		case hit <- struct{}{}:
		default:
		}
	}
	if err != nil {
		return applecloud.AccountStatus{}, err
	}
	return c.fakeCloudMeshBackend.Status(ctx)
}

func (c *countingStatusCloudBackend) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusCalls
}

func TestAcceptServerStatusDirtyChecksCloudMeshSync(t *testing.T) {
	backend := &countingStatusCloudBackend{
		fakeCloudMeshBackend: fakeCloudMeshBackend{
			status: applecloud.AccountStatus{State: "not_provisioned", ContainerID: "iCloud.app.kong"},
		},
		statusHit: make(chan struct{}, 16),
	}
	a := newApp()
	a.cloudMesh.backend = backend
	a.cloudMesh.started = true
	a.server.connected = true

	waitSyncIdle := func() {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			a.cloudMesh.mu.Lock()
			busy := a.cloudMesh.syncing || a.cloudMesh.syncQueued
			a.cloudMesh.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("cloud mesh sync did not settle")
	}

	base := kongd.ServerStatus{
		HostID:    "host-1",
		HostLabel: "MacBook",
		Network: kongd.NetworkStatus{
			State:          "running",
			TLSFingerprint: "sha256:abc",
			LANAddresses:   []string{"https://192.168.1.10:8421"},
			IrohEndpointID: "ep-1",
		},
	}

	// First observation triggers one CloudKit sync.
	a.acceptServerStatus(base)
	select {
	case <-backend.statusHit:
	case <-time.After(2 * time.Second):
		t.Fatal("first acceptServerStatus did not trigger cloud mesh sync")
	}
	waitSyncIdle()
	if got := backend.calls(); got != 1 {
		t.Fatalf("after first acceptServerStatus: calls=%d, want 1", got)
	}

	// Unrelated server_status updates (e.g. client_joined / client_left / periodic refresh)
	// with identical host/network coordinates MUST NOT re-trigger CloudKit sync.
	sameCoords := base
	sameCoords.Clients = []kongd.ClientInfo{{ID: "cli-2", Label: "Phone"}}
	a.acceptServerStatus(sameCoords)
	a.acceptServerStatus(sameCoords)
	time.Sleep(50 * time.Millisecond)
	waitSyncIdle()
	if got := backend.calls(); got != 1 {
		t.Fatalf("unchanged host/network coords re-triggered cloud mesh sync: calls=%d, want 1", got)
	}

	// Changing a network coordinate MUST trigger a sync.
	changedCoords := sameCoords
	changedCoords.Network.LANAddresses = []string{"https://192.168.1.25:8421"}
	a.acceptServerStatus(changedCoords)
	select {
	case <-backend.statusHit:
	case <-time.After(2 * time.Second):
		t.Fatal("changed network coords did not trigger cloud mesh sync")
	}
	waitSyncIdle()
	if got := backend.calls(); got != 2 {
		t.Fatalf("after changed network coords: calls=%d, want 2", got)
	}
}

func TestCloudSyncErrorBackoffProgression(t *testing.T) {
	want := []time.Duration{
		2 * time.Second,
		5 * time.Second,
		10 * time.Second,
		20 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	for i, w := range want {
		if got := cloudSyncErrorBackoff(i + 1); got != w {
			t.Fatalf("cloudSyncErrorBackoff(%d) = %v, want %v", i+1, got, w)
		}
	}

	var mu sync.Mutex
	var recorded []int
	backend := &countingStatusCloudBackend{
		statusErr: errors.New("cloudkit timeout"),
	}
	a := newApp()
	a.cloudMesh.backend = backend
	a.cloudMesh.errorBackoff = func(consecutive int) time.Duration {
		mu.Lock()
		recorded = append(recorded, consecutive)
		mu.Unlock()
		return 0
	}

	// Queue a second sync while the first fails so consecutiveErrs increments twice.
	a.cloudMesh.mu.Lock()
	a.cloudMesh.syncQueued = true
	a.cloudMesh.mu.Unlock()
	a.triggerCloudMeshSync()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.cloudMesh.mu.Lock()
		busy := a.cloudMesh.syncing
		errs := a.cloudMesh.consecutiveErrs
		a.cloudMesh.mu.Unlock()
		if !busy && errs >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Trigger a second failure and then a success to verify reset.
	a.triggerCloudMeshSync()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.cloudMesh.mu.Lock()
		busy := a.cloudMesh.syncing
		a.cloudMesh.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	gotRecorded := slices.Clone(recorded)
	mu.Unlock()
	if len(gotRecorded) < 2 || gotRecorded[0] != 1 || gotRecorded[1] != 2 {
		t.Fatalf("expected consecutive error counts [1, 2, ...], got %v", gotRecorded)
	}

	// Recover and confirm consecutiveErrs resets to 0.
	backend.mu.Lock()
	backend.statusErr = nil
	backend.status = applecloud.AccountStatus{State: "not_provisioned", ContainerID: "iCloud.app.kong"}
	backend.mu.Unlock()
	a.triggerCloudMeshSync()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.cloudMesh.mu.Lock()
		busy := a.cloudMesh.syncing
		errs := a.cloudMesh.consecutiveErrs
		a.cloudMesh.mu.Unlock()
		if !busy && errs == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("consecutiveErrs did not reset to 0 after successful sync")
}

func TestRemoveICloudHostOptsOutAutoEnrollAndReappearsInDiscovery(t *testing.T) {
	dir := t.TempDir()
	fp := "sha256:" + strings.Repeat("b", 64)
	peer := applecloud.CloudPeerHost{
		Card: applecloud.CloudHostCard{
			SchemaVersion:      applecloud.CurrentHostCardSchemaVersion,
			HostID:             "hostid:peer-mac",
			Label:              "Studio Mac",
			Endpoints:          []string{"p2p://" + strings.Repeat("c", 64)},
			TLSFingerprint:     fp,
			DevicePublicKey:    "hpke-p256-sha256-aesgcm256-auth-v1:peer-pub",
			Platform:           "macos",
			UpdatedAtUnix:      time.Now().Unix(),
			LeaseExpiresAtUnix: time.Now().Add(time.Hour).Unix(),
		},
		Token: strings.Repeat("d", 64),
	}
	backend := &fakeCloudMeshBackend{
		status: applecloud.AccountStatus{
			State:        "available",
			ContainerID:  "iCloud.app.kong",
			AccountScope: "account-optout",
		},
		peers: []applecloud.CloudPeerHost{peer},
	}
	store := &recordingRemoteHostStore{}

	a := newApp()
	a.server.cfg = kongd.Config{StateDir: dir}
	a.server.status.HostID = "hostid:local-mac"
	a.cloudMesh.backend = backend
	a.cloudMesh.autoEnroll = true

	// 1. Initial sync auto-enrolls the same-account peer into My Devices.
	a.syncAppleCloudOnceWithStore(context.Background(), store)
	listed, _ := store.ListHosts(context.Background())
	if len(listed.Hosts) != 1 || listed.Hosts[0].HostID != peer.Card.HostID {
		t.Fatalf("expected auto-enroll of peer, got %+v", listed.Hosts)
	}
	a.applyHostsListOutput(listed)
	if len(a.remoteHostsUI.discovered) != 0 {
		t.Fatalf("expected imported peer to be hidden from discovered list, got %+v", a.remoteHostsUI.discovered)
	}

	// 2. Removing the peer marks it opted-out and immediately surfaces it in Nearby & Same-Account Devices.
	rmOut, err := store.RemoveHost(context.Background(), listed.Hosts[0].ID, listed.Hosts[0].Label)
	if err != nil || !rmOut.Removed {
		t.Fatalf("RemoveHost: out=%+v err=%v", rmOut, err)
	}
	a.markCloudAutoEnrollOptOut(peer.Card.HostID)
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: rmOut.Hosts, Hash: rmOut.Hash})

	if len(a.remoteHostsUI.discovered) != 1 || a.remoteHostsUI.discovered[0].HostID != peer.Card.HostID {
		t.Fatalf("expected removed iCloud peer to immediately reappear in discovered list, got %+v", a.remoteHostsUI.discovered)
	}

	// 3. Subsequent sync and discovery scan must NOT silently re-enroll the opted-out peer.
	a.syncAppleCloudOnceWithStore(context.Background(), store)
	if _, _, err := a.refreshCloudRegistryForDiscovery(context.Background(), store); err != nil {
		t.Fatalf("refreshCloudRegistryForDiscovery: %v", err)
	}
	listed, _ = store.ListHosts(context.Background())
	if len(listed.Hosts) != 0 {
		t.Fatalf("opted-out peer was silently re-enrolled: %+v", listed.Hosts)
	}
	if !a.isCloudAutoEnrollOptOut(peer.Card.HostID) {
		t.Fatal("expected opt-out to remain active")
	}

	// 4. Opt-out survives reload from icloud-registry.json on restart.
	b := newApp()
	b.server.cfg = kongd.Config{StateDir: dir}
	b.server.status.HostID = "hostid:local-mac"
	b.cloudMesh.backend = backend
	b.cloudMesh.autoEnroll = true
	b.syncAppleCloudOnceWithStore(context.Background(), store)
	listed, _ = store.ListHosts(context.Background())
	if len(listed.Hosts) != 0 {
		t.Fatalf("persisted opt-out was not respected after reload: %+v", listed.Hosts)
	}

	// 5. Explicitly clearing opt-out (re-importing) allows it back into My Devices and hides it from discovered.
	b.clearCloudAutoEnrollOptOut(peer.Card.HostID)
	b.syncAppleCloudOnceWithStore(context.Background(), store)
	listed, _ = store.ListHosts(context.Background())
	if len(listed.Hosts) != 1 || listed.Hosts[0].HostID != peer.Card.HostID {
		t.Fatalf("expected peer to enroll after opt-out cleared, got %+v", listed.Hosts)
	}
	b.applyHostsListOutput(listed)
	if len(b.remoteHostsUI.discovered) != 0 {
		t.Fatalf("expected re-imported peer to leave discovered list, got %+v", b.remoteHostsUI.discovered)
	}
}
