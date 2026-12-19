//go:build ios || android

package devices

// detectProxyApp returns "": a phone cannot list the apps running on it.
func detectProxyApp() string { return "" }
