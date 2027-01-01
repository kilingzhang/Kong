package kongd

import "golang.org/x/sys/windows"

// desktopDir is the folder that shows on the user's desktop. OneDrive may keep
// it, which moves it out of the home folder.
func desktopDir() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Desktop, windows.KF_FLAG_DEFAULT)
}
