package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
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

// pickFiles asks for any files and hands on what the user chose.
func (a *app) pickFiles(what string, receive func([]string)) {
	parent := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Title: what, Multiple: true})
		a.agentRunOnMain(func() {
			if err != nil {
				a.shell().ActionBlockedToast(what, err.Error())
			} else if len(paths) > 0 {
				receive(paths)
			}
		})
	}()
}

// libraryNames gives pictures the names they have in the phone's library. The
// picker puts a number in front of each, to keep two of one name apart in its
// folder; here each gets a folder of its own instead.
func libraryNames(paths []string) []string {
	out := slices.Clone(paths)
	for i, path := range paths {
		dir, file := filepath.Split(path)
		number, name, _ := strings.Cut(file, "-")
		if _, err := strconv.Atoi(number); err != nil || name == "" {
			continue
		}
		to := filepath.Join(dir, number, name)
		if os.Mkdir(filepath.Dir(to), 0o700) == nil && os.Rename(path, to) == nil {
			out[i] = to
		}
	}
	return out
}

// usePickedPicture hands the first chosen file's bytes to onPick.
func (a *app) usePickedPicture(paths []string, err error, onPick func(data []byte)) {
	if err == nil && len(paths) == 0 {
		return
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(paths[0])
	}
	a.agentRunOnMain(func() {
		if err != nil {
			a.shell().ActionBlockedToast(a.msg().BotsPictureFailed(), err.Error())
			return
		}
		onPick(data)
		a.invalidateAllWindows()
	})
}
