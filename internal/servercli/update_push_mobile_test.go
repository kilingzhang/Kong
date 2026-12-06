//go:build !ios && !android

package servercli

import (
	"strings"
	"testing"
)

func TestParseDevicectlDevicesJSON(t *testing.T) {
	raw := []byte(`{
		"result": {
			"devices": [
				{
					"identifier": "sim-1",
					"hardwareProperties": {"reality": "simulated", "platform": "iOS", "udid": "SIM-UDID", "marketingName": "iPhone 17"},
					"connectionProperties": {"pairingState": "paired", "transportType": "wired", "tunnelState": "connected"},
					"deviceProperties": {"name": "Simulator"}
				},
				{
					"identifier": "watch-1",
					"hardwareProperties": {"reality": "physical", "platform": "watchOS", "udid": "WATCH-UDID", "marketingName": "Apple Watch"},
					"connectionProperties": {"pairingState": "paired", "transportType": "localNetwork", "tunnelState": "available"},
					"deviceProperties": {"name": "My Watch"}
				},
				{
					"identifier": "iphone-unavail",
					"hardwareProperties": {"reality": "physical", "platform": "iOS", "udid": "UNAVAIL-UDID", "marketingName": "iPhone 15"},
					"connectionProperties": {"pairingState": "paired", "transportType": "", "tunnelState": "unavailable"},
					"deviceProperties": {"name": "Offline iPhone"}
				},
				{
					"identifier": "iphone-16pro",
					"hardwareProperties": {"reality": "physical", "platform": "iOS", "udid": "00008140-000000000000000A", "marketingName": "iPhone 16 Pro"},
					"connectionProperties": {"pairingState": "paired", "transportType": "wired", "tunnelState": "disconnected"},
					"deviceProperties": {"name": "Guess's iPhone"}
				},
				{
					"identifier": "iphone-wifi",
					"hardwareProperties": {"reality": "physical", "platform": "iOS", "udid": "00008140-WIFI", "marketingName": "iPhone 16"},
					"connectionProperties": {"pairingState": "paired", "transportType": "localNetwork", "tunnelState": "available"},
					"deviceProperties": {"name": "Office iPhone"}
				},
				{
					"identifier": "ipad-no-reality",
					"hardwareProperties": {"platform": "iOS", "udid": "00008027-000000000000000B"},
					"connectionProperties": {"pairingState": "paired", "transportType": "wired", "tunnelState": "disconnected"},
					"deviceProperties": {"name": "My iPad"}
				},
				{
					"identifier": "sim-no-reality",
					"hardwareProperties": {"platform": "iOS", "udid": "SIM-2-UDID"},
					"connectionProperties": {"pairingState": "paired", "transportType": "sameMachine", "tunnelState": "disconnected"},
					"deviceProperties": {"name": "iPad Simulator"}
				}
			]
		}
	}`)

	all, err := parseDevicectlDevicesJSON(raw, nil)
	if err != nil {
		t.Fatalf("parseDevicectlDevicesJSON: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3 reachable physical iOS devices, got %d (%+v)", len(all), all)
	}

	filtered, err := parseDevicectlDevicesJSON(raw, []string{"Guess's iPhone"})
	if err != nil {
		t.Fatalf("filtered parse: %v", err)
	}
	if len(filtered) != 1 || filtered[0].UDID != "00008140-000000000000000A" {
		t.Fatalf("expected Guess's iPhone, got %+v", filtered)
	}
}

func TestSelectBestIOSRoutesPrefersLocalAndWired(t *testing.T) {
	udid := "00008140-000000000000000A"
	routes := selectBestIOSRoutes([]discoveredIOSRoute{
		{
			Device:    iosDeviceInfo{UDID: udid, Name: "Guess's iPhone", TransportType: "localNetwork", TunnelState: "available"},
			IsLocal:   false,
			HostLabel: "kong-dev-remote",
		},
		{
			Device:    iosDeviceInfo{UDID: udid, Name: "Guess's iPhone", TransportType: "wired", TunnelState: "connected"},
			IsLocal:   false,
			HostLabel: "kong-lab-pc-01",
		},
		{
			Device:    iosDeviceInfo{UDID: udid, Name: "Guess's iPhone", TransportType: "localNetwork", TunnelState: "available"},
			IsLocal:   true,
			HostLabel: "local",
		},
		{
			Device:    iosDeviceInfo{UDID: "SECOND-UDID", Name: "Remote iPhone", TransportType: "wired", TunnelState: "connected"},
			IsLocal:   false,
			HostLabel: "kong-dev-remote",
		},
	})
	if len(routes) != 2 {
		t.Fatalf("expected 2 deduplicated routes, got %d (%+v)", len(routes), routes)
	}
	if routes[0].Device.UDID != udid || !routes[0].IsLocal {
		t.Fatalf("expected local route preferred for %s, got %+v", udid, routes[0])
	}
	if routes[1].Device.UDID != "SECOND-UDID" || routes[1].HostLabel != "kong-dev-remote" {
		t.Fatalf("expected remote route for SECOND-UDID, got %+v", routes[1])
	}

	remoteOnly := selectBestIOSRoutes([]discoveredIOSRoute{
		{
			Device:    iosDeviceInfo{UDID: udid, Name: "Guess's iPhone", TransportType: "localNetwork", TunnelState: "available"},
			IsLocal:   false,
			HostLabel: "kong-dev-remote",
		},
		{
			Device:    iosDeviceInfo{UDID: udid, Name: "Guess's iPhone", TransportType: "wired", TunnelState: "connected"},
			IsLocal:   false,
			HostLabel: "kong-lab-pc-01",
		},
	})
	if len(remoteOnly) != 1 || remoteOnly[0].HostLabel != "kong-lab-pc-01" {
		t.Fatalf("expected wired remote host preferred over localNetwork remote host, got %+v", remoteOnly)
	}
}

func TestBuildRemoteIOSInstallScript(t *testing.T) {
	script := buildRemoteIOSInstallScript(remoteIOSInstallParams{
		Parts:          []string{"/Users/dev/Library/Application Support/Kong/uploads/ios.part00"},
		ExpectedSHA256: "cafebabe",
		IsIPA:          true,
		BundleBase:     "kong-0.2.23.ipa",
		DeviceUDID:     "00008140-000000000000000A",
		OutPath:        "/tmp/ios-out.log",
		ErrPath:        "/tmp/ios-err.log",
	})
	for _, want := range []string{
		"trap cleanup EXIT",
		"/Applications/Xcode.app/Contents/Developer",
		"'/Users/dev/Library/Application Support/Kong/uploads/ios.part00'",
		"ditto -x -k",
		"devicectl device install app --device '00008140-000000000000000A'",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected %q in remote iOS install script:\n%s", want, script)
		}
	}
}
