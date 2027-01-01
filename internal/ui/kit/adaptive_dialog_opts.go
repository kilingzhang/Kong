package kit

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
