//go:build !darwin && !windows

package remoteview

import "errors"

// New returns ErrUnsupported on platforms without a native video decoder.
func New() (Service, error) { return nil, errors.ErrUnsupported }

func supportsHEVC() bool { return false }
