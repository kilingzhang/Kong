//go:build !windows && !ios && !android

package kongd

import (
	"os"
	"path/filepath"
)

// desktopDir is the folder that shows on the user's desktop.
func desktopDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Desktop"), nil
}
