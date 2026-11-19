package main

import (
	"context"
	"io"
	"os"

	"kong/internal/kongd"
)

// previewFS reads the files beside a previewed file: the instructions a
// Markdown file pulls in and the resources a skill ships. Local previews use
// this Mac's disk; a file opened from a remote session is analyzed through
// that host's filesystem, so its skill references are checked on the machine
// the skill actually lives on.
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

type localPreviewFS struct{}

func (localPreviewFS) Stat(path string) (previewFSInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return previewFSInfo{}, nil
		}
		return previewFSInfo{}, err
	}
	return previewFSInfo{Exists: true, IsDir: info.IsDir(), Size: info.Size()}, nil
}

func (localPreviewFS) ReadDir(dir string) ([]previewFSEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]previewFSEntry, 0, len(entries))
	for _, entry := range entries {
		info, iErr := entry.Info()
		if iErr != nil {
			continue
		}
		out = append(out, previewFSEntry{
			Name:      entry.Name(),
			IsDir:     entry.IsDir(),
			IsSymlink: entry.Type()&os.ModeSymlink != 0,
			Size:      info.Size(),
		})
	}
	return out, nil
}

func (localPreviewFS) ReadFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

// remotePreviewFS serves preview parsing from the host a remote session runs
// on. Paths are absolute paths on that host and resolve through kongd.
type remotePreviewFS struct {
	ctx    context.Context
	client *kongd.Client
}

func (r remotePreviewFS) Stat(path string) (previewFSInfo, error) {
	st, err := r.client.FSStat(r.ctx, path)
	if err != nil {
		return previewFSInfo{}, err
	}
	if !st.Exists || st.BrokenSymlink {
		return previewFSInfo{}, nil
	}
	return previewFSInfo{Exists: true, IsDir: st.IsDir, Size: st.Size}, nil
}

func (r remotePreviewFS) ReadDir(dir string) ([]previewFSEntry, error) {
	out, err := r.client.FSList(r.ctx, kongd.FSListInput{Path: dir})
	if err != nil {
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

func (r remotePreviewFS) ReadFile(path string, maxBytes int64) ([]byte, error) {
	raw, _, _, err := readRemoteFileBytes(r.ctx, r.client, path, maxBytes)
	return raw, err
}
