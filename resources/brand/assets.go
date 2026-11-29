package brandresources

import "embed"

//go:embed *.svg LICENSE manifest.json
var Assets embed.FS
