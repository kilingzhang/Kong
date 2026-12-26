//go:build !darwin && !windows && !ios && !android

package wsfs

import (
	"context"
	"os/exec"

	"kong/internal/childproc"
)

func startPlatformSleepInhibit(reason string) func() {
	bin, err := exec.LookPath("systemd-inhibit")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	if reason == "" {
		reason = "Kong remote attached workspace active"
	}
	cmd := childproc.Command(ctx, bin, "--what=idle:sleep", "--who=Kong", "--why="+reason, "sleep", "infinity")
	if err := cmd.Start(); err != nil {
		cancel()
		return nil
	}
	return func() {
		cancel()
		_ = cmd.Wait()
	}
}
