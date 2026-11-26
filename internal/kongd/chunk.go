package kongd

import "kong/internal/kongproto"

var errChunkedMessageTooLarge = kongproto.ErrChunkedMessageTooLarge

func encodeChunkedFrames(id string, encoded []byte) ([][]byte, error) {
	return kongproto.EncodeChunkedFrames(id, encoded)
}

type chunkReassembler struct {
	inner kongproto.ChunkReassembler
}

func (r *chunkReassembler) add(msg ChunkMessage) ([]byte, bool, error) {
	return r.inner.Add(msg)
}
