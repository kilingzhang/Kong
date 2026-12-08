package kongrpc

import (
	"errors"

	"kong/internal/kongproto"
)

// IsAuthRejection reports whether err is the other side refusing the
// credentials (401 or 403), as opposed to a transport failure.
func IsAuthRejection(err error) bool {
	if err == nil {
		return false
	}
	var wsErr interface{ HTTPStatus() int }
	if errors.As(err, &wsErr) && (wsErr.HTTPStatus() == 401 || wsErr.HTTPStatus() == 403) {
		return true
	}
	var apiErr *kongproto.APIError
	return errors.As(err, &apiErr) && (apiErr.Status == 401 || apiErr.Status == 403)
}
