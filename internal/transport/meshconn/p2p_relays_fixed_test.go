package meshconn

import (
	"strings"
	"testing"

	"kong/internal/kongproto"
)

func fixedRelayTestSet() []kongproto.CustomIrohRelay {
	return []kongproto.CustomIrohRelay{
		{ID: "fast", Name: "Fast", URL: "https://relay-a.example:7842/", Token: "tok-a", Enabled: true},
		{ID: "slow", Name: "Slow", URL: "https://relay-b.example:7842/", Enabled: true},
		{ID: "off", Name: "Off", URL: "https://relay-c.example:7842/", Enabled: false},
	}
}

func TestIrohRelayDialConfigAutoKeepsExistingBehavior(t *testing.T) {
	csv, disable := IrohRelayDialConfig(fixedRelayTestSet(), "", "", false)
	if disable {
		t.Fatalf("auto mode must keep default relays merged")
	}
	if !strings.Contains(csv, "relay-a.example") || !strings.Contains(csv, "relay-b.example") {
		t.Fatalf("auto mode should dial every enabled custom relay, got %q", csv)
	}
	if strings.Contains(csv, "relay-c.example") {
		t.Fatalf("auto mode must skip disabled relays, got %q", csv)
	}
}

func TestIrohRelayDialConfigFixedPinsOneRelayAndDisablesDefaults(t *testing.T) {
	csv, disable := IrohRelayDialConfig(fixedRelayTestSet(), "", "https://relay-b.example:7842/", false)
	if !disable {
		t.Fatalf("fixed relay must disable the default relay map")
	}
	if !strings.Contains(csv, "relay-b.example") || strings.Contains(csv, "relay-a.example") {
		t.Fatalf("fixed relay must dial only the pinned relay, got %q", csv)
	}

	csv, disable = IrohRelayDialConfig(fixedRelayTestSet(), "", "https://relay-a.example:7842/", true)
	if !disable || !strings.Contains(csv, "relay-a.example") || !strings.Contains(csv, "token=tok-a") {
		t.Fatalf("pinned custom relay should carry its auth token, got %q disable=%v", csv, disable)
	}
}

func TestIrohRelayDialConfigFixedUnknownURLAndDisabledFallback(t *testing.T) {
	csv, disable := IrohRelayDialConfig(fixedRelayTestSet(), "", "https://relay-z.example:7842/", false)
	if !disable || strings.TrimSpace(csv) != "https://relay-z.example:7842/" {
		t.Fatalf("unknown fixed URL should be dialed directly, got %q disable=%v", csv, disable)
	}

	csv, disable = IrohRelayDialConfig(fixedRelayTestSet(), "", "https://relay-c.example:7842/", false)
	if disable || strings.Contains(csv, "relay-c.example") {
		t.Fatalf("fixed URL pointing at a disabled relay must fall back to auto, got %q disable=%v", csv, disable)
	}
}
