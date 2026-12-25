package remotertp

import (
	"time"

	"kong/internal/kongproto"
)

// DatagramHub carries the datagrams of the streams on one link. Remotertp
// knows no more of the link than this.
type DatagramHub interface {
	Register(tag uint32, fn func(kind byte, payload []byte)) func()
	Send(tag uint32, kind byte, payload []byte) error
	MaxPayloadSize() int
}

// linkReader is a hub that reports how its link does.
type linkReader interface {
	DatagramLink() (kongproto.LinkReading, bool)
}

// roadFiller is a hub whose link can keep its road busy for a moment, with
// packets of nothing while there is nothing else to send.
type roadFiller interface {
	// FillRoad has bps leave in all for d. Zero leaves the road alone.
	FillRoad(d time.Duration, bps int64)
	// RoadWasFull has the link remember what it knows of its road now as what
	// the road carries when it is full (LinkReading.Full).
	RoadWasFull()
}

// roadChooser is a hub whose link takes a road for what it carries.
type roadChooser interface {
	// CarryScreen has the link take a road that carries bps, if there is one,
	// for the next few seconds. carries is what the road it is on turned out to
	// carry when that is less, else zero.
	CarryScreen(bps, carries int64)
}

func readLink(hub DatagramHub) (kongproto.LinkReading, bool) {
	if r, ok := hub.(linkReader); ok {
		return r.DatagramLink()
	}
	return kongproto.LinkReading{}, false
}

// RemoteHostBufferedDatagram holds a pre-config RTP/FEC/audio datagram buffered
// before the receiver initializes.
type RemoteHostBufferedDatagram struct {
	Kind    byte
	Payload []byte
}
