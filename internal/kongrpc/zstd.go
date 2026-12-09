package kongrpc

import (
	"io"
	"net/http"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// Replies and events frames to another device travel compressed with zstd
// when the request offers it (Accept-Encoding). A device that does not know
// the offer ignores it and replies plainly, so nothing else depends on it.

const (
	// encodingZstd is the Accept-Encoding and Content-Encoding token.
	encodingZstd = "zstd"
	// minCompressBytes is the smallest reply worth compressing.
	minCompressBytes = 1024
	// frameWindowBytes bounds what an events stream's compressor and
	// decompressor hold, so each stream costs little memory.
	frameWindowBytes = 1 << 20
)

var (
	replyEncoder, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1))
	replyDecoder, _ = zstd.NewReader(nil, zstd.WithDecoderMaxMemory(maxReplyBytes))
)

// OffersZstd reports whether a request accepts zstd replies.
func OffersZstd(h http.Header) bool {
	for _, v := range h.Values("Accept-Encoding") {
		for tok := range strings.SplitSeq(v, ",") {
			name, _, _ := strings.Cut(tok, ";")
			if strings.EqualFold(strings.TrimSpace(name), encodingZstd) {
				return true
			}
		}
	}
	return false
}

// offerZstd marks a request as accepting zstd replies.
func offerZstd(h http.Header) {
	h.Set("Accept-Encoding", encodingZstd)
}

// isZstd reports whether a reply is zstd compressed.
func isZstd(h http.Header) bool {
	return strings.EqualFold(strings.TrimSpace(h.Get("Content-Encoding")), encodingZstd)
}

// WriteReply writes a whole reply, compressed when the request offered it
// and the body is large enough to gain from it.
func WriteReply(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	if len(body) >= minCompressBytes && r != nil && OffersZstd(r.Header) {
		body = replyEncoder.EncodeAll(body, make([]byte, 0, len(body)/4))
		h.Set("Content-Encoding", encodingZstd)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// DecodeReply returns a reply's body as JSON, decompressing it when its
// header says it is compressed.
func DecodeReply(h http.Header, data []byte) ([]byte, error) {
	if !isZstd(h) {
		return data, nil
	}
	return replyDecoder.DecodeAll(data, nil)
}

// FrameWriter compresses an events stream. Each Flush ends a block, so the
// frames written before it can be read at once on the other side.
type FrameWriter struct {
	w   http.ResponseWriter
	enc *zstd.Encoder
}

// NewFrameWriter starts the events stream's reply: compressed when the
// request offered it, plain otherwise. The caller sets other headers first.
func NewFrameWriter(w http.ResponseWriter, r *http.Request) *FrameWriter {
	fw := &FrameWriter{w: w}
	if OffersZstd(r.Header) {
		w.Header().Set("Content-Encoding", encodingZstd)
		fw.enc, _ = zstd.NewWriter(w, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(frameWindowBytes))
	}
	return fw
}

func (fw *FrameWriter) Write(p []byte) (int, error) {
	if fw.enc != nil {
		return fw.enc.Write(p)
	}
	return fw.w.Write(p)
}

// Flush sends everything written so far.
func (fw *FrameWriter) Flush() error {
	if fw.enc != nil {
		if err := fw.enc.Flush(); err != nil {
			return err
		}
	}
	if f, ok := fw.w.(http.Flusher); ok {
		f.Flush()
	}
	return nil
}

// Close releases the compressor; the stream itself ends with its handler.
func (fw *FrameWriter) Close() {
	if fw.enc != nil {
		_ = fw.enc.Close()
	}
}

// frameReader returns the events stream's body as plain frames.
func frameReader(resp *http.Response) (io.Reader, func(), error) {
	if !isZstd(resp.Header) {
		return resp.Body, func() {}, nil
	}
	dec, err := zstd.NewReader(resp.Body, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(frameWindowBytes))
	if err != nil {
		return nil, nil, err
	}
	return dec, dec.Close, nil
}
