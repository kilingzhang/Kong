//go:build !darwin || ios || android

package hostcapsvc

import "kong/internal/kongd"

func New() (kongd.HostCapBackend, error) {
	return nil, kongd.HostCapAPIError(kongd.ErrCodeHostCapUnsupported, "Host capabilities require macOS.")
}
