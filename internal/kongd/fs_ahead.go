//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const (
	// aheadFolderEntries and aheadEntries bound what one look ahead brings: a
	// large folder waits until somebody opens it.
	aheadFolderEntries = 300
	aheadEntries       = 1500
	aheadFolders       = 200
	// aheadTime ends a look ahead at a slow disk or a folder of another
	// computer; what was read until then counts.
	aheadTime = 2 * time.Second
)

// handleFSListAhead lists folders on somebody's screen, so that the file tree
// opens them without a wait.
func (s *Server) handleFSListAhead(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if apiErr := yourDeviceRequired(p); apiErr != nil {
		return nil, apiErr
	}
	var in kongrpc.FSListAheadInput
	if err := json.Unmarshal(payload, &in); err != nil || len(in.Folders) == 0 || len(in.Folders) > aheadFolders {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid fs.list_ahead payload")
	}
	ctx, cancel := context.WithTimeout(ctx, aheadTime)
	defer cancel()
	// A read that hangs keeps its worker, and holds nobody up.
	found := make(chan kongrpc.FSFolder, len(in.Folders))
	go func() {
		defer close(found)
		inParallel(len(in.Folders), filesAtOnce, func(i int) {
			if ctx.Err() != nil {
				return
			}
			if folder, ok := folderAhead(in.Folders[i]); ok {
				found <- folder
			}
		})
	}()
	out := kongrpc.FSListAheadOutput{Folders: []kongrpc.FSFolder{}}
	room := aheadEntries
	for {
		select {
		case folder, more := <-found:
			if !more {
				return out, nil
			}
			if len(folder.Entries) <= room {
				room -= len(folder.Entries)
				out.Folders = append(out.Folders, folder)
			}
		case <-ctx.Done():
			return out, nil
		}
	}
}

// folderAhead lists a folder that is small and no link to another place.
func folderAhead(raw string) (kongrpc.FSFolder, bool) {
	path, home, err := resolveFSPath(raw)
	if err != nil || asksForAccess(home, path) {
		return kongrpc.FSFolder{}, false
	}
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		return kongrpc.FSFolder{}, false
	}
	dir, err := os.Open(path)
	if err != nil {
		return kongrpc.FSFolder{}, false
	}
	defer dir.Close()
	entries, _ := dir.ReadDir(aheadFolderEntries + 1)
	if len(entries) > aheadFolderEntries {
		return kongrpc.FSFolder{}, false
	}
	listed, _ := listedEntries(path, entries, kongrpc.FSListInput{IncludeHidden: true})
	return kongrpc.FSFolder{Path: raw, Entries: listed}, true
}

// asksForAccess reports whether macOS may ask the person before it lets Kong
// read a folder. A folder that merely shows in a list must not bring up that
// question.
func asksForAccess(home, path string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	path = strings.ToLower(filepath.Clean(path))
	if filepath.Dir(path) == "/volumes" || strings.HasSuffix(path, ".photoslibrary") {
		return true
	}
	below, inHome := strings.CutPrefix(path, strings.ToLower(filepath.Clean(home))+"/")
	if !inHome {
		return false
	}
	switch below {
	case "desktop", "documents", "downloads", "movies", "music", "pictures", ".trash":
		// Further down, the question has been asked and answered.
		return true
	}
	return below == "library" || strings.HasPrefix(below, "library/")
}
