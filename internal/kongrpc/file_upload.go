package kongrpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
)

// FileUpload is a file of this device on its way to another computer. That
// computer keeps what arrived of it until the upload is finished, or for a few
// days.
type FileUpload struct {
	Node string // "" is the server the client is connected to
	Path string // the file on this device
	Name string // what the other computer is to call it
	Mime string

	id     string // names the upload on the other computer
	sent   int64  // how much of the file is there
	unsure bool   // that sent still holds: a request ended before its answer
}

// NewFileUpload returns the upload of the file at path, of which nothing is
// sent yet.
func NewFileUpload(node, path, name, mime string) *FileUpload {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	return &FileUpload{
		Node: node, Path: path, Name: name, Mime: mime,
		id: time.Now().UTC().Format("20060102") + hex.EncodeToString(raw[:]),
	}
}

// SendUpload sends what the other computer does not have of the file. When the
// road breaks on the way, it goes on where that broke off, as long as more
// arrives. finish makes a file of the upload and returns its path there.
func (c *Client) SendUpload(ctx context.Context, up *FileUpload, finish bool) (string, error) {
	if c == nil {
		return "", ErrNotConnected
	}
	f, err := os.Open(up.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", fmt.Errorf("cannot upload directory %q", up.Path)
	}
	if err := checkUploadSize(st.Size()); err != nil {
		return "", err
	}
	var broke error // what ended the request before
	stuck := false
	for {
		if up.unsure {
			arrived, err := c.uploadArrived(ctx, up)
			if broke != nil && (err != nil || arrived <= up.sent && stuck) {
				return "", broke
			}
			if err != nil {
				return "", err
			}
			stuck = arrived <= up.sent
			up.sent, up.unsure = min(arrived, st.Size()), false
		}
		up.unsure = true
		path, err := c.sendRest(ctx, up, io.NewSectionReader(f, up.sent, max(st.Size()-up.sent, 0)), finish)
		if err == nil {
			up.sent, up.unsure = st.Size(), false
			return path, nil
		}
		if broke = err; ctx.Err() != nil {
			return "", err
		}
	}
}

// DropUpload throws away what arrived of a file that is not wanted after all.
func (c *Client) DropUpload(ctx context.Context, up *FileUpload) error {
	if up.sent == 0 && !up.unsure {
		return nil
	}
	resp, err := c.askAboutUpload(ctx, up, http.MethodDelete)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func checkUploadSize(size int64) error {
	if size > kongproto.MaxUploadTotalBytes {
		return fmt.Errorf("attachment exceeds %d MiB limit", kongproto.MaxUploadTotalBytes>>20)
	}
	return nil
}

// sendRest makes the request that carries the rest of an upload.
func (c *Client) sendRest(ctx context.Context, up *FileUpload, rest *io.SectionReader, finish bool) (string, error) {
	q := up.query()
	q.Set("offset", strconv.FormatInt(up.sent, 10))
	if !finish {
		q.Set("final", "0")
	}
	return c.sendFile(ctx, fileRequest{
		node: up.Node, query: q, body: rest, size: rest.Size(), mime: up.Mime, budget: kongproto.FileSendBudget(rest.Size()),
	})
}

// uploadArrived asks how much of the file the other computer has.
func (c *Client) uploadArrived(ctx context.Context, up *FileUpload) (int64, error) {
	resp, err := c.askAboutUpload(ctx, up, http.MethodHead)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("asking for the state of an upload failed: %s", resp.Status)
	}
	arrived, err := strconv.ParseInt(strings.TrimSpace(resp.Header.Get(kongproto.HeaderUploadOffset)), 10, 64)
	return max(arrived, 0), err
}

func (c *Client) askAboutUpload(ctx context.Context, up *FileUpload, method string) (*http.Response, error) {
	return c.doFile(ctx, fileRequest{
		node: up.Node, method: method, path: uploadPath, query: up.query(), budget: kongproto.FileReplyBudget,
	})
}

func (up *FileUpload) query() url.Values {
	return url.Values{"filename": {up.Name}, "upload_id": {up.id}}
}

// UploadNodeAttachmentFile sends the file at localPath to the computer nodeID
// names, "" for the server itself, and returns its path there.
func (c *Client) UploadNodeAttachmentFile(ctx context.Context, nodeID, localPath, filename, mime string) (string, error) {
	return c.SendUpload(ctx, NewFileUpload(nodeID, localPath, filename, mime), true)
}

// UploadAttachmentFile sends the file at localPath to the server and returns
// its path there.
func (c *Client) UploadAttachmentFile(ctx context.Context, localPath, filename, mime string) (string, error) {
	return c.UploadNodeAttachmentFile(ctx, "", localPath, filename, mime)
}

// UploadAttachmentBytes makes a file of data on the server and returns its
// path there.
func (c *Client) UploadAttachmentBytes(ctx context.Context, filename, mime string, data []byte) (string, error) {
	size := int64(len(data))
	if err := checkUploadSize(size); err != nil {
		return "", err
	}
	return c.sendFile(ctx, fileRequest{
		query: url.Values{"filename": {filename}}, body: bytes.NewReader(data), size: size, mime: mime,
		budget: kongproto.FileSendBudget(size),
	})
}

// uploadPath takes files: a whole one, or a part that follows what is there.
const uploadPath = "/api/fs/upload"

// sendFile makes one upload request and returns where the other computer put
// what it kept.
func (c *Client) sendFile(ctx context.Context, in fileRequest) (string, error) {
	in.method, in.path = http.MethodPost, uploadPath
	resp, err := c.doFile(ctx, in)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("upload failed (%s): %s", resp.Status, strings.TrimSpace(string(rawErr)))
	}
	var out FSUploadAttachmentOutput
	err = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out)
	return out.Path, err
}
