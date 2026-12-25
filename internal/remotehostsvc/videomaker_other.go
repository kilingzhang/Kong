//go:build (!darwin && !windows) || ios || android

package remotehostsvc

import (
	"errors"

	"kong/internal/lightvideo"
)

// NewVideoMaker reports that this system has no encoder Kong uses for files.
func NewVideoMaker() (lightvideo.Maker, error) { return nil, errors.ErrUnsupported }
