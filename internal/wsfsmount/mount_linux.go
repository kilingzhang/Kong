//go:build linux && !android

package wsfsmount

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"slices"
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

// TargetPath implements Mounter.
func (m *linuxFUSEMounter) TargetPath(attachmentID, repoName string) string {
	_, target := mountTargetPath(m.stateDir, attachmentID, repoName)
	return target
}

func (m *linuxFUSEMounter) Mount(_ context.Context, client *wsfsclient.Client, repoName string) (*MountHandle, error) {
	if client == nil {
		return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusFuseUnavailable, "wsfs client is nil")
	}
	client.TuneForOSMount()
	if ok, st := m.CheckAvailable(); !ok {
		return nil, wrapUnavailable(st, "/dev/fuse is unavailable or inaccessible")
	}

	att := client.Attachment()
	parentDir, targetPath := mountTargetPath(m.stateDir, att.AttachmentID, repoName)
	if err := os.MkdirAll(targetPath, 0o700); err != nil {
		return nil, err
	}

	root := &wsFuseNode{client: client, handles: &fuseHandles{}}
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
		removeMountPoint(parentDir, targetPath)
		return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusFuseUnavailable, err.Error())
	}

	go srv.Wait()

	return &MountHandle{
		AttachmentID: att.AttachmentID,
		MountRoot:    targetPath,
		Client:       client,
		unmountFn: func(bool) error {
			uErr := srv.Unmount()
			if uErr != nil {
				// A program still has a file or its working folder in it.
				_ = exec.Command("fusermount3", "-uz", targetPath).Run()
				_ = exec.Command("umount", "-l", targetPath).Run()
			}
			removeMountPoint(parentDir, targetPath)
			return uErr
		},
	}, nil
}

// wsFuseNode is one file or directory of the workspace as the kernel knows
// it. Its path is not stored: the kernel library keeps the tree of nodes
// current across a rename, so the path is read from the tree each time.
type wsFuseNode struct {
	fs.Inode
	client  *wsfsclient.Client
	handles *fuseHandles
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
	_ fs.NodeSymlinker  = (*wsFuseNode)(nil)
	_ fs.NodeLinker     = (*wsFuseNode)(nil)
)

// rel is the path of the node inside the workspace. The node must still
// have its place in the tree, as attached reports.
func (n *wsFuseNode) rel() string {
	rel := n.Path(n.Root())
	if rel == "" {
		return "."
	}
	return rel
}

// attached reports whether the node still has a place in the tree of nodes.
// A file that was removed or replaced while a program keeps it open has
// none.
func (n *wsFuseNode) attached() bool {
	if n.IsRoot() {
		return true
	}
	_, parent := n.Parent()
	return parent != nil
}

// childRel is the path of the entry called name inside the node.
func (n *wsFuseNode) childRel(name string) string {
	return path.Join(n.rel(), name)
}

func (n *wsFuseNode) childNode() *wsFuseNode {
	return &wsFuseNode{client: n.client, handles: n.handles}
}

// sizeWithPending is the length of the file at rel as a program sees it: the
// length on the workspace host, or the end of the writes still waiting in
// an open handle when those reach further.
func (n *wsFuseNode) sizeWithPending(rel string, st kongproto.WSFSStat) kongproto.WSFSStat {
	if st.Kind == kongproto.WSFSKindFile {
		st.Size = max(st.Size, n.handles.pendingExtent(rel))
	}
	return st
}

func mapWSFSErrToErrno(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	switch wsfsclient.ClassifyError(err) {
	case wsfsclient.ErrorKindNotFound:
		return syscall.ENOENT
	case wsfsclient.ErrorKindExist:
		return syscall.EEXIST
	case wsfsclient.ErrorKindPermission:
		return syscall.EACCES
	case wsfsclient.ErrorKindNotEmpty:
		return syscall.ENOTEMPTY
	case wsfsclient.ErrorKindIsDirectory:
		return syscall.EISDIR
	case wsfsclient.ErrorKindNotDirectory:
		return syscall.ENOTDIR
	case wsfsclient.ErrorKindInvalid:
		return syscall.EINVAL
	case wsfsclient.ErrorKindLinkDown:
		return syscall.ETIMEDOUT
	case wsfsclient.ErrorKindBusy:
		return syscall.EBUSY
	case wsfsclient.ErrorKindTooLarge:
		return syscall.EFBIG
	case wsfsclient.ErrorKindNoSpace:
		return syscall.ENOSPC
	case wsfsclient.ErrorKindUnsupported:
		return syscall.EOPNOTSUPP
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
	fillFuseTimes(st.ModTimeUnixMs, &out.Mtime, &out.Mtimensec)
	fillFuseTimes(st.AccessTimeUnixMs, &out.Atime, &out.Atimensec)
	out.Ctime = out.Mtime
	out.Ctimensec = out.Mtimensec
}

func fillFuseTimes(unixMs int64, sec *uint64, nsec *uint32) {
	if unixMs <= 0 {
		return
	}
	*sec = uint64(unixMs / 1000)
	*nsec = uint32((unixMs % 1000) * 1e6)
}

func (n *wsFuseNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.attached() {
		return syscall.ENOENT
	}
	rel := n.rel()
	st, err := n.client.Stat(ctx, rel)
	if err != nil {
		return mapWSFSErrToErrno(err)
	}
	fillFuseAttr(n.sizeWithPending(rel, st), &out.Attr)
	return 0
}

func (n *wsFuseNode) Setattr(ctx context.Context, _ fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if !n.attached() {
		return syscall.ENOENT
	}
	rel := n.rel()
	if sz, ok := in.GetSize(); ok {
		// What was written through an open handle is sent before the
		// cut, so that the flush of that handle does not bring it back.
		if err := n.handles.flush(ctx, rel); err != nil {
			return mapWSFSErrToErrno(err)
		}
		if err := n.client.Truncate(ctx, rel, int64(sz)); err != nil {
			return mapWSFSErrToErrno(err)
		}
	}
	req := wsfsclient.SetAttrRequest{}
	if in.Valid&fuse.FATTR_MODE != 0 {
		mode := in.Mode & 0o777
		req.Mode = &mode
	}
	now := time.Now().UnixMilli()
	if in.Valid&fuse.FATTR_MTIME != 0 {
		ms := now
		if in.Valid&fuse.FATTR_MTIME_NOW == 0 {
			ms = int64(in.Mtime)*1000 + int64(in.Mtimensec)/1e6
		}
		req.ModTimeUnixMs = &ms
	}
	if in.Valid&fuse.FATTR_ATIME != 0 {
		ms := now
		if in.Valid&fuse.FATTR_ATIME_NOW == 0 {
			ms = int64(in.Atime)*1000 + int64(in.Atimensec)/1e6
		}
		req.AccessTimeUnixMs = &ms
	}
	if req.Mode != nil || req.ModTimeUnixMs != nil || req.AccessTimeUnixMs != nil {
		if _, err := n.client.SetAttr(ctx, rel, req); err != nil {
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
	fillFuseAttr(n.sizeWithPending(rel, st), &out.Attr)
	return n.NewInode(ctx, n.childNode(), fs.StableAttr{Mode: out.Attr.Mode}), 0
}

func (n *wsFuseNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	entries, err := n.client.ReaddirPlus(ctx, n.rel())
	if err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	// The workspace host lists names only. The two entries of the
	// directory itself are what programs reading a directory in pieces
	// expect first, and the kernel leaves them to the file system.
	list := make([]fuse.DirEntry, 0, len(entries)+2)
	dotdot := fuse.DirEntry{Mode: fuse.S_IFDIR | 0o755, Name: ".."}
	if _, parent := n.Parent(); parent != nil {
		dotdot.Mode, dotdot.Ino = parent.Mode(), parent.StableAttr().Ino
	}
	list = append(list, fuse.DirEntry{Mode: n.Mode(), Name: ".", Ino: n.StableAttr().Ino}, dotdot)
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
	st, err := n.client.Stat(ctx, n.rel())
	if err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	if st.SymlinkTarget == "" {
		return nil, syscall.EINVAL
	}
	return []byte(st.SymlinkTarget), 0
}

func (n *wsFuseNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	rel := n.rel()
	if flags&uint32(os.O_TRUNC) != 0 {
		// An open handle may hold what was written to the file. The
		// truncation discards that, so the handle is emptied first and
		// does not write it back later.
		if err := n.handles.flush(ctx, rel); err != nil {
			return nil, 0, mapWSFSErrToErrno(err)
		}
		if err := n.client.Truncate(ctx, rel, 0); err != nil {
			return nil, 0, mapWSFSErrToErrno(err)
		}
	}
	// Without FOPEN_KEEP_CACHE the kernel drops its copy of the file each
	// time it is opened, so an edit made on the workspace host is read on
	// the next open.
	f := newFuseFile(n, n.client.NewWriteBuffer(rel, false, false, false, nil))
	n.handles.add(f)
	return f, 0, 0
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
	fillFuseAttr(n.sizeWithPending(rel, st), &out.Attr)
	// The new file takes the name. What a program wrote to the previous
	// file of that name, through a handle it still keeps open, went with
	// that file.
	n.handles.discard(rel)
	child := n.childNode()
	inode := n.NewInode(ctx, child, fs.StableAttr{Mode: out.Attr.Mode})
	f := newFuseFile(child, n.client.NewWriteBuffer(rel, false, false, false, nil))
	n.handles.add(f)
	return inode, f, 0, 0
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
	return n.NewInode(ctx, n.childNode(), fs.StableAttr{Mode: out.Attr.Mode}), 0
}

func (n *wsFuseNode) Unlink(ctx context.Context, name string) syscall.Errno {
	rel := n.childRel(name)
	errno := mapWSFSErrToErrno(n.client.Remove(ctx, rel, false))
	if errno == 0 {
		n.handles.discard(rel)
	}
	return errno
}

func (n *wsFuseNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	rel := n.childRel(name)
	errno := mapWSFSErrToErrno(n.client.Remove(ctx, rel, false))
	if errno == 0 {
		n.handles.discard(rel)
	}
	return errno
}

// The flags renameat(2) takes, from the kernel's linux/fs.h.
const (
	renameNoReplace = 1 << 0
	renameExchange  = 1 << 1
)

func (n *wsFuseNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	np, ok := newParent.(*wsFuseNode)
	if !ok {
		return syscall.EXDEV
	}
	if flags&renameExchange != 0 {
		return syscall.EINVAL
	}
	oldRel := n.childRel(name)
	newRel := np.childRel(newName)
	if oldRel == newRel {
		return 0
	}
	moved := n.handles.at(oldRel)
	// The name the file now has held another file, which is gone with
	// the handles kept open to it. They are picked before the moved
	// handles are held, so that a move of a directory onto its own
	// subtree, which the workspace host refuses, cannot lock a handle
	// twice.
	var replaced []*wsFuseFile
	for _, h := range n.handles.at(newRel) {
		if !slices.ContainsFunc(moved, func(m *wsFuseFile) bool { return m == h }) {
			replaced = append(replaced, h)
		}
	}
	// A program may keep the moved file open. Its handle follows the
	// file to the new name, and what was written through it is sent
	// before the move. The handles are held until the move is over, so
	// that nothing is written to either name meanwhile.
	for _, h := range moved {
		h.mu.Lock()
	}
	defer func() {
		for _, h := range moved {
			h.mu.Unlock()
		}
	}()
	for _, h := range moved {
		if h.gone {
			continue
		}
		if err := h.client.FlushWriteBuffer(ctx, h.wb); err != nil {
			return mapWSFSErrToErrno(err)
		}
	}
	if err := n.client.Rename(ctx, oldRel, newRel, flags&renameNoReplace == 0); err != nil {
		return mapWSFSErrToErrno(err)
	}
	discardAll(replaced)
	for _, h := range moved {
		if h.gone {
			continue
		}
		h.wb = h.client.NewWriteBuffer(newRel+strings.TrimPrefix(h.node.rel(), oldRel), false, false, false, nil)
	}
	return 0
}

func (n *wsFuseNode) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	rel := n.childRel(name)
	st, err := n.client.Symlink(ctx, rel, target)
	if err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	fillFuseAttr(st, &out.Attr)
	return n.NewInode(ctx, n.childNode(), fs.StableAttr{Mode: out.Attr.Mode}), 0
}

func (n *wsFuseNode) Link(_ context.Context, _ fs.InodeEmbedder, _ string, _ *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	// The workspace protocol has no hard link. EXDEV is what a local file
	// system reports for a link it cannot make, and tools that see it copy
	// the file instead.
	return nil, syscall.EXDEV
}

// fuseHandles lists the files a program has open in one mount. An operation
// that reaches a file by its path sends the writes still waiting in its
// handles first, because until then only the handle that wrote them knows
// about them.
type fuseHandles struct {
	mu      sync.Mutex
	handles []*wsFuseFile
}

func (t *fuseHandles) add(f *wsFuseFile) {
	t.mu.Lock()
	t.handles = append(t.handles, f)
	t.mu.Unlock()
}

func (t *fuseHandles) remove(f *wsFuseFile) {
	t.mu.Lock()
	for i, h := range t.handles {
		if h == f {
			t.handles = append(t.handles[:i], t.handles[i+1:]...)
			break
		}
	}
	t.mu.Unlock()
}

// at lists the open handles of the file at rel and of the files below it.
func (t *fuseHandles) at(rel string) []*wsFuseFile {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*wsFuseFile
	for _, h := range t.handles {
		if !h.node.attached() {
			continue
		}
		if hRel := h.node.rel(); hRel == rel || strings.HasPrefix(hRel, rel+"/") {
			out = append(out, h)
		}
	}
	return out
}

// pendingExtent is the end of the writes waiting in the open handles of rel.
func (t *fuseHandles) pendingExtent(rel string) int64 {
	var end int64
	for _, h := range t.at(rel) {
		h.mu.Lock()
		if h.wb != nil {
			end = max(end, h.wb.PendingExtent())
		}
		h.mu.Unlock()
	}
	return end
}

// flush sends the writes waiting in every open handle of rel.
func (t *fuseHandles) flush(ctx context.Context, rel string) error {
	for _, h := range t.at(rel) {
		if err := h.flush(ctx); err != nil {
			return err
		}
	}
	return nil
}

// discard empties the open handles of rel and of the files below it, for a
// name that now holds another file or nothing. Their writes are accepted
// and dropped from here on, as they would reach a file without a name.
func (t *fuseHandles) discard(rel string) {
	discardAll(t.at(rel))
}

func discardAll(handles []*wsFuseFile) {
	for _, h := range handles {
		h.mu.Lock()
		h.gone = true
		h.wb = nil
		h.mu.Unlock()
	}
}

type wsFuseFile struct {
	mu     sync.Mutex
	node   *wsFuseNode
	client *wsfsclient.Client
	wb     *wsfsclient.WriteBuffer
	// gone is set once the file was removed or replaced while this handle
	// stayed open. wb is nil from then on.
	gone bool
}

var (
	_ fs.FileReader   = (*wsFuseFile)(nil)
	_ fs.FileWriter   = (*wsFuseFile)(nil)
	_ fs.FileFlusher  = (*wsFuseFile)(nil)
	_ fs.FileFsyncer  = (*wsFuseFile)(nil)
	_ fs.FileReleaser = (*wsFuseFile)(nil)
)

func newFuseFile(n *wsFuseNode, wb *wsfsclient.WriteBuffer) *wsFuseFile {
	return &wsFuseFile{node: n, client: n.client, wb: wb}
}

// flush sends the writes waiting in this handle.
func (f *wsFuseFile) flush(ctx context.Context) error {
	f.mu.Lock()
	wb := f.wb
	f.mu.Unlock()
	return f.client.FlushWriteBuffer(ctx, wb)
}

// rel is the path of the open file, or false once the file is gone.
func (f *wsFuseFile) rel() (string, bool) {
	if !f.node.attached() {
		return "", false
	}
	return f.node.rel(), true
}

func (f *wsFuseFile) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	rel, ok := f.rel()
	if !ok {
		return nil, syscall.ENOENT
	}
	// Another handle of the same file may hold what was written to it.
	if err := f.node.handles.flush(ctx, rel); err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	data, _, err := f.client.ReadAt(ctx, rel, off, len(dest))
	if err != nil {
		return nil, mapWSFSErrToErrno(err)
	}
	return fuse.ReadResultData(data), 0
}

func (f *wsFuseFile) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone {
		return uint32(len(data)), 0
	}
	if err := f.client.StageWrite(ctx, f.wb, off, data); err != nil {
		return 0, mapWSFSErrToErrno(err)
	}
	return uint32(len(data)), 0
}

func (f *wsFuseFile) Flush(ctx context.Context) syscall.Errno {
	return mapWSFSErrToErrno(f.flush(ctx))
}

func (f *wsFuseFile) Fsync(ctx context.Context, _ uint32) syscall.Errno {
	if errno := f.Flush(ctx); errno != 0 {
		return errno
	}
	rel, ok := f.rel()
	if !ok {
		return 0
	}
	return mapWSFSErrToErrno(f.client.Sync(ctx, rel))
}

func (f *wsFuseFile) Release(ctx context.Context) syscall.Errno {
	defer f.node.handles.remove(f)
	return f.Flush(ctx)
}

// OpenMountSetup has no guided setup on Linux: /dev/fuse comes from the kernel
// module and the fuse3 package, which Kong cannot enable for the user.
func OpenMountSetup() error {
	return errors.ErrUnsupported
}

// CleanOrphanMounts unmounts leftover FUSE mounts in <stateDir>/ws on startup.
func CleanOrphanMounts(stateDir string) {
	cleanMountPoints(stateDir, func(targetPath string) {
		if syscall.Unmount(targetPath, syscall.MNT_DETACH) != nil {
			// Without root only the helper may unmount.
			_ = exec.Command("fusermount3", "-uz", targetPath).Run()
		}
	})
}
