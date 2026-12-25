package prefs

import "testing"

func TestKeptFilesChoiceStaysOnTheDevice(t *testing.T) {
	src := Default()
	if src.Files.KeepGB != DefaultKeepGB || DifferFromDefaults(src) {
		t.Fatalf("a new device keeps %d GB", src.Files.KeepGB)
	}
	src.Files.KeepGB = 10
	dst := Default()
	ApplyDevicePreferences(&dst, DevicePreferencesFrom(src))
	if dst.Files.KeepGB != 10 || !DifferFromDefaults(dst) {
		t.Fatalf("10 GB became %d GB after a restart", dst.Files.KeepGB)
	}
	// A document from before the setting has no choice.
	old := DevicePreferencesFrom(Default())
	old.Files = FilePreferences{}
	ApplyDevicePreferences(&dst, old)
	if dst.Files.KeepGB != DefaultKeepGB {
		t.Fatalf("an older document gives %d GB", dst.Files.KeepGB)
	}
}
