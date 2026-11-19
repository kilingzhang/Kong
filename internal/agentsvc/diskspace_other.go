//go:build !unix || ios || android

package agentsvc

func availableDiskBytes(_ string) (uint64, bool) {
	return 0, false
}
