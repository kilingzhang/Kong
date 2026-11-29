//go:build !ios && !android

package daemonctl

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// RemoteHostHelperRequirements is the code identity a production helper must
// carry before it may offer the desktop (spec §18.6).
type RemoteHostHelperRequirements struct {
	BundleID    string
	TeamID      string
	Requirement string
}

// remoteHostHelperIdentity is the parsed subset of `codesign -d --verbose=4`.
type remoteHostHelperIdentity struct {
	Identifier     string
	TeamIdentifier string
	Flags          string
	Authorities    []string
	Timestamp      string
	Requirement    string
}

// remoteHostCodesignRunner is injectable so identity tests never touch Keychain
// or a real signature.
var remoteHostCodesignRunner = func(args ...string) (string, error) {
	cmd := exec.Command("/usr/bin/codesign", args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

var errRemoteHostHelperIdentity = errors.New("remotehost: helper code identity rejected")

const (
	KongAppBundleID = "app.kong"
	kongTeamID      = "SD58V5WA54"
)

// expectedKongTeamID is the Developer ID team every trusted Kong bundle must
// carry (spec D6/§18.6). It is never empty: an unset override falls back to
// the shipping team so an ad-hoc build cannot claim trust by clearing it.
func ExpectedKongTeamID() string {
	if v := strings.TrimSpace(os.Getenv("KONG_SIGN_TEAM_ID")); v != "" {
		return v
	}
	return kongTeamID
}

// verifyRemoteHostHelperIdentity checks signature validity, bundle identifier,
// Developer ID team, designated requirement, hardened runtime and timestamp.
//
//archlint:keep platform-specific helper invoked by package tests
func verifyRemoteHostHelperIdentity(appPath string, reqs RemoteHostHelperRequirements) error {
	appPath = strings.TrimSpace(appPath)
	if appPath == "" {
		return fmt.Errorf("%w: empty helper path", errRemoteHostHelperIdentity)
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "MacOS", "kong")); err != nil {
		return fmt.Errorf("%w: helper executable missing: %v", errRemoteHostHelperIdentity, err)
	}
	ident, err := describeRemoteHostHelper(appPath)
	if err != nil {
		return err
	}
	return checkRemoteHostHelperIdentity(ident, reqs)
}

// describeRemoteHostHelper validates the seal and returns the parsed identity.
func describeRemoteHostHelper(appPath string) (remoteHostHelperIdentity, error) {
	if out, err := remoteHostCodesignRunner("--verify", "--deep", "--strict", appPath); err != nil {
		return remoteHostHelperIdentity{}, fmt.Errorf("%w: signature invalid: %s", errRemoteHostHelperIdentity, strings.TrimSpace(out))
	}
	out, err := remoteHostCodesignRunner("-d", "--verbose=4", "--requirements", "-", appPath)
	if err != nil {
		return remoteHostHelperIdentity{}, fmt.Errorf("%w: describe signature: %s", errRemoteHostHelperIdentity, strings.TrimSpace(out))
	}
	return parseRemoteHostHelperIdentity(out), nil
}

// remoteHostHelperIsAdHoc reports an unsigned or ad-hoc seal, which only a
// development build may carry.
func remoteHostHelperIsAdHoc(ident remoteHostHelperIdentity) bool {
	team := strings.TrimSpace(ident.TeamIdentifier)
	return team == "" || team == "not set"
}

func checkRemoteHostHelperIdentity(ident remoteHostHelperIdentity, reqs RemoteHostHelperRequirements) error {
	if want := strings.TrimSpace(reqs.BundleID); want != "" && ident.Identifier != want {
		return fmt.Errorf("%w: bundle id %q, want %q", errRemoteHostHelperIdentity, ident.Identifier, want)
	}
	if want := strings.TrimSpace(reqs.TeamID); want != "" && ident.TeamIdentifier != want {
		return fmt.Errorf("%w: team %q, want %q", errRemoteHostHelperIdentity, ident.TeamIdentifier, want)
	}
	if !remoteHostHasHardenedRuntime(ident) {
		return fmt.Errorf("%w: hardened runtime flag missing", errRemoteHostHelperIdentity)
	}
	if strings.TrimSpace(ident.Timestamp) == "" || strings.EqualFold(ident.Timestamp, "none") {
		return fmt.Errorf("%w: release timestamp missing", errRemoteHostHelperIdentity)
	}
	if want := strings.TrimSpace(reqs.Requirement); want != "" && !strings.Contains(ident.Requirement, want) {
		return fmt.Errorf("%w: designated requirement does not mention %q", errRemoteHostHelperIdentity, want)
	}
	return nil
}

func parseRemoteHostHelperIdentity(out string) remoteHostHelperIdentity {
	var ident remoteHostHelperIdentity
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "CodeDirectory ") {
			// codesign prints the code flags on the CodeDirectory line, for
			// example `flags=0x10000(runtime)`, not as a `Flags=` key.
			for _, field := range strings.Fields(line) {
				if value, ok := strings.CutPrefix(field, "flags="); ok {
					ident.Flags = value
				}
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			if strings.HasPrefix(line, "designated =>") {
				ident.Requirement = strings.TrimSpace(strings.TrimPrefix(line, "designated =>"))
			}
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "Identifier":
			ident.Identifier = value
		case "TeamIdentifier":
			ident.TeamIdentifier = value
		case "Flags":
			ident.Flags = value
		case "Authority":
			ident.Authorities = append(ident.Authorities, value)
		case "Timestamp":
			ident.Timestamp = value
		case "designated":
			ident.Requirement = value
		}
	}
	return ident
}

func remoteHostHasHardenedRuntime(ident remoteHostHelperIdentity) bool {
	flags := strings.ToLower(ident.Flags)
	// A Developer ID certificate says who signed the bundle, not how it is
	// protected. Only the code-signing flag proves hardened runtime, so a
	// Developer ID build without `runtime` must still fail the check.
	return strings.Contains(flags, "runtime")
}
