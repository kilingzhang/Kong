package kongd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func (c *Client) FSList(ctx context.Context, in FSListInput) (FSListOutput, error) {
	var out FSListOutput
	_, err := c.Call(ctx, "fs.list", in, &out)
	return out, err
}

func (c *Client) FSMkdir(ctx context.Context, dirPath string) (string, error) {
	var out struct {
		Path string `json:"path"`
	}
	_, err := c.Call(ctx, "fs.mkdir", FSMkdirInput{Path: dirPath}, &out)
	return out.Path, err
}

func (c *Client) FSStat(ctx context.Context, path string) (FSStatOutput, error) {
	var out FSStatOutput
	_, err := c.Call(ctx, "fs.stat", FSStatInput{Path: path}, &out)
	return out, err
}

func (c *Client) FSRead(ctx context.Context, in FSReadInput) (FSReadOutput, error) {
	var out FSReadOutput
	_, err := c.Call(ctx, "fs.read", in, &out)
	return out, err
}

func (c *Client) FSGitInfo(ctx context.Context, path string) (FSGitInfoOutput, error) {
	var out FSGitInfoOutput
	_, err := c.Call(ctx, "fs.git_info", FSGitInfoInput{Path: path}, &out)
	return out, err
}

func (c *Client) FSGitBranch(ctx context.Context, path string) (FSGitInfoOutput, error) {
	var out FSGitInfoOutput
	_, err := c.Call(ctx, "fs.git_info", FSGitInfoInput{Path: path, BranchOnly: true}, &out)
	return out, err
}

func (c *Client) FSGitDiff(ctx context.Context, in FSGitDiffInput) (FSGitDiffOutput, error) {
	var out FSGitDiffOutput
	_, err := c.Call(ctx, "fs.git_diff", in, &out)
	return out, err
}

func (c *Client) FSGitSummary(ctx context.Context, in FSGitSummaryInput) (FSGitSummaryOutput, error) {
	var out FSGitSummaryOutput
	_, err := c.Call(ctx, "fs.git_summary", in, &out)
	return out, err
}

func (c *Client) FSGitBranches(ctx context.Context, path string) (FSGitBranchesOutput, error) {
	var out FSGitBranchesOutput
	_, err := c.Call(ctx, "fs.git_branches", FSGitBranchesInput{Path: path}, &out)
	return out, err
}

func (c *Client) FSGitCheckout(ctx context.Context, in FSGitCheckoutInput) (FSGitCheckoutOutput, error) {
	var out FSGitCheckoutOutput
	_, err := c.Call(ctx, "fs.git_checkout", in, &out)
	return out, err
}

func (c *Client) FSGitAction(ctx context.Context, in FSGitActionInput) (FSGitActionOutput, error) {
	var out FSGitActionOutput
	_, err := c.Call(ctx, "fs.git_action", in, &out)
	return out, err
}

func (c *Client) FSGitPullRequests(ctx context.Context, path string) (FSGitPullRequestsOutput, error) {
	var out FSGitPullRequestsOutput
	_, err := c.Call(ctx, "fs.git_prs", FSGitPullRequestsInput{Path: path}, &out)
	return out, err
}

// tryBinaryUpload streams raw binary attachment bytes over POST /api/fs/upload
// without Base64 inflation or 512 KiB stop-and-wait RPC round trips. Returns
// fallback=true when the server does not support the binary endpoint yet.
func (c *Client) tryBinaryUpload(ctx context.Context, filename, mime string, body io.Reader) (remotePath string, fallback bool, err error) {
	return c.tryBinaryUploadNode(ctx, "", filename, mime, body)
}

// tryBinaryUploadNode streams raw binary attachment bytes to target nodeID
// (empty/"local" targets the ingress gateway directly; peer nodes tunnel over
// `/api/mesh/node/<nodeID>/api/fs/upload`) across any active Client transport.
func (c *Client) tryBinaryUploadNode(ctx context.Context, nodeID, filename, mime string, body io.Reader) (remotePath string, fallback bool, err error) {
	if c == nil {
		return "", true, nil
	}
	hc, baseURL := c.HTTPClient(5 * time.Minute)
	if tr, ok := hc.Transport.(*http.Transport); ok && tr != nil {
		defer tr.CloseIdleConnections()
	}
	u := strings.TrimRight(baseURL, "/") + meshNodePathPrefix(nodeID) + "/api/fs/upload?filename=" + url.QueryEscape(filename)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, body)
	if err != nil {
		return "", false, err
	}
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	} else {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	c.attachClientHTTPHeaders(req)
	resp, err := hc.Do(req)
	if err != nil {
		return "", true, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", true, nil
	}
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", false, fmt.Errorf("binary upload failed (%s): %s", resp.Status, strings.TrimSpace(string(rawErr)))
	}
	var out FSUploadAttachmentOutput
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return "", false, err
	}
	return out.Path, false, nil
}

// ImagePreviewMeta describes metadata returned by GET /api/fs/image.
type ImagePreviewMeta struct {
	BytesWritten int64
	OriginalSize int64
	OrigWidth    int
	OrigHeight   int
	ContentType  string
	IsPreview    bool
}

func (c *Client) attachClientHTTPHeaders(req *http.Request) {
	req.Host = c.endpointHostHeader()
	c.mu.Lock()
	tok := strings.TrimSpace(c.opts.BearerToken)
	baseHdr := c.opts.Headers
	c.mu.Unlock()
	for k, vals := range baseHdr {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if tok != "" && req.Header.Get("Authorization") == "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
}

func meshNodePathPrefix(nodeID string) string {
	n := strings.TrimSpace(nodeID)
	if n == "" || strings.EqualFold(n, "local") || strings.EqualFold(n, "self") {
		return ""
	}
	return "/api/mesh/node/" + url.PathEscape(n)
}

// DownloadImagePreview fetches a bandwidth-optimized preview of remotePath via
// GET /api/fs/image over the client's pooled keep-alive transport.
// Returns unsupported=true when the remote kongd is an older version without /api/fs/image.
func (c *Client) DownloadImagePreview(ctx context.Context, remotePath string, maxDim, quality int, dst io.Writer) (meta ImagePreviewMeta, unsupported bool, err error) {
	return c.DownloadNodeImagePreview(ctx, "", remotePath, maxDim, quality, dst)
}

// DownloadNodeImagePreview fetches an adaptive image preview from target nodeID
// (or the ingress node when nodeID is empty/"local") over the single gateway transport.
func (c *Client) DownloadNodeImagePreview(ctx context.Context, nodeID, remotePath string, maxDim, quality int, dst io.Writer) (meta ImagePreviewMeta, unsupported bool, err error) {
	if c == nil {
		return ImagePreviewMeta{}, false, ErrNotConnected
	}
	hc, baseURL := c.pooledMediaHTTPClient()
	q := url.Values{}
	q.Set("path", remotePath)
	if maxDim > 0 {
		q.Set("max_dim", strconv.Itoa(maxDim))
	}
	if quality > 0 {
		q.Set("q", strconv.Itoa(quality))
	}
	u := strings.TrimRight(baseURL, "/") + meshNodePathPrefix(nodeID) + "/api/fs/image?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ImagePreviewMeta{}, false, err
	}
	c.attachClientHTTPHeaders(req)
	resp, err := hc.Do(req)
	if err != nil {
		return ImagePreviewMeta{}, false, err
	}
	defer resp.Body.Close()
	supported := resp.Header.Get("X-Kong-FS-Image") == "1"
	if resp.StatusCode == http.StatusNotFound && !supported {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ImagePreviewMeta{}, true, fmt.Errorf("image preview endpoint unsupported")
	}
	if resp.StatusCode == http.StatusNotFound && supported {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ImagePreviewMeta{}, false, NewAPIError(ErrCodeNotFound, 404, "file not found")
	}
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return ImagePreviewMeta{}, false, fmt.Errorf("image preview failed (%s): %s", resp.Status, strings.TrimSpace(string(rawErr)))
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

// ProxyMediaDownload forwards an HTTP GET/HEAD request (including Range headers)
// to the remote kongd's /api/fs/download endpoint so native AVPlayer / audio
// players can stream large remote videos/audio with instant seeking and zero
// upfront full-file download.
func (c *Client) ProxyMediaDownload(ctx context.Context, w http.ResponseWriter, r *http.Request, remotePath string) error {
	if c == nil {
		http.Error(w, "host disconnected", http.StatusBadGateway)
		return ErrNotConnected
	}
	hc, baseURL := c.pooledMediaHTTPClient()
	u := strings.TrimRight(baseURL, "/") + "/api/fs/download?path=" + url.QueryEscape(remotePath)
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
	if c == nil {
		return 0, ErrNotConnected
	}
	hc, baseURL := c.pooledMediaHTTPClient()
	u := strings.TrimRight(baseURL, "/") + meshNodePathPrefix(nodeID) + "/api/fs/download?path=" + url.QueryEscape(remotePath)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	c.attachClientHTTPHeaders(req)
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return 0, NewAPIError(ErrCodeNotFound, 404, "file not found")
	}
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 0, fmt.Errorf("binary download failed (%s): %s", resp.Status, strings.TrimSpace(string(rawErr)))
	}
	return io.Copy(dst, resp.Body)
}

// QueryResumableUploadOffset queries how many bytes the server has already
// persisted for uploadID so an interrupted transfer can resume cleanly.
func (c *Client) QueryResumableUploadOffset(ctx context.Context, uploadID, filename string) (int64, error) {
	return c.QueryNodeResumableUploadOffset(ctx, "", uploadID, filename)
}

// QueryNodeResumableUploadOffset queries the persisted resumable upload offset on
// target nodeID (empty/"local" targets the ingress gateway directly).
func (c *Client) QueryNodeResumableUploadOffset(ctx context.Context, nodeID, uploadID, filename string) (int64, error) {
	if c == nil {
		return 0, ErrNotConnected
	}
	hc, baseURL := c.HTTPClient(15 * time.Second)
	if tr, ok := hc.Transport.(*http.Transport); ok && tr != nil {
		defer tr.CloseIdleConnections()
	}
	u := fmt.Sprintf("%s%s/api/fs/upload?upload_id=%s&filename=%s",
		strings.TrimRight(baseURL, "/"), meshNodePathPrefix(nodeID), url.QueryEscape(uploadID), url.QueryEscape(filename))
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return 0, err
	}
	c.attachClientHTTPHeaders(req)
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("query resume offset failed: %s", resp.Status)
	}
	off, err := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("X-Kong-Upload-Offset")), 10, 64)
	if err != nil || off < 0 {
		return 0, nil
	}
	return off, nil
}

// UploadFileResumable streams localPath using raw binary resumable transfer.
// If uploadID was partially uploaded before a disconnect, it queries the server
// offset via HEAD, seeks directly to that offset, and transfers only remaining bytes.
func (c *Client) UploadFileResumable(ctx context.Context, localPath, filename, mime, uploadID string) (FSUploadAttachmentOutput, error) {
	return c.UploadNodeFileResumable(ctx, "", localPath, filename, mime, uploadID)
}

// UploadNodeFileResumable streams localPath using raw binary resumable transfer
// to target nodeID over the single active gateway transport.
func (c *Client) UploadNodeFileResumable(ctx context.Context, nodeID, localPath, filename, mime, uploadID string) (FSUploadAttachmentOutput, error) {
	if c == nil {
		return FSUploadAttachmentOutput{}, ErrNotConnected
	}
	f, err := os.Open(localPath)
	if err != nil {
		return FSUploadAttachmentOutput{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return FSUploadAttachmentOutput{}, err
	}
	if st.Size() > maxUploadTotalBytes {
		return FSUploadAttachmentOutput{}, fmt.Errorf("attachment exceeds %d MiB limit", maxUploadTotalBytes>>20)
	}
	var offset int64
	if strings.TrimSpace(uploadID) != "" {
		if existingOff, qErr := c.QueryNodeResumableUploadOffset(ctx, nodeID, uploadID, filename); qErr == nil && existingOff > 0 && existingOff <= st.Size() {
			offset = existingOff
		}
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return FSUploadAttachmentOutput{}, err
		}
	}
	hc, baseURL := c.HTTPClient(5 * time.Minute)
	if tr, ok := hc.Transport.(*http.Transport); ok && tr != nil {
		defer tr.CloseIdleConnections()
	}
	q := url.Values{}
	q.Set("filename", filename)
	if strings.TrimSpace(uploadID) != "" {
		q.Set("upload_id", strings.TrimSpace(uploadID))
	}
	q.Set("offset", strconv.FormatInt(offset, 10))
	q.Set("final", "1")
	u := strings.TrimRight(baseURL, "/") + meshNodePathPrefix(nodeID) + "/api/fs/upload?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, f)
	if err != nil {
		return FSUploadAttachmentOutput{}, err
	}
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	} else {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	c.attachClientHTTPHeaders(req)
	resp, err := hc.Do(req)
	if err != nil {
		return FSUploadAttachmentOutput{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return FSUploadAttachmentOutput{}, fmt.Errorf("resumable upload failed (%s): %s", resp.Status, strings.TrimSpace(string(rawErr)))
	}
	var out FSUploadAttachmentOutput
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return FSUploadAttachmentOutput{}, err
	}
	return out, nil
}

// UploadAttachmentBytes streams `data` to `<StateDir>/uploads/` on the target server
// using raw binary streaming when supported (falling back to chunked Base64 RPC).
func (c *Client) UploadAttachmentBytes(ctx context.Context, filename, mime string, data []byte) (string, error) {
	if int64(len(data)) > maxUploadTotalBytes {
		return "", fmt.Errorf("attachment exceeds %d MiB limit", maxUploadTotalBytes>>20)
	}
	if len(data) > 0 {
		if p, fallback, err := c.tryBinaryUpload(ctx, filename, mime, bytes.NewReader(data)); !fallback {
			return p, err
		}
	}
	if len(data) == 0 {
		var out FSUploadAttachmentOutput
		_, err := c.Call(ctx, "fs.upload_attachment", FSUploadAttachmentInput{
			Filename: filename,
			Mime:     mime,
			Offset:   0,
			EOF:      true,
		}, &out)
		return out.Path, err
	}
	var uploadID, remotePath string
	for off := 0; off < len(data); off += maxUploadChunkBytes {
		end := off + maxUploadChunkBytes
		if end > len(data) {
			end = len(data)
		}
		eof := end == len(data)
		var out FSUploadAttachmentOutput
		_, err := c.Call(ctx, "fs.upload_attachment", FSUploadAttachmentInput{
			UploadID: uploadID,
			Filename: filename,
			Mime:     mime,
			Offset:   int64(off),
			EOF:      eof,
			DataB64:  base64.StdEncoding.EncodeToString(data[off:end]),
		}, &out)
		if err != nil {
			return "", err
		}
		uploadID = out.UploadID
		remotePath = out.Path
	}
	return remotePath, nil
}

// UploadAttachmentFile streams the file at localPath in <=512 KiB chunks to
// `<StateDir>/uploads/` on the target server without loading the entire file into memory.
func (c *Client) UploadAttachmentFile(ctx context.Context, localPath, filename, mime string) (string, error) {
	return c.UploadNodeAttachmentFile(ctx, "", localPath, filename, mime)
}

// UploadNodeAttachmentFile streams localPath to `<StateDir>/uploads/` on the
// target mesh node (empty nodeID targets the directly connected ingress server).
func (c *Client) UploadNodeAttachmentFile(ctx context.Context, nodeID, localPath, filename, mime string) (string, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", fmt.Errorf("cannot upload directory %q", localPath)
	}
	totalSize := st.Size()
	if totalSize > maxUploadTotalBytes {
		return "", fmt.Errorf("attachment exceeds %d MiB limit", maxUploadTotalBytes>>20)
	}
	target := strings.TrimSpace(nodeID)
	if totalSize == 0 {
		var out FSUploadAttachmentOutput
		_, err := c.CallNode(ctx, target, "fs.upload_attachment", FSUploadAttachmentInput{
			Filename: filename,
			Mime:     mime,
			Offset:   0,
			EOF:      true,
		}, &out)
		return out.Path, err
	}

	if totalSize > 0 {
		if p, fallback, uErr := c.tryBinaryUploadNode(ctx, target, filename, mime, f); !fallback {
			return p, uErr
		}
		if _, sErr := f.Seek(0, io.SeekStart); sErr != nil {
			return "", sErr
		}
	}

	buf := make([]byte, maxUploadChunkBytes)
	var (
		uploadID   string
		remotePath string
		offset     int64
	)
	for {
		n, rErr := io.ReadFull(f, buf)
		eof := errors.Is(rErr, io.EOF) || errors.Is(rErr, io.ErrUnexpectedEOF)
		if rErr != nil && !eof {
			return "", rErr
		}
		if n == 0 && eof {
			break
		}
		if offset+int64(n) > maxUploadTotalBytes {
			return "", fmt.Errorf("attachment exceeds %d MiB limit", maxUploadTotalBytes>>20)
		}
		isLast := eof || offset+int64(n) >= totalSize
		var out FSUploadAttachmentOutput
		_, err := c.CallNode(ctx, target, "fs.upload_attachment", FSUploadAttachmentInput{
			UploadID: uploadID,
			Filename: filename,
			Mime:     mime,
			Offset:   offset,
			EOF:      isLast,
			DataB64:  base64.StdEncoding.EncodeToString(buf[:n]),
		}, &out)
		if err != nil {
			return "", err
		}
		uploadID = out.UploadID
		remotePath = out.Path
		offset += int64(n)
		if isLast {
			break
		}
	}
	return remotePath, nil
}
