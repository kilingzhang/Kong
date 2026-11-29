//go:build (!darwin || ios) && !windows

package meshconn

func discoverSystemIrohProxies() []string {
	return nil
}
