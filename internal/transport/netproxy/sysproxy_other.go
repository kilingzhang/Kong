//go:build (!darwin || ios) && !windows

package netproxy

func discoverSystemProxy() systemProxySnapshot {
	return systemProxySnapshot{}
}
