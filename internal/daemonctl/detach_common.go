//go:build !ios && !android

package daemonctl

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
)

func detachSpawn(job LaunchdJob) error {
	if len(job.ProgramArguments) == 0 {
		return fmt.Errorf("missing server executable")
	}
	if job.StandardOutPath != "" {
		if err := os.MkdirAll(filepath.Dir(job.StandardOutPath), 0700); err != nil {
			return err
		}
	}
	var outFile *os.File
	if job.StandardOutPath != "" {
		f, err := os.OpenFile(job.StandardOutPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		outFile = f
		defer outFile.Close()
	}

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer devNull.Close()

	cmd := exec.Command(job.ProgramArguments[0], job.ProgramArguments[1:]...)
	cmd.Dir = job.WorkingDirectory
	cmd.Stdin = devNull
	if outFile != nil {
		cmd.Stdout = outFile
		cmd.Stderr = outFile
	}
	env := os.Environ()
	if len(job.EnvironmentVariables) > 0 {
		keys := make([]string, 0, len(job.EnvironmentVariables))
		for k := range job.EnvironmentVariables {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env = append(env, k+"="+job.EnvironmentVariables[k])
		}
	}
	cmd.Env = env
	configureDetachedCmd(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return cmd.Process.Release()
	}
	// Reap exited Unix daemons when spawned from a long-lived parent process so
	// terminated children never linger as zombies.
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}
