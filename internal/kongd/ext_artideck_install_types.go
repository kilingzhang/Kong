//go:build !ios && !android

package kongd

import "kong/internal/kongrpc"

type artideckRelease struct {
	Version    string
	TarballURL string
	HookURL    string
	HookSHA256 string
}

type artideckRuntimeRelease struct {
	PackageName string
	Version     string
	Integrity   string
	TarballURL  string
}

type pluginArtideckInstallCtx struct {
	automatic        bool
	artideckManual   bool
	artideckForce    bool
	artideckRelease  *artideckRelease
	artideckRuntime  *artideckRuntimeRelease
	artideckPrevious *kongrpc.ExtensionRecord
}
