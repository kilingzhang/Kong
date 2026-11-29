package uiresources

import "embed"

//go:embed icons/*.svg
var Icons embed.FS

//go:embed source/themes.json
var BundledThemesJSON []byte

//go:embed shortcuts*.json
var Shortcuts embed.FS

//go:embed ui/InterfaceTrafficLights-light@2x.png ui/InterfaceTrafficLights-dark@2x.png
var TrafficLights embed.FS
