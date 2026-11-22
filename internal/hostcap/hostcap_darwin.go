//go:build darwin && !ios && !android

package hostcap

func New() (Service, error) { return NewService() }
