package meshconn

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
)

// IsTestBinary reports whether the running program is a Go test binary. The
// test flags count as well as the name: `go test -c -o kongd.race` drops the
// .test suffix, and such a run once joined the user's real tailnet as 18 devices.
func IsTestBinary() bool {
	return flag.Lookup("test.v") != nil || len(os.Args) > 0 && strings.HasSuffix(filepath.Base(os.Args[0]), ".test")
}
