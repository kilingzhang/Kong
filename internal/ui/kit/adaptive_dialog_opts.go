package kit

import (
	"kong/internal/agentproto"

	"github.com/egoist/mygo/ui"
)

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
	Key              string
	Sheet            bool
	Open             *bool
	OnDismiss        func()
	BaseAlpha        float32
	BorderColor      ui.Color
	DragHeaderHeight float32
	TrackUnderlay    bool
}

// ActionSheetItem describes one action or separator in an adaptive menu or sheet.
type ActionSheetItem struct {
	Label       string
	Subtitle    string
	Icon        *IconRef
	Destructive bool
	Disabled    bool
	Checked     bool
	Separator   bool
	Run         func()
	// Quick puts the item among the big buttons under the list of the phone's
	// sheet, where the thumb is, in this order from 1. Short is its word there.
	Quick int
	Short string
	// Reactions, when set, is a row of emoji to pick from in place of the item.
	Reactions *ReactionPicker
}

// MobileSwipeRowSpec configures a touch-swipeable session row.
type MobileSwipeRowSpec struct {
	RowKey          string
	Sess            agentproto.Session
	TurnRunning     bool
	ScrollGateReady bool
	ScrollGate      bool
	SessRowH        float32
	SessRadius      float32
	ActionLabel     string
	ActionIcon      IconRef
}
