//go:build !darwin && !windows

package kit

import "github.com/egoist/mygo/ui"

// LoadVideoPoster returns nil on non-Darwin platforms where AVFoundation is absent.
func LoadVideoPoster(string) ui.ImageSource { return nil }
