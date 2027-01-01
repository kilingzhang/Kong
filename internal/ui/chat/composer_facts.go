package chat

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *Controller) agentComposerModelDisplayLabel(tx locales.Messages, serverID, engine, effModel string) string {
	modelLabel := tx.AgentModelDefault()
	if effModel != "" {
		modelLabel = effModel
		if a != nil && a.Host != nil {
			for _, opt := range a.Host.ModelSelectOptionsForEngine(tx, serverID, engine) {
				if opt.Value == effModel {
					modelLabel = opt.Label
					break
				}
			}
		}
	} else if a != nil && a.Host != nil && !a.Host.ProviderCapabilitiesForServer(serverID, engine).SupportsDeveloperInstructions {
		if defMod, ok := a.Host.ModelOptionForEngine(serverID, engine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
			modelLabel = strings.TrimSpace(defMod.DisplayName)
		}
	}
	return modelLabel
}

// composerShowsHideKeyboard reports whether the composer offers a button that
// dismisses the on-screen keyboard.
func (a *Controller) composerShowsHideKeyboard(pv *PaneView) bool {
	return a.Host.Viewport().KeyboardOpen || (pv.CompFocus.ComposerFocused && (a.Host.UsesPhoneSessionRoot() || !a.Host.IsDesktopPlatform()))
}

// botChatPlaceholder invites a message to the bot by name. The chat title
// follows the bot's name.
func botChatPlaceholder(tx locales.Messages, sess agentproto.Session) string {
	name := strings.TrimSpace(sess.Title)
	if name == "" {
		name = tx.BotsAssistantName()
	}
	return tx.BotsMessagePlaceholder(name)
}

// isBotChatBlock reports whether blk shows a bot's permanent chat.
func (a *Controller) isBotChatBlock(blk *kit.UIBlock) bool {
	if blk == nil || blk.SessionID == "" {
		return false
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	return ok && sess.IsBotChat()
}

// composerMetaControlHeight is how high the buttons under a message box are.
func (a *Controller) composerMetaControlHeight() float32 {
	if vp := a.Host.Viewport(); vp.DockedComposer && vp.IsCompact() {
		return 34
	}
	return kit.WorkspaceControlSize(26)
}
