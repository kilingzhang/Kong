//go:build !ios && !android

package daemonctl

import (
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const kongBonjourService = "_kong._tcp"

func readAppPlist(app string) (map[string]any, error) {
	raw, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		return nil, fmt.Errorf("read helper Info.plist: %w", err)
	}
	values := parsePlistRoot(raw)
	if len(values) == 0 {
		return nil, errors.New("read helper Info.plist: empty or unsupported property list")
	}
	return values, nil
}

func validateHelperAppInfo(app string) error {
	values, err := readAppPlist(app)
	if err != nil {
		return err
	}
	return validateHelperInfoValues(values)
}

func validateHelperInfoValues(values map[string]any) error {
	checks := []struct {
		key  string
		want string
	}{
		{key: "CFBundleIdentifier", want: kongproto.ServerBundleID},
		{key: "CFBundleExecutable", want: "kong"},
		{key: "CFBundlePackageType", want: "APPL"},
		{key: "CFBundleIconFile", want: "AppIcon.icns"},
		{key: "NSPrincipalClass", want: "NSApplication"},
	}
	for _, check := range checks {
		if got := strings.TrimSpace(plistString(values, check.key)); got != check.want {
			return fmt.Errorf("helper Info.plist %s = %q, want %q", check.key, got, check.want)
		}
	}
	if !plistBool(values, "LSUIElement") {
		return errors.New("helper Info.plist must declare LSUIElement=true")
	}
	if strings.TrimSpace(plistString(values, "NSLocalNetworkUsageDescription")) == "" {
		return errors.New("helper Info.plist must explain local network access")
	}
	if !slices.Contains(plistStrings(values, "NSBonjourServices"), kongBonjourService) {
		return fmt.Errorf("helper Info.plist must declare the %s Bonjour service", kongBonjourService)
	}
	return nil
}

func readCodeEntitlements(app string) (map[string]any, error) {
	out, err := exec.Command("/usr/bin/codesign", "-d", "--entitlements", ":-", app).Output()
	if err != nil {
		return nil, fmt.Errorf("read helper entitlements: %w", err)
	}
	values := parsePlistRoot(out)
	if len(values) == 0 {
		return nil, errors.New("read helper entitlements: empty or unsupported property list")
	}
	return values, nil
}

func validateReleaseHelperEntitlements(helperApp, teamID string) error {
	helperEntitlements, err := readCodeEntitlements(helperApp)
	if err != nil {
		return err
	}
	var ownerEntitlements map[string]any
	if ownerApp := ownerAppBundleForHelper(helperApp); ownerApp != "" {
		ownerEntitlements, err = readCodeEntitlements(ownerApp)
		if err != nil {
			return fmt.Errorf("read owning app entitlements: %w", err)
		}
	}
	return validateHelperEntitlementValues(helperEntitlements, ownerEntitlements, teamID)
}

func validateHelperEntitlementValues(helper, owner map[string]any, teamID string) error {
	teamID = strings.TrimSpace(teamID)
	applicationID := strings.TrimSpace(plistString(helper, "com.apple.application-identifier"))
	helperTeam := strings.TrimSpace(plistString(helper, "com.apple.developer.team-identifier"))
	ubiquityID := strings.TrimSpace(plistString(helper, "com.apple.developer.ubiquity-kvstore-identifier"))
	keychainIDs := plistStrings(helper, "keychain-access-groups")
	containers := plistStrings(helper, "com.apple.developer.icloud-container-identifiers")
	if applicationID == "" {
		return errors.New("helper entitlement com.apple.application-identifier is missing")
	}
	if teamID == "" {
		return errors.New("expected helper team id is empty")
	}
	if helperTeam != teamID {
		return fmt.Errorf("helper team entitlement %q, want %q", helperTeam, teamID)
	}
	if !strings.HasPrefix(applicationID, teamID+".") {
		return fmt.Errorf("helper application identifier %q does not belong to team %q", applicationID, teamID)
	}
	if ubiquityID != applicationID {
		return fmt.Errorf("helper ubiquity identifier %q, want %q", ubiquityID, applicationID)
	}
	if !slices.Contains(keychainIDs, applicationID) {
		return fmt.Errorf("helper keychain access groups do not contain %q", applicationID)
	}
	if len(containers) == 0 {
		return errors.New("helper has no iCloud container identifiers")
	}
	if owner == nil {
		return nil
	}
	for _, key := range []string{
		"com.apple.application-identifier",
		"com.apple.developer.team-identifier",
		"com.apple.developer.ubiquity-kvstore-identifier",
	} {
		if got, want := plistString(helper, key), plistString(owner, key); got != want {
			return fmt.Errorf("helper entitlement %s = %q, want owner value %q", key, got, want)
		}
	}
	if !slices.Equal(plistStrings(helper, "keychain-access-groups"), plistStrings(owner, "keychain-access-groups")) {
		return errors.New("helper keychain access groups differ from the owning app")
	}
	if !slices.Equal(containers, plistStrings(owner, "com.apple.developer.icloud-container-identifiers")) {
		return errors.New("helper iCloud containers differ from the owning app")
	}
	return nil
}

func plistString(values map[string]any, key string) string {
	value, _ := values[key].(string)
	return value
}

func plistBool(values map[string]any, key string) bool {
	value, _ := values[key].(bool)
	return value
}

func plistStrings(values map[string]any, key string) []string {
	value, _ := values[key].([]string)
	return value
}
