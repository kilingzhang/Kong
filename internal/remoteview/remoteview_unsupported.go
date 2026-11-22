//go:build !darwin

package remoteview

import "errors"

// New returns ErrUnsupported on platforms without an Apple decoder.
func New() (Service, error) { return nil, errors.ErrUnsupported }
