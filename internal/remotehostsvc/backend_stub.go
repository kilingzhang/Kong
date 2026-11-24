//go:build !darwin || ios || android

package remotehostsvc

import "kong/internal/kongd"

func New() (kongd.RemoteHostBackend, error) {
	return nil, kongd.RemoteHostAPIError(kongd.ErrCodeRemoteHostUnsupported, "Remote host requires macOS.")
}
