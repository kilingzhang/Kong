//go:build !ios && !android

package codex

import (
	"fmt"
	"regexp"
)

var codexAccessRequirementRejectionRe = regexp.MustCompile(
	"invalid value for `(approval_policy|sandbox_mode)`: `([A-Za-z]{1,32})(?:\\([^`]{0,512}\\)| \\{[^`]{0,512}\\})?` is not in the allowed set ",
)

// FormatManagedRequirementError rewrites raw Codex managed-policy constraint errors into
// an actionable message without exposing local filesystem constraint dumps (#49540).
func FormatManagedRequirementError(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	m := codexAccessRequirementRejectionRe.FindStringSubmatch(raw)
	if len(m) != 3 {
		return "", false
	}
	return fmt.Sprintf(
		"Codex's managed requirements do not allow `%s` `%s`, which this thread's access mode uses. Switch the thread to an access mode the policy allows.",
		m[1],
		m[2],
	), true
}
