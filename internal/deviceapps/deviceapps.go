// Package deviceapps lets a bot use the user's own apps on the Mac, iPhone,
// or iPad that Kong runs on: Calendar, Contacts, and Reminders on a Mac, and
// Health, Location, Alarms, and Home, which no Mac has, on an iPhone or iPad.
// The system asks the user before the first use of each.
//
// It keeps these permissions itself because MyGo's permissionflow knows
// neither Contacts on the Mac nor Health, Alarms, and Home on the iPhone.
package deviceapps

import (
	"context"
	"io"
)

// Answer is what came of using an app.
type Answer struct {
	// Result is JSON.
	Result string
	// Problem says in English why it did not work. It is empty when it did.
	Problem string
}

// Service uses the device's apps.
//
//mygo:native
type Service interface {
	// Access says for each app this device has whether Kong may use it:
	// "allowed", "ask", or "denied". It never asks the user.
	Access() map[string]string
	// Ask shows the system's question when the user has not answered it, and
	// returns where the app stands then.
	Ask(ctx context.Context, app string) (string, error)
	// OpenSettings opens the place where the user changes the answer.
	//
	//mygo:mainthread
	OpenSettings(app string) error
	// Run uses an app. args is a JSON object.
	Run(ctx context.Context, app, action, args string) (Answer, error)
	// WatchHealth asks iOS to wake the app when the Health app has new data
	// for a day, and calls woke each time it does. The closer stops it. It
	// does nothing where Health is not allowed, and never asks the user.
	WatchHealth(woke func()) io.Closer
	// ReportsData says whether this device reports its own data on its own
	// (Health, Location, Alarms, Home): an iPhone does, as the device the
	// user carries. An iPad keeps its live apps and reports nothing.
	ReportsData() bool
}
