package shell

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"kong/internal/agentproto"
	"kong/internal/citation"
)

// AgentMarkdownOpts is text that an agent or the user wrote with Markdown, for
// the host to draw as the chats do, in one color.
type AgentMarkdownOpts struct {
	Source   string
	Tone     s.Color
	MaxLines int
	// Title is the title of a chat, and Preview a line from what it says.
	Title, Preview bool
	FontSize       float32
	FontWeight     s.Weight
}

// cleanAgentLabel is such text without its marks.
func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
