package openapp

// IconKind identifies which icon should be rendered for an external app option.
type IconKind string

const (
	IconFinder      IconKind = "finder"
	IconCursor      IconKind = "cursor"
	IconAntigravity IconKind = "antigravity"
	IconTerminal    IconKind = "terminal"
	IconEditor      IconKind = "editor"
)

// Option describes one discovered external application for opening project folders.
type Option struct {
	ID       string
	Name     string
	AppPath  string
	IconKind IconKind
}

// Installed returns the list of installed external applications on the current host.
func Installed() []Option {
	return installed()
}

// OpenPath opens dirPath in the external application identified by appID.
func OpenPath(appID, dirPath string) error {
	return openPath(appID, dirPath)
}
