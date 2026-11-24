//go:build darwin && !ios

package kongd

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
	"kong/internal/resourcediag"
)

func (s *Server) signalResourceProcesses(ctx context.Context, sessionID string, owned []resourcediag.Identity, force bool) error {
	sig := unix.SIGTERM
	if force {
		sig = unix.SIGKILL
	}
	var errs []error
	for _, expected := range owned {
		if err := ctx.Err(); err != nil {
			return err
		}
		if expected.PID <= 1 || expected.PID == os.Getpid() || expected.Started <= 0 {
			return errors.New("refused unsafe process identity")
		}
		err := s.resources.WithOwnedIdentity(sessionID, expected, func() error {
			return unix.Kill(expected.PID, sig)
		})
		if err != nil && !errors.Is(err, unix.ESRCH) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
