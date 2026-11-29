//go:build !ios && !android

package agentsvc

const (
	// ProtocolModeV2 indicates modern app-server v2 protocol behavior (0.115.0+ or unknown latest binary).
	ProtocolModeV2 = "v2"
	// ProtocolModeLegacy indicates version-gated compatibility mode for legacy servers (< 0.115.0).
	ProtocolModeLegacy = "legacy"
)

func BuildProtocolProfile(v Semver) CodexProtocolProfile {
	modern := !v.Known || v.AtLeast(0, 115, 0)
	promptSuggestion := !v.Known || v.AtLeast(0, 165, 0)
	mode := ProtocolModeLegacy
	if modern {
		mode = ProtocolModeV2
	}
	return CodexProtocolProfile{
		Version:                  v,
		Mode:                     mode,
		UseThreadRevert:          modern,
		UsePaginatedHydration:    modern,
		AcceptLegacyApprovals:    !modern,
		AcceptLegacyNotifs:       !modern,
		SupportsPromptSuggestion: promptSuggestion,
	}
}
