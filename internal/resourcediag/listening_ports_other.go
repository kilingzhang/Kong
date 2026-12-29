//go:build !windows && !ios && !android

package resourcediag

import "context"

func discoverWindowsListeningPorts(context.Context, bool) ([]ListeningPort, bool) { return nil, false }
