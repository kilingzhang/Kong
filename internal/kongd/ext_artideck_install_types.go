//go:build !ios && !android

package kongd

import "kong/internal/kongrpc"

type artideckRelease struct {
	Version    string
	TarballURL string
	Hook       artideckBinaryAsset
	Daemon     artideckBinaryAsset
}

type artideckBinaryAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
}

type artideckRuntimeRelease struct {
	Version    string
	Integrity  string
	TarballURL string
}

type pluginArtideckInstallCtx struct {
	automatic        bool
	artideckManual   bool
	artideckForce    bool
	artideckRelease  *artideckRelease
	artideckRuntime  *artideckRuntimeRelease
	artideckPrevious *kongrpc.ExtensionRecord
}
