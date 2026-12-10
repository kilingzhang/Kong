//go:build !ios && !android

package codex

import (
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
)

// The display contract names these instruction kinds without exported constants.
const (
	wellbeingReplacementKind = "wellbeingPromptHelpline"
	wellbeingAnnotationKind  = "wellbeingHelpline"
)

// restrictedAnswerSource reports whether safety moderation restricts an answer, and which
// notification source replaces it. The app-server keeps the answer text on the wire and
// leaves it to the client not to present it.
//
// A display instruction with a mode is authoritative: "show" presents the answer, "hide" and
// "block" restrict it, and an unknown mode stays restricted because the client cannot read
// what it should show instead. Older app-servers send a legacy action with no mode. Without
// any display instruction, a moderated answer stays restricted: the app-server reports an
// unreadable stored instruction that way.
func restrictedAnswerSource(moderation *protocol.AgentMessageModeration) (string, bool) {
	if moderation == nil {
		return "", false
	}
	display := moderation.Display
	if display == nil {
		if !moderation.Moderated {
			return "", false
		}
		return agentproto.TurnItemSourceAnswerHidden, true
	}
	switch display.Mode {
	case protocol.AgentMessageDisplayModeShow:
		return "", false
	case protocol.AgentMessageDisplayModeHide:
		if display.Replacement != nil && display.Replacement.Kind == wellbeingReplacementKind {
			return agentproto.TurnItemSourceAnswerWellbeing, true
		}
		return agentproto.TurnItemSourceAnswerHidden, true
	case protocol.AgentMessageDisplayModeBlock:
		return agentproto.TurnItemSourceAnswerBlocked, true
	case "":
		switch strings.ToLower(strings.TrimSpace(display.Action)) {
		case "show":
			return "", false
		case "hide":
			return agentproto.TurnItemSourceAnswerHidden, true
		case "block":
			return agentproto.TurnItemSourceAnswerBlocked, true
		}
		if !moderation.Moderated {
			return "", false
		}
		return agentproto.TurnItemSourceAnswerHidden, true
	}
	return agentproto.TurnItemSourceAnswerHidden, true
}

// presentedAnswerSource returns the annotation source of an answer the provider presents:
// a wellbeing helpline note about the user's prompt, one about the answer itself, or none.
// The provider sends no note text, so the client writes it from the subject alone.
func presentedAnswerSource(moderation *protocol.AgentMessageModeration) string {
	if moderation == nil || moderation.Display == nil || moderation.Display.Mode != protocol.AgentMessageDisplayModeShow {
		return ""
	}
	annotation := moderation.Display.Annotation
	if annotation == nil || annotation.Kind != wellbeingAnnotationKind {
		return ""
	}
	switch annotation.Subject {
	case protocol.HelplineSubjectPrompt:
		return agentproto.TurnItemSourceWellbeingPrompt
	case protocol.HelplineSubjectAnswer:
		return agentproto.TurnItemSourceWellbeingAnswer
	}
	return ""
}
