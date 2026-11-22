//go:build ios || android

package main

import "errors"

func installedOpenInApps() []openInAppOption {
	return []openInAppOption{{ID: "finder", Name: "Files", Icon: openInFinderIcon}}
}

func openPathInExternalApp(string, string) error {
	return errors.ErrUnsupported
}
