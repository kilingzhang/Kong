package kongd

import "testing"

// testPipe is a folder: Windows has no pipes among its files.
func testPipe(t *testing.T) string { return t.TempDir() }
