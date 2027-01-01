package chat

import (
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/chat/toolcards"
)

// CardMarkdownOptions is how prose within a tool card reads.
func (a *Controller) CardMarkdownOptions(args toolcards.MarkdownOptsArgs) *markdown.Options {
	l := a.lookHere()
	l.P, l.Tones, l.Tx = args.P, args.Tones, args.Tx
	return l.cardMarkdown(textPlace{Pv: a.State.Panes[args.BlockID], Block: args.BlockID, Root: args.ProjectRoot})
}

// HoldCard keeps a card where it is on the screen while it opens or closes.
func (a *Controller) HoldCard(blockID string) { a.State.Panes[blockID].holdPlace() }
