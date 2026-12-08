package kongproto

import (
	"net/http"
	"slices"
	"strings"
)

// MeshProtocol numbers the device-to-device protocol. Two devices link only
// when they speak the same number; otherwise the link stands at
// update_required until one of them updates. It changes only with a change
// the other side cannot follow, never for a new method: the methods a device
// serves travel in its hello.
const MeshProtocol = 1

// Device kinds a hello states.
const (
	DeviceKindComputer = "computer"
	DeviceKindPhone    = "phone"
)

// Hello is the first exchange on a new link, and what a server states to
// its clients in the events welcome: who the device is and what it serves.
type Hello struct {
	Protocol int    `json:"protocol"`
	Build    string `json:"build,omitempty"`
	Kind     string `json:"kind,omitempty"`
	// Methods are the methods the device serves, sorted.
	Methods []string `json:"methods"`
}

// NewHello states this device: its build, kind and the methods it serves.
func NewHello(build, kind string, methods []string) Hello {
	m := slices.Clone(methods)
	slices.Sort(m)
	return Hello{Protocol: MeshProtocol, Build: strings.TrimSpace(build), Kind: kind, Methods: slices.Compact(m)}
}

// Serves reports whether the device serves method.
func (h Hello) Serves(method string) bool {
	_, ok := slices.BinarySearch(h.Methods, method)
	return ok
}

// ErrUnsupportedByPeer is the APIError of a call to a method the other
// device does not serve. It fails before it reaches the wire.
func ErrUnsupportedByPeer(method string) *APIError {
	return &APIError{
		Code: ErrCodeUnsupportedByPeer, Status: http.StatusNotImplemented,
		Message: "the other device does not serve " + method + "; update it to use this",
	}
}

// IsUnsupportedByPeer reports whether err is ErrUnsupportedByPeer.
func IsUnsupportedByPeer(err error) bool {
	apiErr, ok := AsAPIError(err)
	return ok && apiErr.Code == ErrCodeUnsupportedByPeer
}
