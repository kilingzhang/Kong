// Package screenwatch remembers what the user does on a Mac, for their Bot: it
// follows which app is in front, saves a picture when the screen changed, and
// reads the words on it. It hands over a span, the time from when the user came
// until they went idle, once it ended. After Alma's activity recorder
// (server-go/internal/activity/recorder).
//
// It counts key presses and clicks and never learns which keys they were.
package screenwatch

import "context"

// Front is what is in front on the screen, and how the user goes about it.
type Front struct {
	App      string
	BundleID string
	Title    string // of the window
	URL      string // of the page, in a browser
	// Idle is how many seconds ago the user last did something.
	Idle float64
	// Clicks and Keys count up as long as the Mac runs.
	Clicks int
	Keys   int
	Locked bool
	// Battery and Slow say that the Mac runs on its battery, and that it saves
	// power or is hot.
	Battery bool
	Slow    bool
}

// Service sees the screen of the Mac.
//
//mygo:native
type Service interface {
	// Front says what is in front. The title and the address cost more, so
	// they are looked up only when asked for.
	Front(ctx context.Context, words bool) (Front, error)
	// Small is a picture of the screen with the front window, 160 by 90, a byte
	// of gray for each pixel.
	Small(ctx context.Context) ([]byte, error)
	// Picture saves that screen as a JPEG, its longer side edge at most.
	Picture(ctx context.Context, path string, edge int, quality float64) error
	// Read returns the words in a picture, a line each.
	Read(ctx context.Context, path string, languages []string) (string, error)
}
