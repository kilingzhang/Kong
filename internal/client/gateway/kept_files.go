package gateway

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/client/filestore"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
)

// keptFiles is what this device keeps of other computers' files. The system
// may empty the folder whenever it needs the room.
type keptFiles struct {
	mu    sync.Mutex
	store *filestore.Store
	keep  filestore.Limits

	// used is how much there was at asked, for the settings.
	used   int64
	asked  time.Time
	asking bool
}

// keptUseFresh is how long the settings show the same amount.
const keptUseFresh = 5 * time.Second

// keptLimits are what the user's choice of gb allows. The folder is looked
// through file by file, which many thousand small pictures would slow down.
func keptLimits(gb int) filestore.Limits {
	return filestore.Limits{Bytes: int64(gb) << 30, Files: min(2500*gb, 20_000)}
}

// keptFiles is where files of other computers are kept on this device.
func (g *Manager) keptFiles() *filestore.Store {
	g.kept.mu.Lock()
	defer g.kept.mu.Unlock()
	if g.kept.store == nil {
		dir := strings.TrimSpace(g.host.RemoteMediaCacheDir())
		if dir == "" && g.host.IsRuntimeReady() {
			dir, _ = mygo.App.Path(mygo.PathCache)
		}
		if dir == "" {
			dir = filepath.Join(os.TempDir(), "kong")
		}
		g.kept.store = filestore.New(filepath.Join(dir, "files"), g.kept.keep)
		// Whole copies of media, which Kong kept before.
		go os.RemoveAll(filepath.Join(dir, "remote-media-cache"))
	}
	return g.kept.store
}

// LimitKeptFiles sets how many GB of other computers' files this device keeps.
func (g *Manager) LimitKeptFiles(gb int) {
	limits := keptLimits(gb)
	g.kept.mu.Lock()
	same := g.kept.keep == limits
	g.kept.keep = limits
	store := g.kept.store
	if store != nil {
		store.SetLimits(limits)
	}
	g.kept.mu.Unlock()
	if !same && store != nil {
		go func() {
			store.Tidy()
			g.countKeptFiles()
		}()
	}
}

// KeptFilesUse returns how many bytes of other computers' files are on this
// device. It does not wait for the disk: known is false until the first look
// is done, and the settings are drawn again when the amount changed.
func (g *Manager) KeptFilesUse() (bytes int64, known bool) {
	g.kept.mu.Lock()
	defer g.kept.mu.Unlock()
	if !g.kept.asking && time.Since(g.kept.asked) > keptUseFresh {
		g.kept.asking = true
		go g.countKeptFiles()
	}
	return g.kept.used, !g.kept.asked.IsZero()
}

func (g *Manager) countKeptFiles() {
	used := g.keptFiles().Used()
	g.kept.mu.Lock()
	changed := used != g.kept.used || g.kept.asked.IsZero()
	g.kept.used, g.kept.asked, g.kept.asking = used, time.Now(), false
	g.kept.mu.Unlock()
	if changed {
		g.host.PostHubUIUpdate(g.host.InvalidateSettingsViews)
	}
}

// ClearKeptFiles deletes what this device keeps of other computers' files.
func (g *Manager) ClearKeptFiles() {
	go func() {
		g.keptFiles().Clear()
		g.countKeptFiles()
	}()
}

// onThisDevice reports whether node is the computer the app runs on, whose
// files need no copy.
func (g *Manager) onThisDevice(node string) bool {
	if node == "" {
		node = LocalServerID
	}
	return g.CanOpenInLocalHostShell(node)
}

// fileKey names a file the same whichever way its computer is reached.
func (g *Manager) fileKey(node, path string) filestore.Key {
	if node == "" {
		if gw := g.Gateway(); gw != nil {
			node = gw.HostID()
		}
	}
	return filestore.Key{Node: strings.ToLower(node), Path: path}
}

func (g *Manager) smallPictureKey(ask kongrpc.ImageAsk) filestore.Key {
	key := g.fileKey(ask.Node, ask.Path)
	key.Form = fmt.Sprintf("picture %d %d", ask.MaxSide, ask.Quality)
	return key
}

func (g *Manager) readKept(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer, fetch filestore.Fetch) (kongrpc.FileSent, error) {
	if g.onThisDevice(ask.Node) {
		return fetch(ctx, ask, dst)
	}
	return g.keptFiles().Read(ctx, g.fileKey(ask.Node, ask.Path), ask, dst, fetch)
}

// playerFiles is what players and web views read files with.
type playerFiles struct {
	g      *Manager
	client nodebridge.GatewayProvider
}

func (p playerFiles) ReadFile(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer, road func(io.Writer) io.Writer) (kongrpc.FileSent, error) {
	cli := p.client()
	if cli == nil {
		return kongrpc.FileSent{}, kongrpc.ErrNotConnected
	}
	fetch := throughBreaks(cli)
	return p.g.readKept(ctx, ask, dst, func(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
		return fetch(ctx, ask, road(dst))
	})
}

func (p playerFiles) ReadVideoPiece(ctx context.Context, node, path, part string, dst io.Writer, road func(io.Writer) io.Writer) error {
	cli := p.client()
	if cli == nil {
		return kongrpc.ErrNotConnected
	}
	if p.g.onThisDevice(node) {
		_, err := cli.ReadVideoPart(ctx, node, path, part, "", dst)
		return err
	}
	key := p.g.fileKey(node, path)
	key.Form = "light " + part
	tag, content := p.g.keptFiles().Kept(key, nil)
	var arrived bytes.Buffer
	sent, err := cli.ReadVideoPart(ctx, node, path, part, tag, road(io.MultiWriter(&arrived, dst)))
	switch {
	case err != nil:
	case sent.Unchanged:
		_, err = dst.Write(content)
	default:
		p.g.keptFiles().Keep(key, sent.Tag, nil, arrived.Bytes())
	}
	return err
}
