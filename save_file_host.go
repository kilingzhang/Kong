package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/savefile"
	"kong/internal/kongrpc"
	"kong/internal/photosave"
	"kong/internal/ui/kit"
)

// saveTo is where a copy of a file goes.
type saveTo uint8

const (
	saveToDownloads saveTo = iota
	saveToPhotos
	saveToFiles
	saveToShare
)

// fileSaveItems are the ways to save f to the device in hand: the Downloads
// folder of a computer, and what a phone has in its place.
func (a *app) fileSaveItems(f kit.FileToSave) []kit.ActionSheetItem {
	if !f.Known() {
		return nil
	}
	tx := a.msg()
	item := func(label string, icon kit.IconRef, to saveTo) kit.ActionSheetItem {
		return kit.ActionSheetItem{Label: label, Icon: &icon, Run: func() { a.saveFile(f, to) }}
	}
	if a.wsCtrl().IsDesktopPlatform() {
		return []kit.ActionSheetItem{item(tx.SaveFileDownload(), kit.SaveIcon, saveToDownloads)}
	}
	var items []kit.ActionSheetItem
	if photo, _ := photoLibraryTakes(f.FileName()); photo && runtime.GOOS != "android" {
		items = append(items, item(tx.SaveFileToPhotos(), kit.FileImageIcon, saveToPhotos))
	}
	return append(items,
		item(tx.SaveFileToFiles(), kit.FolderIcon, saveToFiles),
		item(tx.SaveFileShare(), kit.ShareIcon, saveToShare),
	)
}

// otherFileSaveItems are fileSaveItems for a list of files: one of the computer
// in hand is saved already, and shows in its folder.
func (a *app) otherFileSaveItems(serverID, path string) []kit.ActionSheetItem {
	if a.gwMgr().CanOpenInLocalHostShell(serverID) {
		return nil
	}
	return a.fileSaveItems(kit.FileToSave{ServerID: serverID, Path: path})
}

// photoLibraryTakes reports whether the photo library of a phone takes a file
// of that name, and whether it is a video.
func photoLibraryTakes(name string) (takes, video bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".heic", ".heif", ".webp", ".avif", ".bmp", ".tif", ".tiff":
		return true, false
	case ".mov", ".mp4", ".m4v":
		return true, true
	}
	return false, false
}

func (a *app) savedFileSource(f kit.FileToSave) savefile.Source {
	switch {
	case f.Path == "":
		return savefile.FromBytes(f.Read)
	case f.OnDevice || a.gwMgr().CanOpenInLocalHostShell(f.ServerID):
		return savefile.FromDisk(f.Path)
	}
	return savefile.FromComputer(func(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
		return a.gwMgr().ReadNodeFile(ctx, f.ServerID, ask, dst)
	}, f.Path)
}

var savesBegun atomic.Uint64

// saveFile gets a copy of f and hands it to where it goes. A copy that takes
// its time says how far it is, and can be canceled.
func (a *app) saveFile(f kit.FileToSave, to saveTo) {
	ctx, cancel := context.WithCancel(context.Background())
	n := &saveNotice{a: a, id: "save-file-" + strconv.FormatUint(savesBegun.Add(1), 10), name: savefile.Name(f.FileName()), cancel: cancel}
	n.size.Store(-1)
	source := a.savedFileSource(f)
	work := func() {
		defer cancel()
		stop := n.tellProgress()
		path, err := a.copyToSave(ctx, source, to, n)
		// A photo library may take its time too. The others ask the user.
		if to != saveToPhotos {
			stop()
		}
		saved := err == nil
		if saved && to != saveToDownloads {
			saved, err = handOverSavedFile(ctx, to, path, n.name)
		}
		if to == saveToPhotos {
			stop()
		}
		a.agentRunOnMain(func() { n.finish(to, path, saved, err) })
	}
	if a.winLifecycle.runtimeReady {
		go work()
	} else {
		work()
	}
}

func (a *app) copyToSave(ctx context.Context, source savefile.Source, to saveTo, n *saveNotice) (string, error) {
	var dir string
	var err error
	if to == saveToDownloads {
		dir, err = downloadsDir()
	} else {
		dir, err = savefile.Passing(filepath.Join(os.TempDir(), "kong-saves"), time.Now())
	}
	if err != nil {
		return "", err
	}
	return savefile.Copy{Source: source, Dir: dir, Name: n.name, Arrived: func(done, size int64) {
		n.done.Store(done)
		n.size.Store(size)
	}}.Make(ctx)
}

// saveNotice is what the user reads about one file on its way.
type saveNotice struct {
	a          *app
	id, name   string
	cancel     func()
	done, size atomic.Int64
	// shown, hushed and over are of the UI thread: the notice is up, the user
	// closed it, and the file has come or failed.
	shown, hushed, over bool
}

// savedAtOnce is how long a copy may take before it says that it is on its way.
const savedAtOnce = time.Second

// tellProgress says how far the copy is, until the returned function runs.
func (n *saveNotice) tellProgress() (stop func()) {
	if !n.a.winLifecycle.runtimeReady {
		return func() {}
	}
	ended := make(chan struct{})
	go func() {
		tick := time.NewTicker(savedAtOnce)
		defer tick.Stop()
		for {
			select {
			case <-ended:
				return
			case <-tick.C:
				n.a.agentRunOnMain(n.progress)
			}
		}
	}()
	return func() { close(ended) }
}

func (n *saveNotice) progress() {
	if n.over || n.hushed {
		return
	}
	tx := n.a.msg()
	detail := ""
	if done, size := n.done.Load(), n.size.Load(); size > 0 {
		detail = tx.SaveFileProgress(kit.FormatByteSize(min(done, size)), kit.FormatByteSize(size))
	} else if done > 0 {
		detail = kit.FormatByteSize(done)
	}
	n.shown = true
	n.a.shell().QueueToastSpec(ui.Toast{
		ID: n.id, Type: "loading", Title: tx.SaveFileRunning(n.name), Description: detail, Timeout: -1,
		Action: tx.ServerCancel(), OnAction: n.cancel, OnClose: func() { n.hushed = true },
	})
}

func (n *saveNotice) finish(to saveTo, path string, saved bool, err error) {
	n.over = true
	tx := n.a.msg()
	t := ui.Toast{ID: n.id, Type: "success", Description: n.name}
	switch {
	case errors.Is(err, context.Canceled):
	case errors.Is(err, photosave.ErrNotAllowed):
		t.Type, t.Title, t.Description = "blocked", tx.SaveFilePhotosOff(), tx.SaveFilePhotosOffDetail()
		t.Timeout, t.Action, t.OnAction = 10*time.Second, tx.PermActionOpenSettings(), openPhoneSettings
	case err != nil:
		t.Type, t.Title, t.Description = "error", tx.SaveFileFailed(n.name), n.a.gwMgr().FormatAppError(err)
		t.Timeout = 10 * time.Second
	case !saved || to == saveToShare:
	case to == saveToDownloads:
		t.Title, t.Timeout = tx.SaveFileInDownloads(), 8*time.Second
		t.Description = filepath.Base(path)
		t.Action, t.OnAction = tx.FilePreviewRevealInFinder(), func() { showSavedFile(path) }
	case to == saveToPhotos:
		t.Title = tx.SaveFileInPhotos()
	default:
		t.Title = tx.SaveFileInFiles()
	}
	if t.Title == "" {
		if n.shown {
			n.a.shell().CloseToastID(n.id)
		}
		return
	}
	n.a.shell().QueueToastSpec(t)
}
