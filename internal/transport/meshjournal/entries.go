package meshjournal

import (
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// LinkEntry is the journal entry of a link event.
func LinkEntry(ev meshconn.LinkEvent) kongproto.LinkJournalEntry {
	return kongproto.LinkJournalEntry{
		AtMs:         ev.At.UnixMilli(),
		Device:       ev.Peer,
		Event:        ev.Event,
		State:        ev.State.String(),
		Reason:       ev.Reason,
		Path:         ev.Path,
		RTTMs:        ev.RTTMs,
		LossPermille: ev.LossPermille,
		PeerBuild:    ev.PeerBuild,
		PeerKind:     ev.PeerKind,
		Move:         ev.Move,
	}
}

// Journaled reports whether a link event belongs in the link journal: every
// transition and path change except the start of a dial, which the "up" or
// "down" that ends it records.
func Journaled(ev meshconn.LinkEvent) bool {
	return ev.Event != "connecting"
}
