package media

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/imageeditor"
)

// Controller owns the workspace image preview lightbox, annotated image editor, and video lightbox overlays.
type Controller struct {
	host         Host
	ImagePreview ImagePreviewState
	Editor       EditorState
	VideoPreview VideoPreviewState
}

// New constructs a media overlay Controller bound to host.
func New(host Host) *Controller {
	return &Controller{
		host: host,
		Editor: EditorState{
			Crop: imageeditor.FullNormRect(),
			TextEdit: TextEditState{
				selectedTextIdx: -1,
				editingTextIdx:  -1,
			},
		},
	}
}

func (c *Controller) invalidateAll() {
	if c != nil && c.host != nil {
		c.host.InvalidateAllWindows()
	}
}

// HasOpenModal reports whether either the image preview lightbox or image editor modal is open.
func (c *Controller) HasOpenModal() bool {
	if c == nil {
		return false
	}
	return c.ImagePreview.Open || c.Editor.Open
}

// IsVideoPlayerInLightbox reports whether player is actively displayed inside the video lightbox.
func (c *Controller) IsVideoPlayerInLightbox(player *ui.VideoPlayer) bool {
	if c == nil || player == nil {
		return false
	}
	return c.VideoPreview.Open && c.VideoPreview.Player == player
}

// DetachInlineVideoIfBorrowed closes the video lightbox cleanly when an inline video player is closing.
func (c *Controller) DetachInlineVideoIfBorrowed(player *ui.VideoPlayer) {
	if c == nil || player == nil {
		return
	}
	if c.VideoPreview.Open && c.VideoPreview.BorrowedInline && c.VideoPreview.Player == player {
		c.VideoPreview.BorrowedInline = false
		c.CloseVideoPreview()
	}
}

// SwapBorrowedPlayer has the lightbox go on with player where it shows old,
// another version of the same video.
func (c *Controller) SwapBorrowedPlayer(old, player *ui.VideoPlayer) {
	if c.IsVideoPlayerInLightbox(old) {
		c.VideoPreview.Player = player
	}
}

// ReleaseBorrowedExplorerPlayer detaches a player borrowed from Explorer before Explorer disposes it.
func (c *Controller) ReleaseBorrowedExplorerPlayer(player *ui.VideoPlayer) {
	if c == nil || player == nil {
		return
	}
	vp := &c.VideoPreview
	if vp.Open && vp.Player == player && vp.BorrowedReturn != nil {
		vp.BorrowedReturn = nil
		vp.Player = nil
		c.CloseVideoPreview()
	}
}
