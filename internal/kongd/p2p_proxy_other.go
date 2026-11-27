//go:build (!darwin || ios) && !windows

package kongd

func discoverSystemIrohProxies() []string {
	return nil
}
