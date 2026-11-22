//go:build !ios && !android

package kongd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// HostCapHelperRequirements is the code identity a production helper must
// carry before it may offer the desktop (spec §18.6).
type HostCapHelperRequirements struct {
	BundleID    string
	TeamID      string
	Requirement string
}

// hostCapHelperIdentity is the parsed subset of `codesign -d --verbose=4`.
type hostCapHelperIdentity struct {
	Identifier     string
	TeamIdentifier string
	Flags          string
	Authorities    []string
	Timestamp      string
	Requirement    string
}

// hostCapCodesignRunner is injectable so identity tests never touch Keychain
// or a real signature.
var hostCapCodesignRunner = func(args ...string) (string, error) {
	cmd := exec.Command("/usr/bin/codesign", args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

var errHostCapHelperIdentity = errors.New("hostcap: helper code identity rejected")

const (
	kongAppBundleID = "app.kong"
	kongTeamID      = "SD58V5WA54"
)

// expectedKongTeamID is the Developer ID team every trusted Kong bundle must
// carry (spec D6/§18.6). It is never empty: an unset override falls back to
// the shipping team so an ad-hoc build cannot claim trust by clearing it.
func expectedKongTeamID() string {
	if v := strings.TrimSpace(os.Getenv("KONG_SIGN_TEAM_ID")); v != "" {
		return v
	}
	return kongTeamID
}

// verifyHostCapHelperIdentity checks signature validity, bundle identifier,
// Developer ID team, designated requirement, hardened runtime and timestamp.
func verifyHostCapHelperIdentity(appPath string, reqs HostCapHelperRequirements) error {
	appPath = strings.TrimSpace(appPath)
	if appPath == "" {
		return fmt.Errorf("%w: empty helper path", errHostCapHelperIdentity)
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "MacOS", "kong")); err != nil {
		return fmt.Errorf("%w: helper executable missing: %v", errHostCapHelperIdentity, err)
	}
	ident, err := describeHostCapHelper(appPath)
	if err != nil {
		return err
	}
	return checkHostCapHelperIdentity(ident, reqs)
}

// describeHostCapHelper validates the seal and returns the parsed identity.
func describeHostCapHelper(appPath string) (hostCapHelperIdentity, error) {
	if out, err := hostCapCodesignRunner("--verify", "--deep", "--strict", appPath); err != nil {
		return hostCapHelperIdentity{}, fmt.Errorf("%w: signature invalid: %s", errHostCapHelperIdentity, strings.TrimSpace(out))
	}
	out, err := hostCapCodesignRunner("-d", "--verbose=4", "--requirements", "-", appPath)
	if err != nil {
		return hostCapHelperIdentity{}, fmt.Errorf("%w: describe signature: %s", errHostCapHelperIdentity, strings.TrimSpace(out))
	}
	return parseHostCapHelperIdentity(out), nil
}

// hostCapHelperIsAdHoc reports an unsigned or ad-hoc seal, which only a
// development build may carry.
func hostCapHelperIsAdHoc(ident hostCapHelperIdentity) bool {
	team := strings.TrimSpace(ident.TeamIdentifier)
	return team == "" || team == "not set"
}

func checkHostCapHelperIdentity(ident hostCapHelperIdentity, reqs HostCapHelperRequirements) error {
	if want := strings.TrimSpace(reqs.BundleID); want != "" && ident.Identifier != want {
		return fmt.Errorf("%w: bundle id %q, want %q", errHostCapHelperIdentity, ident.Identifier, want)
	}
	if want := strings.TrimSpace(reqs.TeamID); want != "" && ident.TeamIdentifier != want {
		return fmt.Errorf("%w: team %q, want %q", errHostCapHelperIdentity, ident.TeamIdentifier, want)
	}
	if !hostCapHasHardenedRuntime(ident) {
		return fmt.Errorf("%w: hardened runtime flag missing", errHostCapHelperIdentity)
	}
	if strings.TrimSpace(ident.Timestamp) == "" || strings.EqualFold(ident.Timestamp, "none") {
		return fmt.Errorf("%w: release timestamp missing", errHostCapHelperIdentity)
	}
	if want := strings.TrimSpace(reqs.Requirement); want != "" && !strings.Contains(ident.Requirement, want) {
		return fmt.Errorf("%w: designated requirement does not mention %q", errHostCapHelperIdentity, want)
	}
	return nil
}

func parseHostCapHelperIdentity(out string) hostCapHelperIdentity {
	var ident hostCapHelperIdentity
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

func hostCapHasHardenedRuntime(ident hostCapHelperIdentity) bool {
	flags := strings.ToLower(ident.Flags)
	// A Developer ID certificate says who signed the bundle, not how it is
	// protected. Only the code-signing flag proves hardened runtime, so a
	// Developer ID build without `runtime` must still fail the check.
	return strings.Contains(flags, "runtime")
}
