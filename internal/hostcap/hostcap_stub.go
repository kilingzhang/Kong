//go:build !darwin || ios || android

package hostcap

import "errors"

func New() (Service, error) { return nil, errors.ErrUnsupported }
