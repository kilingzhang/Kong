//go:build !darwin || ios

package kongrpc

func discoverSystemIrohProxies() []string {
	return nil
}
