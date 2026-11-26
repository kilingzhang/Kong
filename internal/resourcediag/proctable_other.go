//go:build (!darwin || ios) && (!linux || android)

package resourcediag

func snapshotProcessTable(_ bool) ([]ProcEntry, error) {
	return nil, errSamplerUnavailable
}

func processCommandLine(_ int) (string, bool) {
	return "", false
}
