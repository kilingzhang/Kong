// Package photosave puts pictures and videos into the photo library of an
// iPhone or iPad. Kong only adds to it: the system asks once for that, apart
// from reading the library.
package photosave

import (
	"context"

	"github.com/egoist/mygo/native"
)

// ErrNotAllowed says that the user does not let Kong add to the library.
var ErrNotAllowed = native.NewError("not_allowed")

// Service adds files to the photo library.
//
//mygo:native
type Service interface {
	// Save adds a copy of the picture at path, or of the video, as it is.
	Save(ctx context.Context, path string, video bool) error
}
