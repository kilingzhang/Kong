//go:build !darwin || ios || android

package remotehost

import "errors"

func New() (Service, error) { return nil, errors.ErrUnsupported }
