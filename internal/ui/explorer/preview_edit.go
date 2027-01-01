package explorer

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func (fp *filePreviewPane) canEdit() bool {
	if fp == nil || fp.load.waiting || fp.partly() || fp.truncated || fp.readOnly || fp.path == "" || fp.turnDiffSessionID != "" {
		return false
	}
	if fp.edState.Buffer == nil {
		return false
	}
	return fp.diskHasReadableText()
}

func (fp *filePreviewPane) isDirty() bool {
	if fp == nil || !fp.edit.editing || fp.edState.Buffer == nil {
		return false
	}
	if fp.edState.Buffer.Version() != fp.edit.baseVersion {
		return fp.edState.Buffer.String() != fp.edit.baseContent
	}
	return false
}

func (fp *filePreviewPane) enterEditMode(ex *Controller) {
	if !fp.canEdit() {
		return
	}
	fp.diffView.diffViewMode = false
	if fp.mdView.formatted = fp.previewModeActive() && fp.canWriteFormatted(); fp.mdView.formatted {
		fp.mdView.writing.Reset()
		fp.carryMarkdownScroll()
	} else if fp.supportsPreviewMode() {
		fp.setPreviewMode(false)
	}
	fp.edit = fpEditState{
		editing: true, baseContent: fp.edState.Buffer.String(), baseVersion: fp.edState.Buffer.Version(),
	}
	fp.edState.ReadOnly = false
	if ex != nil {
		ex.host.InvalidateAllWindows()
	}
}

// discardEdit goes back to the file as it is, and undo brings the edit back.
func (fp *filePreviewPane) discardEdit(ex *Controller) {
	if fp == nil || !fp.edit.editing {
		return
	}
	base := fp.edit.baseContent
	if fp.edState.Buffer != nil {
		fp.edState.Buffer.Set(base)
	}
	fp.endEdit()
	if f := fp.load.shown; f != nil && f.text != base {
		fp.show(ex, f)
	} else if f != nil {
		fp.showEdited(f)
	}
	ex.host.InvalidateAllWindows()
}

func (fp *filePreviewPane) endEdit() {
	if fp.writesFormatted() {
		fp.carryMarkdownScroll()
	}
	fp.edit = fpEditState{}
	fp.edState.ReadOnly = true
}

// showUnsaved has the rendered view show what the reader typed.
func (fp *filePreviewPane) showUnsaved() {
	text := fp.edState.Buffer.String()
	fp.showEdited(&fileCopy{fileLoadResult: readSource(fp.path, fp.fileSize, fp.modTime, text)})
}

// showEdited shows what f holds where the editor has its text already.
func (fp *filePreviewPane) showEdited(f *fileCopy) {
	fp.textContent = f.text
	fp.showParsed(f, false)
}

// readSource reads a text that this device has in full.
func readSource(path string, size int64, modTime time.Time, text string) fileLoadResult {
	var res fileLoadResult
	if isAssetPath(path) {
		res = loadAssetPreview(path, size, modTime, func() ([]byte, bool, error) { return []byte(text), false, nil })
	} else {
		res = classifyLoadedTextBytes(path, size, modTime, []byte(text), false)
	}
	res.tokens = estimateTextTokens(res.text)
	return res
}

// saveEdit writes what the reader typed. Before the answer is there they may
// type on, or go to another file.
func (fp *filePreviewPane) saveEdit(ex *Controller) {
	if fp == nil || !fp.edit.editing || fp.edit.saving || fp.edState.Buffer == nil || fp.path == "" {
		return
	}
	server, path := kit.NormalizeServerID(fp.serverID), fp.path
	if !ex.host.HasControlBackendFor(server) {
		fp.edit.saveErr = ex.host.Tx().RemoteHostNotConnected(ex.host.ServerLabel(server))
		return
	}
	content, version := fp.edState.Buffer.String(), fp.edState.Buffer.Version()
	fp.edit.saving, fp.edit.saveErr = true, ""
	ex.background(func(onMain func(func())) {
		var out kongrpc.FSWriteOutput
		err := ex.host.CallServerNode(context.Background(), server, "fs.write", kongrpc.FSWriteInput{Path: path, Content: content, Encoding: "utf8"}, &out)
		var saved *fileCopy
		if err == nil {
			modTime, timeErr := time.Parse(time.RFC3339, out.ModTime)
			if timeErr != nil {
				modTime = time.Now()
			}
			saved = &fileCopy{fileLoadResult: readSource(path, out.Size, modTime, content)}
			saved.serverID, saved.tag = server, out.Tag
		}
		onMain(func() {
			here := fp.edit.saving && fp.path == path && kit.NormalizeServerID(fp.serverID) == server
			switch {
			case err != nil && here:
				fp.edit.saving, fp.edit.saveErr = false, err.Error()
			case err != nil:
				ex.host.QueueToast("error", kit.RemotePathBase(path), err.Error())
			default:
				ex.keepFile(path, saved)
				if here {
					fp.takeSaved(ex, saved, content, version)
				}
				ex.notifyExplorerWorkspaceChange(server, path)
			}
			ex.host.InvalidateAllWindows()
		})
	})
}

// takeSaved shows that f holds what the reader had typed at version. What they
// typed since is still to be saved.
func (fp *filePreviewPane) takeSaved(ex *Controller, f *fileCopy, content string, version uint64) {
	// What was on its way is older than this.
	fp.stopLoading()
	if fp.load.shown != nil {
		f.details = fp.load.shown.details
	}
	fp.load.shown = f
	fp.fileSize, fp.modTime = f.size, f.modTime
	fp.lineCount = fp.edState.Buffer.LineCount()
	fp.edit = fpEditState{editing: true, savedAt: time.Now(), baseContent: content, baseVersion: version}
	if fp.edState.Buffer.Version() == version {
		fp.edState.Buffer.MarkSaved()
	}
	fp.showEdited(f)
	if fp.kind == fileKindHTML && fp.richView.docView != nil {
		fp.ensureDocView(ex)
	}
}

// saves reports whether ev asks to save the edit, and saves it then.
func (fp *filePreviewPane) saves(ex *Controller, ev editor.InputEvent) bool {
	if !fp.edit.editing || ev.Kind != editor.InputKeyDown || ev.Key != ui.KeyS || ev.Mods != ui.Cmd {
		return false
	}
	fp.saveEdit(ex)
	return true
}
