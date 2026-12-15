// Package appmarks has the marks of the services in Kong's own list of apps.
package appmarks

import _ "embed"

//go:embed marks.json
var JSON []byte
