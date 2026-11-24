//go:build !darwin || ios

package kongd

func discoverSystemIrohProxies() []string {
	return nil
}
