package chat

import (
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	citpkg "kong/internal/citation"
	translationui "kong/internal/ui/chat/translation"
	voiceui "kong/internal/ui/chat/voice"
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

// ChatSelectionContext is the selected text that the actions beside it are
// about.
type ChatSelectionContext struct {
	BlockID   string
	SessionID string
	Text      string
	Citation  *agentCitationSelection
	Source    kit.TextSelectionSource
	OwnerChat *kit.UIBlock
	// Bounds is where it is in the window.
	Bounds ui.Rect
	// Exact is the text just as it is highlighted, for copying.
	Exact func() string
	Clear func()
	// Quote takes a quote of the text into the message box of the pane it is
	// in, when that is not a chat's.
	Quote func(text string)
}

// ChatSelectionAction is a button beside selected text.
type ChatSelectionAction struct {
	ID       string
	Label    string
	Tooltip  string
	Icon     *kit.IconRef
	Accent   bool
	Disabled bool
	Order    int
	OnInvoke func(blk *kit.UIBlock, pv *PaneView, sel ChatSelectionContext)
}

// ChatSelectionActionProvider returns what it offers for a selection, or nil.
// pv is nil beside text that is not in a chat.
type ChatSelectionActionProvider func(a *Controller, tx locales.Messages, blk *kit.UIBlock, pv *PaneView, sel ChatSelectionContext) *ChatSelectionAction

type ChatSelectionActionRegistry struct {
	// Providers are those besides the built-in ones.
	Providers []ChatSelectionActionProvider
	copied    *selectionCopied
}

// selectionCopied is the selection that Copy just put on the clipboard.
type selectionCopied struct{ blockID, text string }

func (a *Controller) RegisterChatSelectionAction(prov ChatSelectionActionProvider) {
	if prov != nil {
		a.SelectionActions.Providers = append(a.SelectionActions.Providers, prov)
	}
}

var builtInSelectionActions = [...]ChatSelectionActionProvider{
	builtInCiteSelectionAction,
	builtInCopySelectionAction,
	builtInTranslateSelectionAction,
	builtInSpeakSelectionAction,
	builtInSearchSelectionAction,
}

func (a *Controller) collectChatSelectionActions(tx locales.Messages, blk *kit.UIBlock, pv *PaneView, sel ChatSelectionContext) []ChatSelectionAction {
	var actions []ChatSelectionAction
	for _, prov := range slices.Concat(builtInSelectionActions[:], a.SelectionActions.Providers) {
		if act := prov(a, tx, blk, pv, sel); act != nil && strings.TrimSpace(act.Label) != "" {
			actions = append(actions, *act)
		}
	}
	slices.SortStableFunc(actions, func(x, y ChatSelectionAction) int { return x.Order - y.Order })
	return actions
}

func builtInCiteSelectionAction(a *Controller, tx locales.Messages, blk *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	cite := &ChatSelectionAction{ID: "cite", Label: tx.AgentCiteSelection(), Icon: &kit.QuoteIcon, Order: 10}
	if sel.Citation != nil {
		if cite.Disabled = sel.Citation.tooLong; cite.Disabled {
			cite.Label = tx.AgentCitationTooLong()
		}
		cite.OnInvoke = func(_ *kit.UIBlock, pv *PaneView, sel ChatSelectionContext) { a.agentCiteSelection(pv, sel.Bounds) }
		return cite
	}
	if strings.TrimSpace(sel.Text) == "" {
		return nil
	}
	if sel.Source.Kind == "hive" {
		if sel.Quote == nil {
			return nil
		}
		cite.OnInvoke = func(_ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) {
			sel.Quote(FormatPanelSelectionQuote(sel.Text))
			sel.Clear()
		}
		return cite
	}
	if a.resolveSelectionTargetChat(blk, sel.OwnerChat) == nil && (blk == nil || !a.Host.CanSummonWorkbenchChatForBlock(blk.ID)) {
		return nil
	}
	file := sel.Source.FilePath != ""
	if file {
		cite.Label, cite.Icon = tx.AgentAddToChat(), &kit.AgentPaperclipIcon
		if cite.Disabled = sel.Source.StartLine == 0 && citpkg.RuneLen(sel.Text) > citpkg.MaxTextLength; cite.Disabled {
			cite.Label = tx.AgentCitationTooLong()
		}
	}
	cite.OnInvoke = func(blk *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) {
		dst := a.resolveSelectionTargetChat(blk, sel.OwnerChat)
		if dst == nil && blk != nil {
			dst = a.Host.SummonWorkbenchChatForBlock(blk.ID)
		}
		if dst == nil {
			return
		}
		if file {
			a.AddFileToChatAndComment(dst, sel.Source, sel.Text, sel.Bounds)
		} else if quoted := FormatPanelSelectionQuote(sel.Text); quoted != "" {
			a.insertIntoComposer(dst, quoted, "\n")
		}
		sel.Clear()
	}
	return cite
}

// resolveSelectionTargetChat is the chat that what is selected in blk goes
// into, nil when there is none on screen.
func (a *Controller) resolveSelectionTargetChat(blk *kit.UIBlock, ownerChat *kit.UIBlock) *kit.UIBlock {
	isChat := func(b *kit.UIBlock) bool { return b != nil && b.Kind == kit.BlockKindAgentChat }
	if isChat(ownerChat) {
		return ownerChat
	}
	wl := a.Host.WorkspaceLayout()
	if wl == nil {
		return nil
	}
	if blk != nil && blk.OwnerChatBlockID != "" {
		if b := wl.Blocks[blk.OwnerChatBlockID]; isChat(b) {
			return b
		}
	}
	if blk != nil && blk.OwnerSessionID != "" {
		for _, b := range wl.Blocks {
			if isChat(b) && b.SessionID == blk.OwnerSessionID {
				return b
			}
		}
	}
	if win := wl.ActiveWindow(); win != nil {
		if b := wl.Blocks[win.FocusedBlockID]; isChat(b) {
			return b
		}
	}
	return a.PrimaryChatBlockInWindow(wl.ActiveWindow())
}

// FormatPanelSelectionQuote quotes a selection that has no file behind it.
func FormatPanelSelectionQuote(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return "> " + strings.ReplaceAll(text, "\n", "\n> ") + "\n"
}

func builtInCopySelectionAction(a *Controller, tx locales.Messages, _ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	// Phones show the system's own Copy above a selection.
	if !a.Host.IsDesktopPlatform() || strings.TrimSpace(sel.Text) == "" {
		return nil
	}
	act := &ChatSelectionAction{ID: "copy", Label: tx.ChatSelectionCopy(), Icon: &kit.CopyIcon, Order: 15}
	if done := a.SelectionActions.copied; done != nil && *done == (selectionCopied{sel.BlockID, sel.Text}) {
		act.Label, act.Icon = tx.ChatSelectionCopied(), &kit.CheckIcon
	}
	act.OnInvoke = func(_ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) {
		c := ui.Current()
		c.WriteClipboard(kit.FirstNonEmptyString(sel.Exact(), sel.Text))
		done := &selectionCopied{sel.BlockID, sel.Text}
		a.SelectionActions.copied = done
		c.After(selectionCopiedTTL, func() {
			if a.SelectionActions.copied == done {
				a.SelectionActions.copied = nil
			}
		})
	}
	return act
}

func builtInTranslateSelectionAction(a *Controller, tx locales.Messages, _ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	if !a.Host.Translation().PrefsForSession(sel.SessionID).Enabled || strings.TrimSpace(sel.Text) == "" {
		return nil
	}
	return &ChatSelectionAction{
		ID: "translate", Label: tx.ChatTransActionTranslate(), Icon: &kit.GlobeIcon, Order: 20,
		OnInvoke: func(blk *kit.UIBlock, pv *PaneView, sel ChatSelectionContext) {
			sel.Clear()
			if pv != nil {
				a.Host.Translation().StartPaneSelection(a.Host.SelectionTranslationTargetNode(blk, pv, sel.SessionID), &pv.TransUI, sel.Text, sel.Bounds)
				return
			}
			if blk == nil {
				blk = sel.OwnerChat
			}
			if blk == nil && sel.BlockID != "" {
				blk = a.Host.EnsureLayout().Blocks[sel.BlockID]
			}
			if st := a.EnsurePanelSelection(sel.BlockID); st != nil {
				a.translatePanelSelection(st, a.Host.SelectionTranslationTargetNode(blk, nil, sel.SessionID), sel.Text, sel.Bounds)
			}
		},
	}
}

// translatePanelSelection translates text that is selected in a panel, in a
// popup at anchor.
func (a *Controller) translatePanelSelection(st *PanelSelectionState, node, text string, anchor ui.Rect) {
	st.TransPopup.CancelStream()
	st.TransReqSeq++
	a.Host.Translation().RunSelection(node, text, anchor, st.TransReqSeq,
		func(pop *translationui.SelectionPopup) { st.TransPopup = pop },
		func() *translationui.SelectionPopup { return st.TransPopup })
}

func builtInSpeakSelectionAction(a *Controller, tx locales.Messages, _ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	if !voiceui.HasSpeakableText(sel.Text) {
		return nil
	}
	if a.Host.Voice().IsSpeakingText(sel.Text) {
		return &ChatSelectionAction{
			ID: "speak", Label: tx.ChatSelectionStopSpeaking(), Tooltip: tx.ChatSelectionStopSpeakingTip(), Icon: &kit.SpeakerMutedIcon, Accent: true, Order: 25,
			OnInvoke: func(*kit.UIBlock, *PaneView, ChatSelectionContext) { a.Host.Voice().StopSpeech() },
		}
	}
	return &ChatSelectionAction{
		ID: "speak", Label: tx.ChatSelectionSpeak(), Icon: &kit.SpeakerLoudIcon, Order: 25,
		OnInvoke: func(_ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) {
			a.Host.Voice().ToggleSpeakText(sel.Text, "")
		},
	}
}

func builtInSearchSelectionAction(_ *Controller, tx locales.Messages, _ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	query := strings.TrimSpace(sel.Text)
	if query == "" || strings.Contains(query, "\n") || citpkg.RuneLen(query) > selectionSearchMaxRunes {
		return nil
	}
	return &ChatSelectionAction{
		ID: "search", Label: tx.ChatSelectionSearch(), Tooltip: tx.ChatSelectionSearchTip(), Icon: &kit.SearchIcon, Order: 28,
		OnInvoke: func(_ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) {
			ui.Current().OpenURL(selectionSearchURL + url.QueryEscape(strings.TrimSpace(sel.Text)))
		},
	}
}
