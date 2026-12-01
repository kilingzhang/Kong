package agentproto

import (
	"fmt"
	"strconv"
	"strings"
)

// Semver represents a parsed Codex CLI / app-server semantic version.
type Semver struct {
	Major int
	Minor int
	Patch int
	Raw   string
	Known bool
}

// AtLeast reports whether v is >= major.minor.patch. Unknown versions default to
// true so Kong uses the latest v2 protocol unless an older server is explicitly identified.
func (v Semver) AtLeast(major, minor, patch int) bool {
	if !v.Known {
		return true
	}
	if v.Major != major {
		return v.Major > major
	}
	if v.Minor != minor {
		return v.Minor > minor
	}
	return v.Patch >= patch
}

// CodexProtocolProfile controls protocol version gating for a connected app-server process.
type CodexProtocolProfile struct {
	Version                           Semver
	Mode                              string
	UseThreadRevert                   bool
	UsePaginatedHydration             bool
	AcceptLegacyApprovals             bool
	AcceptLegacyNotifs                bool
	SupportsPromptSuggestion          bool
	PreservesDevInstrAcrossCompaction bool
}

// ParseCodexServerVersion extracts a semver from the initialize userAgent
// (e.g. "kong/0.169.0 (Mac OS 27.0.0; arm64) ...") or falls back to `codex --version` output.
func ParseCodexServerVersion(userAgent, cliVersionOutput string) Semver {
	if sv := parseVersionFromUserAgent(userAgent); sv.Known {
		return sv
	}
	return parseVersionFromTokens(cliVersionOutput)
}

func parseVersionFromUserAgent(userAgent string) Semver {
	trimmed := strings.TrimSpace(userAgent)
	if trimmed == "" {
		return Semver{}
	}
	// Stop before parenthetical OS / client metadata such as "(Mac OS 27.0.0; arm64) ... (kong; 0.2.2)".
	head := trimmed
	if idx := strings.IndexByte(head, '('); idx >= 0 {
		head = head[:idx]
	}
	for _, tok := range strings.Fields(head) {
		if slash := strings.IndexByte(tok, '/'); slash >= 0 && slash+1 < len(tok) {
			if sv, ok := ParseSemverToken(tok[slash+1:]); ok {
				return sv
			}
		} else if sv, ok := ParseSemverToken(tok); ok {
			return sv
		}
	}
	return Semver{}
}

func parseVersionFromTokens(raw string) Semver {
	for _, tok := range strings.Fields(raw) {
		cand := tok
		if slash := strings.IndexByte(tok, '/'); slash >= 0 && slash+1 < len(tok) {
			cand = tok[slash+1:]
		}
		if sv, ok := ParseSemverToken(cand); ok {
			return sv
		}
	}
	return Semver{}
}

func ParseSemverToken(tok string) (Semver, bool) {
	clean := strings.Trim(strings.TrimSpace(tok), "(),;\"'")
	clean = strings.TrimPrefix(clean, "v")
	clean = strings.TrimPrefix(clean, "V")
	if plus := strings.IndexByte(clean, '+'); plus >= 0 {
		clean = clean[:plus]
	}
	if dash := strings.IndexByte(clean, '-'); dash >= 0 {
		clean = clean[:dash]
	}
	if clean == "" {
		return Semver{}, false
	}
	parts := strings.Split(clean, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return Semver{}, false
	}
	nums := make([]int, 3)
	for i, part := range parts {
		if part == "" {
			return Semver{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return Semver{}, false
		}
		nums[i] = n
	}
	return Semver{
		Major: nums[0],
		Minor: nums[1],
		Patch: nums[2],
		Raw:   fmt.Sprintf("%d.%d.%d", nums[0], nums[1], nums[2]),
		Known: true,
	}, true
}

// BuildProtocolProfile maps a server Semver into concrete protocol switches.
