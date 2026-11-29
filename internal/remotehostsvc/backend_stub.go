//go:build (!darwin && !windows) || ios || android

package remotehostsvc

import (
	"kong/internal/kongproto"
)

func New() (kongproto.RemoteHostBackend, error) {
	return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Remote host requires macOS or Windows.")
}
