//go:build !ios && !android

package main

import "github.com/egoist/mygo"

func desktopAttachmentImageOptions(parent *mygo.Window, title string) mygo.OpenDialogOptions {
	return mygo.OpenDialogOptions{
		Parent: parent, Title: title, Multiple: true,
		Filters: []mygo.FileFilter{{Name: title, Extensions: []string{
			"png", "jpg", "jpeg", "gif", "webp", "heic", "heif", "avif", "bmp", "tif", "tiff",
			"mov", "mp4", "m4v", "webm", "mkv", "avi",
		}}},
	}
}

func (a *app) pickDesktopAttachmentImages(parent *mygo.Window, title string, receive func([]string)) {
	options := desktopAttachmentImageOptions(parent, title)
	go func() {
		paths, err := mygo.Dialog.Open(options)
		a.agentRunOnMain(func() {
			if err != nil {
				a.shell().ActionBlockedToast(title, err.Error())
			} else if len(paths) > 0 {
				receive(paths)
			}
		})
	}()
}

func (a *app) agentPickImages(blockID string, _ bool) {
	a.pickDesktopAttachmentImages(a.win, a.msg().AgentAttachPhotos(), func(paths []string) {
		a.chatCtrl().AgentAttachFiles(blockID, paths...)
	})
}

func (a *app) feedbackPickImages(_ bool) {
	parent := a.win
	if a.shell().Feedback.OpenInSettings && a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
		parent = a.winLifecycle.settingsWin
	}
	a.pickDesktopAttachmentImages(parent, a.msg().AgentAttachPhotos(), func(paths []string) {
		a.shell().AddFeedbackAttachments(paths...)
	})
}

// pickPhotos asks for photos and videos on this computer.
func (a *app) pickPhotos(what string, receive func([]string)) {
	a.pickDesktopAttachmentImages(a.win, what, receive)
}

// pickBotPicture asks for one picture from this computer.
func (a *app) pickBotPicture(onPick func(data []byte)) {
	title := a.msg().BotsPictureUpload()
	options := mygo.OpenDialogOptions{
		Parent: a.win, Title: title,
		Filters: []mygo.FileFilter{{Name: title, Extensions: []string{"png", "jpg", "jpeg"}}},
	}
	go func() {
		paths, err := mygo.Dialog.Open(options)
		a.usePickedPicture(paths, err, onPick)
	}()
}
