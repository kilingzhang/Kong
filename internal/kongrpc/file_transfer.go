package kongrpc

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// fileRequest is one request for a whole file, or with one, on /api/fs/*.
type fileRequest struct {
	// node is the computer the file is on, or "" for the server itself.
	node   string
	method string
	// path is the /api/fs/ path, and query its parameters.
	path  string
	query url.Values
	// body is what to send of a file: size bytes of a MIME type.
	body io.Reader
	size int64
	mime string
	// zstd offers to take the file compressed.
	zstd bool
	// known is the tag of the version the caller has already, and version that
	// of the only one it wants.
	known, version string
	// budget is how long the reply may take to start.
	budget time.Duration
}

// doFile makes a file request on the request clock: it fails when its budget
// passes before the reply starts, or when a started reply goes silent, and
// like every request it ignores the caller's deadline and honours its cancel.
// The clock runs until the reply's body is closed.
func (c *Client) doFile(ctx context.Context, in fileRequest) (*http.Response, error) {
	if c == nil {
		return nil, ErrNotConnected
	}
	clock := c.newClock(ctx, in.budget, in.node)
	hc, baseURL := c.pooledMediaHTTPClient()
	u := strings.TrimRight(baseURL, "/") + c.nodePathPrefix(in.node) + in.path + "?" + in.query.Encode()
	req, err := http.NewRequestWithContext(clock.ctx, in.method, u, in.body)
	if err != nil {
		clock.end()
		return nil, err
	}
	if in.body != nil {
		req.Header.Set("Content-Type", firstNonEmpty(in.mime, "application/octet-stream"))
		if req.ContentLength = in.size; in.size == 0 {
			req.Body = http.NoBody
		}
	}
	c.attachClientHTTPHeaders(req)
	if in.zstd {
		OfferZstd(req.Header)
	}
	if in.known != "" {
		req.Header.Set("If-None-Match", in.known)
	}
	if in.version != "" {
		req.Header.Set("If-Match", in.version)
	}
	resp, err := hc.Do(req)
	if err != nil {
		err = transportError(clock.ctx, err)
		clock.end()
		return nil, err
	}
	clock.replyStarted()
	resp.Body = &fileReply{ReadCloser: clock.body(resp.Body), clock: clock}
	return resp, nil
}

// fileReply is the body of a file request's reply on its clock.
type fileReply struct {
	io.ReadCloser
	clock *requestClock
}

func (b *fileReply) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		err = transportError(b.clock.ctx, err)
	}
	return n, err
}

func (b *fileReply) Close() error {
	err := b.ReadCloser.Close()
	b.clock.end()
	return err
}
