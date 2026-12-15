package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/voice"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
)

// A bot's chat has the input of a messenger: one pill with a plus for files,
// the text, and one button, which is the microphone until there is something
// to send, and Stop while the bot works.

// composerLook is how the input of a chat is laid out.
type composerLook uint8

const (
	composerLookCard composerLook = iota // the text over a row of buttons
	composerLookPill
)

const (
	composerPillRadius = float32(23)
	composerPillButton = float32(34)
	composerPillPad    = float32(5)
)

func (a *Controller) composerLookOf(blk *kit.UIBlock) composerLook {
	if a.isBotChatBlock(blk) {
		return composerLookPill
	}
	return composerLookCard
}

// composerPillSize is the side of the pill's buttons.
func composerPillSize(c *ui.Context) float32 { return kit.WorkspaceControlSize(c, composerPillButton) }

// renderComposerPillVoice takes the pill over while the user speaks.
func (a *Controller) renderComposerPillVoice(c *ui.Context, fc *composerRenderCtx) bool {
	size := composerPillSize(c)
	switch {
	case a.Host.Voice().IsDictating(fc.Blk.ID):
		a.Host.Voice().RenderMobileDictationToolbar(c, voiceui.ToolbarArgs{
			Theme: fc.T, Palette: fc.P, Surf: fc.Surf, Tones: fc.Tones, Tx: fc.Tx, BlockID: fc.Blk.ID, BarHeight: size, DisableMotion: fc.DisableMotion,
		})
	case a.Host.Voice().VoiceIsRecording(fc.Blk.ID):
		ui.Row(c).Grow(1).MinWidth(0).Height(size).Padding(0, 6).Gap(6).AlignItems(ui.Center).Children(func() {
			a.renderAgentVoiceRecordingBar(c, AgentComposerDeckArgs{P: fc.P, Surf: fc.Surf, Tones: fc.Tones, Tx: fc.Tx, Blk: fc.Blk, barHeight: size, DisableMotion: fc.DisableMotion})
		})
	default:
		return false
	}
	return true
}

// renderComposerPillAction draws the button at the end of the pill.
func (a *Controller) renderComposerPillAction(c *ui.Context, fc *composerRenderCtx, popupOpen bool) {
	size := composerPillSize(c)
	writes := agentHasSendableContent(fc.Pv) && !fc.Pv.Creating.CreatingSession
	if fc.Running {
		if writes {
			a.renderComposerPillCircle(c, fc, pillCircle{key: "composer-send-", label: fc.Tx.AgentSend(), icon: kit.AgentSendIcon, fill: fc.P.Accent, tone: fc.P.AccentOnSolid}, func() {
				if !fc.Pv.TransUI.Busy {
					fc.fireWithMode(fc.Pv.Draft, true)
				}
			})
			return
		}
		a.renderComposerPillCircle(c, fc, pillCircle{key: "composer-stop-", label: fc.Tx.AgentStop(), icon: kit.AgentStopIcon, fill: fc.P.Text.Alpha(.09), tone: fc.P.Text}, func() {
			a.AgentRequestStopTurn(fc.Blk.SessionID)
		})
		return
	}
	// Writing anything else replaces the suggestion, so it needs no button to
	// put it away.
	if fc.offeredSuggestion != "" && !popupOpen {
		a.renderComposerSuggestionAccept(c, fc, composerSuggestionChipHeight(c, size), size)
	}
	// A turn that failed has its own Retry in the chat.
	if speaks := voice.Supported() || a.Host.Voice().DictationSupported(); speaks && !writes {
		a.renderComposerMic(c, fc, size)
		return
	}
	a.renderComposerPrimaryAction(c, fc, size, false, popupOpen)
}

// pillCircle is a round button at the end of the pill.
type pillCircle struct {
	key, label string
	icon       kit.IconRef
	fill, tone ui.Color
}

func (a *Controller) renderComposerPillCircle(c *ui.Context, fc *composerRenderCtx, b pillCircle, run func()) {
	size := composerPillSize(c)
	btn := ui.ButtonBase(c.Key(b.key+fc.Blk.ID)).Size(size, size).Radius(size / 2).Center().Shrink(0).Label(b.label).Tooltip(b.label).KeepFocus()
	fill := b.fill
	switch {
	case btn.Pressed():
		fill = fill.Mix(fc.P.Text, .16)
	case kit.TouchHover(c, btn):
		fill = fill.Mix(fc.P.Text, .08)
	}
	kit.FadeIn(c, btn, fc.DisableMotion)
	kit.ApplyTouchPressScale(c, btn, .94, fc.DisableMotion)
	btn.Children(func() {
		side := min(size, 36)
		ui.Box(c).Size(side, side).Radius(side / 2).Center().Background(fill).Children(func() { b.icon.StandardView(c, b.tone) })
	})
	kit.BindTouchClick(c, btn, func() {
		a.Host.TouchHapticMedium(c)
		run()
	})
}

func (a *Controller) renderComposerMic(c *ui.Context, fc *composerRenderCtx, size float32) {
	label := fc.Tx.AgentVoiceRecord()
	if !a.Host.IsDesktopPlatform() {
		label = a.Host.Voice().MobileVoiceLabel(fc.Tx)
	}
	btn := ui.ButtonBase(c.Key("voice-btn-"+fc.Blk.ID)).Size(size, size).Radius(size / 2).Center().Shrink(0).Label(label).Tooltip(label)
	if btn.Pressed() {
		btn.Background(fc.P.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(fc.Surf.RowHover)
	}
	kit.ApplyHoverColorTransition(c, btn)
	kit.ApplyTouchPressScale(c, btn, 0.92, fc.DisableMotion)
	btn.Children(func() { kit.MicIcon.StandardView(c, fc.Tones.Secondary) })
	kit.BindTouchClick(c, btn, func() {
		if a.Host.IsDesktopPlatform() {
			a.Host.Voice().ToggleVoiceRecord(fc.Blk.ID)
			return
		}
		a.Host.TouchHapticSelection(c)
		a.Host.Voice().ToggleMobileVoice(fc.Blk.ID)
	})
}
