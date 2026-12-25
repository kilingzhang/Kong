package prefs

// DefaultKeepGB is the same on phones and computers.
const DefaultKeepGB = 2

// KeepGBChoices are the amounts the settings offer.
var KeepGBChoices = []int{1, 2, 5, 10, 20, 50}

// FilePreferences is what this device does with files of other computers.
type FilePreferences struct {
	// KeepGB is how much of them stays on this device's disk.
	KeepGB int `json:"keepGB"`
}

// Normalize gives a document without a choice the default.
func (f *FilePreferences) Normalize() {
	if f.KeepGB <= 0 {
		f.KeepGB = DefaultKeepGB
	}
	f.KeepGB = min(f.KeepGB, KeepGBChoices[len(KeepGBChoices)-1])
}
