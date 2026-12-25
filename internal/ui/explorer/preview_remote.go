package explorer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"kong/internal/assetviewer"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
)

// Every request to another computer waits for the road there and back, so all
// that a file needs is asked for at once, as far as its name tells what it is.
// The beginning of a long text is a request of its own: a short reply travels
// ahead of the long ones.

// beginningAlone is how long the beginning of a file waits for the rest before
// it shows alone.
const beginningAlone = 50 * time.Millisecond

// fileRead reads the file of a pane.
type fileRead struct {
	ex   *Controller
	path string
	// line is where the reader goes to, 0 for nowhere.
	line     int
	progress *fileProgress
	// known is the copy that shows already, nil without one.
	known *fileCopy
	// beginning shows the first part of a long file. It is nil where something
	// shows already.
	beginning func(fileLoadResult)
}

// load reads the file from server, or from elsewhere when that has none.
func (r *fileRead) load(ctx context.Context, server string, elsewhere filePreviewElsewhere) fileLoadResult {
	res := r.from(ctx, server)
	if res.found() || res.outcome == cameNoAnswer && r.known != nil || ctx.Err() != nil {
		// What shows already is of server, which cannot say just now whether it
		// still is right.
		return res
	}
	if elsewhere.serverID != "" {
		other := r.from(ctx, elsewhere.serverID)
		if other.found() {
			return other
		}
		if elsewhere.first {
			res, server = other, elsewhere.serverID
		}
	}
	if onDisk := elsewhere.attached || r.ex.host.CanOpenInLocalHostShell(server); onDisk && ctx.Err() == nil && kit.FileExistsOnDisk(r.path) {
		res = loadFilePreviewData(r.path, r.line)
		res.serverID = server
	}
	return res
}

func (r *fileRead) from(ctx context.Context, server string) fileLoadResult {
	var res fileLoadResult
	switch {
	case r.ex.host.HasControlBackendFor(server):
		res = r.ask(ctx, server)
	case r.ex.host.CanOpenInLocalHostShell(server):
		res = loadFilePreviewData(r.path, r.line)
	default:
		res = fileLoadResult{kind: fileKindError, outcome: cameNoAnswer}
	}
	res.serverID = server
	return res
}

// ask reads the file from a computer that can be asked.
func (r *fileRead) ask(ctx context.Context, server string) fileLoadResult {
	early, stopEarly := context.WithCancel(ctx)
	defer stopEarly()
	at := &remoteFile{fileRead: r, ctx: early, server: server}
	if r.known != nil && r.known.serverID == server {
		at.tag = r.known.tag
	}
	stat := ahead(at.stat)
	as := readAsNamed(r.path)
	read := at.reader(as)

	st := stat.wait()
	switch {
	case st.err != nil:
		return failedRead(st.err)
	case !st.Exists:
		return fileLoadResult{kind: fileKindNotFound}
	case st.IsDir || st.Kind == "directory":
		return fileLoadResult{kind: fileKindDirectory, size: st.Size, modTime: st.modTime}
	}
	if inside := map[string]readAs{"pdf": asPDF, "sqlite": asSQLite, "image": asPicture}[st.Kind]; inside != asText && (as == asText || as == asPlist) {
		// A look into the file tells what its name does not.
		stopEarly()
		after := *at
		after.ctx = ctx
		read = after.reader(inside)
	}
	res := read(st)
	res.detailsPending = res.found() && !st.modTime.IsZero()
	return res
}

// failedRead is what comes of a request that failed. Unless the computer said
// so itself, the file still may be what it was.
func failedRead(err error) fileLoadResult {
	if hasCode(err, kongproto.ErrCodeNotFound) {
		return fileLoadResult{kind: fileKindNotFound}
	}
	res := fileLoadResult{kind: fileKindError, errText: err.Error()}
	if !answered(err) {
		res.outcome = cameNoAnswer
	}
	return res
}

func hasCode(err error, code string) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && apiErr.Code == code
}

// answered reports whether err is what a computer said, and not that it could
// not be asked.
func answered(err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && !kongproto.IsTransportErrorCode(apiErr.Code)
}

// coming is something on its way.
type coming[T any] struct {
	here chan struct{}
	what T
}

func ahead[T any](fetch func() T) *coming[T] {
	c := &coming[T]{here: make(chan struct{})}
	go func() {
		defer close(c.here)
		c.what = fetch()
	}()
	return c
}

func (c *coming[T]) wait() T {
	<-c.here
	return c.what
}

// within reports whether it arrives before d is over.
func (c *coming[T]) within(d time.Duration) bool {
	select {
	case <-c.here:
		return true
	case <-time.After(d):
		return false
	}
}

// remoteFile is the file of a fileRead on one computer.
type remoteFile struct {
	*fileRead
	ctx    context.Context
	server string
	// tag names the version that shows already, "" for none.
	tag string
}

type fileStat struct {
	kongrpc.FSStatOutput
	modTime time.Time
	err     error
}

func (f *remoteFile) stat() (st fileStat) {
	st.err = f.ex.host.CallServerNode(f.ctx, f.server, "fs.stat", kongrpc.FSStatInput{Path: f.path}, &st.FSStatOutput)
	st.modTime, _ = time.Parse(time.RFC3339, st.ModTime)
	return st
}

// reader asks for what a file of this sort needs, and returns how to read it
// once fs.stat has answered.
func (f *remoteFile) reader(as readAs) func(fileStat) fileLoadResult {
	switch as {
	case asAsset:
		return f.asset()
	case asPicture:
		if f.ex.host.CanOpenInLocalHostShell(f.server) {
			return f.originalPicture()
		}
		return f.smallPicture()
	case asVideo:
		return f.video
	case asAudio:
		return f.audio
	case asPDF:
		return func(st fileStat) fileLoadResult {
			return f.copied(st, fileKindPDF, kit.FilePreviewMaxRemotePDFSize, ".pdf")
		}
	case asSQLite:
		return f.database
	case asPlist:
		return f.propertyList
	}
	return f.text()
}

// filePart is what came of a request for a part of the file.
type filePart struct {
	raw  []byte
	sent kongrpc.FileSent
	// more says that the file goes on behind raw.
	more bool
	err  error
}

// part asks for the part of the file from from on that is at most first long.
// An older Kong sends all there is, of which limit is kept.
func (f *remoteFile) part(ctx context.Context, from, first, limit int64) (p filePart) {
	ask := kongrpc.FileAsk{Path: f.path, From: from, First: first}
	if from == 0 {
		ask.Known = f.tag
	}
	// A file that changes while it is read is read once more.
	for range 2 {
		head := kongrpc.FileHead{Limit: limit}
		p.sent, p.err = f.ex.host.ReadNodeFile(ctx, f.server, ask, counting{&head, &f.progress.arrived})
		p.raw = head.Bytes()
		p.more = head.More() || p.sent.Size > from+int64(len(p.raw))
		if head.More() {
			p.err = nil
		}
		if !errors.Is(p.err, kongrpc.ErrFileChanged) {
			break
		}
	}
	return p
}

// counting counts what it writes.
type counting struct {
	to    io.Writer
	total *atomic.Int64
}

func (c counting) Write(p []byte) (int, error) {
	n, err := c.to.Write(p)
	c.total.Add(int64(n))
	return n, err
}

// unchanged is the answer that what shows already is right.
func (f *remoteFile) unchanged(st fileStat) fileLoadResult {
	res := f.known.fileLoadResult
	res.outcome, res.size, res.modTime = cameNoChange, st.Size, st.modTime
	return res
}

func (f *remoteFile) text() func(fileStat) fileLoadResult {
	limit := int64(kit.FilePreviewMaxBytes)
	if f.line > 0 {
		limit = kit.FilePreviewMaxLineBytes
	}
	if f.beginning == nil || f.line > 0 || !showsInPart(f.path) {
		whole := ahead(func() filePart { return f.part(f.ctx, 0, limit, limit) })
		return func(st fileStat) fileLoadResult {
			f.progress.size.Store(min(st.Size, limit))
			return f.textOf(st, whole.wait())
		}
	}

	restCtx, stopRest := context.WithCancel(f.ctx)
	head := ahead(func() filePart { return f.part(f.ctx, 0, kongproto.FileBeginning, limit) })
	rest := ahead(func() filePart {
		return f.part(restCtx, kongproto.FileBeginning, limit-kongproto.FileBeginning, limit-kongproto.FileBeginning)
	})
	return func(st fileStat) fileLoadResult {
		defer stopRest()
		first := head.wait()
		begun := f.textOf(st, first)
		if !begun.readable() || !first.more || first.sent.Size < 0 {
			return begun
		}
		if !rest.within(beginningAlone) {
			begun.outcome, begun.truncated, begun.detailsPending = camePart, false, true
			begun.serverID, begun.tokens = f.server, 0
			f.beginning(begun)
		}
		second := rest.wait()
		if second.err != nil {
			return failedRead(second.err)
		}
		if second.sent.Tag != first.sent.Tag {
			// The file changed between the two.
			return f.textOf(st, f.part(f.ctx, 0, limit, limit))
		}
		second.raw = append(bytes.Clone(first.raw), second.raw...)
		return f.textOf(st, second)
	}
}

// showsInPart reports whether the beginning of a text shows as the whole does.
func showsInPart(path string) bool {
	return !kit.IsCSVPreviewExt(path) && !kit.IsHTMLPreviewExt(path) && !previewfmt.IsNotebookExt(path) &&
		!previewfmt.IsPatchExt(path) && !previewfmt.IsConfigExt(path) && !previewfmt.IsEnvPath(path)
}

func (f *remoteFile) textOf(st fileStat, p filePart) fileLoadResult {
	switch {
	case p.err != nil:
		return failedRead(p.err)
	case p.sent.Unchanged:
		return f.unchanged(st)
	}
	size := p.sent.Size
	if size < 0 {
		size = st.Size
	}
	res := classifyLoadedTextBytes(f.path, size, st.modTime, p.raw, p.more)
	res.tokens = estimateTextTokens(res.text)
	res.tag = p.sent.Tag
	return res
}

func (f *remoteFile) asset() func(fileStat) fileLoadResult {
	const limit = kit.FilePreviewMaxBytes
	var source *coming[filePart]
	if assetviewer.HasSource(f.path) {
		source = ahead(func() filePart { return f.part(f.ctx, 0, limit, limit) })
	}
	return func(st fileStat) fileLoadResult {
		var p filePart
		res := loadAssetPreview(f.path, st.Size, st.modTime, func() ([]byte, bool, error) {
			p = source.wait()
			return p.raw, p.more, p.err
		})
		switch {
		case p.err != nil:
			return failedRead(p.err)
		case p.sent.Unchanged:
			return f.unchanged(st)
		}
		res.tag = p.sent.Tag
		return res
	}
}

// originalPicture reads a picture of this computer.
func (f *remoteFile) originalPicture() func(fileStat) fileLoadResult {
	const limit = kit.FilePreviewMaxImageSize
	original := ahead(func() filePart { return f.part(f.ctx, 0, limit, limit) })
	return func(st fileStat) fileLoadResult {
		f.progress.size.Store(st.Size)
		p := original.wait()
		switch {
		case p.err != nil:
			return failedRead(p.err)
		case p.sent.Unchanged:
			return f.unchanged(st)
		case p.more:
			return hexResult(st.Size, st.modTime)
		}
		res := pictureResult(f.path, p.raw, st.Size, st.modTime)
		res.tag = p.sent.Tag
		return res
	}
}

// smallPicture reads a picture of another computer as large as a window shows
// it. The original follows once someone looks closer.
func (f *remoteFile) smallPicture() func(fileStat) fileLoadResult {
	type answer struct {
		head        kongrpc.FileHead
		meta        kongrpc.ImagePreviewMeta
		unsupported bool
		err         error
	}
	small := ahead(func() (a answer) {
		a.head.Limit = kit.FilePreviewMaxImageSize
		a.meta, a.unsupported, a.err = f.ex.host.ReadNodeImage(f.ctx, f.server, kongrpc.ImageAsk{
			Path: f.path, MaxSide: kit.SmallPictureMaxSide, Quality: kit.SmallPictureQuality, Known: f.tag,
		}, &a.head)
		return a
	})
	return func(st fileStat) fileLoadResult {
		a := small.wait()
		switch {
		case a.unsupported:
			return f.originalPicture()(st)
		case a.head.More() || hasCode(a.err, kongproto.ErrCodeTooLarge):
			return hexResult(st.Size, st.modTime)
		case a.err != nil:
			return failedRead(a.err)
		case a.meta.Unchanged:
			return f.unchanged(st)
		}
		res := pictureResult(f.path, a.head.Bytes(), st.Size, st.modTime)
		res.tag, res.imgSmall = a.meta.Tag, a.meta.IsPreview
		if a.meta.OrigWidth > 0 && a.meta.OrigHeight > 0 {
			res.imgW, res.imgH = a.meta.OrigWidth, a.meta.OrigHeight
		}
		return res
	}
}

func (f *remoteFile) video(st fileStat) fileLoadResult {
	if f.ex.host.RuntimeReady() && f.ex.host.RemoteMediaStreamURL(f.server, f.path) != "" {
		return fileLoadResult{kind: fileKindVideo, size: st.Size, modTime: st.modTime, streamed: true}
	}
	return f.copied(st, fileKindVideo, kit.FilePreviewMaxRemoteVideoSize, ".mp4")
}

func (f *remoteFile) audio(st fileStat) fileLoadResult {
	if f.ex.host.CanOpenInLocalHostShell(f.server) && kit.FileExistsOnDisk(f.path) {
		return fileLoadResult{kind: fileKindAudio, size: st.Size, modTime: st.modTime}
	}
	res := f.copied(st, fileKindAudio, kit.FilePreviewMaxRemoteAudioSize, ".wav")
	if res.localMediaPath != "" {
		f.ex.host.CacheRemoteAudioPath(kit.QualifyServerEntityID(f.server, f.path), res.localMediaPath)
	}
	return res
}

func (f *remoteFile) database(st fileStat) fileLoadResult {
	if !kit.PlatformDesktop {
		return hexResult(st.Size, st.modTime)
	}
	res := f.copied(st, fileKindSQLite, kit.FilePreviewMaxRemoteSQLiteSize, ".sqlite")
	if res.localMediaPath != "" {
		res.sqlite = loadSQLitePreview(f.ctx, res.localMediaPath)
	}
	return res
}

func (f *remoteFile) propertyList(st fileStat) fileLoadResult {
	if st.Size > kit.FilePreviewMaxBytes {
		return f.text()(st)
	}
	res := f.copied(st, fileKindConfig, kit.FilePreviewMaxBytes, ".plist")
	if res.localMediaPath != "" {
		res.readPlist(res.localMediaPath)
	}
	return res
}

// copied puts the file on this device's disk, for what reads only from there.
// One larger than maxBytes shows as bytes.
func (f *remoteFile) copied(st fileStat, kind fileContentKind, maxBytes int64, ext string) fileLoadResult {
	if st.Size > maxBytes {
		return hexResult(st.Size, st.modTime)
	}
	f.progress.size.Store(st.Size)
	local, err := f.ex.host.FetchNodeMediaToCache(f.ctx, pathfmt.MediaFile{
		ServerID: f.server, Path: f.path, Size: st.Size, ModTime: st.modTime,
		MaxBytes: maxBytes, FallbackExt: ext, Arrived: f.progress.arrived.Store,
	})
	if err != nil {
		return failedRead(err)
	}
	return fileLoadResult{kind: kind, size: st.Size, modTime: st.modTime, localMediaPath: local}
}
