//go:build linux && !android

package wsfsmount

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

type linuxFUSEMounter struct {
	stateDir string
}

func newPlatformMounter(stateDir string) Mounter {
	return &linuxFUSEMounter{stateDir: stateDir}
}

func (m *linuxFUSEMounter) CheckAvailable() (bool, string) {
	f, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if err != nil {
		return false, kongproto.AttachedWorkspaceStatusFuseUnavailable
	}
	_ = f.Close()
	return true, kongproto.AttachedWorkspaceStatusReady
}

func (m *linuxFUSEMounter) Mount(_ context.Context, client *wsfsclient.Client, repoName string) (*MountHandle, error) {
	if client == nil {
		return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusFuseUnavailable, "wsfs client is nil")
	}
	if ok, st := m.CheckAvailable(); !ok {
		return nil, wrapUnavailable(st, "/dev/fuse is unavailable or inaccessible")
	}

	att := client.Attachment()
	parentDir, targetPath := mountTargetPath(m.stateDir, att.AttachmentID, repoName)
	if err := os.MkdirAll(targetPath, 0o700); err != nil {
		return nil, err
	}

	root := &wsFuseNode{
		client: client,
		rel:    ".",
	}
	ttl := 500 * time.Millisecond
	opts := &fs.Options{
		EntryTimeout:    &ttl,
		AttrTimeout:     &ttl,
		NegativeTimeout: &ttl,
		NullPermissions: true,
		MountOptions: fuse.MountOptions{
			Name:               "kongws",
			FsName:             "kongws:" + att.AttachmentID,
			AllowOther:         false,
			DisableXAttrs:      true,
			DirectMount:        true,
			DisableReadDirPlus: false,
			MaxWrite:           128 << 10,
		},
	}

	srv, err := fs.Mount(targetPath, root, opts)
	if err != nil {
		// Fall back to fusermount3 when unprivileged user lacks CAP_SYS_ADMIN.
		opts.DirectMount = false
		srv, err = fs.Mount(targetPath, root, opts)
	}
	if err != nil {
		_ = os.RemoveAll(parentDir)
		return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusFuseUnavailable, err.Error())
	}

	go srv.Wait()

	return &MountHandle{
		AttachmentID: att.AttachmentID,
		MountRoot:    targetPath,
		Client:       client,
		unmountFn: func(force bool) error {
			uErr := srv.Unmount()
			if uErr != nil && force {
				_ = exec.Command("fusermount3", "-uz", targetPath).Run()
				_ = exec.Command("umount", "-l", targetPath).Run()
			}
			_ = os.RemoveAll(parentDir)
			return uErr
		},
	}, nil
}

type wsFuseNode struct {
	fs.Inode
	client *wsfsclient.Client
	rel    string
}

var (
	_ fs.NodeLookuper   = (*wsFuseNode)(nil)
	_ fs.NodeGetattrer  = (*wsFuseNode)(nil)
	_ fs.NodeSetattrer  = (*wsFuseNode)(nil)
	_ fs.NodeReaddirer  = (*wsFuseNode)(nil)
	_ fs.NodeOpener     = (*wsFuseNode)(nil)
	_ fs.NodeCreater    = (*wsFuseNode)(nil)
	_ fs.NodeMkdirer    = (*wsFuseNode)(nil)
	_ fs.NodeUnlinker   = (*wsFuseNode)(nil)
	_ fs.NodeRmdirer    = (*wsFuseNode)(nil)
	_ fs.NodeRenamer    = (*wsFuseNode)(nil)
	_ fs.NodeReadlinker = (*wsFuseNode)(nil)
)

func (n *wsFuseNode) childRel(name string) string {
	if n.rel == "" || n.rel == "." {
		return name
	}
	return n.rel + "/" + name
}

func mapWSFSErrToErrno(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	if errors.Is(err, wsfsclient.ErrLinkDown) {
		return syscall.EIO
	}
	if errors.Is(err, wsfsclient.ErrScanStorm) {
		return syscall.EAGAIN
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "not_found"), strings.Contains(msg, "no such file"), strings.Contains(msg, "not found"):
		return syscall.ENOENT
	case strings.Contains(msg, "permission"), strings.Contains(msg, "read-only"), strings.Contains(msg, "refused"):
		return syscall.EACCES
	case strings.Contains(msg, "exist"), strings.Contains(msg, "conflict"):
		return syscall.EEXIST
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"):
		return syscall.ETIMEDOUT
	default:
		return syscall.EIO
	}
}

func fillFuseAttr(st kongproto.WSFSStat, out *fuse.Attr) {
	mode := st.Mode & 0o777
	switch st.Kind {
	case kongproto.WSFSKindDir:
		if mode == 0 {
			mode = 0o755
		}
		out.Mode = fuse.S_IFDIR | mode
	case kongproto.WSFSKindSymlink:
		if mode == 0 {
			mode = 0o777
		}
		out.Mode = fuse.S_IFLNK | mode
	default:
		if mode == 0 {
			mode = 0o644
		}
		out.Mode = fuse.S_IFREG | mode
	}
	if st.ReadOnly {
		out.Mode &^= 0o222
	}
	out.Size = uint64(max(st.Size, 0))
	sec := st.ModTimeUnixMs / 1000
	nsec := (st.ModTimeUnixMs % 1000) * 1e6
	out.Mtime = uint64(sec)
	out.Mtimensec = uint32(nsec)
	out.Ctime = out.Mtime
	out.Ctimensec = out.Mtimensec
	out.Atime = out.Mtime
	out.Atimensec = out.Mtimensec
}

func (n *wsFuseNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	st, err := n.client.Stat(ctx, n.rel)
	if err != nil {
		return mapWSFSErrToErrno(err)
	}
	fillFuseAttr(st, &out.Attr)
	return 0
}

func (n *wsFuseNode) Setattr(ctx context.Context, _ fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if sz, ok := in.GetSize(); ok {
		if err := n.client.Truncate(ctx, n.rel, int64(sz)); err != nil {
			return mapWSFSErrToErrno(err)
		}
	}
	return n.Getattr(ctx, nil, out)
}

func (n *wsFuseNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	rel := n.childRel(name)
	st, err := n.client.Stat(ctx, rel)
	if err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	fillFuseAttr(st, &out.Attr)
	child := &wsFuseNode{client: n.client, rel: rel}
	return n.NewInode(ctx, child, fs.StableAttr{Mode: out.Attr.Mode}), 0
}

func (n *wsFuseNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	entries, err := n.client.ReaddirPlus(ctx, n.rel)
	if err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	list := make([]fuse.DirEntry, 0, len(entries))
	for _, ent := range entries {
		var attr fuse.Attr
		fillFuseAttr(ent.Stat, &attr)
		list = append(list, fuse.DirEntry{
			Name: ent.Name,
			Mode: attr.Mode,
		})
	}
	return fs.NewListDirStream(list), 0
}

func (n *wsFuseNode) Readlink(ctx context.Context) ([]byte, syscall.Errno) {
	st, err := n.client.Stat(ctx, n.rel)
	if err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	if st.SymlinkTarget == "" {
		return nil, syscall.EINVAL
	}
	return []byte(st.SymlinkTarget), 0
}

func (n *wsFuseNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if flags&uint32(os.O_TRUNC) != 0 {
		if err := n.client.Truncate(ctx, n.rel, 0); err != nil {
			return nil, 0, mapWSFSErrToErrno(err)
		}
	}
	return &wsFuseFile{
		client: n.client,
		rel:    n.rel,
		wb:     n.client.NewWriteBuffer(n.rel, false, false, false, nil),
	}, fuse.FOPEN_KEEP_CACHE, 0
}

func (n *wsFuseNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	rel := n.childRel(name)
	m := mode & 0o777
	wb := n.client.NewWriteBuffer(rel, true, flags&uint32(os.O_TRUNC) != 0, flags&uint32(os.O_EXCL) != 0, &m)
	if err := n.client.FlushWriteBuffer(ctx, wb); err != nil {
		return nil, nil, 0, mapWSFSErrToErrno(err)
	}
	st, err := n.client.Stat(ctx, rel)
	if err != nil {
		return nil, nil, 0, mapWSFSErrToErrno(err)
	}
	fillFuseAttr(st, &out.Attr)
	child := &wsFuseNode{client: n.client, rel: rel}
	inode := n.NewInode(ctx, child, fs.StableAttr{Mode: out.Attr.Mode})
	return inode, &wsFuseFile{
		client: n.client,
		rel:    rel,
		wb:     n.client.NewWriteBuffer(rel, false, false, false, nil),
	}, 0, 0
}

func (n *wsFuseNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	rel := n.childRel(name)
	if err := n.client.Mkdir(ctx, rel, mode&0o777, false); err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	st, err := n.client.Stat(ctx, rel)
	if err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	fillFuseAttr(st, &out.Attr)
	child := &wsFuseNode{client: n.client, rel: rel}
	return n.NewInode(ctx, child, fs.StableAttr{Mode: out.Attr.Mode}), 0
}

func (n *wsFuseNode) Unlink(ctx context.Context, name string) syscall.Errno {
	return mapWSFSErrToErrno(n.client.Remove(ctx, n.childRel(name), false))
}

func (n *wsFuseNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	return mapWSFSErrToErrno(n.client.Remove(ctx, n.childRel(name), false))
}

func (n *wsFuseNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	np, ok := newParent.(*wsFuseNode)
	if !ok {
		return syscall.EXDEV
	}
	_ = flags
	oldRel := n.childRel(name)
	newRel := np.childRel(newName)
	return mapWSFSErrToErrno(n.client.Rename(ctx, oldRel, newRel, true))
}

type wsFuseFile struct {
	mu     sync.Mutex
	client *wsfsclient.Client
	rel    string
	wb     *wsfsclient.WriteBuffer
}

var (
	_ fs.FileReader   = (*wsFuseFile)(nil)
	_ fs.FileWriter   = (*wsFuseFile)(nil)
	_ fs.FileFlusher  = (*wsFuseFile)(nil)
	_ fs.FileFsyncer  = (*wsFuseFile)(nil)
	_ fs.FileReleaser = (*wsFuseFile)(nil)
)

func (f *wsFuseFile) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	f.mu.Lock()
	_ = f.client.FlushWriteBuffer(ctx, f.wb)
	f.mu.Unlock()

	data, eof, err := f.client.ReadAt(ctx, f.rel, off, len(dest))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, mapWSFSErrToErrno(err)
	}
	_ = eof
	return fuse.ReadResultData(data), 0
}

func (f *wsFuseFile) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.client.StageWrite(ctx, f.wb, off, data); err != nil {
		return 0, mapWSFSErrToErrno(err)
	}
	return uint32(len(data)), 0
}

func (f *wsFuseFile) Flush(ctx context.Context) syscall.Errno {
	f.mu.Lock()
	defer f.mu.Unlock()
	return mapWSFSErrToErrno(f.client.FlushWriteBuffer(ctx, f.wb))
}

func (f *wsFuseFile) Fsync(ctx context.Context, _ uint32) syscall.Errno {
	return f.Flush(ctx)
}

func (f *wsFuseFile) Release(ctx context.Context) syscall.Errno {
	return f.Flush(ctx)
}

// OpenFileSystemExtensionsSettings is macOS-only.
func OpenFileSystemExtensionsSettings() error {
	return errors.ErrUnsupported
}

// cleanLeftoverLinuxMounts best-effort unmounts stale kongws mounts inside stateDir on startup.
func CleanOrphanMounts(stateDir string) {
	wsDir := filepath.Join(strings.TrimSpace(stateDir), "ws")
	entries, err := os.ReadDir(wsDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		attDir := filepath.Join(wsDir, ent.Name())
		subEntries, err := os.ReadDir(attDir)
		if err == nil {
			for _, sub := range subEntries {
				mp := filepath.Join(attDir, sub.Name())
				_ = syscall.Unmount(mp, syscall.MNT_DETACH)
			}
		}
		_ = os.RemoveAll(attDir)
	}
}
