package sidebar

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/citation"
)

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
