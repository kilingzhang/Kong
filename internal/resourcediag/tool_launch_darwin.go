//go:build darwin && !ios

package resourcediag

import (
	"encoding/json"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func execLimitedTool(args []string, limits ToolLimits, report *os.File) error {
	address, err := installToolLimit("address space", unix.RLIMIT_AS, limits.AddressSpaceBytes)
	if err != nil {
		return err
	}
	cpu, err := installToolLimit("CPU time", unix.RLIMIT_CPU, limits.CPUSeconds)
	if err != nil {
		return err
	}
	reported := false
	if report != nil {
		if _, err := unix.FcntlInt(report.Fd(), unix.F_SETFD, unix.FD_CLOEXEC); err == nil {
			reported = json.NewEncoder(report).Encode(InstalledToolLimits{AddressSpaceBytes: address, CPUSeconds: cpu}) == nil
		} else {
			_ = report.Close()
		}
	}
	err = unix.Exec(args[0], args, os.Environ())
	if reported {
		// Invalidate the acknowledgement when the executable never started.
		_, _ = report.Write([]byte{0})
	}
	return fmt.Errorf("exec %q: %w", args[0], err)
}

func installToolLimit(label string, resource int, limit uint64) (*ToolLimitPair, error) {
	if limit == 0 {
		return nil, nil
	}
	var inherited unix.Rlimit
	if err := unix.Getrlimit(resource, &inherited); err != nil {
		return nil, fmt.Errorf("read inherited %s limit: %w", label, err)
	}
	want := unix.Rlimit{Cur: min(inherited.Cur, limit), Max: min(inherited.Max, limit)}
	if err := unix.Setrlimit(resource, &want); err != nil {
		return nil, fmt.Errorf("set %s limit to %d: %w", label, limit, err)
	}
	var got unix.Rlimit
	if err := unix.Getrlimit(resource, &got); err != nil {
		return nil, fmt.Errorf("verify %s limit: %w", label, err)
	}
	if got != want {
		return nil, fmt.Errorf("verify %s limit: got %d/%d, expected %d/%d", label, got.Cur, got.Max, want.Cur, want.Max)
	}
	return &ToolLimitPair{Soft: got.Cur, Hard: got.Max}, nil
}
