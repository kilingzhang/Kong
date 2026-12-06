//go:build (!darwin || ios) && (!linux || android) && !windows

package resourcediag

func snapshotProcessTable(_ bool) ([]ProcEntry, error) {
	return nil, errSamplerUnavailable
}

func processCommandLine(_ int) (string, bool) {
	return "", false
}

func processHasEnvEntry(_ int, _ string) bool {
	return false
}
