//go:build !ios && !android

package daemonctl

import (
	"os"
	"testing"
)

// A test binary built under any other name (go test -c -o kongd.race) still
// has to stay away from the user's real devices, server and iCloud.
func TestATestProgramIsKnownByAnyName(t *testing.T) {
	name := os.Args[0]
	t.Cleanup(func() { os.Args[0] = name })
	os.Args[0] = "/tmp/kongd.race"
	if !IsTestProcess() {
		t.Fatal("a renamed test program passes for the real Kong")
	}
}
