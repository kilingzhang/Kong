package main

import (
	"context"
	"encoding/base64"

	"kong/internal/kongd"
)

// previewFS reads the files beside a previewed file (for example, Markdown
// instruction includes and skill reference files) strictly through the owning
// Kong Server node via GatewayClient so the client never performs direct
// workspace disk reads.
type previewFS interface {
	Stat(path string) (previewFSInfo, error)
	ReadDir(dir string) ([]previewFSEntry, error)
	ReadFile(path string, maxBytes int64) ([]byte, error)
}

type previewFSInfo struct {
	Exists bool
	IsDir  bool
	Size   int64
}

type previewFSEntry struct {
	Name      string
	IsDir     bool
	IsSymlink bool
	Size      int64
}

// noopPreviewFS is used only when parsing standalone text buffers with no
// attached GatewayClient (zero local disk reads).
type noopPreviewFS struct{}

func (noopPreviewFS) Stat(string) (previewFSInfo, error)            { return previewFSInfo{}, nil }
func (noopPreviewFS) ReadDir(string) ([]previewFSEntry, error)      { return nil, nil }
func (noopPreviewFS) ReadFile(string, int64) ([]byte, error)        { return nil, nil }

// nodePreviewFS resolves workspace paths strictly on the target mesh node via
// the single active GatewayClient (local Mac nodes traverse the sub-ms Unix socket).
type nodePreviewFS struct {
	ctx    context.Context
	gw     GatewayClient
	nodeID string
	client *kongd.Client // optional direct client for legacy unit tests
}

// remotePreviewFS is an alias of nodePreviewFS retained for existing callers.
type remotePreviewFS = nodePreviewFS

func (r nodePreviewFS) call(method string, in any, out any) error {
	ctx := r.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if r.gw != nil {
		_, err := r.gw.CallNode(ctx, r.nodeID, method, in, out)
		return err
	}
	if r.client != nil {
		_, err := r.client.CallNode(ctx, r.nodeID, method, in, out)
		return err
	}
	return context.Canceled
}

func (r nodePreviewFS) Stat(path string) (previewFSInfo, error) {
	var st kongd.FSStatOutput
	if err := r.call("fs.stat", kongd.FSStatInput{Path: path}, &st); err != nil {
		return previewFSInfo{}, err
	}
	if !st.Exists || st.BrokenSymlink {
		return previewFSInfo{}, nil
	}
	return previewFSInfo{Exists: true, IsDir: st.IsDir, Size: st.Size}, nil
}

func (r nodePreviewFS) ReadDir(dir string) ([]previewFSEntry, error) {
	var out kongd.FSListOutput
	if err := r.call("fs.list", kongd.FSListInput{Path: dir}, &out); err != nil {
		return nil, err
	}
	entries := make([]previewFSEntry, 0, len(out.Entries))
	for _, entry := range out.Entries {
		entries = append(entries, previewFSEntry{
			Name:      entry.Name,
			IsDir:     entry.IsDir,
			IsSymlink: entry.IsSymlink,
			Size:      entry.Size,
		})
	}
	return entries, nil
}

func (r nodePreviewFS) ReadFile(path string, maxBytes int64) ([]byte, error) {
	var out kongd.FSReadOutput
	if err := r.call("fs.read", kongd.FSReadInput{Path: path, Limit: int(maxBytes)}, &out); err != nil {
		return nil, err
	}
	if out.Encoding == "base64" {
		return base64.StdEncoding.DecodeString(out.Content)
	}
	return []byte(out.Content), nil
}
