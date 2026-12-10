// Package notices provides macOS notification authorization and sound previews.
package notices

import "context"

// Service exposes system capabilities absent from MyGo public APIs.
//
//mygo:native
type Service interface {
	// Authorization returns the current notification permission without prompting.
	Authorization(ctx context.Context) (string, error)
	// RequestAuthorization asks the system for notification permission. Call it
	// only from an explicit user action.
	RequestAuthorization(ctx context.Context) (string, error)
	// OpenSettings opens the system's notification settings.
	OpenSettings(ctx context.Context) error
	// OpenSystemSettingsPane opens a supported macOS System Settings pane such as
	// "extensions" (File System Extensions) or "local-network".
	OpenSystemSettingsPane(ctx context.Context, pane string) error
	// Play previews a notification sound at the requested normalized volume.
	//mygo:mainthread
	Play(name string, volume float64) error
}
