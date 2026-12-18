//go:build !ios && !android

package servercli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func nearbyHost(label, key string) kongproto.DiscoveredHost {
	return kongproto.DiscoveredHost{Label: label, IrohEndpointID: key, Source: "lan"}
}

func TestPickNearbyForJoin(t *testing.T) {
	studio := nearbyHost("Studio", strings.Repeat("a", 64))
	office := nearbyHost("office-mac", strings.Repeat("b", 64))
	cases := []struct {
		name    string
		hosts   []kongproto.DiscoveredHost
		via     string
		wantKey string
		wantErr string
	}{
		{name: "only one nearby", hosts: []kongproto.DiscoveredHost{studio}, wantKey: studio.IrohEndpointID},
		{name: "none nearby", wantErr: "No device nearby"},
		{name: "several need via", hosts: []kongproto.DiscoveredHost{studio, office}, wantErr: "Studio, office-mac"},
		{name: "via name", hosts: []kongproto.DiscoveredHost{studio, office}, via: "OFFICE-MAC", wantKey: office.IrohEndpointID},
		{name: "via key prefix", hosts: []kongproto.DiscoveredHost{studio, office}, via: "aaaaaaaa", wantKey: studio.IrohEndpointID},
		{name: "short prefix is not a match", hosts: []kongproto.DiscoveredHost{studio}, via: "aaaa", wantErr: "isn't nearby"},
		{name: "unknown via", hosts: []kongproto.DiscoveredHost{studio}, via: "game", wantErr: "Nearby: Studio"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card, err := pickNearbyForJoin(tc.hosts, tc.via)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := card.DeviceKey(); got != tc.wantKey {
				t.Fatalf("picked %q, want %q", got, tc.wantKey)
			}
		})
	}
}

func TestNormalizeJoinCodeAcceptsTypedSpacing(t *testing.T) {
	for _, in := range []string{"654321", "654 321", "654-321"} {
		if got := normalizeJoinCode(in); got != "654321" || !kongproto.ValidJoinCode(got) {
			t.Fatalf("normalizeJoinCode(%q) = %q", in, got)
		}
	}
}

func TestWriteDevicesCodeMatchesTheSheet(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	writeDevicesCode(&out, kongproto.DevicesCode{Code: "654321", Link: "kong://join/x", ExpiresAt: now.Add(10 * time.Minute)}, now)
	text := out.String()
	for _, want := range []string{"Code: 654 321", "Link: kong://join/x", "Valid for 10 minutes.", "Join with a Code"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
}

func TestDevicesJoinRefusesAnotherDevice(t *testing.T) {
	var out, errOut bytes.Buffer
	code := dispatchDevicesGroupWithIO(cliTarget{serverSelector: "game"}, []string{"join", "654321"}, &out, &errOut)
	if code != remoteExitUsage || !strings.Contains(errOut.String(), "without -S") {
		t.Fatalf("code %d, stderr %q", code, errOut.String())
	}
}
