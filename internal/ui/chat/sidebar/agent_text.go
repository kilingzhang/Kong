package sidebar

import (
	"strings"

	"kong/internal/agentproto"
)

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(strings.TrimSpace(source), 0))
}
