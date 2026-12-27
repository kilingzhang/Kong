package media

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// EditTarget identifies the composer image attachment or feedback screenshot being edited.
type EditTarget struct {
	BlockID       string
	MediaIdx      int
	ServerID      string
	Media         agentproto.MediaInput
	FeedbackAttID string
}

// ImagePreviewOpenOpts configures opening the workspace image lightbox.
type ImagePreviewOpenOpts struct {
	Label   string
	Src     ui.ImageSource
	Width   int
	Height  int
	Size    int64
	GIFData []byte
	// LoadFullRes supplies a preview-owned original after showing Src.
	// It must not return a shared cached image. A nil source keeps Src.
	LoadFullRes      func(context.Context) (src ui.ImageSource, size int64, gifData []byte)
	EditTarget       *EditTarget
	InSettingsWindow bool
	// File is the picture itself, for the user to save.
	File kit.FileToSave
	// Gallery, if set, is the pictures shown together with this one.
	Gallery *ImageGallery
}

// VideoPreviewOpenOpts configures opening the workspace video lightbox/fullscreen overlay.
type VideoPreviewOpenOpts struct {
	Title          string
	Path           string
	ModTime        time.Time
	Size           int64
	BlockID        string
	BaseDir        string
	Borrowed       *ui.VideoPlayer
	FromInline     bool
	BorrowedReturn func(muted, loop bool)
	// WaitDetail is what to say beside a wait for the video, nil for nothing.
	WaitDetail func(tx locales.Messages) string
	// Loaded is which parts of the video are on this device, nil where that is
	// not worth telling.
	Loaded func() []kit.LoadedPart
}

// Host supplies localization, viewport metrics, storage access, and external actions to Controller.
type Host interface {
	Tx(c *ui.Context) locales.Messages
	MonoFontFamily() string
	Viewport(c *ui.Context) kit.ViewportProfile
	IsDesktopPlatform() bool
	IsMainWindowLive() bool
	IsSettingsWindowLive() bool
	TouchControlSize(c *ui.Context, base float32) float32
	UseTouchUI(c *ui.Context) bool
	MotionDisabled(c *ui.Context) bool
	MotionMode() kit.MotionMode
	GestureSheetAnim(c *ui.Context) ui.Animation
	TouchHapticSelection(c *ui.Context)
	TouchHapticLight(c *ui.Context)
	IsRuntimeReady() bool
	InvalidateAllWindows()
	ReadEditorSourceBytes(serverID string, m agentproto.MediaInput) ([]byte, string, error)
	BlockWorkspaceServerID(blockID string) string
	VoiceOwnerKey(blockID string) string
	SavePastedBytes(ownerKey, prefix, ext string, data []byte) (string, error)
	ReplaceComposerImage(target EditTarget, savedPath string, pngBytes []byte, previewBmp *ui.Bitmap, outW, outH int)
	LookupFeedbackAttachment(attID string) (name string, data []byte, isImage bool, inSettings bool, ok bool)
	ReplaceFeedbackAttachment(attID string, pngBytes []byte, previewBmp *ui.Bitmap) bool
	StopAudioPlayback()
	PauseInlineMarkdownVideo()
	PauseExplorerVideoPreviews()
	SyncInlineVideoState(muted, loop bool)
	OpenFilePreviewInSplit(blockID, baseDir, path string)
	// FileSaveItems are the ways to save a file to the device in hand.
	FileSaveItems(f kit.FileToSave) []kit.ActionSheetItem
	// AttachContextMenu opens items on a right click or a long press of el.
	AttachContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items func() []kit.ActionSheetItem)
	// AttachMenuButton opens items on a press of btn.
	AttachMenuButton(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, items func() []kit.ActionSheetItem)
}

func colorLabel(tx locales.Messages, idx int) string {
	switch idx {
	case 0:
		return tx.AgentImageEditorColorRed()
	case 1:
		return tx.AgentImageEditorColorYellow()
	case 2:
		return tx.AgentImageEditorColorGreen()
	case 3:
		return tx.AgentImageEditorColorBlue()
	case 4:
		return tx.AgentImageEditorColorPurple()
	case 5:
		return tx.AgentImageEditorColorWhite()
	case 6:
		return tx.AgentImageEditorColorBlack()
	default:
		return tx.AgentImageEditorColorRed()
	}
}
