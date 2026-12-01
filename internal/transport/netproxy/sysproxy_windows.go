//go:build windows

package netproxy

import "golang.org/x/sys/windows/registry"

const windowsInternetSettingsRegPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

func discoverSystemProxy() systemProxySnapshot {
	k, err := registry.OpenKey(registry.CURRENT_USER, windowsInternetSettingsRegPath, registry.QUERY_VALUE)
	if err != nil {
		return systemProxySnapshot{}
	}
	defer k.Close()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled != 1 {
		return systemProxySnapshot{}
	}
	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return systemProxySnapshot{}
	}
	override, _, _ := k.GetStringValue("ProxyOverride")
	return parseWindowsProxySettings(server, override)
}
