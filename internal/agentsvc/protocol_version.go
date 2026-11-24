//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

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

// BuildInitializeParams builds the handshake parameters matched to versionHint.
func BuildInitializeParams(clientVersion string, versionHint Semver) *protocol.InitializeParams {
	ver := strings.TrimSpace(clientVersion)
	if ver == "" {
		ver = "0.2.2"
	}
	params := &protocol.InitializeParams{
		ClientInfo: protocol.ClientInfo{
			Name:    "kong",
			Version: ver,
			Title:   protocol.Ptr("Kong"),
		},
	}
	if !versionHint.Known || versionHint.AtLeast(0, 115, 0) {
		params.Capabilities = &protocol.InitializeCapabilities{
			ExperimentalAPI:    true,
			RequestAttestation: true,
			Extensions: map[string]json.RawMessage{
				"openai/form": json.RawMessage(`{}`),
			},
			OptOutNotificationMethods: []string{
				protocol.NotifyFileChangeOutputDelta,
				protocol.NotifyThreadCompacted,
			},
		}
	}
	return params
}

// ProbeBinaryVersion runs `<binPath> --version` once with a short timeout to seed initialize capabilities.
func ProbeBinaryVersion(ctx context.Context, binPath string, env []string) Semver {
	cleanPath := strings.TrimSpace(binPath)
	if cleanPath == "" {
		return Semver{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, cleanPath, "--version")
	hideCmdWindow(cmd)
	if len(env) > 0 {
		cmd.Env = env
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return Semver{}
	}
	return ParseCodexServerVersion("", out.String())
}
