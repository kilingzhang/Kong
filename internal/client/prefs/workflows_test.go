package prefs

import "testing"

// Whether a chat stands beside the canvas is remembered on this device, and is
// not a setting that a reset brings back.
func TestAShutWorkflowChatStaysOnTheDevice(t *testing.T) {
	p := Default()
	p.Workflows.TalkShut = true
	if DifferFromDefaults(p) {
		t.Fatal("a chat that was shut counts as a changed setting")
	}
	back := Default()
	ApplyDevicePreferences(&back, DevicePreferencesFrom(p))
	if !back.Workflows.TalkShut {
		t.Fatal("the device forgot that the chat was shut")
	}
}
