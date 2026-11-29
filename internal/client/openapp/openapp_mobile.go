//go:build ios || android

package openapp

import "errors"

func installed() []Option {
	return []Option{{ID: "finder", Name: "Files", IconKind: IconFinder}}
}

func openPath(string, string) error {
	return errors.ErrUnsupported
}
