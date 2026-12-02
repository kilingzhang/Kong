//go:build !linux || android

package linuxhost

import "errors"

func New() (Service, error) { return nil, errors.ErrUnsupported }
