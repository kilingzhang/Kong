package explorer

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// compactBarW is the width under which a bar with large buttons keeps to
	// one line and puts most of them into a menu.
	compactBarW = float32(520)
	// foldersBarW is how wide a bar has to be to name the folders of the file,
	// and buttonsBarW a compact one to keep the buttons for the text.
	foldersBarW = float32(430)
	buttonsBarW = float32(360)
)

// bar is over the file: where it is, how it shows, and what can be done with it.
func (d *preview) bar() {
	compact := live.Of(func() bool { w := d.paneW(); return d.touch && w > 0 && w < compactBarW })
	ui.DynamicOn(compact, func(compact bool) {
		ui.Row().Key("fp-inspector-"+d.id).Style(s.MinHeight(kit.WorkspaceControlSize(34)), s.NoShrink(true), s.Padding(5, 10, 5, 14),
			s.GapX(8), s.GapY(3), s.Wrap(!compact), s.AlignContent(s.Center)).Children(func() {
			d.place(compact)
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			d.targetPill()
			d.modes()
			d.translationButton()
			d.actions(compact)
		})
	})
}

// place names the file and the folders that it is in.
func (d *preview) place(compact bool) {
	p, tx, fp := d.p, d.tx, d.fp
	if d.beside != nil {
		kit.LeafAction(p, p.Muted, "fp-tree-toggle-"+d.id, kit.SidebarIcon, tx.ExplorerToggleTree(), d.beside.toggleTree)
	}
	live.From(func() string {
		switch v := &fp.diffView; {
		case !fp.hasDiff():
			return ""
		case v.diffKind == "add", v.diffKind == "delete":
			return v.diffKind
		case v.diffMovePath != "":
			return "move"
		}
		return ""
	}, func(change string) {
		switch change {
		case "add":
			kit.AgentReqPillBadge(p.SuccessContainer, s.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
		case "delete":
			kit.AgentReqPillBadge(p.DangerContainer, s.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
		case "move":
			kit.AgentReqPillBadge(p.InfoContainer, s.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
		}
	})
	type named struct {
		path, root string
		file       bool // and not a turn's changes
	}
	live.From(func() named {
		return named{fp.displayPath(tx), fp.projectRoot, fp.turnDiffSessionID == "" && fp.path != ""}
	}, func(at named) {
		_, base := kit.SplitDisplayPath(at.path, at.root)
		switch {
		case compact:
			d.folderLine(at.path, at.root)
		case at.file:
			live.Show(func() bool { w := d.paneW(); return w <= 0 || w >= foldersBarW }, func() { d.crumbs(at.path, at.root) })
			d.fileName(at.path, base)
		default:
			live.Show(func() bool { w := d.paneW(); return w <= 0 || w >= foldersBarW }, func() { d.crumbs(at.path, at.root) })
			line(base, kit.FontLabel, s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.MinWidth(0), s.Shrink(1)).Tooltip(pathfmt.ShortenHome(at.path))
		}
	})
	type counted struct{ added, deleted int }
	live.From(func() counted {
		if !fp.hasDiff() {
			return counted{}
		}
		return counted{fp.diffView.diffAdditions, fp.diffView.diffDeletions}
	}, func(n counted) { d.changedLines(n.added, n.deleted) })
}

// changedLines counts the lines that a diff adds and deletes.
func (d *pen) changedLines(added, deleted int) {
	count := func(sign string, n int, tone s.Color) {
		if n > 0 {
			ui.Text(sign+strconv.Itoa(n)).Style(d.code(kit.FontCaption), s.TextColor(tone), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		}
	}
	count("+", added, d.p.Success)
	count("-", deleted, d.p.Danger)
}

// folderLine is all that a compact bar tells: the title is above it already.
func (d *preview) folderLine(path, root string) {
	dir, _ := kit.SplitDisplayPath(path, root)
	dir = strings.TrimSuffix(dir, "/")
	live.From(func() string { return kit.FirstNonEmptyString(dir, d.fp.langName) }, func(words string) {
		if words != "" {
			line(words, kit.FontCaption, d.monoFont(), s.TextColor(d.p.Muted), s.MinWidth(0), s.Shrink(1)).Tooltip(pathfmt.ShortenHome(path))
		}
	})
}

// crumbs are the folders of the file, which open in the Files tab.
func (d *preview) crumbs(path, root string) {
	labels, dirs := kit.FilePreviewCrumbSegments(path, root)
	row := ui.Row().Key("fp-crumb-"+d.id).Style(s.Shrink(1), s.MinWidth(0), s.Gap(5)).Tooltip(pathfmt.ShortenHome(path))
	if len(labels) == 0 {
		return
	}
	next := func() { line("›", kit.FontLabel, s.TextColor(d.p.Tertiary), s.NoShrink(true)) }
	crumb := func(key any, label, tip string, look s.Attr, open func()) {
		ui.ButtonBase().Key(key).Label(label).Tooltip(tip).Style(s.Height(20), s.Padding(0, 3), s.Radius(4), kit.Hovered(s.Background(d.p.Hover)), look).
			OnClick(open).Children(func() {
			line(label, kit.FontLabel, s.TextColor(d.p.Muted), s.MinWidth(0))
		})
		next()
	}
	row.Children(func() {
		live.From(func() int {
			if len(labels) > 3 && !d.fp.crumbExpanded {
				return len(labels) - 2
			}
			return 0
		}, func(first int) {
			if first > 0 {
				ui.ButtonBase().Key("expand").Label(d.tx.FilePreviewCrumbExpand()).Tooltip(pathfmt.ShortenHome(path)).
					Style(s.Height(20), s.Padding(0, 3), s.Radius(4), s.NoShrink(true), kit.Hovered(s.Background(d.p.Hover))).
					OnClick(func() { d.fp.crumbExpanded = true }).Children(func() { line("…", kit.FontLabel, s.TextColor(d.p.Muted)) })
				next()
			}
			for i := first; i < len(labels); i++ {
				crumb(i, labels[i], pathfmt.ShortenHome(dirs[i]), s.Of(s.Shrink(1), s.MinWidth(0)), func() {
					d.ex.host.RevealFileInExplorer(d.host, d.fp.projectRoot, dirs[i], d.fp.serverID)
				})
			}
		})
	})
}

// fileName is the file's name, which opens the list of the files beside it.
func (d *preview) fileName(path, name string) {
	p, sib := d.p, &d.fp.siblings
	open := live.Of(func() bool { return sib.open })
	btn := ui.ButtonBase().Key("fp-sib-btn-"+d.id).Label(name).Tooltip(pathfmt.ShortenHome(path)).Style(
		s.Height(22), s.Padding(0, 5), s.Radius(5), s.Gap(3), s.MinWidth(0), s.Shrink(1),
		kit.Hovered(s.Background(p.Hover)), s.When(open, s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
		OnClick(func() { sib.open = !sib.open })
	btn.Children(func() {
		line(name, kit.FontLabel, s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.MinWidth(0), s.Shrink(1))
	})
	d.siblings(btn)
}

// targetPill goes back to the line that the file was opened at.
func (d *preview) targetPill() {
	p, tx, fp := d.p, d.tx, d.fp
	type lines struct{ from, to int }
	live.From(func() lines {
		if fp.targetLine <= 0 || fp.isShowingDiff() {
			return lines{}
		}
		return lines{fp.targetLine, fp.targetEndLine}
	}, func(at lines) {
		if at.from == 0 {
			return
		}
		words, tip := "L"+strconv.Itoa(at.from), tx.FilePreviewJumpTarget(strconv.Itoa(at.from))
		if at.to > at.from {
			words, tip = fmt.Sprintf("L%d–%d", at.from, at.to), tx.FilePreviewJumpRange(strconv.Itoa(at.from), strconv.Itoa(at.to))
		}
		pill := ui.ButtonBase().Key("fp-jump-"+d.id).Label(tip).Tooltip(tip).Style(s.Height(kit.WorkspaceControlSize(22)), s.NoShrink(true),
			s.Padding(0, 8), s.Radius(11), s.Gap(4), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.28)))
		kit.StylePillControl(pill, p.Accent).OnClick(func() {
			fp.diffView.diffViewMode = false
			if fp.supportsPreviewMode() {
				fp.setPreviewMode(false)
			}
			fp.triggerJump()
		}).Children(func() {
			kit.TargetLineIcon.StandardView(p.AccentOnContainer)
			line(words, kit.FontCaption, s.FontWeight(kit.WeightStrong), s.TextColor(p.AccentOnContainer), s.FontFeatures("tnum"))
		})
	})
}

// modes switches between the diff, the rendered view and the source, where the
// file has more than one of them.
func (d *preview) modes() {
	tx, fp := d.tx, d.fp
	type offered struct{ diff, rendered, source bool }
	live.From(func() offered {
		diff, rendered := fp.hasDiff(), fp.supportsPreviewMode()
		if diff && !fp.diskHasReadableText() || !diff && !rendered {
			return offered{}
		}
		return offered{diff, rendered, true}
	}, func(has offered) {
		if has == (offered{}) {
			return
		}
		rendered := func() bool { return fp.supportsPreviewMode() && fp.previewModeActive() }
		diff := func() bool { return fp.hasDiff() && fp.diffView.diffViewMode }
		d.modeSwitch("fp-mode-seg-", func() {
			if has.diff {
				d.mode("fp-diff-mode-", tx.FilePreviewModeDiff(), diff, func() { fp.diffView.diffViewMode = true })
			}
			if has.rendered {
				d.mode("fp-render-mode-", tx.FilePreviewModeRendered(), func() bool { return !diff() && rendered() }, func() {
					fp.diffView.diffViewMode = false
					fp.showRendered()
				})
			}
			d.mode("fp-source-mode-", tx.FilePreviewModeSource(), func() bool { return !diff() && !rendered() }, func() {
				fp.diffView.diffViewMode = false
				fp.setPreviewMode(false)
				if fp.targetLine > 0 {
					fp.triggerJump()
				}
			})
		})
	})
}

// modeSwitch holds buttons of which one is chosen (mode).
func (d *preview) modeSwitch(key string, buttons func()) {
	height, radius := float32(22), float32(6)
	if d.touch {
		height, radius = 30, 8
	}
	ui.Row().Key(key+d.id).Style(s.Height(height), s.NoShrink(true), s.Padding(2), s.Radius(radius), s.Gap(2),
		s.Background(d.p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(d.p.Border)).Children(buttons)
}

func (d *preview) mode(key, label string, on func() bool, choose func()) {
	p := d.p
	height, radius, pad, size := float32(18), float32(4.5), float32(8), kit.FontCaption
	if d.touch {
		height, radius, pad, size = 25, 6, 10, kit.FontLabel
	}
	on = live.Of(on)
	ui.ButtonBase().Key(key+d.id).Label(label).AccessSelected(on).Style(s.Height(height), s.Padding(0, pad), s.Radius(radius),
		s.BorderWidth(0.5), s.BorderColor(s.Transparent), s.TextColor(p.Muted), kit.Hovered(s.Background(p.Hover)),
		kit.Holds(on, s.Background(p.SurfaceRaised), s.BorderColor(p.Border), s.TextColor(p.Text), s.FontWeight(kit.WeightMedium)),
	).OnClick(choose).Children(func() { line(label, size) })
}

// actions are what can be done with the file. A compact bar has most of them in
// a menu.
func (d *preview) actions(compact bool) {
	p, tx, fp, host := d.p, d.tx, d.fp, d.ex.host
	button := func(shown func() bool, key string, icon kit.IconRef, label string, do func()) {
		live.Show(shown, func() { kit.LeafAction(p, p.Muted, key+d.id, icon, label, do) })
	}
	source := func() bool { return !fp.isShowingDiff() && fp.showingSourceText() && fp.edState.Buffer != nil }
	reads := func() bool {
		return !fp.isShowingDiff() && fp.onDisk() && !fp.edit.editing && fp.turnDiffSessionID == ""
	}
	roomy := func() bool { return !compact || d.paneW() >= buttonsBarW }

	ui.Row().Key("fp-actions-"+d.id).Style(s.NoShrink(true), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(2), s.Wrap(true)).Children(func() {
		d.gitPill()
		if !compact {
			d.editButtons()
		}
		if d.beside != nil {
			kit.LeafAction(p, p.Accent, "fp-pin-tab-"+d.id, kit.AgentPinIcon, tx.FilePreviewPinToTab(), d.beside.pin)
		}
		button(func() bool { return fp.onDisk() && host.CanAddToChat(d.host) }, "fp-add-to-chat-", kit.AgentPaperclipIcon, tx.FilePreviewAddFileToChat(), d.addFileToChat)
		live.Show(func() bool { return fp.kind == fileKindMarkdown && !fp.edit.editing && !fp.isShowingDiff() }, d.outlineButton)
		live.Show(func() bool { return roomy() && (fp.isShowingDiff() || source()) }, d.wrapButton)
		button(func() bool { return roomy() && source() }, "fp-find-", kit.SearchIcon, tx.FilePreviewFind(), d.find)
		if compact {
			key, label := "fp-actions-more-"+d.id, tx.FilePreviewMoreActions()
			d.menu(d.menuButton(key, kit.IconRef{Symbol: "ellipsis"}, label), key, label, d.moreItems)
			return
		}

		live.Show(func() bool { return fp.isShowingDiff() && fp.diffView.diffCopyText != "" }, func() {
			kit.LeafCopy(p, "fp-copy-diff-"+d.id, kit.CopyIcon, tx.AgentCopyDiff(), tx.AgentCopiedMessage(), func() string { return fp.diffView.diffCopyText })
		})
		button(reads, "fp-reload-", kit.RefreshIcon, tx.FilePreviewReload(), func() { fp.reload(d.ex) })
		if d.beside == nil {
			button(reads, "fp-reveal-files-", kit.RevealInTreeIcon, tx.FilePreviewRevealInFiles(), d.showInFiles)
		}
		save := "fp-save-copy-" + d.id
		d.saveButton(save, func(name string) ui.Element { return d.menuButton(save, kit.SaveIcon, name) })
		live.Show(d.hasPath, func() {
			kit.LeafCopy(p, "fp-copy-"+d.id, kit.CopyIcon, tx.AgentCopyPath(), tx.FilePreviewCopiedPath(), func() string { return fp.path })
		})
		live.Show(func() bool { return filePreviewCanCopyContext(fp) }, func() {
			kit.LeafCopy(p, "fp-copy-context-"+d.id, kit.CopyContextIcon, tx.FilePreviewCopyAsContext(), tx.FilePreviewCopiedContext(), func() string {
				return d.ex.filePreviewContextText(fp)
			})
		})
		button(d.opensOutside, "fp-reveal-", kit.FolderIcon, tx.FilePreviewRevealInFinder(), d.reveal)
		button(d.opensOutside, "fp-ext-", kit.ExternalOpenIcon, tx.FilePreviewOpenExternal(), d.openOutside)
	})
}

// hasPath reports whether the path is one to copy: a turn's changes have none.
func (d *preview) hasPath() bool { return !d.fp.isShowingDiff() || d.fp.turnDiffSessionID == "" }

func (d *preview) opensOutside() bool {
	return (!d.fp.isShowingDiff() || d.fp.onDisk()) && d.ex.host.CanOpenInLocalHostShell(d.fp.serverID)
}

func (d *preview) showInFiles() {
	d.ex.host.RevealFileInExplorer(d.host, d.fp.projectRoot, d.fp.path, d.fp.serverID)
}

func (d *preview) find()       { d.fp.edState.Run(editor.Find) }
func (d *preview) toggleWrap() { d.fp.softWrap = !d.fp.softWrap }

// moreItems are the actions that a compact bar has no buttons for.
func (d *preview) moreItems() []kit.ActionSheetItem {
	tx, fp, copy := d.tx, d.fp, ui.Current().WriteClipboard
	items := d.ex.saveItems(fp)
	add := func(label string, run func()) { items = append(items, kit.ActionSheetItem{Label: label, Run: run}) }
	diff, narrow := fp.isShowingDiff(), d.paneW() < buttonsBarW
	if diff || fp.showingSourceText() && fp.edState.Buffer != nil {
		if narrow {
			add(tx.FilePreviewToggleWrap(), d.toggleWrap)
			if !diff {
				add(tx.FilePreviewFind(), d.find)
			}
		}
	}
	if diff && fp.diffView.diffCopyText != "" {
		add(tx.AgentCopyDiff(), func() { copy(fp.diffView.diffCopyText) })
	}
	if !diff {
		switch {
		case !fp.canEdit():
		case fp.edit.editing:
			add(tx.FilePreviewSave(), func() { fp.saveEdit(d.ex) })
			add(tx.FilePreviewDiscard(), func() { fp.discardEdit(d.ex) })
		default:
			add(tx.FilePreviewEdit(), func() { fp.enterEditMode(d.ex) })
		}
		if fp.onDisk() && !fp.edit.editing && fp.turnDiffSessionID == "" {
			add(tx.FilePreviewReload(), func() { fp.reload(d.ex) })
			if d.beside == nil {
				add(tx.FilePreviewRevealInFiles(), d.showInFiles)
			}
		}
		if fp.diskHasReadableText() && fp.edState.Buffer != nil && !fp.partly() {
			add(tx.FilePreviewCopyContent(), func() { copy(fp.edState.Buffer.String()) })
		}
	}
	if d.hasPath() {
		add(tx.AgentCopyPath(), func() { copy(fp.path) })
	}
	if filePreviewCanCopyContext(fp) {
		add(tx.FilePreviewCopyAsContext(), func() { copy(d.ex.filePreviewContextText(fp)) })
	}
	if d.opensOutside() {
		add(tx.FilePreviewRevealInFinder(), d.reveal)
		add(tx.FilePreviewOpenExternal(), d.openOutside)
	}
	return items
}

// menuButton is a button of the bar that opens a menu.
func (d *preview) menuButton(key string, icon kit.IconRef, label string) ui.Element {
	size := kit.WorkspaceControlSize(24)
	btn := ui.ButtonBase().Key(key).Label(label).Tooltip(label).Style(s.Width(size), s.Height(size), s.Radius(8), s.NoShrink(true),
		kit.Hovered(s.Background(d.p.Hover)), s.Pressed(s.Background(d.p.Pressed)))
	kit.ApplyTouchPressScale(btn, 0.92, d.still)
	return btn.Children(func() { icon.StandardView(d.p.Muted) })
}

func (d *preview) wrapButton() {
	p, fp := d.p, d.fp
	on := live.Of(func() bool { return fp.softWrap })
	size, label := kit.WorkspaceControlSize(24), d.tx.FilePreviewToggleWrap()
	btn := ui.ButtonBase().Key("fp-wrap-" + d.id).Label(label).Tooltip(label).AccessSelected(on)
	if d.touch {
		size = max(size, 40)
		btn.Style(s.Radius(8), s.TextColor(p.Muted), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)),
			kit.Holds(on, s.Background(s.Transparent), s.TextColor(p.Accent)))
		kit.ApplyTouchPressScale(btn, 0.92, d.still)
	} else {
		btn.Style(s.Radius(6), s.TextColor(p.Muted), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)),
			kit.Holds(on, s.Background(p.AccentContainer), s.TextColor(p.AccentOnContainer)))
	}
	btn.Style(s.Width(size), s.Height(size), s.NoShrink(true)).OnClick(func() {
		kit.PlayTouchHapticSelection()
		d.toggleWrap()
	}).Children(func() {
		if !d.touch {
			kit.WrapLinesIcon.ActionView(s.Color{})
			return
		}
		ui.Box().Style(s.Width(30), s.Height(30), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(0.75), s.BorderColor(s.Transparent),
			s.When(on, s.Background(p.Accent.Alpha(0.14)), s.BorderColor(p.Accent.Alpha(0.32)))).Children(func() {
			kit.WrapLinesIcon.ActionView(s.Color{})
		})
	})
}

// gitPill says that the file is changed, and shows the changes.
func (d *preview) gitPill() {
	p, tx, fp := d.p, d.tx, d.fp
	live.From(func() string {
		if !fp.git.Dirty() {
			return ""
		}
		switch at := fp.git.Status; at {
		case "A", "U", "D", "R":
			return at
		}
		return "M"
	}, func(letter string) {
		if letter == "" {
			return
		}
		label, tone := tx.FilePreviewGitModified(), p.Warning
		switch letter {
		case "A":
			label, tone = tx.FilePreviewGitAdded(), p.Success
		case "U":
			label, tone = tx.FilePreviewGitUntracked(), p.Info
		case "D":
			tone = p.Danger
		case "R":
			tone = p.Info
		}
		c := ui.Current()
		tip := live.Of(func() string {
			tip := label
			if fp.git.CommitHash != "" && !fp.git.CommitTime.IsZero() {
				tip += " · " + tx.FilePreviewGitLastCommit(fp.git.CommitHash, kit.FormatRelativeAge(tx, c.Now(), fp.git.CommitTime.UnixMilli()))
			}
			if fp.gitDiffLoading {
				tip += " · …"
			} else if fp.gitDiffErr != "" {
				tip += " · " + pathfmt.ShortenHomeInText(fp.gitDiffErr)
			}
			return tip
		})
		btn := ui.ButtonBase().Key("fp-git-"+d.id).Label(tip).Tooltip(tip).Style(s.Height(kit.WorkspaceControlSize(20)), s.NoShrink(true),
			s.Padding(0, 8), s.Radius(7), s.Gap(4), kit.Hovered(s.Background(tone.Alpha(0.12))), s.Pressed(s.Background(tone.Alpha(0.20))))
		kit.ApplyTouchPressScale(btn, 0.94, d.still)
		btn.OnClick(func() {
			kit.PlayTouchHapticSelection()
			d.ex.openFilePreviewGitDiff(fp)
		}).Children(func() {
			kit.GitIcon.StandardView(tone)
			line(letter, kit.FontCaption, s.FontWeight(kit.WeightStrong), s.TextColor(tone))
		})
	})
}

// dirty reports whether there are changes to save, and follows the typing.
func (d *preview) dirty() bool {
	if d.fp.edState.Buffer != nil {
		d.fp.edState.Version()
	}
	return d.fp.isDirty()
}

// editButtons start an edit, and save or drop it.
func (d *preview) editButtons() {
	p, tx, fp := d.p, d.tx, d.fp
	type editing struct{ can, on bool }
	live.From(func() editing { return editing{fp.canEdit(), fp.edit.editing} }, func(now editing) {
		if !now.can {
			return
		}
		if !now.on {
			kit.LeafAction(p, p.Muted, "fp-edit-"+d.id, kit.WSEditIcon, tx.FilePreviewEdit(), func() { fp.enterEditMode(d.ex) })
			return
		}
		dirty := live.Of(d.dirty)
		ui.ButtonBase().Key("fp-save-"+d.id).Label(tx.FilePreviewSave()).Style(s.Height(22), s.Padding(0, 8), s.Radius(6), s.Gap(4), s.NoShrink(true),
			s.Background(p.SurfaceRaised), s.TextColor(p.Muted), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.75)),
			s.When(dirty, s.Background(p.Accent), s.TextColor(p.AccentOnSolid))).
			OnClick(func() { fp.saveEdit(d.ex) }).Children(func() {
			kit.SaveIcon.View(13, s.Color{})
			line(tx.FilePreviewSave(), kit.FontCaption, s.FontWeight(kit.WeightStrong))
			ui.Show(dirty, func() { kit.RenderStatusDot(6, p.AccentOnSolid) })
		})
		kit.LeafAction(p, p.Muted, "fp-discard-"+d.id, kit.CloseIcon, tx.FilePreviewDiscard(), func() { fp.discardEdit(d.ex) })
	})
}
