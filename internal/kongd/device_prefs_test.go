//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDevicePreferencesRPCAuthPersistenceAndDirtyCheck(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, Config{
		ExtraListeners: []string{"tcp://127.0.0.1:0"},
	})
	tcpEP := findTCPListenerEndpoint(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	// 1. Direct handler auth check: untrusted / anonymous principals are rejected (403).
	anon := Principal{Kind: "anonymous", Admission: AdmissionAnonymous, Transport: "tcp"}
	if _, apiErr := srv.goMethods["device.preferences.get"].handler(ctx, anon, nil); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("anonymous device.preferences.get = %+v, want 403", apiErr)
	}
	if _, apiErr := srv.goMethods["device.preferences.set"].handler(ctx, anon, json.RawMessage(`{"preferences":{"interface":{"scheme":2}}}`)); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("anonymous device.preferences.set = %+v, want 403", apiErr)
	}

	// 2. Local owner client connects (subscribing to events) and mints a paired bearer token for an interconnected device.
	events := make(chan SequencedEvent, 8)
	localCli, _, err := Connect(ctx, ClientOptions{
		Config: Config{
			StateDir:   dir,
			SocketPath: filepath.Join(dir, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
		},
		OnEvent: func(ev SequencedEvent) {
			if ev.Type == "device_preferences_changed" {
				select {
				case events <- ev:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("local Connect: %v", err)
	}
	defer localCli.Close(context.Background())

	token, _, err := localCli.MintPairedClient(ctx, "Peer Mac")
	if err != nil {
		t.Fatalf("MintPairedClient: %v", err)
	}
	peerCli, err := ConnectControl(ctx, ClientOptions{
		Config:      Config{StateDir: t.TempDir()},
		Endpoint:    tcpEP,
		BearerToken: token,
	})
	if err != nil {
		t.Fatalf("peer ConnectControl: %v", err)
	}
	defer peerCli.Close(context.Background())

	// 3. Peer writes preferences -> revision 1, persisted with 0600, broadcast emitted.
	var doc1 DevicePreferencesDocument
	if _, err := peerCli.Call(ctx, "device.preferences.set", DevicePreferencesSetInput{
		Preferences:    json.RawMessage(`{ "interface": { "scheme": 2 }, "terminal": { "font_size": 16 } }`),
		MergeShared:    true,
		SourceClientID: "peer-1",
	}, &doc1); err != nil {
		t.Fatalf("peer device.preferences.set: %v", err)
	}
	if doc1.Revision != 1 || !doc1.MergeShared || doc1.SourceClientID != "peer-1" {
		t.Fatalf("unexpected doc1: %+v", doc1)
	}
	select {
	case ev := <-events:
		var pushed DevicePreferencesDocument
		if err := json.Unmarshal(ev.Data, &pushed); err != nil || pushed.Revision != 1 {
			t.Fatalf("unexpected pushed event: err=%v doc=%+v", err, pushed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for device_preferences_changed event")
	}

	fi, err := os.Stat(srv.devicePrefsFilePath())
	if err != nil {
		t.Fatalf("stat persisted device_preferences.json: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("device_preferences.json mode = %o, want 0600", fi.Mode().Perm())
	}

	// 4. Dirty-check: semantically identical JSON (different whitespace) must NOT bump revision or emit another broadcast.
	var doc2 DevicePreferencesDocument
	if _, err := peerCli.Call(ctx, "device.preferences.set", DevicePreferencesSetInput{
		Preferences:    json.RawMessage(`{"interface":{"scheme":2},"terminal":{"font_size":16}}`),
		MergeShared:    true,
		SourceClientID: "peer-2",
	}, &doc2); err != nil {
		t.Fatalf("peer no-op device.preferences.set: %v", err)
	}
	if doc2.Revision != 1 {
		t.Fatalf("dirty-check failed: revision bumped to %d on identical payload", doc2.Revision)
	}
	select {
	case ev := <-events:
		t.Fatalf("dirty-check failed: unexpected duplicate broadcast %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}

	// 5. Peer can read back persisted document.
	var got DevicePreferencesDocument
	if _, err := peerCli.Call(ctx, "device.preferences.get", nil, &got); err != nil {
		t.Fatalf("peer device.preferences.get: %v", err)
	}
	if got.Revision != 1 || !strings.Contains(string(got.Preferences), `"font_size":16`) {
		t.Fatalf("unexpected read-back doc: %+v", got)
	}

	// 6. Oversized payload (>256 KiB) is rejected with 400.
	oversized := `{"pad":"` + strings.Repeat("x", maxDevicePreferencesBytes+64) + `"}`
	if _, err := peerCli.Call(ctx, "device.preferences.set", DevicePreferencesSetInput{
		Preferences: json.RawMessage(oversized),
	}, nil); err == nil {
		t.Fatal("expected oversized preferences payload to be rejected")
	}
}
