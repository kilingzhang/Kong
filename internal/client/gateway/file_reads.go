package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"kong/internal/client/filestore"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// fileReader is a gateway that brings files from the computers behind it.
type fileReader interface {
	ReadNodeFile(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error)
	DownloadImagePreview(ctx context.Context, ask kongrpc.ImageAsk, dst io.Writer) (meta kongrpc.ImagePreviewMeta, unsupported bool, err error)
}

func (g *realGatewayClient) ReadNodeFile(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
	ask.Node = g.normalizeTargetNode(ask.Node)
	return g.cli.ReadNodeFile(ctx, ask, dst)
}

func (g *realGatewayClient) DownloadImagePreview(ctx context.Context, ask kongrpc.ImageAsk, dst io.Writer) (kongrpc.ImagePreviewMeta, bool, error) {
	ask.Node = g.normalizeTargetNode(ask.Node)
	return g.cli.DownloadImagePreview(ctx, ask, dst)
}

// ReadNodeFile writes the file on serverID, or the part of it, that ask names
// to dst. What arrived of this version before comes from this device's disk.
func (g *Manager) ReadNodeFile(ctx context.Context, serverID string, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
	files, ok := g.Gateway().(fileReader)
	if !ok {
		return kongrpc.FileSent{}, kongrpc.ErrNotConnected
	}
	ask.Node = g.TargetNodeID(serverID)
	return g.readKept(ctx, ask, dst, throughBreaks(files))
}

// throughBreaks reads from files. When the road breaks on the way, it goes on
// where that broke off, as long as more arrives each time.
func throughBreaks(files fileReader) filestore.Fetch {
	return func(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
		var written int64
		for {
			sent, err := files.ReadNodeFile(ctx, ask, dst)
			arrived := sent.Written
			written += arrived
			sent.Written = written
			if err == nil || arrived == 0 || sent.Size < 0 || ctx.Err() != nil || !brokeOff(err) {
				return sent, err
			}
			left := sent.Size - ask.From
			if ask.First > 0 {
				left = min(left, ask.First)
			}
			if left -= arrived; left <= 0 {
				return sent, nil
			}
			ask.From, ask.First = ask.From+arrived, left
			ask.Known, ask.Version, ask.Begin = "", sent.Tag, nil
		}
	}
}

// brokeOff reports whether a request failed on its way, not at its target.
func brokeOff(err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && kongproto.IsTransportErrorCode(apiErr.Code)
}

// ReadNodeImage writes a small version of a picture on serverID to dst, from
// this device's disk when it still is the one there. An older Kong makes none:
// the answer is unsupported.
func (g *Manager) ReadNodeImage(ctx context.Context, serverID string, ask kongrpc.ImageAsk, dst io.Writer) (meta kongrpc.ImagePreviewMeta, unsupported bool, err error) {
	files, ok := g.Gateway().(fileReader)
	if !ok {
		return kongrpc.ImagePreviewMeta{}, false, kongrpc.ErrNotConnected
	}
	ask.Node = g.TargetNodeID(serverID)
	if g.onThisDevice(ask.Node) {
		return files.DownloadImagePreview(ctx, ask, dst)
	}
	key := g.smallPictureKey(ask)
	var before kongrpc.ImagePreviewMeta
	tag, content := g.keptFiles().Kept(key, &before)
	asked := ask.Known
	if asked == "" {
		ask.Known = tag
	}
	var arrived bytes.Buffer
	meta, unsupported, err = files.DownloadImagePreview(ctx, ask, io.MultiWriter(&arrived, dst))
	switch {
	case unsupported || err != nil:
	case meta.Unchanged && asked == "":
		_, err = dst.Write(content)
		return before, false, err
	case !meta.Unchanged:
		g.keptFiles().Keep(key, meta.Tag, meta, arrived.Bytes())
	}
	return meta, unsupported, err
}

// KeptNodeImage returns the picture on serverID as this device last got it,
// the small version that ask names or else the picture itself, without asking
// whether it still is that.
func (g *Manager) KeptNodeImage(serverID string, ask kongrpc.ImageAsk) (content []byte, meta kongrpc.ImagePreviewMeta, ok bool) {
	ask.Node = g.TargetNodeID(serverID)
	if tag, content := g.keptFiles().Kept(g.smallPictureKey(ask), &meta); tag != "" {
		return content, meta, true
	}
	tag, content := g.keptFiles().Kept(g.fileKey(ask.Node, ask.Path), nil)
	return content, kongrpc.ImagePreviewMeta{OriginalSize: int64(len(content))}, tag != ""
}

// ReadNodeFileBytes reads up to maxBytes of path on serverID. truncated says
// that the file goes on, and totalSize how long it is.
func (g *Manager) ReadNodeFileBytes(ctx context.Context, serverID, path string, maxBytes int64) (raw []byte, totalSize int64, truncated bool, err error) {
	if maxBytes <= 0 {
		return nil, 0, false, nil
	}
	head := kongrpc.FileHead{Limit: maxBytes}
	sent, err := g.ReadNodeFile(ctx, serverID, kongrpc.FileAsk{Path: path, First: maxBytes}, &head)
	if err != nil && !head.More() {
		return nil, 0, false, err
	}
	raw = head.Bytes()
	totalSize = max(sent.Size, int64(len(raw)))
	return raw, totalSize, head.More() || totalSize > int64(len(raw)), nil
}

// FetchNodeMediaToCache returns the path of a copy of file on this device's
// disk, and gets what is missing of this version.
func (g *Manager) FetchNodeMediaToCache(ctx context.Context, file pathfmt.MediaFile) (string, error) {
	files, ok := g.Gateway().(fileReader)
	if !ok {
		return "", kongrpc.ErrNotConnected
	}
	node, kept := g.TargetNodeID(file.ServerID), g.keptFiles()
	key := g.fileKey(node, file.Path)
	stamp := fmt.Sprintf("%d %d", file.Size, file.ModTime.UnixNano())
	if whole := kept.Complete(key, stamp, false); whole != "" {
		return whole, nil
	}
	fetch := func(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
		begin := ask.Begin
		ask.Begin = func(sent kongrpc.FileSent) error {
			if sent.Tag == "" || sent.Size < 0 {
				// An older Kong names no version: fs.stat did.
				sent.Tag, sent.Size = "stat "+stamp, file.Size
			}
			return begin(sent)
		}
		return throughBreaks(files)(ctx, ask, dst)
	}
	// A file that changes while it is on its way is read once more.
	var err error
	for range 2 {
		_, err = kept.Read(ctx, key, kongrpc.FileAsk{Node: node, Path: file.Path}, &mediaCopy{file: file}, fetch)
		if !errors.Is(err, kongrpc.ErrFileChanged) {
			break
		}
	}
	if err != nil {
		return "", err
	}
	whole := kept.Complete(key, stamp, true)
	if whole == "" {
		return "", errors.New("the file could not be kept on this device")
	}
	return whole, nil
}

// mediaCopy counts what there is of the copy of file, and allows no more of it
// than file does.
type mediaCopy struct {
	file pathfmt.MediaFile
	here int64
}

func (c *mediaCopy) Write(p []byte) (int, error) {
	if err := c.Skip(int64(len(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *mediaCopy) Skip(n int64) error {
	if limit := c.file.MaxBytes; limit > 0 && c.here+n > limit {
		return fmt.Errorf("remote file exceeds %d MiB limit", limit>>20)
	}
	c.here += n
	if c.file.Arrived != nil {
		c.file.Arrived(c.here)
	}
	return nil
}
