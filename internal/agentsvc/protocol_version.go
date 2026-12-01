//go:build !ios && !android

package agentsvc

import "kong/internal/agentproto"

const (
	// ProtocolModeV2 indicates modern app-server v2 protocol behavior (0.115.0+ or unknown latest binary).
	ProtocolModeV2 = "v2"
	// ProtocolModeLegacy indicates version-gated compatibility mode for legacy servers (< 0.115.0).
	ProtocolModeLegacy = "legacy"
)

func BuildProtocolProfile(v agentproto.Semver) agentproto.CodexProtocolProfile {
	modern := !v.Known || v.AtLeast(0, 115, 0)
	promptSuggestion := !v.Known || v.AtLeast(0, 165, 0)
	preservesDevInstr := v.Known && v.AtLeast(0, 171, 0)
	mode := ProtocolModeLegacy
	if modern {
		mode = ProtocolModeV2
	}
	return agentproto.CodexProtocolProfile{
		Version:                           v,
		Mode:                              mode,
		UseThreadRevert:                   modern,
		UsePaginatedHydration:             modern,
		AcceptLegacyApprovals:             !modern,
		AcceptLegacyNotifs:                !modern,
		SupportsPromptSuggestion:          promptSuggestion,
		PreservesDevInstrAcrossCompaction: preservesDevInstr,
	}
}
