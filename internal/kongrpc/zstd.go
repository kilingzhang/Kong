package kongrpc

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"

	"kong/internal/kongproto"
)

// Replies and events frames to another device travel compressed with zstd
// when the request offers it (Accept-Encoding). A device that does not know
// the offer ignores it and replies plainly, so nothing else depends on it.
// Requests travel compressed once the server has offered the same in a reply.

const (
	// encodingZstd is the Accept-Encoding and Content-Encoding token.
	encodingZstd = "zstd"
	// minCompressBytes is the smallest body worth compressing.
	minCompressBytes = 1024
	// frameWindowBytes bounds what an events stream's compressor and
	// decompressor hold, so each stream costs little memory.
	frameWindowBytes = 1 << 20
)

var (
	// The default level leaves pictures and archives, which travel as base64
	// in JSON, a third larger than they are. This one brings them back to
	// about their own size for 0.2 ms more per 256 KiB.
	bodyEncoder, _    = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBetterCompression), zstd.WithEncoderConcurrency(4))
	replyDecoder, _   = zstd.NewReader(nil, zstd.WithDecoderMaxMemory(maxReplyBytes))
	requestDecoder, _ = zstd.NewReader(nil, zstd.WithDecoderMaxMemory(kongproto.MaxRequestBytes))
)

// compressBody returns body compressed, or false when that gains nothing.
func compressBody(body []byte) ([]byte, bool) {
	if len(body) < minCompressBytes {
		return body, false
	}
	small := bodyEncoder.EncodeAll(body, make([]byte, 0, len(body)/4))
	if len(small) >= len(body) {
		return body, false
	}
	return small, true
}

// OffersZstd reports whether the sender of h accepts zstd.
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

// OfferZstd marks a request as accepting zstd replies, and a reply as coming
// from a server that accepts zstd requests.
func OfferZstd(h http.Header) {
	h.Set("Accept-Encoding", encodingZstd)
}

// isZstd reports whether the body that came with h is zstd compressed.
func isZstd(h http.Header) bool {
	return strings.EqualFold(strings.TrimSpace(h.Get("Content-Encoding")), encodingZstd)
}

// WriteReply writes a whole reply, compressed when the request offered it
// and the body is large enough to gain from it.
func WriteReply(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	if r != nil && OffersZstd(r.Header) {
		var smaller bool
		if body, smaller = compressBody(body); smaller {
			h.Set("Content-Encoding", encodingZstd)
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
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

// DecodeRequest returns a request's body as JSON, decompressing it when its
// header says it is compressed. One that is larger than
// kongproto.MaxRequestBytes once decompressed is refused as too large.
func DecodeRequest(h http.Header, data []byte) ([]byte, error) {
	if !isZstd(h) {
		return data, nil
	}
	plain, err := requestDecoder.DecodeAll(data, nil)
	if errors.Is(err, zstd.ErrDecoderSizeExceeded) || errors.Is(err, zstd.ErrWindowSizeExceeded) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeTooLarge, http.StatusRequestEntityTooLarge, "request exceeds the size limit")
	}
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, "request could not be decompressed: "+err.Error())
	}
	return plain, nil
}

// WriteTextFile writes a whole text file as the reply, compressed on the way.
// It returns false, having written nothing, when the request did not offer
// that, asks for a part of the file, or the file is small or not text.
func WriteTextFile(w http.ResponseWriter, r *http.Request, file io.ReadSeeker, size int64) (bool, error) {
	if r.Method != http.MethodGet || r.Header.Get("Range") != "" || size < minCompressBytes || !OffersZstd(r.Header) {
		return false, nil
	}
	head := make([]byte, 512)
	n, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	if !strings.HasPrefix(http.DetectContentType(head[:n]), "text/") {
		return false, nil
	}
	enc, err := zstd.NewWriter(w, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(frameWindowBytes))
	if err != nil {
		return false, err
	}
	w.Header().Set("Content-Encoding", encodingZstd)
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(enc, file); err != nil {
		// Without the end of the frame the receiver knows the file is cut.
		return true, err
	}
	return true, enc.Close()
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

// plainReader returns a body that arrives bit by bit, such as the events
// stream's frames or a file, decompressed when its header says so.
func plainReader(resp *http.Response) (io.Reader, func(), error) {
	if !isZstd(resp.Header) {
		return resp.Body, func() {}, nil
	}
	dec, err := zstd.NewReader(resp.Body, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(frameWindowBytes))
	if err != nil {
		return nil, nil, err
	}
	return dec, dec.Close, nil
}
