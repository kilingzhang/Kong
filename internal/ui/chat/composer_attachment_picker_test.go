package chat

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type attachmentPickerTestHost struct {
	Host
	items       []kit.ActionSheetItem
	pickedBlock string
	camera      bool
}

func (*attachmentPickerTestHost) Tx() locales.Messages { return locales.In("en") }
func (h *attachmentPickerTestHost) AgentPickImages(blockID string, camera bool) {
	h.pickedBlock, h.camera = blockID, camera
}
func (h *attachmentPickerTestHost) AttachAdaptiveMenuButtonLazy(_ kit.Palette, _ ui.Element, _, _ string, items func() []kit.ActionSheetItem) {
	h.items = items()
}

func TestAttachmentSheetRoutesPhotosAndRetainsNativeCapabilities(t *testing.T) {
	host := &attachmentPickerTestHost{}
	controller := &Controller{Host: host}
	ui.NewTester(func() {
		button := ui.Button("Attach")
		controller.BindMobileAttachmentPickerSheet(kit.Colors(false), button, "target-pane")
	}, 390, 844)
	tx := host.Tx()
	photos, files, camera := false, false, false
	for _, item := range host.items {
		switch item.Label {
		case tx.AgentAttachPhotos():
			photos = true
			item.Run()
		case tx.AgentAttachChooseFiles():
			files = item.Run != nil
		case tx.AgentAttachTakePhoto():
			camera = true
		}
	}
	if !photos || !files || camera == kit.PlatformDesktop {
		t.Fatalf("wrong available actions: photos=%v files=%v camera=%v desktop=%v", photos, files, camera, kit.PlatformDesktop)
	}
	if host.pickedBlock != "target-pane" || host.camera {
		t.Fatalf("photo action lost its pane or requested mobile capture: %+v", host)
	}
}
