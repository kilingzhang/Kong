//go:build !ios && !android

package daemonctl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeHelperInfoFixture(t *testing.T, plist string) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), "Kong Server.app")
	path := filepath.Join(app, "Contents", "Info.plist")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestValidateHelperAppInfoRequiresPermissionDeclarations(t *testing.T) {
	if err := validateHelperAppInfo(writeHelperInfoFixture(t, HelperAppInfoPlist)); err != nil {
		t.Fatalf("valid helper plist rejected: %v", err)
	}
	cases := []struct {
		name  string
		plist string
	}{
		{
			name: "missing principal class",
			plist: strings.Replace(HelperAppInfoPlist,
				"\t<key>NSPrincipalClass</key>\n\t<string>NSApplication</string>\n", "", 1),
		},
		{
			name: "missing local network description",
			plist: strings.Replace(HelperAppInfoPlist,
				"Kong finds your own Macs on the local network to share terminals, files and the desktop.", "", 1),
		},
		{
			name:  "wrong Bonjour service",
			plist: strings.Replace(HelperAppInfoPlist, "_kong._tcp", "_other._tcp", 1),
		},
		{
			name: "visible app",
			plist: strings.Replace(HelperAppInfoPlist, "<key>LSUIElement</key>\n\t<true/>",
				"<key>LSUIElement</key>\n\t<false/>", 1),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateHelperAppInfo(writeHelperInfoFixture(t, tc.plist)); err == nil {
				t.Fatal("incomplete helper plist accepted")
			}
		})
	}
}

func TestParsePlistRootReadsPermissionValues(t *testing.T) {
	values := parsePlistRoot([]byte(HelperAppInfoPlist))
	if !slices.Contains(plistStrings(values, "NSBonjourServices"), kongBonjourService) {
		t.Fatalf("Bonjour services = %v", values["NSBonjourServices"])
	}
	if !plistBool(values, "LSUIElement") {
		t.Fatal("LSUIElement was not parsed")
	}
	if got := plistString(values, "NSPrincipalClass"); got != "NSApplication" {
		t.Fatalf("NSPrincipalClass = %q", got)
	}
}

func TestValidateHelperEntitlementsMatchOwner(t *testing.T) {
	owner := map[string]any{
		"com.apple.application-identifier":                 "SD58V5WA54.app.kong",
		"com.apple.developer.team-identifier":              "SD58V5WA54",
		"com.apple.developer.ubiquity-kvstore-identifier":  "SD58V5WA54.app.kong",
		"keychain-access-groups":                           []string{"SD58V5WA54.app.kong"},
		"com.apple.developer.icloud-container-identifiers": []string{"iCloud.app.kong"},
	}
	helper := map[string]any{
		"com.apple.application-identifier":                 "SD58V5WA54.app.kong",
		"com.apple.developer.team-identifier":              "SD58V5WA54",
		"com.apple.developer.ubiquity-kvstore-identifier":  "SD58V5WA54.app.kong",
		"keychain-access-groups":                           []string{"SD58V5WA54.app.kong"},
		"com.apple.developer.icloud-container-identifiers": []string{"iCloud.app.kong"},
	}
	if err := validateHelperEntitlementValues(helper, owner, "SD58V5WA54"); err != nil {
		t.Fatalf("matching entitlements rejected: %v", err)
	}
	if err := validateHelperEntitlementValues(helper, nil, "SD58V5WA54"); err != nil {
		t.Fatalf("standalone release helper rejected: %v", err)
	}
	bad := map[string]any{
		"com.apple.application-identifier":                 "SD58V5WA54.app.other",
		"com.apple.developer.team-identifier":              "SD58V5WA54",
		"com.apple.developer.ubiquity-kvstore-identifier":  "SD58V5WA54.app.other",
		"keychain-access-groups":                           []string{"SD58V5WA54.app.other"},
		"com.apple.developer.icloud-container-identifiers": []string{"iCloud.app.kong"},
	}
	if err := validateHelperEntitlementValues(bad, owner, "SD58V5WA54"); err == nil {
		t.Fatal("mismatched owner entitlements accepted")
	}
}
