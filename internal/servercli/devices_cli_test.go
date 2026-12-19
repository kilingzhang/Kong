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

func TestPickNearbyDevice(t *testing.T) {
	studio := nearbyHost("Studio", strings.Repeat("a", 64))
	office := nearbyHost("office-mac", strings.Repeat("b", 64))
	cases := []struct {
		name    string
		hosts   []kongproto.DiscoveredHost
		want    string
		wantKey string
		wantErr string
	}{
		{name: "by name", hosts: []kongproto.DiscoveredHost{studio, office}, want: "OFFICE-MAC", wantKey: office.IrohEndpointID},
		{name: "by key prefix", hosts: []kongproto.DiscoveredHost{studio, office}, want: "aaaaaaaa", wantKey: studio.IrohEndpointID},
		{name: "short prefix is not a match", hosts: []kongproto.DiscoveredHost{studio}, want: "aaaa", wantErr: "isn't nearby"},
		{name: "none nearby", want: "game", wantErr: "Open Kong on it"},
		{name: "unknown name lists the nearby ones", hosts: []kongproto.DiscoveredHost{studio, office}, want: "game", wantErr: "Nearby: Studio, office-mac"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card, err := pickNearbyDevice(tc.hosts, tc.want)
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

func TestWriteDevicesLinkPrintsTheQRCodeAndTheLink(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	writeDevicesLink(&out, kongproto.DevicesLink{Link: "kong://join?b=x", ExpiresAt: now.Add(10 * time.Minute)}, now)
	text := out.String()
	for _, want := range []string{"█", "Link: kong://join?b=x", "Works once, for 10 minutes.", "then click Join"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Code:") {
		t.Fatalf("output still offers a code:\n%s", text)
	}
}

func TestWriteDevicesQuestionsAsksTheWayTheAppDoes(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	writeDevicesQuestions(&out, []kongproto.DevicesAskQuestion{
		{Name: "MacBook Air", Number: "482913", ExpiresAt: now.Add(90 * time.Second)},
	}, now)
	text := out.String()
	for _, want := range []string{"Add MacBook Air to your devices?", "Number 482 913", "1m30s left", "kong devices accept <number>"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
	out.Reset()
	writeDevicesQuestions(&out, []kongproto.DevicesAskQuestion{{Name: "Studio", Number: "000042", Joining: true, ExpiresAt: now}}, now)
	if !strings.Contains(out.String(), "Join Studio's devices?") || !strings.Contains(out.String(), "000 042") {
		t.Fatalf("joining question:\n%s", out.String())
	}
	out.Reset()
	writeDevicesQuestions(&out, nil, now)
	if out.String() != "No device is asking.\n" {
		t.Fatalf("no questions: %q", out.String())
	}
}

func TestDevicesJoinRefusesAnotherDevice(t *testing.T) {
	var out, errOut bytes.Buffer
	code := dispatchDevicesGroupWithIO(cliTarget{serverSelector: "game"}, []string{"join", "studio"}, &out, &errOut)
	if code != remoteExitUsage || !strings.Contains(errOut.String(), "without -S") {
		t.Fatalf("code %d, stderr %q", code, errOut.String())
	}
}
