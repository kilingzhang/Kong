//go:build windows

package kongd

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/windows"
	"kong/internal/resourcediag"
)

const winProcessStillActive = 259

func (s *Server) signalResourceProcesses(ctx context.Context, sessionID string, owned []resourcediag.Identity, _ bool) error {
	var errs []error
	for _, expected := range owned {
		if err := ctx.Err(); err != nil {
			return err
		}
		if expected.PID <= 1 || expected.PID == os.Getpid() || expected.Started <= 0 {
			return errors.New("refused unsafe process identity")
		}
		err := s.resources.WithOwnedIdentity(sessionID, expected, func() error {
			return terminateWindowsProcess(expected)
		})
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func terminateWindowsProcess(expected resourcediag.Identity) error {
	h, err := windows.OpenProcess(
		windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION,
		false,
		uint32(expected.PID),
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err == nil && exitCode != winProcessStillActive {
		return nil
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return err
	}
	if creation.Nanoseconds()/1000 != expected.Started {
		return nil
	}
	if err := windows.TerminateProcess(h, 1); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			if eErr := windows.GetExitCodeProcess(h, &exitCode); eErr == nil && exitCode != winProcessStillActive {
				return nil
			}
		}
		return err
	}
	return nil
}
