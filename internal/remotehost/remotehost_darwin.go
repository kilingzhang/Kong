//go:build darwin && !ios && !android

package remotehost

func New() (Service, error) { return NewService() }
