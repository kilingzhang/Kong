package resources

import "embed"

// Only the two icon-style renditions ship. Retired brand variants may remain on
// disk for history, but they are not part of the signed bundle.
//
//go:embed icon.png appicons/default-light@*.png appicons/default-dark@*.png
var AppIcons embed.FS
