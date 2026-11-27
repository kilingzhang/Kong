//go:build !darwin && !windows && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/resourcediag"
)

func (s *Server) signalResourceProcesses(context.Context, string, []resourcediag.Identity, bool) error {
	return errors.New("native resource protection requires macOS")
}
