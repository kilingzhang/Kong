//go:build !darwin || ios || android

package remotehostsvc

import "kong/internal/kongrpc"

func New() (kongrpc.RemoteHostBackend, error) {
	return nil, kongrpc.RemoteHostAPIError(kongrpc.ErrCodeRemoteHostUnsupported, "Remote host requires macOS.")
}
