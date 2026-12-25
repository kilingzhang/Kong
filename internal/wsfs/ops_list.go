//go:build !ios && !android

package wsfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"kong/internal/kongproto"
)

// statTarget looks up one path below an authorized root.
func (l *Lease) statTarget(t resolvedTarget) (kongproto.WSFSStat, error) {
	info, err := t.root.Lstat(t.rel)
	if err == nil && l.watchHanded(t, info) || errors.Is(err, fs.ErrNotExist) && l.watchAsked(t) {
		info, err = t.root.Lstat(t.rel)
	}
	if err != nil {
		return kongproto.WSFSStat{}, err
	}
	symTarget := ""
	if info.Mode()&fs.ModeSymlink != 0 {
		symTarget, _ = t.root.Readlink(t.rel)
	}
	return fileInfoToStat(targetDisplayName(l, t), info, t.readOnly, symTarget), nil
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

	if t.isWildcard {
		entries := windowsDriveEntries()
		if t.absHostPath != "" {
			if entries, err = listHostFolder(t); err != nil {
				return kongproto.WSFSReaddirPlusOutput{}, err
			}
		}
		return paginateDirEntries(entries, cursor, limit, lease.watcher.currentGen()), nil
	}
	entries, reported, err := lease.listTarget(t)
	if err != nil {
		return kongproto.WSFSReaddirPlusOutput{}, err
	}
	out := paginateDirEntries(entries, cursor, limit, lease.watcher.currentGen())
	out.Reported = reported
	return out, nil
}

// listHostFolder lists a folder anywhere on this computer, for a lease that may
// reach all of it.
func listHostFolder(t resolvedTarget) ([]kongproto.WSFSDirEntry, error) {
	dirEntries, err := os.ReadDir(t.absHostPath)
	if err != nil {
		return nil, err
	}
	entries := make([]kongproto.WSFSDirEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		full := filepath.Join(t.absHostPath, de.Name())
		info, err := os.Lstat(full)
		if err != nil {
			continue
		}
		symTarget := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			symTarget, _ = os.Readlink(full)
		}
		entries = append(entries, kongproto.WSFSDirEntry{Name: de.Name(), Stat: fileInfoToStat(de.Name(), info, t.readOnly, symTarget)})
	}
	sortDirEntries(entries)
	return entries, nil
}

func sortDirEntries(entries []kongproto.WSFSDirEntry) {
	slices.SortFunc(entries, func(a, b kongproto.WSFSDirEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
}

// listTarget lists a folder below an authorized root. reported tells that every
// change in it will be reported from now on.
func (l *Lease) listTarget(t resolvedTarget) (entries []kongproto.WSFSDirEntry, reported bool, err error) {
	if t.virtualGitSub != "" {
		reported = l.watcher.git.complete()
		entries, err = l.virtualGitReaddir(t.virtualGitSub)
		return entries, reported, err
	}
	// The watch has to be there before the folder is read, or a change in
	// between is in neither.
	watched := t.rootAlias == "" && l.watcher.watches(t.rel)
	f, err := t.root.Open(t.rel)
	if err != nil {
		return nil, false, err
	}
	dirEntries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return nil, false, err
	}
	states := make(map[string]pathState, len(dirEntries))
	entries = make([]kongproto.WSFSDirEntry, 0, len(dirEntries)+1)
	for _, de := range dirEntries {
		name := de.Name()
		if t.rootAlias == "" && t.rel == "." && name == ".git" {
			gitStat, gErr := l.virtualGitStat(".")
			if gErr == nil {
				entries = append(entries, kongproto.WSFSDirEntry{Name: ".git", Stat: gitStat})
			}
			continue
		}
		entryRel := name
		if t.rel != "." {
			entryRel = t.rel + "/" + name
		}
		if t.rootAlias == "" && l.withholds(entryRel) {
			continue
		}
		info, err := t.root.Lstat(entryRel)
		if err == nil && len(dirEntries) <= maxWatchedListing {
			entry := t
			entry.rel = entryRel
			if l.watchHanded(entry, info) {
				info, err = t.root.Lstat(entryRel)
			}
		}
		if err != nil {
			continue
		}
		symTarget := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			symTarget, _ = t.root.Readlink(entryRel)
		}
		states[name] = l.watcher.toldState(entryRel, info)
		entries = append(entries, kongproto.WSFSDirEntry{
			Name: name,
			Stat: fileInfoToStat(name, info, t.readOnly, symTarget),
		})
	}
	sortDirEntries(entries)
	return entries, watched && l.watcher.promiseReports(t.rel, states), nil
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

const (
	// maxFilesPerRead and maxFilesReadBytes bound one reply of several files.
	maxFilesPerRead   = 256
	maxFilesReadBytes = 1 << 20
	// smallFileBytes is the largest file that travels with others.
	smallFileBytes = 64 << 10
)

// ReadFiles implements `wsfs.read_files`.
func (s *LeaseStore) ReadFiles(in kongproto.WSFSReadFilesInput) (kongproto.WSFSReadFilesOutput, error) {
	lease, err := s.Authorize(in.AttachmentID, in.CapabilityToken)
	if err != nil {
		return kongproto.WSFSReadFilesOutput{}, err
	}
	// What changes from here on is reported with a higher generation.
	out := kongproto.WSFSReadFilesOutput{WorkspaceGen: lease.watcher.currentGen()}
	total := 0
	for _, p := range in.Paths[:min(len(in.Paths), maxFilesPerRead)] {
		if total >= maxFilesReadBytes {
			break
		}
		file, err := s.Read(kongproto.WSFSReadInput{WSFSAuth: in.WSFSAuth, Path: p, Length: smallFileBytes}, false)
		if err != nil || !file.EOF {
			continue
		}
		total += len(file.Data)
		out.Files = append(out.Files, kongproto.WSFSFileContent{Path: p, Data: file.Data, Stat: file.Stat})
	}
	return out, nil
}
