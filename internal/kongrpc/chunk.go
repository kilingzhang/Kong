package kongrpc

import "kong/internal/kongproto"

var ErrChunkedMessageTooLarge = kongproto.ErrChunkedMessageTooLarge

func EncodeChunkedFrames(id string, encoded []byte) ([][]byte, error) {
	return kongproto.EncodeChunkedFrames(id, encoded)
}

type ChunkReassembler struct {
	inner kongproto.ChunkReassembler
}

func (r *ChunkReassembler) Add(msg ChunkMessage) ([]byte, bool, error) {
	return r.inner.Add(msg)
}
