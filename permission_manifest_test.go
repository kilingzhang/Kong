package main

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestPermissionPrivacyDeclarationsStayComplete(t *testing.T) {
	raw, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MacOS struct {
			InfoPlist map[string]any `json:"infoPlist"`
		} `json:"macos"`
		IOS struct {
			InfoPlist map[string]any `json:"infoPlist"`
		} `json:"ios"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	requireStrings := func(platform string, values map[string]any, keys ...string) {
		t.Helper()
		for _, key := range keys {
			if value, _ := values[key].(string); value == "" {
				t.Errorf("%s Info.plist is missing %s", platform, key)
			}
		}
	}
	requireBonjour := func(platform string, values map[string]any) {
		t.Helper()
		rawServices, _ := values["NSBonjourServices"].([]any)
		services := make([]string, 0, len(rawServices))
		for _, service := range rawServices {
			if value, ok := service.(string); ok {
				services = append(services, value)
			}
		}
		if !slices.Contains(services, "_kong._tcp") {
			t.Errorf("%s Info.plist is missing the _kong._tcp Bonjour service", platform)
		}
	}
	requireBackgroundMode := func(platform string, values map[string]any, mode string) {
		t.Helper()
		rawModes, _ := values["UIBackgroundModes"].([]any)
		modes := make([]string, 0, len(rawModes))
		for _, value := range rawModes {
			if name, ok := value.(string); ok {
				modes = append(modes, name)
			}
		}
		if !slices.Contains(modes, mode) {
			t.Errorf("%s Info.plist is missing the %s background mode", platform, mode)
		}
	}

	// The built-in browser opens any http:// page, so web views are exempt
	// from App Transport Security while the rest of the app is not.
	requireWebContentHTTP := func(platform string, values map[string]any) {
		t.Helper()
		ats, _ := values["NSAppTransportSecurity"].(map[string]any)
		if allowed, _ := ats["NSAllowsArbitraryLoadsInWebContent"].(bool); !allowed {
			t.Errorf("%s Info.plist must set NSAppTransportSecurity.NSAllowsArbitraryLoadsInWebContent", platform)
		}
		if _, ok := ats["NSAllowsArbitraryLoads"]; ok {
			t.Errorf("%s Info.plist must not lift App Transport Security outside web views", platform)
		}
	}
	requireWebContentHTTP("macOS", cfg.MacOS.InfoPlist)
	requireWebContentHTTP("iOS", cfg.IOS.InfoPlist)

	requireStrings("macOS", cfg.MacOS.InfoPlist,
		"NSMicrophoneUsageDescription",
		"NSLocalNetworkUsageDescription",
		"NSCalendarsFullAccessUsageDescription",
		"NSRemindersFullAccessUsageDescription",
		"NSContactsUsageDescription",
	)
	requireBonjour("macOS", cfg.MacOS.InfoPlist)
	requireStrings("iOS", cfg.IOS.InfoPlist,
		"NSMicrophoneUsageDescription",
		"NSCameraUsageDescription",
		"NSPhotoLibraryUsageDescription",
		"NSPhotoLibraryAddUsageDescription",
		"NSLocalNetworkUsageDescription",
		"NSHealthShareUsageDescription",
		"NSHealthUpdateUsageDescription", // Apple asks it of every app with HealthKit; Kong never writes
		"NSLocationWhenInUseUsageDescription",
		"NSLocationAlwaysAndWhenInUseUsageDescription",
		"NSAlarmKitUsageDescription",
		"NSHomeKitUsageDescription",
	)
	requireBonjour("iOS", cfg.IOS.InfoPlist)
	requireBackgroundMode("iOS", cfg.IOS.InfoPlist, "location")
}
