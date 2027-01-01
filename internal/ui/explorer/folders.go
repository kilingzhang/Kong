package explorer

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/client/previewfs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// A Files tab shows at once what is known of a folder, and asks the computer
// again behind it: what any tab saw before, and what came ahead for the closed
// folders on screen. What shows stays until the answer to a newer question is
// there.

const (
	explorerDirMaxEntries = 2000
	// knownEntries bounds what is kept of folders, about 4 MB.
	knownEntries = 20_000
	// folderFresh is how long an answer counts as what the folder holds now.
	folderFresh = 2 * time.Second
	// folderStale is how old an answer gets before a tab that comes back on
	// screen asks again.
	folderStale = 10 * time.Second
	// aheadWait gathers the closed folders that scroll into view.
	aheadWait    = 120 * time.Millisecond
	aheadFolders = 100
)

// explorerEntry is one direct child of a directory the Explorer shows.
type explorerEntry struct {
	Name    string
	Path    string
	IsDir   bool
	Hidden  bool
	Size    int64
	ModTime time.Time
}

type explorerDirData struct {
	Entries      []explorerEntry
	ResolvedPath string
	Err          string
	Truncated    bool
	// refused says that the computer cannot have a folder with such a path.
	refused bool
}

func (d *explorerDirData) has(name string) bool {
	return slices.ContainsFunc(d.Entries, func(e explorerEntry) bool { return e.Name == name })
}

// shownFolder is a folder of a Files tab that is or was open in it.
type shownFolder struct {
	// data is what shows, nil before the first answer.
	data *explorerDirData
	// asked is when data was asked for.
	asked  time.Time
	asking bool
	// outdated folders are asked about again, once they are on screen.
	outdated bool
	// missed is why the last question got no answer. It is asked again once
	// the computer is back. hushed says that the reader took the notice away.
	missed string
	hushed bool
}

// knownFolder is what a folder was last seen to hold. Without data, it was
// asked for ahead and left out.
type knownFolder struct {
	data  *explorerDirData
	asked time.Time
}

func (ex *Controller) keepFolder(at pathAt, data *explorerDirData, asked time.Time) {
	entries := 1
	if data != nil {
		entries += len(data.Entries)
	}
	ex.known.keep(at, knownFolder{data, asked}, int64(entries))
}

// forgetBelow forgets root and every folder in it.
func (ex *Controller) forgetBelow(server, root string) {
	ex.known.forgetIf(func(at pathAt, _ knownFolder) bool {
		return at.server == server && (at.path == root || kit.PathInFolder(root, at.path))
	})
}

// dir is what shows of a folder, nil while nothing is known of it.
func (ep *explorerPane) dir(path string) *explorerDirData {
	if f := ep.folders[path]; f != nil {
		return f.data
	}
	return nil
}

func (ep *explorerPane) dirLoading(path string) bool {
	f := ep.folders[path]
	return f != nil && f.asking
}

// ensureDir brings a folder on screen: what is known of it at once, and what
// it holds now as soon as the computer says so.
func (ep *explorerPane) ensureDir(ex *Controller, dir string) {
	dir = explorerCleanPath(dir)
	if dir == "" {
		return
	}
	server := kit.NormalizeServerID(ep.serverID)
	f := ep.folders[dir]
	if f == nil {
		f = &shownFolder{outdated: true}
		ep.folders[dir] = f
		if known, _ := ex.known.look(pathAt{server, dir}); known.data != nil {
			f.data, f.asked, f.outdated = known.data, known.asked, time.Since(known.asked) > folderFresh
		}
		ep.dataRev++
	}
	if f.asking || !f.outdated {
		return
	}
	f.asking, f.outdated = true, false
	ep.asking++
	ep.dataRev++
	gen, asked := ep.gen, time.Now()
	elsewhere := ""
	if dir == explorerCleanPath(ep.root) {
		elsewhere = ep.elsewhere
	}
	showsFolder := f.data != nil && f.data.Err == ""
	ex.offMain(func() func() {
		from := server
		data, answered := ex.readFolder(server, dir)
		// While the computer of what shows is away, that stays.
		if elsewhere != "" && data.Err != "" && (answered || !showsFolder) {
			if other, said := ex.readFolder(elsewhere, dir); other.Err == "" || data.refused {
				from, data, answered = elsewhere, other, said
			}
		}
		return func() {
			if ep.gen != gen || ep.root == "" {
				return
			}
			moved := from != server
			if moved {
				ep.moveToServer(ex, from, dir, f)
			}
			f.asking = false
			ep.asking--
			ep.takeFolder(ex, dir, f, data, asked, answered)
			if blk, ok := ex.host.Block(ep.blockID); ok && moved {
				ex.loadShown(&blk, ep, ep.root)
			}
			ep.dataRev++
			if ep.asking == 0 {
				ep.refreshing = false
			}
			ex.host.InvalidateAllWindows()
		}
	})
}

// moveToServer has the tab show its root, which is f, on serverID: the one of
// its two computers that turned out to have it. What the other said is dropped.
func (ep *explorerPane) moveToServer(ex *Controller, serverID, root string, f *shownFolder) {
	ep.serverID, ep.elsewhere = serverID, ep.serverID
	ep.gen++
	ep.folders, ep.asking = map[string]*shownFolder{root: f}, 1
	ep.ahead, ep.fetchingAhead = nil, false
	ep.git = explorerGitState{gen: ep.git.gen + 1, rev: ep.git.rev + 1}
	ex.host.SetExplorerServerID(ep.blockID, serverID)
}

// takeFolder puts the answer about a folder on screen.
func (ep *explorerPane) takeFolder(ex *Controller, dir string, f *shownFolder, data *explorerDirData, asked time.Time, answered bool) {
	f.missed, f.hushed = "", f.hushed && !answered
	if !answered {
		f.missed = data.Err
		if f.data != nil && f.data.Err == "" {
			return
		}
	}
	server := kit.NormalizeServerID(ep.serverID)
	f.data, f.asked = data, asked
	if data.Err != "" {
		ex.known.forget(pathAt{server, dir})
		// It may be gone, and then the folder that had it is outdated, too.
		if above := ep.folders[explorerParentDir(dir)]; answered && above != nil && above != f {
			above.outdated = true
		}
		return
	}
	if resolved := explorerCleanPath(data.ResolvedPath); dir == "~" && resolved != "" {
		delete(ep.folders, dir)
		dir = resolved
		ep.folders[dir] = f
		ep.root = dir
		ex.host.SetExplorerRoot(ep.blockID, dir)
		ex.host.SetExplorerExpanded(ep.blockID, map[string]bool{dir: true})
	}
	ex.keepFolder(pathAt{server, dir}, data, asked)
}

// missedAnswer is why a folder that is open on screen may be out of date.
func (ep *explorerPane) missedAnswer(blk *BlockRef, root string) string {
	first, why := "", ""
	for dir, f := range ep.folders {
		if f.missed != "" && !f.hushed && f.data != nil && f.data.Err == "" && (first == "" || dir < first) &&
			(dir == root || blk.ExplorerExpanded[dir] && explorerDirShows(blk, root, dir)) {
			first, why = dir, f.missed
		}
	}
	return why
}

// offMain runs work off the main thread, and what it returns on it.
func (ex *Controller) offMain(work func() func()) {
	if !ex.host.RuntimeReady() {
		work()()
		return
	}
	go func() { mygo.RunOnMain(work()) }()
}

var errDisconnected = errors.New("gateway disconnected")

// ask calls a computer that is connected, and says at once when it is not.
func (ex *Controller) ask(ctx context.Context, server, method string, in, out any) error {
	if !ex.host.HasControlBackendFor(server) {
		return errDisconnected
	}
	return ex.host.CallServerNode(ctx, server, method, in, out)
}

// readFolder asks a computer what a folder holds. Not said means that the
// computer could not be asked, and data only says why.
func (ex *Controller) readFolder(server, dir string) (data *explorerDirData, said bool) {
	var out kongrpc.FSListOutput
	if err := ex.ask(context.Background(), server, "fs.list", kongrpc.FSListInput{Path: dir, IncludeHidden: true}, &out); err != nil {
		return &explorerDirData{Err: err.Error(), refused: hasCode(err, kongproto.ErrCodeBadRequest)}, answered(err)
	}
	data = &explorerDirData{ResolvedPath: out.Path, Truncated: out.Truncated || len(out.Entries) > explorerDirMaxEntries}
	data.Entries = explorerEntries(dir, out.Entries[:min(len(out.Entries), explorerDirMaxEntries)])
	return data, true
}

func explorerEntries(dir string, listed []kongrpc.FSEntry) []explorerEntry {
	entries := make([]explorerEntry, 0, len(listed))
	for _, entry := range listed {
		path := entry.Path
		if path == "" {
			path = previewfs.JoinRemotePath(dir, entry.Name)
		}
		// Without a time the row leaves it out.
		modTime, _ := time.Parse(time.RFC3339, entry.ModTime)
		entries = append(entries, explorerEntry{
			Name:    entry.Name,
			Path:    path,
			IsDir:   entry.IsDir,
			Hidden:  strings.HasPrefix(entry.Name, "."),
			Size:    entry.Size,
			ModTime: modTime,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries
}

// outdateAround marks what a change of path makes old: the folder it is in,
// and one above that does not know the way there yet. It reports whether path
// is in this tree.
func (ep *explorerPane) outdateAround(path string) bool {
	rel, ok := previewfs.RemoteRelativeSlashPath(ep.root, path)
	if !ok {
		return false
	}
	dir := explorerCleanPath(ep.root)
	names := strings.Split(rel, "/")
	for i, name := range names {
		if f := ep.folders[dir]; f != nil {
			last := i == len(names)-1
			if last || ep.sortMode == sortModifiedDesc || f.data != nil && !f.data.has(name) {
				f.outdated = true
			}
		}
		dir = previewfs.JoinRemotePath(dir, name)
	}
	return true
}

// outdateOlder marks everything asked for before then, for a tree that shows
// again after a while.
func (ep *explorerPane) outdateOlder(then time.Time) {
	for _, f := range ep.folders {
		if !f.asking && f.asked.Before(then) {
			f.outdated = true
		}
	}
	if ep.git.asked.Before(then) {
		ep.git.outdated = true
	}
}

// listsAhead reports whether server can be asked for closed folders, which spares
// a wait as they open. On this computer there is none.
func (ex *Controller) listsAhead(server string) bool {
	return !ex.noAhead[server] && !ex.host.CanOpenInLocalHostShell(server) && ex.host.HasControlBackendFor(server)
}

// folderOnScreen notes a closed folder that is to be fetched ahead, as nothing is
// known of it, and reports whether it was not noted yet.
func (ep *explorerPane) folderOnScreen(ex *Controller, r explorerRow) bool {
	server := kit.NormalizeServerID(ep.serverID)
	if r.Hidden || ep.ahead[r.Path] || ep.folders[r.Path] != nil || ex.known.has(pathAt{server, r.Path}) || !ex.listsAhead(server) {
		return false
	}
	if ep.ahead == nil {
		ep.ahead = make(map[string]bool)
	}
	ep.ahead[r.Path] = true
	return true
}

// fetchAhead asks for the folders noted.
func (ep *explorerPane) fetchAhead(ex *Controller) {
	server := kit.NormalizeServerID(ep.serverID)
	if len(ep.ahead) == 0 || ep.fetchingAhead || !ex.listsAhead(server) {
		return
	}
	ep.fetchingAhead = true
	gen := ep.gen
	ask := func() {
		if ep.gen != gen {
			return
		}
		folders := slices.Sorted(maps.Keys(ep.ahead))
		folders = folders[:min(len(folders), aheadFolders)]
		clear(ep.ahead)
		asked := time.Now()
		for _, folder := range folders {
			ex.keepFolder(pathAt{server, folder}, nil, asked)
		}
		ex.offMain(func() func() {
			var out kongrpc.FSListAheadOutput
			err := ex.host.CallServerNode(context.Background(), server, "fs.list_ahead", kongrpc.FSListAheadInput{Folders: folders}, &out)
			return func() {
				if hasCode(err, kongproto.ErrCodeMethodNotFound) {
					ex.noAhead[server] = true
				}
				for _, folder := range out.Folders {
					data := &explorerDirData{ResolvedPath: folder.Path, Entries: explorerEntries(folder.Path, folder.Entries)}
					ex.keepFolder(pathAt{server, folder.Path}, data, asked)
				}
				if ep.gen != gen {
					return
				}
				ep.fetchingAhead = false
				ep.fetchAhead(ex)
			}
		})
	}
	if !ex.host.RuntimeReady() {
		ask()
		return
	}
	time.AfterFunc(aheadWait, func() { mygo.RunOnMain(ask) })
}
