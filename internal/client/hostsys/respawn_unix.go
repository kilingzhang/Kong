//go:build !windows

package hostsys

import (
	"os/exec"
	"strconv"
	"syscall"
)

// SpawnCreationRespawn waits for waitPID to exit and launches hostBinary detached.
func SpawnCreationRespawn(waitPID int, hostBinary string, args, env []string) error {
	shArgs := make([]string, 0, 4+len(args))
	shArgs = append(shArgs,
		"-c",
		`while kill -0 "$1" 2>/dev/null; do sleep 0.05; done; shift; exec "$@"`,
		"kong-respawn",
		strconv.Itoa(waitPID),
		hostBinary,
	)
	shArgs = append(shArgs, args...)
	cmd := exec.Command("/bin/sh", shArgs...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
