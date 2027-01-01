package explorer

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/internal/client/previewfs"
	"kong/internal/ui/kit"
)

// A pane shows at once what any pane last read of its file, and asks the
// computer behind it what the file holds now: an unchanged one is not sent
// again. What shows stays until the answer is there.

const (
	// knownFilesDesktop and knownFilesPhone bound the memory that copies of
	// files take.
	knownFilesDesktop = 96 << 20
	knownFilesPhone   = 32 << 20
)

// fileCopy is a file as it was read once. The panes that show the file share
// it, so its content never changes.
type fileCopy struct {
	fileLoadResult
	// details are what was last known around the file, nil before they came.
	details *filePreviewDetails
}

// loadArrival is where fresh content takes the reader.
type loadArrival uint8

const (
	arriveInPlace  loadArrival = iota // nowhere: the file is on screen already
	arriveAtTarget                    // to the requested line, or the top
	arriveAsSource                    // the same, in source view
)

// fpLoadState is how a pane gets its file.
type fpLoadState struct {
	// gen counts how often the file was asked for: only the last answer counts.
	// cancel ends that request and is nil once it is over.
	gen    uint64
	cancel context.CancelFunc
	// outdated says that the file changed after it was asked for.
	outdated bool
	// shown is the copy on screen, nil while there is none.
	shown *fileCopy
	// waiting says that nothing of the file can show yet, and arrived how much
	// of it has come.
	waiting bool
	arrived *fileProgress
	arrival loadArrival
	// again says that the reader asked to load the file anew: a page loads
	// again, too, for what it shows of other files.
	again bool
	// missed is why no computer could say what the file holds now. It is asked
	// again once it is back. hushed says that the reader took the notice away.
	missed string
	hushed bool
}

// fileProgress follows a file on its way to this device. Without a size there
// is nothing to follow.
type fileProgress struct{ size, arrived atomic.Int64 }

func newKnownFiles() seen[*fileCopy] {
	if kit.PlatformDesktop {
		return newSeen[*fileCopy](knownFilesDesktop)
	}
	return newSeen[*fileCopy](knownFilesPhone)
}

// keepFile remembers what is read of path, for the next pane that opens it.
func (ex *Controller) keepFile(path string, f *fileCopy) {
	ex.files.keep(pathAt{f.serverID, path}, f, f.weight())
}

// knownFile is the last copy of path on server, nil without one that reaches
// line.
func (ex *Controller) knownFile(server, path string, line int) *fileCopy {
	f, ok := ex.files.look(pathAt{server, path})
	if !ok || !f.reaches(line) || f.localMediaPath != "" && !kit.FileExistsOnDisk(f.localMediaPath) {
		return nil
	}
	return f
}

// weight is about how much memory the copy takes.
func (f *fileCopy) weight() int64 {
	text := int64(len(f.text))
	w := 4<<10 + 2*text + int64(f.imgBytes)
	if f.csv != nil || f.jsonl != nil || f.notebook != nil || f.patch != nil || f.config != nil {
		w += 3 * text
	}
	return w
}

// reaches reports whether line, 0 for none, is in the part of the file that
// the copy has.
func (f *fileCopy) reaches(line int) bool {
	return line == 0 || !f.truncated || line <= strings.Count(f.text, "\n")+1
}

// holdsSame reports whether res, read after the copy, is no other content.
func (f *fileCopy) holdsSame(res fileLoadResult) bool {
	switch {
	case res.outcome == cameNoChange:
		return true
	case f.serverID != res.serverID || f.kind != res.kind || f.assetKind != res.assetKind ||
		f.truncated != res.truncated || f.readOnly != res.readOnly:
		return false
	case f.readable():
		return f.text == res.text
	case f.kind == fileKindImage:
		return f.tag != "" && f.tag == res.tag
	}
	return f.size == res.size && f.modTime.Equal(res.modTime)
}

// openTarget has the pane show target.
func (fp *filePreviewPane) openTarget(ex *Controller, target kit.FilePreviewTarget, projectRoot string) {
	l := &fp.load
	at := kit.NormalizeServerID(fp.serverID)
	sid := kit.NormalizeServerID(kit.FirstNonEmptyString(target.ServerID, fp.serverID))
	// The file may have turned out to be on the other of its two computers.
	moved := fp.path == target.Path && at != sid && fp.elsewhere.serverID == sid &&
		target.OtherServerID != "" && at == kit.NormalizeServerID(target.OtherServerID)
	sameFile := fp.path == target.Path && at == sid || moved
	sameDiff := fp.diffView.diffRaw == target.Diff && fp.diffView.diffKind == target.DiffKind && fp.diffView.diffMovePath == target.DiffMovePath
	sameLine := fp.targetLine == target.Line
	showedDiff := fp.isShowingDiff()
	fp.turnDiffSessionID = target.TurnDiffSessionID
	fp.applyTargetDiff(target, !sameFile || !sameDiff)
	if !sameFile {
		fp.leaveFile(ex)
		fp.path = target.Path
	}
	if !moved {
		fp.serverID, fp.elsewhere = sid, filePreviewElsewhere{serverID: target.OtherServerID}
	}
	fp.elsewhere.attached = target.Attached
	fp.projectRoot = projectRoot
	fp.setTargetRange(target.Line, target.EndLine, target.Col)

	// With nowhere in the file to go, what shows keeps the reader's place.
	switch {
	case target.PreferSource:
		l.arrival = arriveAsSource
	case l.shown == nil || target.Line > 0:
		l.arrival = arriveAtTarget
	default:
		l.arrival = arriveInPlace
	}
	if l.arrival != arriveInPlace || target.Diff != "" && !sameDiff || showedDiff != fp.isShowingDiff() {
		fp.arrivals++
	}
	switch {
	case l.shown == nil || !l.shown.reaches(target.Line):
		l.shown, l.waiting = nil, true
		for _, server := range []string{fp.serverID, fp.elsewhere.serverID} {
			if known := ex.knownFile(server, fp.path, target.Line); known != nil {
				fp.moveToServer(ex, server)
				fp.show(ex, known)
				break
			}
		}
		if l.waiting {
			fp.expect()
		}
	case l.arrival != arriveInPlace:
		fp.arrive()
	}
	if sameFile && sameLine {
		// Opened twice, the file is not asked for twice at the same time.
		fp.changed(ex)
		return
	}
	fp.refresh(ex)
}

// expect has the bars around the file show what its name tells, and nothing of
// the file before.
func (fp *filePreviewPane) expect() {
	if kind := kindNamed(fp.path); fp.kind != kind {
		fp.kind = kind
		fp.startInPreview()
	}
	fp.errText, fp.textContent, fp.langName = "", "", ""
	fp.fileSize, fp.modTime, fp.lineCount, fp.tokenEstimate = 0, time.Time{}, 0, 0
	fp.truncated, fp.readOnly = false, false
}

// leaveFile forgets what belongs to the file that showed until now.
func (fp *filePreviewPane) leaveFile(ex *Controller) {
	fp.stopPlaying(ex)
	fp.releasePicture()
	fp.load.shown, fp.load.missed, fp.load.again = nil, "", false
	fp.crumbExpanded = false
	fp.git, fp.gitDiffLoading, fp.gitDiffErr = previewfs.GitFileInfo{}, false, ""
	fp.agentContext = nil
	fp.frontMatter = nil
	fp.edit = fpEditState{}
	fp.outline = fpOutlineState{scroll: new(ui.ScrollState)}
	fp.siblings = fpSiblingState{}
	fp.mediaView.imgZoom = 0
	fp.mediaView.imgBackdrop = 0
	fp.mediaView.imgScroll = new(ui.ScrollState)
	fp.edState.ReadOnly = true
	fp.edState.OnInput = nil
}

// stopPlaying ends the video or sound of a file that shows no longer, or in
// another version.
func (fp *filePreviewPane) stopPlaying(ex *Controller) {
	fp.closeVideoPlayer(ex)
	if fp.kind != fileKindAudio {
		return
	}
	if active, _, _, _, _ := ex.host.AudioPlaybackState(fp.mediaSourcePath()); active {
		ex.host.StopAudioPlayback()
	}
}

// releasePicture gives back the memory of a picture that no longer shows. Its
// copy keeps the file, and shows again from that.
func (fp *filePreviewPane) releasePicture() {
	if fp.mediaView.imgStop != nil {
		fp.mediaView.imgStop()
		fp.mediaView.imgStop = nil
	}
	if picture, ok := fp.mediaView.imgSrc.(*ui.Bitmap); ok {
		picture.ReleasePixels()
	}
}

// stopLoading drops what is still on its way.
func (fp *filePreviewPane) stopLoading() {
	l := &fp.load
	l.gen++
	l.outdated = false
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
}

// partly reports whether only the beginning of the file shows so far.
func (fp *filePreviewPane) partly() bool {
	return fp.load.shown != nil && fp.load.shown.outcome == camePart
}

// reload is refresh for a reader who asked for it.
func (fp *filePreviewPane) reload(ex *Controller) {
	fp.load.again = true
	fp.load.waiting = fp.load.shown == nil
	fp.refresh(ex)
}

// changed is refresh for a file that may have changed. What is on its way still
// shows: where answers come slower than changes, starting over at each change
// would show none.
func (fp *filePreviewPane) changed(ex *Controller) {
	if fp.load.cancel != nil {
		fp.load.outdated = true
		return
	}
	fp.refresh(ex)
}

// refresh asks the computer what the file holds now, and shows the answer.
func (fp *filePreviewPane) refresh(ex *Controller) {
	fp.stopLoading()
	l := &fp.load
	gen, waiting := l.gen, l.waiting
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel, l.arrived = cancel, &fileProgress{}
	read := &fileRead{ex: ex, path: fp.path, line: fp.targetLine, progress: l.arrived}
	if !fp.partly() {
		read.known = l.shown
	}
	server, elsewhere := kit.NormalizeServerID(fp.serverID), fp.elsewhere
	ex.background(func(onMain func(func())) {
		defer cancel()
		put := func(last bool, show func()) {
			onMain(func() {
				if l.gen != gen {
					return
				}
				show()
				if last {
					l.cancel = nil
					if l.outdated {
						fp.refresh(ex)
					}
				}
				ex.host.InvalidateAllWindows()
			})
		}
		if waiting {
			read.beginning = func(res fileLoadResult) {
				put(false, func() {
					fp.moveToServer(ex, res.serverID)
					fp.show(ex, &fileCopy{fileLoadResult: res})
				})
			}
		}
		res := read.load(ctx, server, elsewhere)
		put(!res.detailsPending, func() { fp.take(ex, res) })
		if !res.detailsPending || ctx.Err() != nil {
			return
		}
		details := ex.loadFilePreviewDetails(ctx, read.path, res)
		put(true, func() { fp.takeDetails(details) })
	})
}

// background runs work off the main thread, with a way back onto it.
func (ex *Controller) background(work func(onMain func(func()))) {
	if !ex.host.RuntimeReady() {
		work(func(fn func()) { fn() })
		return
	}
	go work(mygo.RunOnMain)
}

// take shows what a computer answered.
func (fp *filePreviewPane) take(ex *Controller, res fileLoadResult) {
	l := &fp.load
	again := l.again
	l.arrived, l.missed, l.again = nil, "", false
	l.hushed = l.hushed && res.outcome == cameNoAnswer
	defer func() { l.arrival = arriveInPlace }()
	// What the text links to and shows of other files may have changed as well.
	fp.mdView.codeLinks = nil
	if again {
		fp.mdView.looks++
	}
	if res.outcome == cameNoAnswer {
		if res.errText == "" {
			res.errText = ex.host.Tx().RemoteHostNotConnected(ex.host.ServerLabel(res.serverID))
		}
		l.missed = res.errText
		if l.shown != nil && l.shown.serverID == res.serverID {
			return
		}
	}
	fp.moveToServer(ex, res.serverID)
	fp.mediaView.imgFailed = false
	if l.shown != nil && !fp.partly() && l.shown.holdsSame(res) {
		same := *l.shown
		same.size, same.modTime, same.tag = res.size, res.modTime, res.tag
		l.shown = &same
		fp.fileSize, fp.modTime = res.size, res.modTime
		ex.keepFile(fp.path, l.shown)
		ex.keepShowing(fp, again)
		return
	}
	f := &fileCopy{fileLoadResult: res}
	if res.found() {
		ex.keepFile(fp.path, f)
	} else if res.outcome != cameNoAnswer {
		ex.files.forget(pathAt{res.serverID, fp.path})
	}
	if !fp.isDirty() {
		fp.show(ex, f)
		return
	}
	// The reader decides between their changes and what the file holds now.
	if res.found() {
		l.shown = f
	}
	fp.edit.externalModified = res.text != fp.edState.Buffer.String()
	if !fp.edit.externalModified {
		fp.edit.baseContent, fp.edit.baseVersion = res.text, fp.edState.Buffer.Version()
	}
}

// keepShowing follows a file that was asked for again and is unchanged. again
// says that the reader asked.
func (ex *Controller) keepShowing(fp *filePreviewPane, again bool) {
	switch {
	case fp.kind == fileKindVideo:
		if again {
			fp.closeVideoPlayer(ex)
			fp.mediaView.stream = videoStream{quality: fp.mediaView.stream.quality}
		}
		// The address it streams from may be another one by now.
		fp.mediaView.localMediaPath = ex.mediaPath(fp, fp.load.shown)
		ex.syncFilePreviewRichMedia(fp)
	case again && (fp.kind == fileKindHTML || fp.kind == fileKindPDF):
		fp.ensureDocView(ex)
	case again && fp.kind == fileKindAsset:
		fp.richView.asset.loaded = ""
	}
}

// takeDetails shows what was learned around the file on screen.
func (fp *filePreviewPane) takeDetails(d *filePreviewDetails) {
	shown := fp.load.shown
	if shown == nil {
		return
	}
	if d.git == nil && shown.details != nil {
		d.git = shown.details.git
	}
	shown.details = d
	fp.showDetails(d)
}

func (fp *filePreviewPane) showDetails(d *filePreviewDetails) {
	if d.git != nil {
		fp.git = *d.git
	}
	fp.agentContext = d.agentContext
	if fm := fp.frontMatter; d.skill != nil && fm != nil && fm.IsSkill {
		scanned := *fm
		scanned.Resources, scanned.MissingRefs, scanned.FolderTokens = d.skill.resources, d.skill.missing, d.skill.folderTokens
		fp.frontMatter = &scanned
	}
}

// show puts a copy of the file on screen. The first one goes to where the file
// was opened at, and later ones keep the reader's place.
func (fp *filePreviewPane) show(ex *Controller, f *fileCopy) {
	l := &fp.load
	first, sameKind := l.shown == nil, fp.kind == f.kind
	l.shown, l.waiting = nil, false
	if f.found() {
		l.shown = f
	}
	fp.stopPlaying(ex)
	if f.imgSrc != fp.mediaView.imgSrc {
		fp.releasePicture()
	}
	fp.kind = f.kind
	fp.errText = f.errText
	fp.fileSize = f.size
	fp.modTime = f.modTime
	fp.truncated = f.truncated
	fp.readOnly = f.readOnly
	fp.mediaView.stream = videoStream{}
	fp.mediaView.localMediaPath = ex.mediaPath(fp, f)
	fp.mediaView.showPicture(f)
	fp.showParsed(f, first || !sameKind)
	switch {
	case f.details != nil:
		fp.showDetails(f.details)
	case !f.detailsPending:
		fp.git, fp.agentContext = previewfs.GitFileInfo{}, nil
	case f.kind != fileKindMarkdown:
		fp.agentContext = nil
	}
	fp.mdView.jump = ""
	if first {
		fp.opened++
		fp.mdView.mdScroll, fp.mdView.carry = new(ui.ScrollState), -1
	}
	if !sameKind {
		fp.startInPreview()
	}

	// A page may load from the text, which is set by then.
	defer ex.syncFilePreviewRichMedia(fp)
	if !f.readable() {
		fp.textContent = ""
		fp.lineCount = 0
		fp.langName = ""
		fp.edState.Buffer = nil
		fp.edit = fpEditState{}
		return
	}
	target := lineOf(fp.edState.Buffer, fp.targetLine)
	fp.showText(f, first)
	switch {
	case first:
		fp.arrive()
	case l.arrival != arriveInPlace && target != lineOf(fp.edState.Buffer, fp.targetLine):
		// The line that the reader went to is another one now.
		fp.triggerJump()
	}
}

// showText puts the text of f into the editor. An edit that changed nothing yet
// goes on from it.
func (fp *filePreviewPane) showText(f *fileCopy, first bool) {
	fp.textContent = f.text
	if first || fp.edState.Buffer == nil {
		fp.edState.Buffer = editor.NewBuffer(f.text)
	} else {
		fp.edState.Buffer.Reset(f.text)
	}
	buf := fp.edState.Buffer
	lang := editor.LanguageForText(kit.RemotePathBase(fp.path), f.text)
	buf.SetLanguage(lang)
	fp.langName = ""
	if lang != nil {
		fp.langName = lang.Name
	}
	fp.lineCount = buf.LineCount()
	fp.edState.SoftWrap = fp.softWrap
	fp.edState.LineNumbers = editor.LineNumbersOn
	fp.edState.NoScrollPastEnd = true
	fp.edState.KeepScrollbars = true
	if !fp.canEdit() {
		fp.edit = fpEditState{}
	}
	fp.edState.ReadOnly = !fp.edit.editing
	if fp.edit.editing {
		fp.edit.baseContent, fp.edit.baseVersion = f.text, buf.Version()
	}
}

// showParsed shows what was read out of the text of f. anew says that no
// earlier version of the same file was on screen, whose view could go on.
func (fp *filePreviewPane) showParsed(f *fileCopy, anew bool) {
	rv := &fp.richView
	fp.tokenEstimate = f.tokens
	if old := fp.frontMatter; old != nil && old.IsSkill && f.frontMatter != nil && f.frontMatter.IsSkill {
		// What the folder holds stays until it was looked at again.
		fresh := *f.frontMatter
		fresh.Resources, fresh.MissingRefs, fresh.FolderTokens = old.Resources, old.MissingRefs, old.FolderTokens
		fp.frontMatter = &fresh
	} else {
		fp.frontMatter = f.frontMatter
	}
	if anew {
		rv.csvSort, rv.csvScroll = ui.SortOrder{}, new(ui.ScrollState)
		rv.csvPreviewMode = f.kind == fileKindCSV
		rv.jsonlUI = jsonlUIState{Expanded: make(map[int]bool), Scroll: new(ui.ScrollState)}
		rv.notebookUI = notebookUIState{Scroll: new(ui.ScrollState)}
		rv.patchUI = patchUIState{SoftWrap: true, Scroll: new(ui.ScrollState)}
		rv.sqliteUI = sqliteUIState{Scroll: new(ui.ScrollState)}
		rv.configUI = configUIState{Expanded: openedAtFirst(f.config), Scroll: new(ui.ScrollState)}
		rv.envUI = envUIState{Reveal: make(map[int]bool), Scroll: new(ui.ScrollState)}
	}
	rv.asset.kind = f.assetKind
	if f.text == "" {
		// There is no source to show.
		rv.asset.previewMode = true
	}
	rv.csvData = f.csv
	rv.jsonlData = f.jsonl
	rv.notebookData = f.notebook
	rv.patchData = f.patch
	rv.sqliteData = f.sqlite
	rv.configData = f.config
	rv.envData = f.env
}

// startInPreview shows a file rendered when the last one was of another kind.
// Between files of one kind, the reader's choice stays.
func (fp *filePreviewPane) startInPreview() {
	rv := &fp.richView
	switch fp.kind {
	case fileKindMarkdown:
		fp.mdView.mdPreviewMode = true
	case fileKindAsset:
		rv.asset.previewMode = true
	}
	rv.htmlPreviewMode = fp.kind == fileKindHTML
	rv.structuredPreviewMode = fp.kind == fileKindJSONL || fp.kind == fileKindNotebook ||
		fp.kind == fileKindPatch || fp.kind == fileKindConfig
}

// arrive takes the reader to where the file was opened at.
func (fp *filePreviewPane) arrive() {
	if fp.load.arrival == arriveAsSource {
		fp.setPreviewMode(false)
	}
	fp.triggerJump()
}

// lineOf is the text of line, counted from 1, and "" for one that is not there.
func lineOf(buf *editor.Buffer, line int) string {
	if buf == nil || line < 1 || line > buf.LineCount() {
		return ""
	}
	return buf.Line(line - 1)
}

// mediaPath is where a player finds the file: on this device's disk, or behind
// an address that streams it from its computer.
func (ex *Controller) mediaPath(fp *filePreviewPane, f *fileCopy) string {
	if f.streamed {
		if fp.mediaView.stream.light {
			return ex.host.RemoteLightVideoURL(f.serverID, fp.path)
		}
		return ex.host.RemoteMediaStreamURL(f.serverID, fp.path)
	}
	return f.localMediaPath
}

// moveToServer has the pane show the file of serverID, the one of its two
// computers that turned out to have it.
func (fp *filePreviewPane) moveToServer(ex *Controller, serverID string) {
	if serverID == "" || serverID == kit.NormalizeServerID(fp.serverID) {
		return
	}
	fp.serverID, fp.elsewhere.serverID, fp.elsewhere.first = serverID, fp.serverID, !fp.elsewhere.first
	if _, ok := ex.host.Block(fp.blockID); ok {
		ex.host.SetFilePreviewBlockMeta(fp.blockID, serverID, fp.path, fp.turnDiffSessionID)
	}
}
