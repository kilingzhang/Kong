package previewfs

import (
	"context"
	"encoding/base64"

	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
)

// FS reads files beside a previewed file strictly through the owning Kong Server
// node via gateway.Client so clients never perform direct workspace disk reads.
type FS interface {
	Stat(path string) (Info, error)
	ReadDir(dir string) ([]Entry, error)
	ReadFile(path string, maxBytes int64) ([]byte, error)
}

// Info describes basic file metadata returned by Stat.
type Info struct {
	Exists bool
	IsDir  bool
	Size   int64
}

// Entry describes one directory child returned by ReadDir.
type Entry struct {
	Name      string
	IsDir     bool
	IsSymlink bool
	Size      int64
}

// NoopFS is used when parsing standalone text buffers with no attached gateway.Client.
type NoopFS struct{}

func (NoopFS) Stat(string) (Info, error)       { return Info{}, nil }
func (NoopFS) ReadDir(string) ([]Entry, error) { return nil, nil }
func (NoopFS) ReadFile(string, int64) ([]byte, error) {
	return nil, nil
}

// NodeFS resolves workspace paths strictly on the target mesh node via gateway.Client.
type NodeFS struct {
	Ctx     context.Context
	Gateway gateway.Client
	NodeID  string
	Client  *kongrpc.Client // optional direct client for legacy unit tests
}

func (r NodeFS) call(method string, in any, out any) error {
	ctx := r.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if r.Gateway != nil {
		_, err := r.Gateway.CallNode(ctx, r.NodeID, method, in, out)
		return err
	}
	if r.Client != nil {
		_, err := r.Client.CallNode(ctx, r.NodeID, method, in, out)
		return err
	}
	return context.Canceled
}

func (r NodeFS) Stat(path string) (Info, error) {
	var st kongrpc.FSStatOutput
	if err := r.call("fs.stat", kongrpc.FSStatInput{Path: path}, &st); err != nil {
		return Info{}, err
	}
	if !st.Exists || st.BrokenSymlink {
		return Info{}, nil
	}
	return Info{Exists: true, IsDir: st.IsDir, Size: st.Size}, nil
}

func (r NodeFS) ReadDir(dir string) ([]Entry, error) {
	var out kongrpc.FSListOutput
	if err := r.call("fs.list", kongrpc.FSListInput{Path: dir}, &out); err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(out.Entries))
	for _, entry := range out.Entries {
		entries = append(entries, Entry{
			Name:      entry.Name,
			IsDir:     entry.IsDir,
			IsSymlink: entry.IsSymlink,
			Size:      entry.Size,
		})
	}
	return entries, nil
}

func (r NodeFS) ReadFile(path string, maxBytes int64) ([]byte, error) {
	var out kongrpc.FSReadOutput
	if err := r.call("fs.read", kongrpc.FSReadInput{Path: path, Limit: int(maxBytes)}, &out); err != nil {
		return nil, err
	}
	if out.Encoding == "base64" {
		return base64.StdEncoding.DecodeString(out.Content)
	}
	return []byte(out.Content), nil
}
