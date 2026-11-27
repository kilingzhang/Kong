//go:build darwin && !ios && !android

package remotehostsvc

import "kong/internal/remotehost"

func newPlatformService() (remotehost.Service, error) {
	return remotehost.New()
}
