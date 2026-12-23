package chat

import (
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	citpkg "kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// selectionCopiedTTL is how long Copy reports that it worked.
	selectionCopiedTTL = 1200 * time.Millisecond
	// selectionSearchMaxRunes keeps Search to phrases; a whole passage is not
	// something to look up.
	selectionSearchMaxRunes = 200
	selectionSearchURL      = "https://www.google.com/search?q="
)

// selectionCopied remembers the selection Copy just put on the clipboard.
type selectionCopied struct {
	blockID, text string
	until         time.Time
}

// expire forgets a copy whose confirmation has run out, and otherwise asks for
// the frame that will.
func (s *selectionCopied) expire(c *ui.Context) {
	if s.until.IsZero() {
		return
	}
	if left := s.until.Sub(c.Now()); left > 0 {
		c.After(left)
		return
	}
	*s = selectionCopied{}
}

func builtInCopySelectionAction(a *Controller, tx locales.Messages, _ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	// Phones show the system's own Copy above a selection.
	if a == nil || !a.Host.IsDesktopPlatform() || strings.TrimSpace(sel.Text) == "" {
		return nil
	}
	label, icon := tx.ChatSelectionCopy(), &kit.CopyIcon
	if done := a.SelectionActions.copied; done.blockID == sel.BlockID && done.text == sel.Text {
		label, icon = tx.ChatSelectionCopied(), &kit.CheckIcon
	}
	return &ChatSelectionAction{
		ID:    "copy",
		Label: label,
		Icon:  icon,
		Order: 15,
		OnInvoke: func(c *ui.Context, _ *kit.UIBlock, pv *PaneView, selCtx ChatSelectionContext) {
			text := selCtx.Text
			// A chat selection's context carries the citation's text; copy
			// what is highlighted, as the keyboard shortcut does.
			if pv != nil {
				if col := c.Resolve(pv.MdLayout.ChatColHandle); col.Valid() {
					if exact := joinPanelSelection(col.SelectedTexts()); exact != "" {
						text = exact
					}
				}
			}
			c.Services().WriteClipboard(text)
			a.SelectionActions.copied = selectionCopied{blockID: selCtx.BlockID, text: selCtx.Text, until: c.Now().Add(selectionCopiedTTL)}
			c.Invalidate()
		},
	}
}

func builtInSearchSelectionAction(_ *Controller, tx locales.Messages, _ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	query := strings.TrimSpace(sel.Text)
	if query == "" || strings.Contains(query, "\n") || citpkg.RuneLen(query) > selectionSearchMaxRunes {
		return nil
	}
	return &ChatSelectionAction{
		ID:      "search",
		Label:   tx.ChatSelectionSearch(),
		Tooltip: tx.ChatSelectionSearchTip(),
		Icon:    &kit.SearchIcon,
		Order:   28,
		OnInvoke: func(c *ui.Context, _ *kit.UIBlock, _ *PaneView, _ ChatSelectionContext) {
			c.Services().OpenURL(selectionSearchURL + url.QueryEscape(query))
		},
	}
}
