package explorer

import (
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// besideTree is what a preview offers that shows beside the tree of a Files tab.
type besideTree struct{ pin, toggleTree func() }

type previewOpts struct {
	PaneOpts
	key    string // the pane's
	beside *besideTree
}

// preview draws a file.
type preview struct {
	pen
	fp *filePreviewPane
	// id is the pane's, and host the block that it shows in.
	id, host string
	tones    kit.PreviewTones
	beside   *besideTree
}

func (ex *Controller) renderPreviewTab(o PaneOpts) {
	live.Sync(func() {
		fp := ex.ensureFilePreviewPane(o.BlockID)
		if blk, ok := ex.host.Block(o.BlockID); ok && fp.serverID == kit.LocalServerID {
			fp.serverID = blk.DefaultServerID()
		}
	})
	ex.renderPreview(previewOpts{PaneOpts: o, key: o.BlockID})
}

func (ex *Controller) renderPreview(o previewOpts) {
	live.View(func() {
		d := &preview{
			pen: ex.pen(o.PaneOpts), fp: live.Which(func() *filePreviewPane { return ex.ensureFilePreviewPane(o.key) }),
			id: o.key, host: o.BlockID, tones: ex.host.ChatTones(o.Theme, o.Palette), beside: o.beside,
		}
		ui.Column().Key("file-preview-root-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
			live.Show(func() bool { return d.fp.path != "" }, d.file, func() {
				kit.RenderFilePreviewEmptyCard(d.p, kit.FolderIcon, d.tx.FilePreviewPaneTitle(), "", nil)
			})
			kit.RenderInactivePaneFadeScrim(d.t.Dark, d.p, ex.host.InactivePaneSurface(d.t, d.p))
		})
	})
}

func (d *preview) file() {
	d.followMarkdown()
	d.bar()
	d.hairline(0.85)
	d.translationBar()
	d.editNotice()
	d.sizeNotice()
	body := ui.Column().Key("fp-body-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	d.comesIn(body)
	body.Children(func() { ui.DynamicOn(live.Of(d.shown), d.body) })
	live.Show(func() bool { return d.fp.isShowingDiff() || d.fp.kind.hasFooter() }, func() {
		d.hairline(0.85)
		d.footer()
	})
	d.problem()
}

// comesIn has the pane light up a little as it goes to another file or view.
func (d *preview) comesIn(body ui.Element) {
	if !d.ex.host.IsDesktopPlatform() {
		return
	}
	light := ui.NewAnimated(1, ui.Animation{Duration: 140 * time.Millisecond, Ease: kit.MotionEaseOut})
	ui.Watch(live.Of(func() int { return d.fp.arrivals }), func(now, _ int) {
		if now == d.fp.arrivalSeen {
			return
		}
		if d.fp.arrivalSeen = now; !d.still {
			light.Jump(0.88)
			light.Set(1)
		}
	})
	body.Style(s.Opacity(light.Get))
}

// fileView is what the pane shows of a file.
type fileView uint8

const (
	viewNone fileView = iota
	viewPatchDiff
	viewDiff
	viewWaiting
	viewNotFound
	viewDirectory
	viewError
	viewImage
	viewAudio
	viewVideo
	viewTable
	viewPage
	viewAsset
	viewJSONL
	viewNotebook
	viewPatch
	viewConfig
	viewEnv
	viewSQLite
	viewWriting
	viewMarkdown
	viewSource
)

func (fp *filePreviewPane) view() fileView {
	rv := &fp.richView
	switch {
	case fp.isShowingDiff() && fp.diffView.patch != nil:
		return viewPatchDiff
	case fp.isShowingDiff():
		return viewDiff
	case fp.load.waiting:
		return viewWaiting
	}
	switch fp.kind {
	case fileKindNotFound:
		return viewNotFound
	case fileKindDirectory:
		return viewDirectory
	case fileKindError:
		return viewError
	case fileKindImage:
		return viewImage
	case fileKindAudio:
		return viewAudio
	case fileKindVideo:
		return viewVideo
	case fileKindPDF:
		return viewPage
	case fileKindEnv:
		return viewEnv
	case fileKindSQLite:
		return viewSQLite
	}
	switch {
	case fp.kind == fileKindCSV && rv.csvPreviewMode:
		return viewTable
	case fp.kind == fileKindHTML && rv.htmlPreviewMode:
		return viewPage
	case fp.kind == fileKindAsset && rv.asset.previewMode:
		return viewAsset
	case fp.kind == fileKindJSONL && rv.structuredPreviewMode:
		return viewJSONL
	case fp.kind == fileKindNotebook && rv.structuredPreviewMode:
		return viewNotebook
	case fp.kind == fileKindPatch && rv.structuredPreviewMode:
		return viewPatch
	case fp.kind == fileKindConfig && rv.structuredPreviewMode:
		return viewConfig
	case fp.writesFormatted():
		return viewWriting
	case fp.kind == fileKindMarkdown && fp.mdView.mdPreviewMode:
		return viewMarkdown
	case fp.edState.Buffer != nil:
		return viewSource
	}
	return viewNone
}

// shownFile tells one thing on screen from another: a file that changed goes on
// in the same view.
type shownFile struct {
	view         fileView
	server, path string
	opened       int
	diff         *ui.ScrollState
}

func (d *preview) shown() shownFile {
	fp := d.fp
	at := shownFile{view: fp.view(), server: fp.serverID, path: fp.path}
	switch at.view {
	case viewDiff, viewPatchDiff:
		at.diff = fp.diffView.diffScroll
	default:
		at.opened = fp.opened
	}
	return at
}

func (d *preview) body(at shownFile) {
	fp := d.fp
	switch at.view {
	case viewPatchDiff:
		// The bar above counts the lines and turns wrapping on and off.
		live.View(func() {
			d.patchFiles(live.Which(func() *kit.PatchPreviewData { return fp.diffView.patch }), &fp.diffView.patchUI, func() bool { return fp.softWrap })
		})
	case viewDiff:
		d.diff()
	case viewWaiting:
		d.waiting()
	case viewNotFound:
		d.says(kit.FileDocIcon, d.tx.FilePreviewNotFoundTitle(), d.tx.FilePreviewNotFoundBody(), d.retry)
	case viewDirectory:
		d.says(kit.FolderIcon, d.tx.FilePreviewDirectoryTitle(), d.tx.FilePreviewDirectoryBody(), func() {
			if d.ex.host.CanOpenInLocalHostShell(fp.serverID) {
				kit.RenderPreviewShellButton(d.p, "fp-reveal-dir-"+d.id, kit.FolderIcon, d.tx.FilePreviewRevealInFinder(), d.reveal)
			}
		})
	case viewError:
		live.From(func() string { return pathfmt.ShortenHomeInText(fp.errText) }, func(why string) {
			d.says(kit.StatusErrorIcon, d.tx.FilePreviewPaneTitle(), why, d.retry)
		})
	case viewImage:
		d.image()
	case viewAudio:
		d.audio()
	case viewVideo:
		d.video()
	case viewTable:
		d.table()
	case viewPage:
		d.page()
	case viewAsset:
		d.asset()
	case viewJSONL:
		d.jsonl()
	case viewNotebook:
		d.notebook()
	case viewPatch:
		d.patch()
	case viewConfig:
		d.config()
	case viewEnv:
		d.env()
	case viewSQLite:
		d.sqlite()
	case viewWriting:
		d.writing()
	case viewMarkdown:
		d.markdown()
	case viewSource:
		d.sourceText()
	}
}

// says tells why there is nothing of the file to see.
func (d *preview) says(icon kit.IconRef, title, body string, actions func()) {
	kit.RenderFilePreviewEmptyCard(d.p, icon, title, pathfmt.ShortenHome(d.fp.path)+"\n\n"+body, actions)
}

// retry is the button under a file that did not load.
func (d *preview) retry() {
	kit.RenderPreviewShellButton(d.p, "fp-retry-"+d.id, kit.RefreshIcon, d.tx.AgentRetryAction(), func() { d.fp.reload(d.ex) })
	d.saveShown()
}

// saveShown saves the file to this device, from under what the pane says of it.
func (d *preview) saveShown() {
	key := "fp-save-shown-" + d.id
	d.saveButton(key, func(string) ui.Element {
		return kit.PreviewShellButton(d.p, key, kit.SaveIcon, d.tx.SaveFileDownload())
	})
}

func (d *preview) reveal() {
	if d.ex.host.RuntimeReady() {
		go mygo.Shell.ShowItemInFolder(d.fp.path)
	}
}

func (d *preview) openOutside() { d.openPathOutside(d.fp.path) }

func (d *preview) openPathOutside(path string) {
	if d.ex.host.RuntimeReady() {
		go func() { _ = mygo.Shell.OpenPath(path) }()
	}
}

const (
	// loadingCounted is how large a file is of which it shows how much has come.
	loadingCounted = 1 << 20
	loadingCounts  = 200 * time.Millisecond
)

func (d *preview) waiting() {
	tick := live.Every(loadingCounts, nil)
	kit.ShowLoadingLate(ui.Column().Key("fp-loading-"+d.id).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8))).Children(func() {
		kit.RenderPixelOrbitSpinner(18, d.t.Dark, d.p, d.still)
		ui.Text(live.Of(func() string {
			tick()
			return d.fp.loadingText(d.tx)
		})).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(d.p.Muted))
	})
}

// problem says that no computer could tell whether the file on screen is as it
// was.
func (d *preview) problem() {
	l := &d.fp.load
	live.From(func() string {
		if l.hushed || l.shown == nil || d.fp.isShowingDiff() {
			return ""
		}
		return l.missed
	}, func(why string) {
		if why == "" {
			return
		}
		kit.ProblemOver{
			Key: "fp-problem-" + d.id, Message: d.tx.AgentSessionRefreshFailed(), Detail: pathfmt.ShortenHomeInText(why), Inset: 24,
			Action: d.tx.ExplorerRefresh(), OnAction: func() { d.fp.reload(d.ex) },
			Dismiss: d.tx.AgentDismissNotice(), OnDismiss: func() { l.hushed = true },
		}.Render()
	})
}

// editNotice says that an edit could not be saved, or that the file changed
// meanwhile.
func (d *preview) editNotice() {
	fp, p, tx := d.fp, d.p, d.tx
	type edited struct {
		err     string
		changed bool
	}
	live.From(func() edited { return edited{fp.edit.saveErr, fp.edit.externalModified} }, func(now edited) {
		if now == (edited{}) {
			return
		}
		msg, bg, fg := tx.FilePreviewExternalChanged(), p.WarningContainer, p.WarningOnContainer
		if now.err != "" {
			msg, bg, fg = now.err, p.DangerContainer, p.DangerOnContainer
		}
		ui.Row().Key("fp-edit-banner-"+d.id).Style(s.MinHeight(30), s.NoShrink(true), s.Padding(4, 12), s.Gap(8), s.Background(bg)).Children(func() {
			kit.StatusErrorIcon.StandardView(fg)
			line(msg, kit.FontLabel, s.TextColor(fg), s.Grow(1), s.MinWidth(0))
			if !now.changed {
				return
			}
			choice := func(key, label string, do func()) {
				ui.ButtonBase().Key(key+d.id).Label(label).Style(s.Height(22), s.Padding(0, 8), s.Radius(6),
					s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.Border)).OnClick(do).Children(func() {
					line(label, kit.FontCaption, s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
				})
			}
			choice("fp-edit-reload-", tx.FilePreviewReload(), func() {
				fp.endEdit()
				if fp.load.shown != nil {
					fp.show(d.ex, fp.load.shown)
				}
				fp.refresh(d.ex)
			})
			choice("fp-edit-keep-", tx.FilePreviewKeepMine(), func() { fp.edit.externalModified = false })
		})
		d.hairline(1)
	})
}

// sizeNotice says that only a part of a large file shows.
func (d *preview) sizeNotice() {
	p, tx := d.p, d.tx
	live.From(func() string { return d.fp.partShown(tx) }, func(notice string) {
		if notice == "" {
			return
		}
		ui.Row().Key("fp-trunc-"+d.id).Style(s.Height(26), s.NoShrink(true), s.Padding(0, 12), s.Gap(8), s.Background(p.WarningContainer)).Children(func() {
			kit.StatusErrorIcon.StandardView(p.WarningOnContainer)
			line(notice, kit.FontCaption, s.TextColor(p.WarningOnContainer), s.MinWidth(0), s.Grow(1))
			live.Show(func() bool { return d.ex.host.CanOpenInLocalHostShell(d.fp.serverID) }, func() {
				ui.ButtonBase().Key("fp-trunc-open-"+d.id).Label(tx.FilePreviewOpenExternal()).Tooltip(tx.FilePreviewOpenExternal()).
					Style(s.Width(20), s.Height(20), s.Radius(5), kit.Hovered(s.Background(p.WarningOnContainer.Alpha(0.10))),
						s.Pressed(s.Background(p.WarningOnContainer.Alpha(0.16)))).
					OnClick(d.openOutside).Children(func() { kit.ExternalOpenIcon.StandardView(p.WarningOnContainer) })
			})
		})
		d.hairline(1)
	})
}

// menu opens items from button: as a menu, or on a phone as a sheet named title.
func (d *preview) menu(button ui.Element, key, title string, items func() []kit.ActionSheetItem) {
	if !kit.IsPhoneWorkspace() {
		button.Menu(func(menu *ui.Menu) {
			for _, item := range items() {
				menu.Item(item.Label).Checked(item.Checked).OnClick(item.Run)
			}
		})
		return
	}
	p, open := d.p, kit.SheetOpen(key+"-sheet")
	button.OnClick(func() {
		kit.PlayTouchHapticSelection()
		open.Set(!open.Peek())
	})
	kit.PhonePopoverOrSheet(button, kit.PhonePopoverSheetOpts{
		Key: key, Open: open, Title: title, SheetBg: d.surf.PopoverBg, BorderCol: d.surf.PopoverBorder,
	}, func(ui.Element, bool) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 0, 10, 0), s.Gap(5)).Children(func() {
			for i, item := range items() {
				row := ui.ButtonBase().Key(i).Label(item.Label).Style(
					s.Width(s.Fill), s.MinHeight(46), s.Padding(8, 14), s.Radius(11), s.Justify(s.SpaceBetween),
					s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border), s.Pressed(s.Background(p.Pressed)))
				kit.ApplyTouchPressScale(row, 0.98, d.still)
				row.OnClick(func() {
					kit.PlayTouchHapticSelection()
					open.Set(false)
					item.Run()
				}).Children(func() {
					line(item.Label, kit.FontReading, s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
					if item.Checked {
						kit.CheckIcon.StandardView(p.Accent)
					}
				})
			}
		})
	})
}
