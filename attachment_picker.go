package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (a *app) bindFeedbackAttachmentSheet(c *ui.Context, p kit.Palette, btn ui.Element) {
	tx := a.msg()
	photoIcon, cameraIcon, fileIcon := kit.FileImageIcon, kit.RDCameraIcon, kit.FileDocIcon
	items := []kit.ActionSheetItem{{
		Label: tx.AgentAttachPhotos(), Icon: &photoIcon,
		Run: func() { a.feedbackPickImages(false) },
	}}
	if !kit.PlatformDesktop {
		items = append(items, kit.ActionSheetItem{
			Label: tx.AgentAttachTakePhoto(), Icon: &cameraIcon,
			Run: func() { a.feedbackPickImages(true) },
		})
	}
	items = append(items, kit.ActionSheetItem{
		Label: tx.AgentAttachChooseFiles(), Icon: &fileIcon,
		Run: func() { a.shell().OpenFeedbackFilePicker() },
	})
	a.wsCtrl().AttachAdaptiveMenuButton(c, p, btn, "feedback-attach-picker-sheet", tx.FeedbackAddAttachmentsAction(), items)
}
