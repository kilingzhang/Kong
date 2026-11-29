package remotertp

// DatagramHub abstracts the low-latency multiplexed datagram transport used by
// RemoteHost RTP senders and receivers so remotertp stays decoupled from meshconn.
type DatagramHub interface {
	Register(tag uint32, fn func(kind byte, payload []byte)) func()
	Send(tag uint32, kind byte, payload []byte) error
	MaxPayloadSize() int
}

type datagramPathInfoProvider interface {
	DatagramPathInfo() (rttMs int64, pathKind string, ok bool)
}

func hubDatagramPathInfo(hub DatagramHub) (rttMs int64, pathKind string, ok bool) {
	p, implements := hub.(datagramPathInfoProvider)
	if !implements || p == nil {
		return 0, "", false
	}
	return p.DatagramPathInfo()
}

// RemoteHostBufferedDatagram holds a pre-config RTP/FEC/audio datagram buffered
// before the receiver initializes.
type RemoteHostBufferedDatagram struct {
	Kind    byte
	Payload []byte
}
