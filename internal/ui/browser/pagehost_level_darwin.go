//go:build darwin && !ios

package browser

import "github.com/ebitengine/purego/objc"

const (
	// nsStatusWindowLevel sits just above the menu bar, which macOS draws on
	// every display, so the page covers the whole display the device streams.
	nsStatusWindowLevel = 25

	nsCollectionCanJoinAllSpaces    = 1 << 0
	nsCollectionStationary          = 1 << 4
	nsCollectionIgnoresCycle        = 1 << 6
	nsCollectionFullScreenAuxiliary = 1 << 8
	pageWindowCollectionBehavior    = nsCollectionCanJoinAllSpaces | nsCollectionStationary | nsCollectionIgnoresCycle | nsCollectionFullScreenAuxiliary
)

// raisePageWindow lifts a hosted page's NSWindow over the menu bar and keeps
// it out of Mission Control, window cycling and the Window menu. Main thread.
func raisePageWindow(handle uintptr) {
	if handle == 0 {
		return
	}
	win := objc.ID(handle)
	// MyGo hides the title bar but retains the titled style, which AppKit
	// constrains to the work area. Use a borderless, nonactivating panel.
	const nonactivatingPanel = 1 << 7
	win.Send(objc.RegisterName("setStyleMask:"), uintptr(nonactivatingPanel))
	win.Send(objc.RegisterName("setLevel:"), uintptr(nsStatusWindowLevel))
	win.Send(objc.RegisterName("setCollectionBehavior:"), uintptr(pageWindowCollectionBehavior))
	win.Send(objc.RegisterName("setExcludedFromWindowsMenu:"), true)
}
