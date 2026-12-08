package meshconn

import (
	"os"
	"path/filepath"
	"strings"
)

// IsTestBinary reports whether the running program is a Go test binary.
func IsTestBinary() bool {
	return len(os.Args) > 0 && strings.HasSuffix(filepath.Base(os.Args[0]), ".test")
}
