package pathfmt

import (
	"os"
	"path/filepath"
)

// ArtideckWorkspaceDotDir identifies the workspace files used by Artideck.
// Artideck moves existing .ryugi files when it opens a project. Until then,
// reads use the old directory if the new one is absent.
func ArtideckWorkspaceDotDir(workspace string) string {
	const current, previous = ".artideck", ".ryugi"
	if workspace != "" {
		if _, err := os.Lstat(filepath.Join(workspace, current)); os.IsNotExist(err) {
			if info, err := os.Stat(filepath.Join(workspace, previous)); err == nil && info.IsDir() {
				return previous
			}
		}
	}
	return current
}
