package explorer

import (
	"context"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (fp *filePreviewPane) canEdit() bool {
	if fp == nil || fp.loading || fp.truncated || fp.readOnly || fp.path == "" || fp.turnDiffSessionID != "" {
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
	if fp.supportsPreviewMode() {
		fp.setPreviewMode(false)
	}
	text := fp.edState.Buffer.String()
	fp.edit.baseContent = text
	fp.edit.baseVersion = fp.edState.Buffer.Version()
	fp.edit.editing = true
	fp.edit.saveErr = ""
	fp.edit.externalModified = false
	fp.edState.ReadOnly = false
	if ex != nil {
		ex.host.InvalidateAllWindows()
	}
}

func (fp *filePreviewPane) discardEdit(ex *Controller) {
	if fp == nil {
		return
	}
	if fp.edState.Buffer != nil && fp.edit.editing {
		fp.edState.Buffer.Set(fp.edit.baseContent)
	}
	fp.edit.editing = false
	fp.edit.saving = false
	fp.edit.saveErr = ""
	fp.edit.externalModified = false
	fp.edState.ReadOnly = true
	if ex != nil {
		ex.host.InvalidateAllWindows()
	}
}

func (fp *filePreviewPane) saveEdit(ex *Controller) {
	if fp == nil || !fp.edit.editing || fp.edit.saving || fp.edState.Buffer == nil || fp.path == "" {
		return
	}
	content := fp.edState.Buffer.String()
	sid := kit.NormalizeServerID(fp.serverID)
	pth := fp.path
	projRoot := fp.projectRoot
	gen := fp.loadGen
	fp.edit.saving = true
	fp.edit.saveErr = ""

	writeAndApply := func() {
		var out kongrpc.FSWriteOutput
		var err error
		if ex.host.HasControlBackendFor(sid) {
			err = ex.host.CallServerNode(context.Background(), sid, "fs.write", kongrpc.FSWriteInput{
				Path:     pth,
				Content:  content,
				Encoding: "utf8",
			}, &out)
		} else {
			err = context.Canceled
		}
		apply := func() {
			if fp.loadGen != gen || fp.path != pth {
				return
			}
			fp.edit.saving = false
			if err != nil {
				fp.edit.saveErr = err.Error()
				ex.host.InvalidateAllWindows()
				return
			}
			fp.textContent = content
			fp.lineCount = fp.edState.Buffer.LineCount()
			fp.fileSize = int64(len(content))
			if out.Size > 0 {
				fp.fileSize = out.Size
			}
			if out.ModTime != "" {
				if parsed, pErr := time.Parse(time.RFC3339, out.ModTime); pErr == nil {
					fp.modTime = parsed
				}
			} else {
				fp.modTime = time.Now()
			}
			if fp.edState.Buffer != nil {
				fp.edState.Buffer.MarkSaved()
				fp.edit.baseVersion = fp.edState.Buffer.Version()
			}
			fp.edit.baseContent = content
			fp.edit.savedAt = time.Now()
			fp.edit.saveErr = ""
			fp.edit.externalModified = false
			fp.reparseTextMetadata(ex, content)
			if fp.kind == fileKindHTML && fp.richView.docView != nil {
				fp.ensureDocView(ex)
			}
			ex.notifyExplorerWorkspaceChange(projRoot, sid, pth)
			ex.host.InvalidateAllWindows()
		}
		if ex.host.RuntimeReady() {
			mygo.RunOnMain(apply)
			return
		}
		apply()
	}

	if !ex.host.RuntimeReady() {
		writeAndApply()
		return
	}
	go writeAndApply()
}

func (fp *filePreviewPane) reparseTextMetadata(ex *Controller, text string) {
	if fp == nil || ex == nil {
		return
	}
	fp.tokenEstimate = estimateTextTokens(text)
	fp.outline = fpOutlineState{}
	switch fp.kind {
	case fileKindMarkdown:
		fp.frontMatter = parseMarkdownFrontMatter(fp.path, text)
		fp.mdView.mdVirtual.reset()
		body := text
		if fp.frontMatter != nil {
			body = fp.frontMatter.Body
		}
		fp.mdView.mdVirtual.ensure(body)
	case fileKindCSV, fileKindJSONL, fileKindNotebook, fileKindPatch, fileKindConfig, fileKindEnv:
		res := classifyLoadedTextBytes(fp.path, fp.fileSize, fp.modTime, []byte(text), fp.truncated)
		fp.richView.csvData = res.csv
		fp.richView.jsonlData = res.jsonl
		fp.richView.notebookData = res.notebook
		fp.richView.patchData = res.patch
		fp.richView.configData = res.config
		fp.richView.envData = res.env
		if res.config != nil {
			fp.richView.structuredPath = fp.path
		}
	}
	_ = filepath.Base(fp.path)
}

func (ex *Controller) renderFilePreviewEditConflictBanner(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if !fp.edit.externalModified && fp.edit.saveErr == "" {
		return
	}
	msg := tx.FilePreviewExternalChanged()
	bg := p.WarningContainer
	fg := p.WarningOnContainer
	if fp.edit.saveErr != "" {
		msg = fp.edit.saveErr
		bg = p.DangerContainer
		fg = p.DangerOnContainer
	}
	ui.Row(c.Key("fp-edit-banner-"+blockID)).MinHeight(30).Shrink(0).Padding(4, 12).Gap(8).
		AlignItems(ui.Center).Background(bg).Children(func() {
		kit.StatusErrorIcon.StandardView(c, fg)
		ui.Text(c, msg).FontSize(kit.FontLabel).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if fp.edit.externalModified {
			reloadBtn := ui.ButtonBase(c.Key("fp-edit-reload-"+blockID)).Height(22).Padding(0, 8).Radius(6).
				Center().Background(p.SurfaceRaised).Border(0.5, p.Border).Label(tx.FilePreviewReload())
			reloadBtn.Children(func() {
				ui.Text(c, tx.FilePreviewReload()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			})
			reloadBtn.OnClick(func() {
				fp.edit.editing = false
				fp.edit.externalModified = false
				fp.edState.ReadOnly = true
				fp.reloadDiskData(ex)
			})
			keepBtn := ui.ButtonBase(c.Key("fp-edit-keep-"+blockID)).Height(22).Padding(0, 8).Radius(6).
				Center().Background(p.SurfaceRaised).Border(0.5, p.Border).Label(tx.FilePreviewKeepMine())
			keepBtn.Children(func() {
				ui.Text(c, tx.FilePreviewKeepMine()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			})
			keepBtn.OnClick(func() {
				fp.edit.externalModified = false
			})
		}
	})
	ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
}

func (ex *Controller) bindFilePreviewEditorSaveShortcut(fp *filePreviewPane) {
	if !fp.edit.editing {
		fp.edState.OnInput = nil
		return
	}
	fp.edState.OnInput = func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyS && ev.Mods == ui.Cmd {
			fp.saveEdit(ex)
			return true
		}
		return false
	}
}
