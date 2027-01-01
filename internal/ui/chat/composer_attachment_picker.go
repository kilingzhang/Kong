package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/voice"
	"kong/internal/ui/kit"
)

func (a *Controller) BindMobileAttachmentPickerSheet(p kit.Palette, btn ui.Element, blockID string) {
	a.Host.AttachAdaptiveMenuButtonLazy(p, btn, "attach-picker-sheet-"+blockID, a.Host.Tx().AgentAttachFiles(), func() []kit.ActionSheetItem { return a.attachItems(blockID) })
}

// attachItems are the ways to attach something to a message on a phone.
func (a *Controller) attachItems(blockID string) []kit.ActionSheetItem {
	tx := a.Host.Tx()
	photoIcon, cameraIcon, fileIcon := kit.FileImageIcon, kit.RDCameraIcon, kit.FileDocIcon
	items := []kit.ActionSheetItem{{
		Label: tx.AgentAttachPhotos(), Icon: &photoIcon,
		Run: func() { a.Host.AgentPickImages(blockID, false) },
	}}
	if !kit.PlatformDesktop {
		items = append(items, kit.ActionSheetItem{
			Label: tx.AgentAttachTakePhoto(), Icon: &cameraIcon,
			Run: func() { a.Host.AgentPickImages(blockID, true) },
		})
	}
	items = append(items, kit.ActionSheetItem{
		Label: tx.AgentAttachChooseFiles(), Icon: &fileIcon,
		Run: func() { a.AgentOpenAttachmentPicker(blockID) },
	})
	if voice.Supported() {
		voiceIcon := kit.AudioWaveIcon
		items = append(items, kit.ActionSheetItem{
			Label: tx.AgentVoiceAudioNote(), Subtitle: tx.AgentVoiceAudioNoteSubtitle(), Icon: &voiceIcon,
			Run: func() { a.Host.Voice().ToggleVoiceRecord(blockID) },
		})
	}
	return items
}
