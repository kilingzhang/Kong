//go:build darwin && !ios

package netproxy

import (
	"context"
	"os/exec"
	"time"
)

func discoverSystemProxy() systemProxySnapshot {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil || len(out) == 0 {
		return systemProxySnapshot{}
	}
	return parseMacOSScutilProxyOutput(string(out))
}
