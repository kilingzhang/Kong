package remotertp

// encodeRemoteHostFECPacket computes one XOR parity packet protecting `count`
// sequence-contiguous marshaled RTP packets starting at `baseSeq`.
// Wire layout:
//
//	[0:2] baseSeq (big-endian uint16)
//	[2]   count   (uint8, 2..16)
//	[3]   reserved (0)
//	[4:6] lenXor  (big-endian uint16, XOR of each RTP packet's byte length)
//	[6:]  xorBody (XOR of all raw RTP packet bytes, zero-padded to maxLen)
func encodeRemoteHostFECPacket(baseSeq uint16, pkts [][]byte) []byte {
	return encodeRemoteHostCauchyFECPacket(baseSeq, 0, pkts)
}
