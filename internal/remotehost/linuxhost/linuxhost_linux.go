//go:build linux && !android

package linuxhost

func New() (Service, error) { return NewService() }
