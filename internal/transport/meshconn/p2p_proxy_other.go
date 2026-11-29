//go:build !darwin || ios

package meshconn

func discoverSystemIrohProxies() []string {
	return nil
}
