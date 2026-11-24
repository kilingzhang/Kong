//go:build !darwin || ios

package resourcediag

import "os"

func markerFileIdentity(*os.File) (markerFileID, error) {
	return markerFileID{}, errSamplerUnavailable
}

func (m *SessionMarkers) Discover([]Process, map[int]Event) map[int]MarkerOwnership {
	return nil
}

func recoverMarkerOwnership([]Process, map[Identity]map[markerFileID]markerOwner) map[int]MarkerOwnership {
	return nil
}
