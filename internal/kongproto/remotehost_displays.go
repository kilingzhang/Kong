package kongproto

import "strings"

// remoteHostVirtualDisplayName is what the display is called that Kong makes on
// a computer for a viewer.
const remoteHostVirtualDisplayName = "Kong Virtual Display"

// MadeByKong reports whether Kong made the display for a viewer.
func (d RemoteHostDisplay) MadeByKong() bool {
	return strings.EqualFold(strings.TrimSpace(d.Name), remoteHostVirtualDisplayName)
}

// MainRemoteHostDisplay is the display someone who comes to a computer expects
// to see: its main one, and one that Kong made only if there is no other. A
// display that is about to go away is left out by its ID.
func MainRemoteHostDisplay(displays []RemoteHostDisplay, without uint32) (RemoteHostDisplay, bool) {
	var best RemoteHostDisplay
	rank := 0
	for _, d := range displays {
		if without != 0 && d.ID == without {
			continue
		}
		r := 1
		if d.IsMain {
			r++
		}
		if !d.MadeByKong() {
			r += 2
		}
		if r > rank {
			best, rank = d, r
		}
	}
	return best, rank > 0
}
