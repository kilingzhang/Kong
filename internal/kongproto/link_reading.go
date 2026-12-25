package kongproto

import "time"

// LinkReading is what a link reports about the road it takes now, for media
// that sets its own rate.
type LinkReading struct {
	// Bandwidth is what the road carries in bit/s, as the link's speed
	// control has measured it. A link that had little to send has seen
	// little, so the road may carry more.
	Bandwidth int64
	// Full is what Bandwidth was when a stream last had this road full, and
	// FullAt when that was. Zero if none has since the link last took another.
	Full    int64
	FullAt  time.Time
	Window  int64         // bytes the link lets be on the way
	RTT     time.Duration // the newest round trip
	Handed  uint64        // bytes of datagrams handed to the link so far
	Waiting int64         // those of them the link has not sent yet
	Sent    uint64        // packets sent over all roads
	Lost    uint64        // those of them that never arrived
	// SentBytes and LostBytes are the bytes of those packets, without the ones
	// that only say what has arrived.
	SentBytes uint64
	LostBytes uint64
	Relay     bool   // the road goes through a relay
	Road      string // its address, another one once the link has moved
}
