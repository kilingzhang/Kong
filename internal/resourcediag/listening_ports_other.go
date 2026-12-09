//go:build !windows && !ios && !android

package resourcediag

import "context"

func discoverWindowsListeningPorts(context.Context) []ListeningPort { return nil }

func discoverWindowsListeningPortsWithStatus(context.Context, bool) ([]ListeningPort, bool) {
	return nil, false
}
