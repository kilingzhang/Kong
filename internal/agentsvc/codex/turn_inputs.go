//go:build !ios && !android

package codex

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"path/filepath"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func buildTurnInputs(
	prompt string,
	media []agentproto.MediaInput,
	skills []agentproto.SkillInput,
	mentions []agentproto.MentionInput,
) []protocol.UserInput {
	trimmed := strings.TrimSpace(prompt)
	var inputs []protocol.UserInput
	if trimmed != "" {
		inputs = append(inputs, &protocol.TextUserInput{Text: trimmed})
	}
	emittedMentionPaths := make(map[string]bool, len(media)+len(mentions))
	for _, m := range media {
		inputs = appendProtocolMediaInputs(inputs, m)
		kind := strings.ToLower(strings.TrimSpace(m.Kind))
		if kind == strings.ToLower(agentproto.MediaKindFile) || kind == strings.ToLower(agentproto.MediaKindLocalVideo) {
			if clean := strings.TrimSpace(m.Path); clean != "" {
				emittedMentionPaths[clean] = true
			}
		}
	}
	for _, sk := range skills {
		name := strings.TrimSpace(sk.Name)
		path := strings.TrimSpace(sk.Path)
		if name == "" || path == "" {
			continue
		}
		inputs = append(inputs, &protocol.SkillUserInput{
			Name: name,
			Path: path,
		})
	}
	for _, mt := range mentions {
		name := strings.TrimSpace(mt.Name)
		path := strings.TrimSpace(mt.Path)
		if name == "" || path == "" || emittedMentionPaths[path] {
			continue
		}
		emittedMentionPaths[path] = true
		inputs = append(inputs, &protocol.MentionUserInput{
			Name: name,
			Path: path,
		})
	}
	if len(inputs) == 0 {
		inputs = append(inputs, &protocol.TextUserInput{Text: prompt})
	}
	return inputs
}

func appendProtocolMediaInputs(inputs []protocol.UserInput, m agentproto.MediaInput) []protocol.UserInput {
	switch strings.ToLower(strings.TrimSpace(m.Kind)) {
	case strings.ToLower(agentproto.MediaKindLocalImage):
		if clean := strings.TrimSpace(m.Path); clean != "" {
			inputs = append(inputs, &protocol.LocalImageUserInput{Path: clean, Detail: imageDetailPtr(m.Detail)})
		}
	case strings.ToLower(agentproto.MediaKindImage):
		urlPtr := nonEmptyStringPtr(m.URL)
		filePtr := nonEmptyStringPtr(m.FileID)
		if urlPtr != nil || filePtr != nil {
			inputs = append(inputs, &protocol.ImageUserInput{URL: urlPtr, FileID: filePtr, Detail: imageDetailPtr(m.Detail)})
		}
	case strings.ToLower(agentproto.MediaKindLocalAudio):
		if clean := strings.TrimSpace(m.Path); clean != "" {
			inputs = append(inputs, &protocol.LocalAudioUserInput{Path: clean})
		}
	case strings.ToLower(agentproto.MediaKindAudio):
		urlPtr := nonEmptyStringPtr(m.URL)
		filePtr := nonEmptyStringPtr(m.FileID)
		if urlPtr != nil || filePtr != nil {
			inputs = append(inputs, &protocol.AudioUserInput{URL: urlPtr, FileID: filePtr})
		}
	case strings.ToLower(agentproto.MediaKindFile), strings.ToLower(agentproto.MediaKindLocalVideo), strings.ToLower(agentproto.MediaKindVideo):
		if clean := strings.TrimSpace(m.Path); clean != "" {
			name := agentsvc.FirstNonEmptyTrimmed(strings.TrimSpace(m.Name), filepath.Base(clean))
			if name == "." || name == "/" {
				name = clean
			}
			inputs = append(inputs, &protocol.MentionUserInput{Name: name, Path: clean})
		} else if u := strings.TrimSpace(m.URL); u != "" {
			name := agentsvc.FirstNonEmptyTrimmed(strings.TrimSpace(m.Name), u)
			kindTag := "file"
			if strings.EqualFold(strings.TrimSpace(m.Kind), agentproto.MediaKindVideo) {
				kindTag = "video"
			}
			inputs = append(inputs, &protocol.TextUserInput{Text: fmt.Sprintf("[%s: %s (%s)]", kindTag, name, u)})
		}
	}
	return inputs
}

func imageDetailPtr(raw string) *protocol.ImageDetail {
	if d := agentproto.NormalizeImageDetail(raw); d != "" {
		det := protocol.ImageDetail(d)
		return &det
	}
	return nil
}

func nonEmptyStringPtr(s string) *string {
	if trimmed := strings.TrimSpace(s); trimmed != "" {
		return &trimmed
	}
	return nil
}

func protocolSandboxConfig(runtimeMode string) (protocol.SandboxMode, protocol.SandboxPolicyWrapper, protocol.AskForApproval) {
	mode, pol, approval := ProtocolPoliciesForRuntimeMode(runtimeMode)
	return mode, protocol.SandboxPolicyWrapper{Value: pol}, approval
}

// normalizeCodexEffort keeps the efforts Codex knows and drops values meant for other
// agents, such as Claude's ultrathink. Max, Ultra and Persistent come from newer model
// catalogs; Persistent makes Codex keep working on long tasks.
func normalizeCodexEffort(raw string) *protocol.ReasoningEffort {
	clean := strings.ToLower(strings.TrimSpace(raw))
	switch clean {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
		eff := protocol.ReasoningEffort(clean)
		return &eff
	default:
		return nil
	}
}
