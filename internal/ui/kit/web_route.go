package kit

import "github.com/egoist/mygo"

// WebRoute is one web view's use of the route to another computer, through
// which pages of its sessions load.
type WebRoute interface {
	// WhenReady runs fn on the UI thread once web views can be made to load
	// through the route, with the options to make them with, or once the route
	// failed.
	WhenReady(fn func(mygo.PageOptions, error))
	// Attach keeps view's rules current until Release.
	Attach(view *mygo.WebView)
	Release()
}
