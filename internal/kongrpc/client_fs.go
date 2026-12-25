package kongrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (c *Client) FSRead(ctx context.Context, in FSReadInput) (FSReadOutput, error) {
	var out FSReadOutput
	err := c.Call(ctx, "fs.read", in, &out)
	return out, err
}

func (c *Client) FSGitDiff(ctx context.Context, in FSGitDiffInput) (FSGitDiffOutput, error) {
	var out FSGitDiffOutput
	err := c.Call(ctx, "fs.git_diff", in, &out)
	return out, err
}

func (c *Client) FSGitSummary(ctx context.Context, in FSGitSummaryInput) (FSGitSummaryOutput, error) {
	var out FSGitSummaryOutput
	err := c.Call(ctx, "fs.git_summary", in, &out)
	return out, err
}

func (c *Client) FSGitBranches(ctx context.Context, path string) (FSGitBranchesOutput, error) {
	var out FSGitBranchesOutput
	err := c.Call(ctx, "fs.git_branches", FSGitBranchesInput{Path: path}, &out)
	return out, err
}

func (c *Client) FSGitCheckout(ctx context.Context, in FSGitCheckoutInput) (FSGitCheckoutOutput, error) {
	var out FSGitCheckoutOutput
	err := c.Call(ctx, "fs.git_checkout", in, &out)
	return out, err
}

func (c *Client) FSGitAction(ctx context.Context, in FSGitActionInput) (FSGitActionOutput, error) {
	var out FSGitActionOutput
	err := c.Call(ctx, "fs.git_action", in, &out)
	return out, err
}

func (c *Client) FSGitPullRequests(ctx context.Context, path string) (FSGitPullRequestsOutput, error) {
	var out FSGitPullRequestsOutput
	err := c.Call(ctx, "fs.git_prs", FSGitPullRequestsInput{Path: path}, &out)
	return out, err
}

// ImageAsk asks for a small version of a picture.
type ImageAsk struct {
	// Node is the computer that has the picture, or "" for the server itself.
	Node string
	Path string
	// MaxSide is the most pixels it may have on either side, and Quality that
	// of its JPEG. Zero leaves them to the server.
	MaxSide, Quality int
	// Known is the tag of the version the caller has, which is not sent again.
	Known string
}

// ImagePreviewMeta describes metadata returned by GET /api/fs/image.
type ImagePreviewMeta struct {
	BytesWritten int64
	OriginalSize int64
	OrigWidth    int
	OrigHeight   int
	ContentType  string
	IsPreview    bool
	// Tag names the version sent, and Unchanged says that it still is the one
	// asked with, and that nothing was sent.
	Tag       string
	Unchanged bool
}

func (c *Client) attachClientHTTPHeaders(req *http.Request) {
	req.Host = c.endpointHostHeader()
	c.mu.Lock()
	baseHdr := c.opts.Headers
	c.mu.Unlock()
	for k, vals := range baseHdr {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
}

// nodePathPrefix is the path prefix of a file request for nodeID, or for a
// node client's node when nodeID is empty.
func (c *Client) nodePathPrefix(nodeID string) string {
	n := strings.TrimSpace(nodeID)
	if n == "" {
		n = c.Node()
	}
	if n == "" || strings.EqualFold(n, "local") || strings.EqualFold(n, "self") {
		return ""
	}
	return "/api/mesh/node/" + url.PathEscape(n)
}

// DownloadImagePreview fetches a small version of a picture, or the picture
// itself when it is small already, via GET /api/fs/image over the client's
// pooled keep-alive transport. It returns unsupported when the other computer
// runs an older Kong without /api/fs/image.
func (c *Client) DownloadImagePreview(ctx context.Context, ask ImageAsk, dst io.Writer) (meta ImagePreviewMeta, unsupported bool, err error) {
	q := url.Values{"path": {ask.Path}}
	if ask.MaxSide > 0 {
		q.Set("max_dim", strconv.Itoa(ask.MaxSide))
	}
	if ask.Quality > 0 {
		q.Set("q", strconv.Itoa(ask.Quality))
	}
	resp, err := c.doFile(ctx, fileRequest{
		node: ask.Node, method: http.MethodGet, path: "/api/fs/image", query: q, known: ask.Known, budget: kongproto.FileReplyBudget,
	})
	if err != nil {
		return ImagePreviewMeta{}, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound && resp.Header.Get("X-Kong-FS-Image") != "1" {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ImagePreviewMeta{}, true, fmt.Errorf("image preview endpoint unsupported")
	}
	meta.Tag = resp.Header.Get("ETag")
	if resp.StatusCode == http.StatusNotModified {
		meta.Unchanged = true
		return meta, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return ImagePreviewMeta{}, false, fileError(resp)
	}
	n, copyErr := io.Copy(dst, resp.Body)
	if copyErr != nil {
		return ImagePreviewMeta{}, false, copyErr
	}
	meta.BytesWritten = n
	meta.ContentType = resp.Header.Get("Content-Type")
	meta.IsPreview = resp.Header.Get("X-Kong-Image-Preview") == "1"
	if v, pErr := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("X-Kong-Image-Original-Size")), 10, 64); pErr == nil && v > 0 {
		meta.OriginalSize = v
	} else {
		meta.OriginalSize = n
	}
	if v, pErr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-Kong-Image-Original-Width"))); pErr == nil && v > 0 {
		meta.OrigWidth = v
	}
	if v, pErr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-Kong-Image-Original-Height"))); pErr == nil && v > 0 {
		meta.OrigHeight = v
	}
	return meta, false, nil
}

// ProxyNodeFileDownload forwards an HTTP GET/HEAD request (including Range
// headers) to target nodeID's /api/fs/download endpoint over the active gateway
// transport. Empty/"local" nodeID targets the ingress node directly.
func (c *Client) ProxyNodeFileDownload(ctx context.Context, w http.ResponseWriter, r *http.Request, nodeID, remotePath string) error {
	if c == nil {
		http.Error(w, "host disconnected", http.StatusBadGateway)
		return ErrNotConnected
	}
	hc, baseURL := c.pooledMediaHTTPClient()
	u := strings.TrimRight(baseURL, "/") + c.nodePathPrefix(nodeID) + "/api/fs/download?path=" + url.QueryEscape(remotePath)
	method := r.Method
	if method != http.MethodHead {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return err
	}
	c.attachClientHTTPHeaders(req)
	for _, hdr := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if val := r.Header.Get(hdr); val != "" {
			req.Header.Set(hdr, val)
		}
	}
	resp, err := hc.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return err
	}
	defer resp.Body.Close()
	for _, hdr := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified", "Cache-Control"} {
		if val := resp.Header.Get(hdr); val != "" {
			w.Header().Set(hdr, val)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if method != http.MethodHead {
		_, err = io.Copy(w, resp.Body)
	}
	return err
}

// DownloadFileStream streams a remote file directly into dst via GET /api/fs/download
// over the client's active transport (including P2P, Relay, SSH, TLS, and Unix)
// with zero Base64 inflation.
func (c *Client) DownloadFileStream(ctx context.Context, remotePath string, dst io.Writer) (int64, error) {
	return c.DownloadNodeFileStream(ctx, "", remotePath, dst)
}

// DownloadNodeFileStream streams a file from target nodeID (or the ingress node
// when nodeID is empty/"local") over the single gateway transport.
func (c *Client) DownloadNodeFileStream(ctx context.Context, nodeID, remotePath string, dst io.Writer) (int64, error) {
	sent, err := c.ReadNodeFile(ctx, FileAsk{Node: nodeID, Path: remotePath}, dst)
	return sent.Written, err
}

// FileAsk asks for a file, or for a part of it.
type FileAsk struct {
	// Node is the computer that has the file, or "" for the server itself.
	Node string
	Path string
	// From and First name the part: First bytes after the first From. A First
	// of 0 is all that follow.
	From, First int64
	// Known is the tag of the version the caller has. A file that still is
	// that one is not sent again.
	Known string
	// Version is the tag of the version the part must be of. Of another one
	// nothing is sent, and the answer is ErrFileChanged.
	Version string
	// Begin, when set, is told what comes before any of it is written, also
	// that nothing does because the part is empty. An error of it ends the
	// request. Nothing begins where nothing is sent.
	Begin func(FileSent) error
}

// ErrOnlyWhole answers a FileAsk for the later part of a file to an older
// Kong, which sends files only as a whole.
var ErrOnlyWhole = errors.New("the other computer runs an older Kong, which sends files only as a whole")

// ErrFileChanged answers a FileAsk for a version that the file no longer is.
var ErrFileChanged = errors.New("the file has changed")

// FileSent is what came of a FileAsk.
type FileSent struct {
	// Tag names the version of the file, "" on an older Kong.
	Tag string
	// Size is the size of the whole file. It is -1 on an older Kong, which
	// sends the whole file whatever part it is asked for.
	Size int64
	// Unchanged says that the file is the version named Known, and that
	// nothing of it was sent.
	Unchanged bool
	Written   int64
}

// ReadNodeFile writes the file, or the part of it, that ask names to dst. An
// older Kong has no parts to send: of a file asked for from its middle on,
// nothing is written.
func (c *Client) ReadNodeFile(ctx context.Context, ask FileAsk, dst io.Writer) (FileSent, error) {
	query := url.Values{"path": {ask.Path}}
	if ask.From > 0 {
		query.Set("from", strconv.FormatInt(ask.From, 10))
	}
	if ask.First > 0 {
		query.Set("first", strconv.FormatInt(ask.First, 10))
	}
	resp, err := c.doFile(ctx, fileRequest{
		node: ask.Node, method: http.MethodGet, path: "/api/fs/download", query: query, known: ask.Known, version: ask.Version,
		zstd: c != nil && (c.usesLink() || c.nodePathPrefix(ask.Node) != ""), budget: kongproto.FileReplyBudget,
	})
	if err != nil {
		return FileSent{}, err
	}
	defer resp.Body.Close()
	sent := FileSent{Tag: resp.Header.Get("ETag"), Size: -1}
	if size, err := strconv.ParseInt(resp.Header.Get(kongproto.HeaderFileSize), 10, 64); err == nil {
		sent.Size = size
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		sent.Unchanged = true
		return sent, nil
	case http.StatusPreconditionFailed:
		return sent, ErrFileChanged
	default:
		return FileSent{}, fileError(resp)
	}
	if sent.Size < 0 && ask.From > 0 {
		return sent, ErrOnlyWhole
	}
	if ask.Begin != nil {
		if err := ask.Begin(sent); err != nil {
			return sent, err
		}
	}
	body, closeBody, err := plainReader(resp)
	if err != nil {
		return FileSent{}, err
	}
	defer closeBody()
	sent.Written, err = io.Copy(dst, body)
	return sent, err
}

// fileError is why the reply to a file request brought no file: what the
// computer that has it says, or that it could not be asked.
func fileError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	said := strings.TrimSpace(string(raw))
	if said == "" {
		said = resp.Status
	}
	code := kongproto.ErrCodeInternal
	switch resp.StatusCode {
	case http.StatusNotFound:
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, http.StatusNotFound, "file not found")
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return kongproto.ErrLinkLost(said)
	case http.StatusBadRequest:
		code = kongproto.ErrCodeBadRequest
	case http.StatusForbidden:
		code = kongproto.ErrCodeRefused
	case http.StatusRequestEntityTooLarge:
		code = kongproto.ErrCodeTooLarge
	}
	return kongproto.NewAPIError(code, resp.StatusCode, said)
}

// FileHead keeps the first Limit bytes of the file written to it. It fails once
// more arrive, which ends a transfer that an older Kong would go on with.
type FileHead struct {
	Limit int64
	buf   bytes.Buffer
	more  bool
}

func (h *FileHead) Write(p []byte) (int, error) {
	if left := h.Limit - int64(h.buf.Len()); int64(len(p)) > left {
		h.more = true
		n, _ := h.buf.Write(p[:left])
		return n, errors.New("file too large")
	}
	return h.buf.Write(p)
}

// Bytes returns what was kept, and More reports whether more arrived.
func (h *FileHead) Bytes() []byte { return h.buf.Bytes() }
func (h *FileHead) More() bool    { return h.more }

// DownloadFileBytes reads a whole file of the server the client is connected
// to. One larger than limit is refused.
func (c *Client) DownloadFileBytes(ctx context.Context, remotePath string, limit int64) ([]byte, error) {
	dst := FileHead{Limit: limit}
	if _, err := c.DownloadFileStream(ctx, remotePath, &dst); err != nil {
		return nil, err
	}
	return dst.Bytes(), nil
}

// VideoLook asks the computer that has a video what it holds and which lighter
// sizes it makes of it. ok is false when it makes none: it runs an older Kong,
// or its system cannot read the video.
func (c *Client) VideoLook(ctx context.Context, node, path string) (look kongproto.VideoLook, ok bool, err error) {
	resp, err := c.doFile(ctx, fileRequest{
		node: node, method: http.MethodGet, path: kongproto.FSVideoPath, query: url.Values{"path": {path}},
		budget: kongproto.FileReplyBudget,
	})
	if err != nil {
		return look, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode >= http.StatusInternalServerError {
			return look, false, fmt.Errorf("video: %s", resp.Status)
		}
		return look, false, nil
	}
	err = json.NewDecoder(resp.Body).Decode(&look)
	return look, err == nil, err
}

// ReadVideoPart writes a part of a video's lighter version to dst
// (kongproto.FSVideoPath). known is the tag of the version of the video that
// the caller has this part of. An older Kong names no version.
func (c *Client) ReadVideoPart(ctx context.Context, node, path, part, known string, dst io.Writer) (FileSent, error) {
	resp, err := c.doFile(ctx, fileRequest{
		node: node, method: http.MethodGet, path: kongproto.FSVideoPath, query: url.Values{"path": {path}, "part": {part}},
		known: known, budget: kongproto.FileReplyBudget,
	})
	if err != nil {
		return FileSent{}, err
	}
	defer resp.Body.Close()
	sent := FileSent{Tag: resp.Header.Get("ETag"), Size: resp.ContentLength}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		sent.Unchanged = true
		return sent, nil
	default:
		return FileSent{}, fileError(resp)
	}
	sent.Written, err = io.Copy(dst, resp.Body)
	return sent, err
}
