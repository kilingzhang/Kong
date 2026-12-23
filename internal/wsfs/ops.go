//go:build !ios && !android

package wsfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
)

const (
	maxSingleReadBytes    = 4 << 20
	maxBulkReadChunkBytes = 1 << 20
	maxWritePayloadBytes  = 8 << 20
	maxIdempotentKeyCache = 256
	maxSymlinkTargetBytes = 4096
)

func toWSFSKind(mode fs.FileMode) string {
	switch {
	case mode&fs.ModeSymlink != 0:
		return kongproto.WSFSKindSymlink
	case mode.IsDir():
		return kongproto.WSFSKindDir
	default:
		return kongproto.WSFSKindFile
	}
}

func fileInfoToStat(name string, info fs.FileInfo, readOnly bool, symlinkTarget string) kongproto.WSFSStat {
	kind := toWSFSKind(info.Mode())
	size := info.Size()
	if kind == kongproto.WSFSKindDir {
		size = 0
	}
	modMs := info.ModTime().UnixMilli()
	return kongproto.WSFSStat{
		Name:             name,
		Kind:             kind,
		Size:             size,
		Mode:             uint32(info.Mode().Perm()),
		ModTimeUnixMs:    modMs,
		AccessTimeUnixMs: accessTimeUnixMs(info),
		Version:          strconv.FormatInt(info.ModTime().UnixNano(), 36) + ":" + strconv.FormatInt(size, 36),
		SymlinkTarget:    symlinkTarget,
		ReadOnly:         readOnly,
		OnDemandOnly:     kind == kongproto.WSFSKindFile && size > kongproto.WSFSDefaultCacheBypassBytes,
	}
}

// Stat implements `wsfs.stat`.
func (s *LeaseStore) Stat(in kongproto.WSFSStatInput) (kongproto.WSFSStatOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSStatOutput{}, err
	}
	t, err := lease.resolveTarget(in.RootAlias, in.Path, false)
	if err != nil {
		return kongproto.WSFSStatOutput{}, err
	}
	if t.virtualGitSub != "" {
		st, err := lease.virtualGitStat(t.virtualGitSub)
		if err != nil {
			return kongproto.WSFSStatOutput{}, err
		}
		return kongproto.WSFSStatOutput{Stat: st, WorkspaceGen: lease.watcher.currentGen()}, nil
	}
	var info fs.FileInfo
	var symTarget string
	if t.isWildcard {
		if t.absHostPath == "" {
			return kongproto.WSFSStatOutput{
				Stat:         kongproto.WSFSStat{Name: "*", Kind: kongproto.WSFSKindDir, Mode: 0555, ReadOnly: true},
				WorkspaceGen: lease.watcher.currentGen(),
			}, nil
		}
		info, err = os.Lstat(t.absHostPath)
		if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			symTarget, _ = os.Readlink(t.absHostPath)
		}
	} else {
		info, err = t.root.Lstat(t.rel)
		if err == nil && lease.watchHanded(t, info) || errors.Is(err, fs.ErrNotExist) && lease.watchAsked(t) {
			info, err = t.root.Lstat(t.rel)
		}
		if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			symTarget, _ = t.root.Readlink(t.rel)
		}
	}
	if err != nil {
		return kongproto.WSFSStatOutput{}, err
	}
	name := filepath.Base(t.rel)
	if t.rel == "." {
		name = lease.Attachment.RepoName
	}
	return kongproto.WSFSStatOutput{
		Stat:         fileInfoToStat(name, info, t.readOnly, symTarget),
		WorkspaceGen: lease.watcher.currentGen(),
	}, nil
}

// ReaddirPlus implements `wsfs.readdir_plus`.
func (s *LeaseStore) ReaddirPlus(in kongproto.WSFSReaddirPlusInput) (kongproto.WSFSReaddirPlusOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSReaddirPlusOutput{}, err
	}
	t, err := lease.resolveTarget(in.RootAlias, in.Path, false)
	if err != nil {
		return kongproto.WSFSReaddirPlusOutput{}, err
	}
	limit := in.Limit
	if limit <= 0 || limit > kongproto.WSFSDefaultReaddirLimit {
		limit = kongproto.WSFSDefaultReaddirLimit
	}
	cursor := max(in.Cursor, 0)

	if t.virtualGitSub != "" {
		entries, err := lease.virtualGitReaddir(t.virtualGitSub)
		if err != nil {
			return kongproto.WSFSReaddirPlusOutput{}, err
		}
		return paginateDirEntries(entries, cursor, limit, lease.watcher.currentGen()), nil
	}

	var dirEntries []fs.DirEntry
	if t.isWildcard {
		if t.absHostPath == "" {
			entries := windowsDriveEntries()
			return paginateDirEntries(entries, cursor, limit, lease.watcher.currentGen()), nil
		}
		dirEntries, err = os.ReadDir(t.absHostPath)
	} else {
		f, openErr := t.root.Open(t.rel)
		if openErr != nil {
			return kongproto.WSFSReaddirPlusOutput{}, openErr
		}
		dirEntries, err = f.ReadDir(-1)
		_ = f.Close()
	}
	if err != nil {
		return kongproto.WSFSReaddirPlusOutput{}, err
	}

	entries := make([]kongproto.WSFSDirEntry, 0, len(dirEntries)+1)
	for _, de := range dirEntries {
		name := de.Name()
		if t.rootAlias == "" && t.rel == "." && name == ".git" {
			gitStat, gErr := lease.virtualGitStat(".")
			if gErr == nil {
				entries = append(entries, kongproto.WSFSDirEntry{Name: ".git", Stat: gitStat})
			}
			continue
		}
		entryRel := name
		if t.rel != "." {
			entryRel = t.rel + "/" + name
		}
		if t.rootAlias == "" && lease.withholds(entryRel) {
			continue
		}
		var info fs.FileInfo
		var symTarget string
		if t.isWildcard {
			full := filepath.Join(t.absHostPath, name)
			info, err = os.Lstat(full)
			if err == nil && info.Mode()&fs.ModeSymlink != 0 {
				symTarget, _ = os.Readlink(full)
			}
		} else {
			info, err = t.root.Lstat(entryRel)
			if err == nil && len(dirEntries) <= maxWatchedListing {
				entry := t
				entry.rel = entryRel
				if lease.watchHanded(entry, info) {
					info, err = t.root.Lstat(entryRel)
				}
			}
			if err == nil && info.Mode()&fs.ModeSymlink != 0 {
				symTarget, _ = t.root.Readlink(entryRel)
			}
		}
		if err != nil {
			continue
		}
		entries = append(entries, kongproto.WSFSDirEntry{
			Name: name,
			Stat: fileInfoToStat(name, info, t.readOnly, symTarget),
		})
	}
	slices.SortFunc(entries, func(a, b kongproto.WSFSDirEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
	return paginateDirEntries(entries, cursor, limit, lease.watcher.currentGen()), nil
}

func paginateDirEntries(entries []kongproto.WSFSDirEntry, cursor, limit int, gen uint64) kongproto.WSFSReaddirPlusOutput {
	if cursor >= len(entries) {
		return kongproto.WSFSReaddirPlusOutput{
			Entries:      []kongproto.WSFSDirEntry{},
			WorkspaceGen: gen,
		}
	}
	end := min(cursor+limit, len(entries))
	hasMore := end < len(entries)
	nextCursor := 0
	if hasMore {
		nextCursor = end
	}
	return kongproto.WSFSReaddirPlusOutput{
		Entries:      entries[cursor:end],
		NextCursor:   nextCursor,
		HasMore:      hasMore,
		WorkspaceGen: gen,
	}
}

func windowsDriveEntries() []kongproto.WSFSDirEntry {
	var entries []kongproto.WSFSDirEntry
	for ch := byte('A'); ch <= 'Z'; ch++ {
		driveRoot := string(ch) + `:\`
		if info, err := os.Stat(driveRoot); err == nil && info.IsDir() {
			name := string(ch)
			entries = append(entries, kongproto.WSFSDirEntry{
				Name: name,
				Stat: fileInfoToStat(name, info, true, ""),
			})
		}
	}
	return entries
}

// Read implements `wsfs.read` and `wsfs.read_bulk`.
func (s *LeaseStore) Read(in kongproto.WSFSReadInput, bulk bool) (kongproto.WSFSReadOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSReadOutput{}, err
	}
	t, err := lease.resolveTarget(in.RootAlias, in.Path, false)
	if err != nil {
		return kongproto.WSFSReadOutput{}, err
	}
	if in.Offset < 0 {
		return kongproto.WSFSReadOutput{}, ErrInvalidPath
	}
	reqLen := in.Length
	capBytes := kongproto.WSFSDefaultReadChunkBytes
	if bulk {
		capBytes = maxSingleReadBytes
	} else {
		capBytes = maxBulkReadChunkBytes
	}
	if reqLen <= 0 || reqLen > capBytes {
		reqLen = capBytes
	}

	if t.virtualGitSub != "" {
		raw, st, gErr := lease.virtualGitRead(t.virtualGitSub)
		if gErr != nil {
			return kongproto.WSFSReadOutput{}, gErr
		}
		if in.Offset >= int64(len(raw)) {
			return kongproto.WSFSReadOutput{Data: []byte{}, EOF: true, Stat: st, WorkspaceGen: lease.watcher.currentGen()}, nil
		}
		end := min(int(in.Offset)+reqLen, len(raw))
		return kongproto.WSFSReadOutput{
			Data:         raw[in.Offset:end],
			EOF:          end >= len(raw),
			Stat:         st,
			WorkspaceGen: lease.watcher.currentGen(),
		}, nil
	}

	var f *os.File
	if t.isWildcard {
		f, err = os.Open(t.absHostPath)
	} else {
		f, err = t.root.Open(t.rel)
	}
	if err != nil {
		return kongproto.WSFSReadOutput{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return kongproto.WSFSReadOutput{}, err
	}
	if info.IsDir() {
		return kongproto.WSFSReadOutput{}, fmt.Errorf("cannot read directory %q as file", t.rel)
	}
	lease.watchHanded(t, info)

	buf := make([]byte, reqLen)
	n, rErr := f.ReadAt(buf, in.Offset)
	if rErr != nil && rErr != io.EOF {
		return kongproto.WSFSReadOutput{}, rErr
	}
	eof := rErr == io.EOF || in.Offset+int64(n) >= info.Size()
	return kongproto.WSFSReadOutput{
		Data:         buf[:n],
		EOF:          eof,
		Stat:         fileInfoToStat(filepath.Base(t.rel), info, t.readOnly, ""),
		WorkspaceGen: lease.watcher.currentGen(),
	}, nil
}

// Write implements `wsfs.write`, preserving existing POSIX file modes and
// honoring idempotency keys, truncate/exclusive flags, and write_seq tracking.
func (s *LeaseStore) Write(in kongproto.WSFSWriteInput) (kongproto.WSFSWriteOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSWriteOutput{}, err
	}
	if len(in.Data) > maxWritePayloadBytes {
		return kongproto.WSFSWriteOutput{}, fmt.Errorf("write payload exceeds %d bytes", maxWritePayloadBytes)
	}
	if in.Offset < 0 {
		return kongproto.WSFSWriteOutput{}, ErrInvalidPath
	}
	t, err := lease.resolveTarget(in.RootAlias, in.Path, true)
	if err != nil {
		return kongproto.WSFSWriteOutput{}, err
	}

	if key := strings.TrimSpace(in.IdempotencyKey); key != "" {
		lease.mu.Lock()
		if cached, ok := lease.idempKeys[key]; ok {
			lease.mu.Unlock()
			return cached, nil
		}
		lease.mu.Unlock()
	}

	// The fs event of this write can reach the watcher before bumpWrite
	// records its self-echo; hold the mutation open until the echo exists.
	lease.watcher.beginMutation()
	defer lease.watcher.endMutation()

	flags := os.O_RDWR
	if in.Create {
		flags |= os.O_CREATE
	}
	if in.Exclusive {
		flags |= os.O_CREATE | os.O_EXCL
	}
	if in.Truncate && in.TruncateSize == nil && in.Offset == 0 {
		flags |= os.O_TRUNC
	}

	perm := fs.FileMode(0644)
	if in.Mode != nil && *in.Mode != 0 {
		perm = fs.FileMode(*in.Mode).Perm()
	} else {
		// Preserve existing POSIX permission bits when editing an existing file.
		var existingInfo fs.FileInfo
		if t.isWildcard {
			existingInfo, _ = os.Lstat(t.absHostPath)
		} else {
			existingInfo, _ = t.root.Lstat(t.rel)
		}
		if existingInfo != nil {
			perm = existingInfo.Mode().Perm()
		}
	}

	f, err := lease.openForWrite(t, flags, perm)
	if err != nil {
		return kongproto.WSFSWriteOutput{}, err
	}
	if info, err := f.Stat(); err == nil {
		lease.watchHanded(t, info)
	}

	var written int
	var wErr error
	if in.TruncateSize != nil && *in.TruncateSize >= 0 {
		wErr = f.Truncate(*in.TruncateSize)
	} else if in.Truncate && in.Offset != 0 {
		// The file was opened truncated and its first write starts away
		// from the beginning, so cutting cannot ride on the open.
		wErr = f.Truncate(0)
	}
	if wErr == nil && len(in.Data) > 0 {
		written, wErr = f.WriteAt(in.Data, in.Offset)
	}
	if wErr == nil && in.Mode != nil && *in.Mode != 0 {
		_ = f.Chmod(fs.FileMode(*in.Mode).Perm())
	}
	if wErr == nil {
		// A mount leaves the flush to wsfs.sync: flushing on every small
		// write costs a disk round trip each, as a local disk does not.
		if !in.DeferSync {
			_ = f.Sync()
		}
	}
	var info fs.FileInfo
	var seq, gen uint64
	if wErr == nil {
		// Several writes to one file can run at once. Looking at the file
		// and numbering the write together makes the highest number carry
		// the newest size and date.
		lease.numberMu.Lock()
		if info, wErr = f.Stat(); wErr == nil {
			seq, gen = lease.bumpWrite(t.rel)
		}
		lease.numberMu.Unlock()
	}
	_ = f.Close()
	if wErr != nil {
		return kongproto.WSFSWriteOutput{}, wErr
	}
	out := kongproto.WSFSWriteOutput{
		Written:      written,
		WriteSeq:     seq,
		WorkspaceGen: gen,
		Stat:         fileInfoToStat(filepath.Base(t.rel), info, false, ""),
	}
	if key := strings.TrimSpace(in.IdempotencyKey); key != "" {
		lease.recordIdempotency(key, out)
	}
	return out, nil
}

// Mkdir implements `wsfs.mkdir`.
func (s *LeaseStore) Mkdir(in kongproto.WSFSMkdirInput) (kongproto.WSFSMkdirOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSMkdirOutput{}, err
	}
	t, err := lease.resolveTarget(in.RootAlias, in.Path, true)
	if err != nil {
		return kongproto.WSFSMkdirOutput{}, err
	}
	lease.watcher.beginMutation()
	defer lease.watcher.endMutation()
	perm := fs.FileMode(0755)
	if in.Mode != 0 {
		perm = fs.FileMode(in.Mode).Perm()
	}
	if t.isWildcard {
		if in.All {
			err = os.MkdirAll(t.absHostPath, perm)
		} else {
			err = os.Mkdir(t.absHostPath, perm)
		}
	} else {
		if in.All {
			err = t.root.MkdirAll(t.rel, perm)
		} else {
			err = t.root.Mkdir(t.rel, perm)
		}
	}
	if err != nil {
		return kongproto.WSFSMkdirOutput{}, err
	}
	_ = lease.watcher.addDirTree(t.absHostPath)
	var info fs.FileInfo
	if t.isWildcard {
		info, err = os.Lstat(t.absHostPath)
	} else {
		info, err = t.root.Lstat(t.rel)
	}
	if err != nil {
		return kongproto.WSFSMkdirOutput{}, err
	}
	seq, gen := lease.bumpWrite(t.rel)
	return kongproto.WSFSMkdirOutput{
		WriteSeq:     seq,
		WorkspaceGen: gen,
		Stat:         fileInfoToStat(filepath.Base(t.rel), info, false, ""),
	}, nil
}

// Rename implements `wsfs.rename`.
func (s *LeaseStore) Rename(in kongproto.WSFSRenameInput) (kongproto.WSFSRenameOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSRenameOutput{}, err
	}
	oldT, err := lease.resolveTarget(in.RootAlias, in.OldPath, true)
	if err != nil {
		return kongproto.WSFSRenameOutput{}, err
	}
	newT, err := lease.resolveTarget(in.RootAlias, in.NewPath, true)
	if err != nil {
		return kongproto.WSFSRenameOutput{}, err
	}
	lease.watcher.beginMutation()
	defer lease.watcher.endMutation()
	if !in.Replace {
		var existsErr error
		if newT.isWildcard {
			_, existsErr = os.Lstat(newT.absHostPath)
		} else {
			_, existsErr = newT.root.Lstat(newT.rel)
		}
		if existsErr == nil {
			return kongproto.WSFSRenameOutput{}, os.ErrExist
		}
	}
	if oldT.isWildcard || newT.isWildcard {
		err = os.Rename(oldT.absHostPath, newT.absHostPath)
	} else {
		err = oldT.root.Rename(oldT.rel, newT.rel)
	}
	if err != nil {
		return kongproto.WSFSRenameOutput{}, err
	}
	lease.readOnly.moved(oldT.absHostPath, newT.absHostPath)
	_, _ = lease.bumpWrite(oldT.rel)
	seq, gen := lease.bumpWrite(newT.rel)
	return kongproto.WSFSRenameOutput{
		WriteSeq:     seq,
		WorkspaceGen: gen,
	}, nil
}

// Remove implements `wsfs.remove`.
func (s *LeaseStore) Remove(in kongproto.WSFSRemoveInput) (kongproto.WSFSRemoveOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSRemoveOutput{}, err
	}
	t, err := lease.resolveTarget(in.RootAlias, in.Path, true)
	if err != nil {
		return kongproto.WSFSRemoveOutput{}, err
	}
	if t.rel == "." {
		return kongproto.WSFSRemoveOutput{}, ErrReadOnly
	}
	lease.watcher.beginMutation()
	defer lease.watcher.endMutation()
	if t.isWildcard {
		if in.Recursive {
			err = os.RemoveAll(t.absHostPath)
		} else {
			err = os.Remove(t.absHostPath)
		}
	} else {
		if in.Recursive {
			err = t.root.RemoveAll(t.rel)
		} else {
			err = t.root.Remove(t.rel)
		}
	}
	if err != nil {
		return kongproto.WSFSRemoveOutput{}, err
	}
	seq, gen := lease.bumpWrite(t.rel)
	return kongproto.WSFSRemoveOutput{
		WriteSeq:     seq,
		WorkspaceGen: gen,
	}, nil
}

// Symlink implements `wsfs.symlink`. The link text is stored as the runner
// sent it; resolving it later still goes through the lease's rooted access,
// so a link cannot expose anything outside the authorized roots.
func (s *LeaseStore) Symlink(in kongproto.WSFSSymlinkInput) (kongproto.WSFSSymlinkOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSSymlinkOutput{}, err
	}
	if in.Target == "" || len(in.Target) > maxSymlinkTargetBytes || strings.ContainsRune(in.Target, 0) {
		return kongproto.WSFSSymlinkOutput{}, ErrInvalidPath
	}
	t, err := lease.resolveTarget(in.RootAlias, in.Path, true)
	if err != nil {
		return kongproto.WSFSSymlinkOutput{}, err
	}
	lease.watcher.beginMutation()
	defer lease.watcher.endMutation()
	if t.isWildcard {
		err = os.Symlink(in.Target, t.absHostPath)
	} else {
		err = t.root.Symlink(in.Target, t.rel)
	}
	if err != nil {
		return kongproto.WSFSSymlinkOutput{}, err
	}
	info, err := lstatTarget(t)
	if err != nil {
		return kongproto.WSFSSymlinkOutput{}, err
	}
	seq, gen := lease.bumpWrite(t.rel)
	return kongproto.WSFSSymlinkOutput{
		WriteSeq:     seq,
		WorkspaceGen: gen,
		Stat:         fileInfoToStat(targetDisplayName(lease, t), info, t.readOnly, in.Target),
	}, nil
}

// SetAttr implements `wsfs.setattr`, changing only the properties the runner
// sent. The modification time is applied last because the other two updates
// set it to the current time.
func (s *LeaseStore) SetAttr(in kongproto.WSFSSetAttrInput) (kongproto.WSFSSetAttrOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSSetAttrOutput{}, err
	}
	if in.Mode == nil && in.AccessTimeUnixMs == nil && in.ModTimeUnixMs == nil {
		return kongproto.WSFSSetAttrOutput{}, ErrInvalidPath
	}
	t, err := lease.resolveTarget(in.RootAlias, in.Path, true)
	if err != nil {
		return kongproto.WSFSSetAttrOutput{}, err
	}
	info, err := lstatTarget(t)
	if err != nil {
		return kongproto.WSFSSetAttrOutput{}, err
	}
	lease.watcher.beginMutation()
	defer lease.watcher.endMutation()
	// Permission bits and times of a link belong to its target on the host,
	// where every system call here follows links. Changing them would reach
	// outside what the lease authorized, so they are left alone and reported
	// as they are.
	if info.Mode()&fs.ModeSymlink == 0 {
		if in.Mode != nil {
			perm := fs.FileMode(*in.Mode).Perm()
			if err := t.chmod(perm); err != nil {
				return kongproto.WSFSSetAttrOutput{}, err
			}
			lease.readOnly.forget(t.absHostPath)
		}
		if in.AccessTimeUnixMs != nil || in.ModTimeUnixMs != nil {
			// A time the request leaves out keeps its current value.
			atime, mtime := accessTime(info), info.ModTime()
			if in.AccessTimeUnixMs != nil {
				atime = time.UnixMilli(*in.AccessTimeUnixMs)
			}
			if in.ModTimeUnixMs != nil {
				mtime = time.UnixMilli(*in.ModTimeUnixMs)
			}
			if t.isWildcard {
				err = os.Chtimes(t.absHostPath, atime, mtime)
			} else {
				err = t.root.Chtimes(t.rel, atime, mtime)
			}
			if err != nil {
				return kongproto.WSFSSetAttrOutput{}, err
			}
		}
	}
	// As in Write, the look at the file and the number belong together.
	lease.numberMu.Lock()
	if info, err = lstatTarget(t); err != nil {
		lease.numberMu.Unlock()
		return kongproto.WSFSSetAttrOutput{}, err
	}
	seq, gen := lease.bumpWrite(t.rel)
	lease.numberMu.Unlock()
	symTarget := ""
	if info.Mode()&fs.ModeSymlink != 0 {
		if t.isWildcard {
			symTarget, _ = os.Readlink(t.absHostPath)
		} else {
			symTarget, _ = t.root.Readlink(t.rel)
		}
	}
	return kongproto.WSFSSetAttrOutput{
		WriteSeq:     seq,
		WorkspaceGen: gen,
		Stat:         fileInfoToStat(targetDisplayName(lease, t), info, t.readOnly, symTarget),
	}, nil
}

// accessTime is when the file of info was last read. It is the modification
// time on a system that reports no access time, so that a request changing
// only one of the two keeps the other as it is.
func accessTime(info fs.FileInfo) time.Time {
	if ms := accessTimeUnixMs(info); ms != 0 {
		return time.UnixMilli(ms)
	}
	return info.ModTime()
}

func lstatTarget(t resolvedTarget) (fs.FileInfo, error) {
	if t.isWildcard {
		return os.Lstat(t.absHostPath)
	}
	return t.root.Lstat(t.rel)
}

// Sync implements `wsfs.sync`, flushing to disk the data written to a file.
// It answers the flush request of a mounted file; writes made with
// DeferSync wait for it.
func (s *LeaseStore) Sync(in kongproto.WSFSSyncInput) (kongproto.WSFSSyncOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSSyncOutput{}, err
	}
	t, err := lease.resolveTarget(in.RootAlias, in.Path, false)
	if err != nil {
		return kongproto.WSFSSyncOutput{}, err
	}
	if t.virtualGitSub != "" {
		return kongproto.WSFSSyncOutput{WorkspaceGen: lease.watcher.currentGen()}, nil
	}
	var f *os.File
	if t.isWildcard {
		f, err = os.OpenFile(t.absHostPath, os.O_RDWR, 0)
	} else {
		f, err = t.root.OpenFile(t.rel, os.O_RDWR, 0)
	}
	if err != nil {
		// A file that cannot be opened for writing was never written
		// through this lease, so it has nothing to flush.
		return kongproto.WSFSSyncOutput{WorkspaceGen: lease.watcher.currentGen()}, nil
	}
	defer f.Close()
	info, statErr := f.Stat()
	if statErr != nil {
		return kongproto.WSFSSyncOutput{}, statErr
	}
	if !info.IsDir() {
		if err := f.Sync(); err != nil {
			return kongproto.WSFSSyncOutput{}, err
		}
	}
	return kongproto.WSFSSyncOutput{WorkspaceGen: lease.watcher.currentGen()}, nil
}

// targetDisplayName is the name a stat result carries for a resolved target;
// the workspace root is reported under the repository name.
func targetDisplayName(lease *Lease, t resolvedTarget) string {
	if t.rel == "." {
		return lease.Attachment.RepoName
	}
	return filepath.Base(t.rel)
}

// WaitWriteSeq blocks until the lease's committed write_seq >= minSeq or ctx finishes.
func (s *LeaseStore) WaitWriteSeq(ctx context.Context, attachmentID, token string, minSeq uint64) (*Lease, error) {
	lease, err := s.Authorize(attachmentID, token)
	if err != nil {
		return nil, err
	}
	if minSeq == 0 {
		return lease, nil
	}
	for {
		lease.mu.Lock()
		if lease.released {
			lease.mu.Unlock()
			return nil, ErrLeaseExpired
		}
		if lease.writeSeq >= minSeq {
			lease.mu.Unlock()
			return lease, nil
		}
		ch := lease.writeWaitCh
		if ch == nil {
			ch = make(chan struct{})
			lease.writeWaitCh = ch
		}
		lease.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ch:
		}
	}
}

// Subscribe returns a live `WSFSChangeEvent` stream and unsubscribe function for one lease.
func (s *LeaseStore) Subscribe(attachmentID, token string) (<-chan kongproto.WSFSChangeEvent, func(), uint64, error) {
	lease, err := s.Authorize(attachmentID, token)
	if err != nil {
		return nil, nil, 0, err
	}
	ch, unsub := lease.watcher.subscribe()
	return ch, unsub, lease.watcher.currentGen(), nil
}

// CaptureChangesDuring runs fn on Host A while tracking paths modified during execution,
// bumping WorkspaceGen and returning `(changedPaths, workspaceGen)`.
func (l *Lease) CaptureChangesDuring(fn func() error) ([]string, uint64, error) {
	l.watcher.startCapture()
	err := fn()
	changed := l.watcher.stopCapture()
	if len(changed) > 0 {
		gen := l.watcher.bumpGen()
		l.watcher.broadcast(kongproto.WSFSChangeEvent{
			Type:         "changes",
			AttachmentID: l.Attachment.AttachmentID,
			WorkspaceGen: gen,
			ChangedPaths: changed,
		})
		return changed, gen, err
	}
	return nil, l.watcher.currentGen(), err
}

func (l *Lease) bumpWrite(relPath string) (uint64, uint64) {
	l.mu.Lock()
	l.writeSeq++
	seq := l.writeSeq
	if l.writeWaitCh != nil {
		close(l.writeWaitCh)
		l.writeWaitCh = nil
	}
	l.mu.Unlock()

	gen := l.watcher.notifyMutation(relPath, seq)
	return seq, gen
}

func (l *Lease) recordIdempotency(key string, out kongproto.WSFSWriteOutput) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.idempKeys[key]; exists {
		return
	}
	for len(l.idempOrder) >= maxIdempotentKeyCache {
		oldest := l.idempOrder[0]
		l.idempOrder = l.idempOrder[1:]
		delete(l.idempKeys, oldest)
	}
	l.idempKeys[key] = out
	l.idempOrder = append(l.idempOrder, key)
}

func (l *Lease) virtualGitStat(sub string) (kongproto.WSFSStat, error) {
	gitDir, ok := l.resolveActualGitDir()
	if !ok {
		return kongproto.WSFSStat{}, os.ErrNotExist
	}
	switch sub {
	case ".":
		info, err := os.Stat(gitDir)
		if err != nil {
			return kongproto.WSFSStat{}, os.ErrNotExist
		}
		return kongproto.WSFSStat{
			Name:          ".git",
			Kind:          kongproto.WSFSKindDir,
			Mode:          0555,
			ModTimeUnixMs: info.ModTime().UnixMilli(),
			ReadOnly:      true,
		}, nil
	case "HEAD", "config":
		raw, st, err := l.virtualGitRead(sub)
		if err != nil {
			return kongproto.WSFSStat{}, err
		}
		st.Size = int64(len(raw))
		return st, nil
	default:
		return kongproto.WSFSStat{}, os.ErrNotExist
	}
}

func (l *Lease) virtualGitReaddir(sub string) ([]kongproto.WSFSDirEntry, error) {
	if sub != "." {
		return nil, os.ErrNotExist
	}
	var out []kongproto.WSFSDirEntry
	for _, name := range []string{"HEAD", "config"} {
		if st, err := l.virtualGitStat(name); err == nil {
			out = append(out, kongproto.WSFSDirEntry{Name: name, Stat: st})
		}
	}
	return out, nil
}

func (l *Lease) virtualGitRead(sub string) ([]byte, kongproto.WSFSStat, error) {
	gitDir, ok := l.resolveActualGitDir()
	if !ok {
		return nil, kongproto.WSFSStat{}, os.ErrNotExist
	}
	switch sub {
	case "HEAD":
		target := filepath.Join(gitDir, "HEAD")
		raw, err := os.ReadFile(target)
		if err != nil {
			return nil, kongproto.WSFSStat{}, os.ErrNotExist
		}
		info, _ := os.Stat(target)
		mod := time.Now()
		if info != nil {
			mod = info.ModTime()
		}
		return raw, kongproto.WSFSStat{
			Name:          "HEAD",
			Kind:          kongproto.WSFSKindFile,
			Size:          int64(len(raw)),
			Mode:          0444,
			ModTimeUnixMs: mod.UnixMilli(),
			ReadOnly:      true,
		}, nil
	case "config":
		cfgPath := filepath.Join(gitDir, "config")
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			// Worktree gitdir stores shared config under commondir/config.
			if commonRaw, cErr := os.ReadFile(filepath.Join(gitDir, "commondir")); cErr == nil {
				commonDir := filepath.Join(gitDir, strings.TrimSpace(string(commonRaw)))
				cfgPath = filepath.Join(commonDir, "config")
				raw, err = os.ReadFile(cfgPath)
			}
		}
		if err != nil {
			return nil, kongproto.WSFSStat{}, os.ErrNotExist
		}
		sanitized := sanitizeGitConfig(raw)
		info, _ := os.Stat(cfgPath)
		mod := time.Now()
		if info != nil {
			mod = info.ModTime()
		}
		return sanitized, kongproto.WSFSStat{
			Name:          "config",
			Kind:          kongproto.WSFSKindFile,
			Size:          int64(len(sanitized)),
			Mode:          0444,
			ModTimeUnixMs: mod.UnixMilli(),
			ReadOnly:      true,
		}, nil
	default:
		return nil, kongproto.WSFSStat{}, os.ErrNotExist
	}
}
