package gateway

import (
	"context"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

const (
	// filesAheadAtOnce is how many files of drafts travel side by side. That
	// leaves room for other transfers.
	filesAheadAtOnce = 2
	// fileAheadGrace is how long a file still travels after it left its draft:
	// sending a message empties the draft just before it asks for the files.
	fileAheadGrace = 10 * time.Second
	// fileAheadRest is how long a file that did not get through waits until
	// more typing sends it on its way again.
	fileAheadRest  = 10 * time.Second
	dropFileBudget = 30 * time.Second
)

// messageFiles are the files of drafts and messages on their way to the
// computers of their chats. A file travels while the person still writes, so
// that sending the message only has to finish it.
type messageFiles struct {
	mu     sync.Mutex
	drafts map[string]draftFiles // what each draft holds
	files  map[messageFileKey]*messageFile
	ahead  chan struct{} // holds a token for each file that travels ahead
}

type draftFiles struct {
	server string
	paths  []string
}

type messageFileKey struct{ server, path string }

// messageFile is one file on its way to one computer.
type messageFile struct {
	key     messageFileKey
	size    int64
	changed time.Time

	sending chan struct{} // holds a token while someone sends; guards up and path
	up      *kongrpc.FileUpload
	path    string // on the other computer, once it is finished

	// messageFiles.mu guards the rest.
	messages int                // that wait for the file
	stop     context.CancelFunc // while it travels ahead
	stuck    time.Time          // when it did not get through
}

// localFile is a file of this device that goes along with a message.
type localFile struct{ path, name, mime string }

// fileSender is a gateway that takes files to the computers behind it.
type fileSender interface {
	SendUpload(ctx context.Context, up *kongrpc.FileUpload, finish bool) (path string, err error)
	DropUpload(ctx context.Context, up *kongrpc.FileUpload) error
}

func (g *realGatewayClient) SendUpload(ctx context.Context, up *kongrpc.FileUpload, finish bool) (string, error) {
	return g.cli.SendUpload(ctx, up, finish)
}

func (g *realGatewayClient) DropUpload(ctx context.Context, up *kongrpc.FileUpload) error {
	return g.cli.DropUpload(ctx, up)
}

// fileSenderTo returns who takes files to serverID, and the node it knows that
// computer by. Without a connection there is none.
func (g *Manager) fileSenderTo(serverID string) (to fileSender, node string) {
	if gw, ok := g.Gateway().(fileSender); ok {
		return gw, g.TargetNodeID(serverID)
	}
	if client := g.ServerClientFor(serverID); client != nil {
		return client, ""
	}
	return nil, ""
}

// SendFilesAhead says which files of this device a draft holds now. They travel
// to serverID, the computer of its chat, while the person writes. One that left
// the draft stops, unless its message was sent.
func (g *Manager) SendFilesAhead(draft, serverID string, atts []string, media []agentproto.MediaInput) {
	if g == nil {
		return
	}
	var files []localFile
	if (len(atts) > 0 || len(media) > 0) && !g.IsLocalMachineNode(serverID) {
		files = filesOfMessage(atts, media)
	}
	now := draftFiles{server: pathfmt.NormalizeServerID(serverID)}
	for _, file := range files {
		now.paths = append(now.paths, file.path)
	}
	m := &g.files
	m.mu.Lock()
	defer m.mu.Unlock()
	before := m.drafts[draft]
	if len(files) == 0 {
		delete(m.drafts, draft)
	} else {
		if m.drafts == nil {
			m.drafts = make(map[string]draftFiles)
		}
		m.drafts[draft] = now
	}
	for _, path := range before.paths {
		g.dropFileLater(messageFileKey{before.server, path})
	}
	for _, file := range files {
		key := messageFileKey{now.server, file.path}
		known := before.server == now.server && slices.Contains(before.paths, file.path)
		if f := m.files[key]; !known || f != nil && f.rested(time.Now()) {
			go g.sendFileAhead(key, file)
		}
	}
}

// rested reports whether a file that got stuck may try again.
func (f *messageFile) rested(now time.Time) bool {
	return f.stop == nil && !f.stuck.IsZero() && now.Sub(f.stuck) > fileAheadRest
}

func (g *Manager) sendFileAhead(key messageFileKey, file localFile) {
	info, err := os.Stat(file.path)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	m := &g.files
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	m.mu.Lock()
	var f *messageFile
	if m.wanted(key) {
		f = g.fileOnItsWay(key, file, info)
	}
	if f == nil || f.stop != nil {
		m.mu.Unlock()
		return
	}
	f.stop = stop
	m.mu.Unlock()

	select {
	case m.ahead <- struct{}{}:
		_, err = f.send(ctx, g, false)
		<-m.ahead
	case <-ctx.Done():
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f.stop, f.stuck = nil, time.Time{}
	if err != nil {
		f.stuck = time.Now()
	}
}

// SendingFiles reports whether a file is on its way to another computer.
func (g *Manager) SendingFiles() bool {
	g.files.mu.Lock()
	defer g.files.mu.Unlock()
	for _, f := range g.files.files {
		if f.messages > 0 || f.stop != nil {
			return true
		}
	}
	return false
}

// wanted reports whether a draft holds the file.
func (m *messageFiles) wanted(key messageFileKey) bool {
	for _, draft := range m.drafts {
		if draft.server == key.server && slices.Contains(draft.paths, key.path) {
			return true
		}
	}
	return false
}

// fileOnItsWay returns the upload of this version of a file, a new one when
// there is none. The caller holds the lock of g.files.
func (g *Manager) fileOnItsWay(key messageFileKey, file localFile, info os.FileInfo) *messageFile {
	m := &g.files
	old := m.files[key]
	if old != nil && old.size == info.Size() && old.changed.Equal(info.ModTime()) {
		return old
	}
	if old != nil && old.messages == 0 {
		go g.dropFile(old, old.stop)
	}
	f := &messageFile{
		key: key, size: info.Size(), changed: info.ModTime(),
		sending: make(chan struct{}, 1), up: kongrpc.NewFileUpload("", file.path, file.name, file.mime),
	}
	if m.files == nil {
		m.files = make(map[messageFileKey]*messageFile)
	}
	m.files[key] = f
	return f
}

// dropFileLater gives a file up that nobody wants any more. The caller holds
// the lock of g.files.
func (g *Manager) dropFileLater(key messageFileKey) {
	m := &g.files
	if m.files[key] == nil || m.wanted(key) {
		return
	}
	time.AfterFunc(fileAheadGrace, func() {
		m.mu.Lock()
		f := m.files[key]
		if f == nil || f.messages > 0 || m.wanted(key) {
			m.mu.Unlock()
			return
		}
		delete(m.files, key)
		stop := f.stop
		m.mu.Unlock()
		g.dropFile(f, stop)
	})
}

// dropFile stops a file on its way and has the other computer throw away what
// arrived.
func (g *Manager) dropFile(f *messageFile, stop context.CancelFunc) {
	if stop != nil {
		stop()
	}
	f.sending <- struct{}{} // for good: nobody sends it any more
	to, node := g.fileSenderTo(f.key.server)
	if to == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dropFileBudget)
	defer cancel()
	f.up.Node = node
	_ = to.DropUpload(ctx, f.up)
}

// send brings over what the other computer lacks of the file. finish makes a
// file of it there and returns its path.
func (f *messageFile) send(ctx context.Context, g *Manager, finish bool) (string, error) {
	select {
	case f.sending <- struct{}{}:
		defer func() { <-f.sending }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if f.path != "" {
		return f.path, nil
	}
	to, node := g.fileSenderTo(f.key.server)
	if to == nil {
		return "", kongrpc.ErrNotConnected
	}
	f.up.Node = node
	path, err := to.SendUpload(ctx, f.up, finish)
	if err == nil && finish {
		f.path = path
	}
	return path, err
}

// StageRemoteTurnAttachments brings the files of this device that a message
// names to the computer of its chat, and names them by their paths there: in
// its attachments and media, and in the citations of its text.
func (g *Manager) StageRemoteTurnAttachments(ctx context.Context, serverID, prompt string, atts []string, media []agentproto.MediaInput) (string, []string, []agentproto.MediaInput, error) {
	if len(atts) == 0 && len(media) == 0 || g.IsLocalMachineNode(serverID) {
		return prompt, atts, media, nil
	}
	if to, _ := g.fileSenderTo(serverID); to == nil {
		return prompt, atts, media, nil
	}
	there, err := g.sendMessageFiles(ctx, pathfmt.NormalizeServerID(serverID), filesOfMessage(atts, media))
	if err != nil {
		return "", nil, nil, err
	}
	moved := maps.Clone(there) // by each way a path is written
	atts, media = slices.Clone(atts), slices.Clone(media)
	for i, m := range media {
		if path, ok := there[mediaFilePath(m)]; ok {
			if m.Path != "" {
				moved[strings.TrimSpace(m.Path)] = path
			}
			media[i].Path, media[i].URL = path, ""
		}
	}
	for i, att := range atts {
		if path, ok := there[localPath(att)]; ok {
			moved[strings.TrimSpace(att)] = path
			atts[i] = path
		}
	}
	return citation.RewriteFilePaths(prompt, moved), atts, media, nil
}

// sendMessageFiles brings files to a computer, side by side, and returns where
// each is there. A path that names no file of this device is left out.
func (g *Manager) sendMessageFiles(ctx context.Context, serverID string, files []localFile) (map[string]string, error) {
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	var mu sync.Mutex
	there := make(map[string]string, len(files))
	var all sync.WaitGroup
	for _, file := range files {
		all.Go(func() {
			info, err := os.Stat(file.path)
			if err != nil || info.IsDir() {
				return
			}
			path, err := g.sendMessageFile(ctx, messageFileKey{serverID, file.path}, file, info)
			if err != nil {
				fail(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			there[file.path] = path
		})
	}
	all.Wait()
	return there, context.Cause(ctx)
}

func (g *Manager) sendMessageFile(ctx context.Context, key messageFileKey, file localFile, info os.FileInfo) (string, error) {
	m := &g.files
	m.mu.Lock()
	f := g.fileOnItsWay(key, file, info)
	f.messages++
	m.mu.Unlock()
	path, err := f.send(ctx, g, true)

	m.mu.Lock()
	defer m.mu.Unlock()
	f.messages--
	if m.files[key] != f {
		return path, err
	}
	if err != nil {
		// What arrived is of use when the message is sent again.
		g.dropFileLater(key)
		return "", err
	}
	delete(m.files, key)
	for name, draft := range m.drafts {
		if draft.server == key.server {
			draft.paths = slices.DeleteFunc(slices.Clone(draft.paths), func(path string) bool { return path == key.path })
			m.drafts[name] = draft
		}
	}
	return path, nil
}

// filesOfMessage lists the files a message names, each once. Some of them may
// be on another computer.
func filesOfMessage(atts []string, media []agentproto.MediaInput) []localFile {
	var files []localFile
	add := func(path, name, mime string) {
		if path == "" || slices.ContainsFunc(files, func(f localFile) bool { return f.path == path }) {
			return
		}
		if name = strings.TrimSpace(name); name == "" {
			name = filepath.Base(path)
		}
		files = append(files, localFile{path, name, mime})
	}
	for _, m := range media {
		add(mediaFilePath(m), m.Name, m.MimeType)
	}
	for _, att := range atts {
		add(localPath(att), "", "")
	}
	return files
}

// mediaFilePath returns the path of the file m stands for, "" for one from the
// web.
func mediaFilePath(m agentproto.MediaInput) string {
	path, link := strings.TrimSpace(m.Path), strings.TrimSpace(m.URL)
	switch {
	case link == "":
		return localPath(path)
	case path == "" && strings.HasPrefix(strings.ToLower(link), "file://"):
		if u, err := url.Parse(link); err == nil {
			return localPath(u.Path)
		}
	}
	return ""
}

func localPath(path string) string {
	if path = strings.TrimSpace(path); path == "" {
		return ""
	}
	return filepath.Clean(path)
}
