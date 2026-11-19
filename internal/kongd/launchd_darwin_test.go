//go:build darwin

package kongd

import (
	"fmt"
	"strings"
	"testing"

	"kong/internal/fdlimit"
)

func TestLaunchdPlistKeepsDaemonAliveOnlyWhenRequested(t *testing.T) {
	job := launchdJob{
		Label:            "app.kong.server.test",
		ProgramArguments: []string{"/bin/true"},
		KeepAlive:        true,
	}
	data, err := job.plist()
	if err != nil {
		t.Fatal(err)
	}
	plist := string(data)
	if !strings.Contains(plist, "<key>KeepAlive</key>") {
		t.Fatal("expected KeepAlive in the plist for a self-healing daemon")
	}
	if !strings.Contains(plist, "<key>SuccessfulExit</key>") || !strings.Contains(plist, "<false/>") {
		t.Fatal("expected KeepAlive to restart only after abnormal exits")
	}

	job.KeepAlive = false
	data, err = job.plist()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "KeepAlive") {
		t.Fatal("did not expect KeepAlive for an isolated daemon")
	}
	wantSoft := fmt.Sprintf("<key>NumberOfFiles</key>\n\t\t<integer>%d</integer>", fdlimit.MaxOpenFiles())
	if !strings.Contains(string(data), "<key>SoftResourceLimits</key>") || !strings.Contains(string(data), wantSoft) {
		t.Fatalf("expected SoftResourceLimits NumberOfFiles in launchd plist, got:\n%s", string(data))
	}
	if strings.Contains(string(data), "<key>HardResourceLimits</key>") {
		t.Fatalf("expected HardResourceLimits to stay unset (unlimited), got:\n%s", string(data))
	}
}
