package explorer

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const savedShows = 3 * time.Second

// about is what the line under a file tells of it: what it is, and what more
// there is to say.
type about struct {
	label string
	facts []string
	// added and deleted lines come after the facts, or in place of them.
	added, deleted int
	// roomy is the line of a file read as text, larger under a finger.
	roomy bool
}

func (a *about) add(facts ...string) {
	for _, fact := range facts {
		if fact != "" {
			a.facts = append(a.facts, fact)
		}
	}
}

// aboutFile is plain: what the line tells now.
func (d *preview) aboutFile(now time.Time) (a about) {
	fp, tx, rv := d.fp, d.tx, &d.fp.richView
	size, tokens := kit.FormatByteSize(fp.fileSize), ""
	if fp.tokenEstimate > 0 {
		tokens = filePreviewTokenLabel(tx, fp.tokenEstimate)
	}
	modified := ""
	if !fp.modTime.IsZero() {
		if at := explorerFormatCompactTime(fp.modTime, now); at != "" {
			modified = tx.FilePreviewModifiedAt(at)
		}
	}
	ending := strings.TrimPrefix(strings.ToUpper(kit.RemotePathExt(fp.path)), ".")
	switch {
	case fp.isShowingDiff():
		return d.aboutDiff()
	case fp.load.waiting:
		// What it says comes with the file.
		return a
	case fp.kind == fileKindAudio:
		meta := d.ex.host.ProbeAudioMeta(fp.mediaSourcePath())
		a.label = kit.FirstNonEmptyString(strings.ToUpper(meta.Format), ending, fp.langName)
		if meta.SampleRate > 0 {
			a.add(fmt.Sprintf("%d Hz", meta.SampleRate))
		}
		if meta.Channels > 0 {
			a.add(strconv.Itoa(meta.Channels) + "ch")
		}
		if meta.Duration > 0 {
			a.add(kit.FormatAudioClock(meta.Duration))
		}
		a.add(size)
		return a
	case fp.kind == fileKindVideo:
		a.label = kit.FirstNonEmptyString(ending, tx.FilePreviewVideoTitle())
		w, h, length := fp.videoFacts()
		if w > 0 && h > 0 {
			a.add(fmt.Sprintf("%d × %d px", w, h))
		}
		if length > 0 {
			a.add(kit.FormatMediaClock(length))
		}
		a.add(size)
		return a
	case fp.kind == fileKindPDF:
		return about{label: "PDF", facts: []string{size}}
	case fp.kind == fileKindCSV && rv.csvPreviewMode && rv.csvData != nil:
		a.label = pick(rv.csvData.Delimiter == '\t', "TSV", csvLabel(ending))
		a.add(tx.FilePreviewStatusRows(rv.csvData.dataRowCount()), tx.FilePreviewStatusColumns(len(rv.csvData.Columns)), size, tokens)
		return a
	case fp.kind == fileKindAsset && (rv.asset.previewMode || fp.textContent == ""):
		a.label = assetKindLabel(tx, rv.asset.kind, fp.path)
		a.add(size, modified)
		return a
	case fp.kind == fileKindHTML && rv.htmlPreviewMode:
		a.label, a.roomy = "HTML", true
		a.add(size, tokens)
		return a
	}
	if label, count, ok := d.aboutParts(); ok {
		a.label = label
		a.add(count)
		if fp.kind == fileKindPatch && rv.patchData != nil {
			a.added, a.deleted = rv.patchData.Additions, rv.patchData.Deletions
		}
		if fp.fileSize > 0 {
			a.add(size)
		}
		if fp.kind != fileKindSQLite {
			a.add(tokens)
		}
		return a
	}
	a.roomy = true
	a.label = fp.langName
	switch {
	case fp.kind == fileKindCSV:
		a.label = csvLabel(ending)
	case fp.kind == fileKindMarkdown && fp.agentContext != nil:
		a.label = tx.FilePreviewAgentContext()
	case fp.kind == fileKindMarkdown && fp.frontMatter != nil && fp.frontMatter.IsSkill:
		a.label = tx.FilePreviewSkillLabel()
	case fp.kind == fileKindHTML:
		a.label = "HTML"
	case fp.kind == fileKindImage:
		a.label = kit.FirstNonEmptyString(a.label, ending)
	}
	a.label = kit.FirstNonEmptyString(a.label, tx.FilePreviewPlainText())
	if m := &fp.mediaView; fp.kind == fileKindImage && m.imgW > 0 && m.imgH > 0 {
		a.add(fmt.Sprintf("%d × %d px", m.imgW, m.imgH))
	} else {
		a.add(tx.FilePreviewStatusLines(pick(fp.partly(), "…", strconv.Itoa(fp.lineCount))))
	}
	a.add(size, tokens, modified)
	return a
}

func csvLabel(ending string) string { return pick(ending == "TSV" || ending == "TAB", "TSV", "CSV") }

// aboutParts counts what a file made of parts holds, in place of its lines.
func (d *preview) aboutParts() (label, count string, ok bool) {
	fp, tx, rv := d.fp, d.tx, &d.fp.richView
	switch fp.kind {
	case fileKindJSONL:
		if label = "JSONL"; rv.jsonlData != nil && !fp.partly() {
			count = tx.FilePreviewJSONLEvents(len(rv.jsonlData.Events))
		}
	case fileKindNotebook:
		if label = "IPYNB"; rv.notebookData != nil {
			count = tx.FilePreviewStatusCells(len(rv.notebookData.Cells))
		}
	case fileKindPatch:
		if label = tx.FilePreviewPatchLabel(); rv.patchData != nil {
			count = tx.FilePreviewPatchFiles(len(rv.patchData.Files))
		}
	case fileKindSQLite:
		if label = "SQLITE"; rv.sqliteData != nil {
			count = tx.FilePreviewStatusTables(len(rv.sqliteData.Tables))
		}
	case fileKindConfig:
		if label = "CONFIG"; rv.configData != nil {
			label = kit.FirstNonEmptyString(strings.ToUpper(rv.configData.Format), label)
			count = tx.FilePreviewStatusKeys(rv.configData.KeyCount)
		}
	case fileKindEnv:
		if label = "ENV"; rv.envData != nil {
			count = tx.FilePreviewStatusKeys(rv.envData.KeyCount)
		}
	default:
		return "", "", false
	}
	return label, count, true
}

func (d *preview) aboutDiff() (a about) {
	fp, tx, v := d.fp, d.tx, &d.fp.diffView
	if a.label = fp.langName; a.label == "" {
		a.label = tx.FilePreviewPlainText()
		if lang := editor.LanguageFor(kit.RemotePathBase(fp.path)); lang != nil {
			a.label = lang.Name
		}
	}
	if a.added, a.deleted = v.diffAdditions, v.diffDeletions; a.added <= 0 && a.deleted <= 0 {
		a.add(tx.FilePreviewStatusLines("0"))
	}
	switch {
	case fp.turnDiffSessionID != "":
	case fp.onDisk():
		a.add(kit.FormatByteSize(fp.fileSize))
	case v.diffKind == "delete":
		a.add(tx.AgentToolDiffDeleted())
	default:
		a.add(tx.FilePreviewNotOnDiskYet())
	}
	return a
}

// footer is the line under the file.
func (d *preview) footer() {
	p, tx, fp, c := d.p, d.tx, d.fp, ui.Current()
	live.From(func() about { return d.aboutFile(c.Now()) }, func(now about) {
		high, pad := float32(24), s.Padding(4, 12)
		if now.roomy {
			pad = s.Padding(4, 14)
			if d.touch {
				high, pad = 28, s.Padding(5, 14)
			}
		}
		ui.Row().Key("fp-footer-"+d.id).Style(s.MinHeight(high), s.NoShrink(true), s.Wrap(true), pad, s.Gap(8)).Children(func() {
			if now.label == "" {
				return
			}
			line(now.label, kit.FontCaption, s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted))
			dot := func() { line("·", kit.FontCaption, s.TextColor(p.Tertiary)) }
			changed := now.added > 0 || now.deleted > 0
			if changed && fp.isShowingDiff() {
				dot()
				d.changedLines(now.added, now.deleted)
			}
			for i, fact := range now.facts {
				dot()
				line(fact, kit.FontCaption, s.TextColor(p.Muted), s.FontFeatures("tnum"))
				if i == 0 && changed && !fp.isShowingDiff() {
					d.changedLines(now.added, now.deleted)
				}
			}
			ui.Box().Style(s.Grow(1))
			if !now.roomy {
				return
			}
			d.editState()
			live.Show(func() bool { return fp.showingSourceText() && fp.edState.Buffer != nil }, func() {
				at := live.Of(func() string {
					cur := fp.edState.CursorPos()
					return tx.FilePreviewStatusCursor(strconv.Itoa(cur.Line+1), strconv.Itoa(cur.Col+1))
				})
				ui.ButtonBase().Key("fp-cursor-btn-"+d.id).Label(tx.FilePreviewGoToLine()).Tooltip(tx.FilePreviewGoToLine()).
					Style(s.Height(18), s.Padding(0, 6), s.Radius(4), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
					OnClick(func() { fp.edState.Run(editor.GoToLine) }).
					Children(func() { line(at, kit.FontCaption, s.TextColor(p.Muted), s.FontFeatures("tnum")) })
			})
		})
	})
}

// editState tells whether the text can be changed, and whether changes to it
// are saved.
func (d *preview) editState() {
	p, tx, fp, c := d.p, d.tx, d.fp, ui.Current()
	left := func() time.Duration { return savedShows - c.Now().Sub(fp.edit.savedAt) }
	live.Sync(func() {
		if fp.edit.editing && left() > 0 {
			live.Again(left())
		}
	})
	live.From(func() string {
		switch {
		case !fp.edit.editing:
			return pick(fp.showingSourceText() && fp.edState.Buffer != nil, tx.FilePreviewReadOnly(), "")
		case d.dirty():
			return tx.FilePreviewUnsaved()
		case left() > 0:
			return tx.FilePreviewSaved()
		}
		return ""
	}, func(says string) {
		switch says {
		case "":
		case tx.FilePreviewUnsaved():
			line(says, kit.FontCaption, s.FontWeight(kit.WeightStrong), s.TextColor(p.Warning))
		case tx.FilePreviewSaved():
			line(says, kit.FontCaption, s.FontWeight(kit.WeightMedium), s.TextColor(p.Success))
		default:
			line(says, kit.FontCaption, s.TextColor(p.Tertiary))
		}
	})
}
