//go:build windows

package meshconn

import "golang.org/x/sys/windows/registry"

const windowsInternetSettingsRegPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// discoverSystemIrohProxies reads Windows Internet Settings proxy configuration
// so GUI launches without HTTP_PROXY env vars can race direct vs local proxy.
func discoverSystemIrohProxies() []string {
	k, err := registry.OpenKey(registry.CURRENT_USER, windowsInternetSettingsRegPath, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled != 1 {
		return nil
	}
	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return nil
	}
	return parseWindowsProxyServer(server)
}
