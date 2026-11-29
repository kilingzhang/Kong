package kit

import "github.com/egoist/mygo/ui"

// AdaptiveDialogPanelOpts configures adaptive confirmation dialogs and sheets.
type AdaptiveDialogPanelOpts struct {
	Sheet         bool
	BorderColor   ui.Color
	DesktopRadius float32
	TopPad        float32
	HorizPad      float32
	BottomPad     float32
}

// AdaptiveSheetGestureOpts binds swipe-to-dismiss gestures on adaptive sheets.
type AdaptiveSheetGestureOpts struct {
	Key         string
	Sheet       bool
	Open        *bool
	OnDismiss   func()
	BaseAlpha   float32
	BorderColor ui.Color
}
