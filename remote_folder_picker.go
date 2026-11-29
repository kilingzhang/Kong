package main

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type remoteFolderPickerState struct {
	open          bool
	serverID      string
	currentPath   string
	parentPath    string
	homeDir       string
	pathInput     string
	filterQuery   string
	showHidden    bool
	loading       bool
	creatingDir   bool
	newFolderOpen bool
	newFolderName string
	selectedPath  string
	entries       []kongrpc.FSEntry
	truncated     bool
	errText       string
	gen           uint64
	lastClickPath string
	lastClickAt   time.Time
	scroll        ui.ScrollState
	onSelect      func(serverID, chosenPath string)
}

func (a *app) openRemoteFolderPicker(serverID string, onSelect func(serverID, chosenPath string)) {
	sid := normalizeServerID(serverID)
	st := &a.subsystems.remotePicker
	st.gen++
	st.open = true
	st.serverID = sid
	st.currentPath = ""
	st.parentPath = ""
	st.homeDir = ""
	st.pathInput = "~"
	st.filterQuery = ""
	st.loading = false
	st.creatingDir = false
	st.newFolderOpen = false
	st.newFolderName = ""
	st.selectedPath = ""
	st.entries = nil
	st.truncated = false
	st.errText = ""
	st.onSelect = onSelect
	a.loadRemoteFolderPickerDir("~")
	a.invalidateAllWindows()
}

func (a *app) closeRemoteFolderPicker() {
	st := &a.subsystems.remotePicker
	st.gen++
	st.open = false
	st.loading = false
	st.creatingDir = false
	st.onSelect = nil
	a.invalidateAllWindows()
}

func (a *app) loadRemoteFolderPickerDir(targetPath string) {
	st := &a.subsystems.remotePicker
	if !st.open {
		return
	}
	if !a.hasControlBackendFor(st.serverID) {
		st.loading = false
		st.errText = a.msg().RemoteHostNotConnected(a.serverLabel(st.serverID))
		a.invalidateAllWindows()
		return
	}
	st.gen++
	gen := st.gen
	includeHidden := st.showHidden
	cleanTarget := strings.TrimSpace(targetPath)
	if cleanTarget == "" {
		cleanTarget = "~"
	}
	st.loading = true
	st.errText = ""
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.FSListOutput
		_, err := a.callServerNode(ctx, st.serverID, "fs.list", kongrpc.FSListInput{
			Path:          cleanTarget,
			IncludeHidden: includeHidden,
			DirsOnly:      true,
		}, &out)
		apply := func() {
			if !st.open || st.gen != gen {
				return
			}
			st.loading = false
			if err != nil {
				st.errText = err.Error()
				a.invalidateAllWindows()
				return
			}
			st.currentPath = out.Path
			st.parentPath = out.Parent
			if out.HomeDir != "" {
				st.homeDir = out.HomeDir
			}
			st.pathInput = out.Path
			st.selectedPath = ""
			st.entries = out.Entries
			st.truncated = out.Truncated
			st.errText = ""
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) createRemotePickerSubfolder() {
	st := &a.subsystems.remotePicker
	if !st.open || st.creatingDir {
		return
	}
	name := strings.TrimSpace(st.newFolderName)
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		st.errText = a.msg().RemotePickerInvalidFolderName()
		a.invalidateAllWindows()
		return
	}
	if !a.hasControlBackendFor(st.serverID) {
		st.errText = a.msg().RemoteHostNotConnected(a.serverLabel(st.serverID))
		a.invalidateAllWindows()
		return
	}
	base := st.currentPath
	if base == "" {
		base = "~"
	}
	fullPath := previewfs.JoinRemotePath(base, name)
	st.creatingDir = true
	st.errText = ""
	gen := st.gen
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var created struct {
			Path string `json:"path"`
		}
		_, err := a.callServerNode(ctx, st.serverID, "fs.mkdir", map[string]any{"path": fullPath}, &created)
		apply := func() {
			if !st.open || st.gen != gen {
				return
			}
			st.creatingDir = false
			if err != nil {
				st.errText = err.Error()
				a.invalidateAllWindows()
				return
			}
			st.newFolderOpen = false
			st.newFolderName = ""
			target := fullPath
			if created.Path != "" {
				target = created.Path
			}
			a.loadRemoteFolderPickerDir(target)
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (st *remoteFolderPickerState) effectiveSelection() string {
	if strings.TrimSpace(st.selectedPath) != "" {
		return st.selectedPath
	}
	return st.currentPath
}

type remotePickerListOpts struct {
	p             kit.Palette
	tx            locales.Messages
	cardColor     ui.Color
	selectedColor ui.Color
	borderColor   ui.Color
	iconSize      float32
	compact       bool
}

func (a *app) renderRemotePickerToolbar(c *ui.Context, p kit.Palette, tx locales.Messages, st *remoteFolderPickerState, controlH float32, compact bool) {
	renderPath := func() {
		kit.SettingsTextField(c, "remote-picker-path", &st.pathInput, tx.RemotePickerPathLabel(), "/path/to/project", 0).
			Grow(1).MinWidth(0).Height(controlH).Font(a.monoFontFamily()).
			OnSubmit(func() { a.loadRemoteFolderPickerDir(st.pathInput) })
	}
	if compact {
		ui.Row(c).FillWidth().Shrink(0).Children(renderPath)
	}
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		canUp := st.parentPath != "" && st.parentPath != st.currentPath && !st.loading
		kit.SettingsIconButton(c, "remote-picker-up", p, tx.RemotePickerUp(), kit.BackIcon).
			MinWidth(kit.WorkspaceControlSize(c, 0)).MinHeight(kit.WorkspaceControlSize(c, 0)).
			Tooltip(tx.RemotePickerUp()).Disabled(!canUp).
			OnClick(func() { a.loadRemoteFolderPickerDir(st.parentPath) })

		kit.SettingsButton(c, "remote-picker-home", p, "~").Height(controlH).MinWidth(kit.WorkspaceControlSize(c, 0)).Disabled(st.loading).
			Tooltip(tx.RemotePickerHome()).
			OnClick(func() {
				target := "~"
				if st.homeDir != "" {
					target = st.homeDir
				}
				a.loadRemoteFolderPickerDir(target)
			})

		if !compact {
			renderPath()
		}

		hiddenIcon := kit.EyeSlashIcon
		if st.showHidden {
			hiddenIcon = kit.EyeIcon
		}
		kit.SettingsIconButton(c, "remote-picker-hidden", p, tx.RemotePickerToggleHidden(), hiddenIcon).
			MinWidth(kit.WorkspaceControlSize(c, 0)).MinHeight(kit.WorkspaceControlSize(c, 0)).
			Tooltip(tx.RemotePickerToggleHidden()).Disabled(st.loading).
			OnClick(func() {
				st.showHidden = !st.showHidden
				a.loadRemoteFolderPickerDir(firstNonEmptyString(st.currentPath, st.pathInput, "~"))
			})

		kit.SettingsIconButton(c, "remote-picker-refresh", p, tx.RemotePickerRefresh(), kit.RefreshIcon).
			MinWidth(kit.WorkspaceControlSize(c, 0)).MinHeight(kit.WorkspaceControlSize(c, 0)).
			Tooltip(tx.RemotePickerRefresh()).Disabled(st.loading).
			OnClick(func() {
				a.loadRemoteFolderPickerDir(firstNonEmptyString(st.currentPath, st.pathInput, "~"))
			})

		kit.SettingsIconButton(c, "remote-picker-mkdir-toggle", p, tx.RemotePickerNewFolder(), kit.NewTabIcon).
			MinWidth(kit.WorkspaceControlSize(c, 0)).MinHeight(kit.WorkspaceControlSize(c, 0)).
			Tooltip(tx.RemotePickerNewFolder()).Disabled(st.loading || st.currentPath == "").
			OnClick(func() {
				st.newFolderOpen = !st.newFolderOpen
				st.errText = ""
			})
	})
}

func (a *app) renderRemotePickerDirectoryList(c *ui.Context, st *remoteFolderPickerState, opts remotePickerListOpts) {
	p, tx := opts.p, opts.tx
	filterLower := strings.ToLower(strings.TrimSpace(st.filterQuery))
	list := ui.Box(c).FillWidth().Radius(8).Background(opts.cardColor).Border(1, opts.borderColor).Clip()
	if opts.compact {
		list.Grow(1).MinHeight(0)
	} else {
		list.Height(260)
	}
	list.Children(func() {
		if st.loading {
			ui.Box(c).Fill().Center().Children(func() {
				ui.Text(c, tx.RemotePickerLoading()).FontSize(12.5).TextColor(p.Muted)
			})
			return
		}
		var visible []kongrpc.FSEntry
		for _, e := range st.entries {
			if !e.IsDir {
				continue
			}
			if filterLower != "" && !strings.Contains(strings.ToLower(e.Name), filterLower) {
				continue
			}
			visible = append(visible, e)
		}
		if len(visible) == 0 {
			ui.Box(c).Fill().Center().Children(func() {
				ui.Text(c, tx.RemotePickerEmpty()).FontSize(12.5).TextColor(p.Muted)
			})
			return
		}
		sc := ui.Scroll(c.Key("remote-picker-scroll")).Fill().TrackScroll(&st.scroll)
		scViewH := sc.LayoutBounds().H
		rowH := kit.WorkspaceControlSize(c, 28)
		sc.Children(func() {
			ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
				first, last, topH, botH, virtual := kit.VirtualRowRange(st.scroll.Y, scViewH, 4, rowH, 2, len(visible), max(220, scViewH*0.6))
				if virtual && first == last {
					if topH > 0 {
						ui.Box(c.Key("remote-dir-vpad-all")).FillWidth().Height(topH).Shrink(0)
					}
					return
				}
				if topH > 0 {
					ui.Box(c.Key("remote-dir-vpad-top")).FillWidth().Height(topH).Shrink(0)
				}
				for _, entry := range visible[first:last] {
					ent := entry
					isSel := st.selectedPath == ent.Path
					row := ui.Row(c.Key("remote-dir-"+ent.Path)).FillWidth().Height(rowH).Padding(0, 8).Gap(8).
						Radius(6).AlignItems(ui.Center)
					if isSel {
						row.Background(opts.selectedColor)
					} else if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						pickBtn := ui.ButtonBase(c.Key("remote-dir-pick-" + ent.Path)).Grow(1).MinWidth(0).FillHeight().
							Gap(7).AlignItems(ui.Center).Justify(ui.Start).Label(ent.Name)
						pickBtn.Children(func() {
							kit.FolderIcon.StandardView(c, p.Accent)
							ui.Text(c, ent.Name).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…")
						})
						pickBtn.OnClick(func() {
							now := time.Now()
							if st.lastClickPath == ent.Path && now.Sub(st.lastClickAt) < 400*time.Millisecond {
								st.lastClickPath = ""
								a.loadRemoteFolderPickerDir(ent.Path)
								return
							}
							st.selectedPath = ent.Path
							st.lastClickPath = ent.Path
							st.lastClickAt = now
						})

						openBtn := ui.ButtonBase(c.Key("remote-dir-open-"+ent.Path)).Size(opts.iconSize, opts.iconSize).Radius(5).Center().
							Shrink(0).Label(tx.RemotePickerOpenDir()).Tooltip(tx.RemotePickerOpenDir())
						if openBtn.Hovered() {
							openBtn.Background(p.Hover)
						}
						openBtn.Children(func() { kit.ForwardIcon.StandardView(c, p.Muted) })
						openBtn.OnClick(func() {
							a.loadRemoteFolderPickerDir(ent.Path)
						})
					})
				}
				if botH > 0 {
					ui.Box(c.Key("remote-dir-vpad-bot")).FillWidth().Height(botH).Shrink(0)
				}
			})
		})
	})
}

func (a *app) remoteFolderPickerOverlay(c *ui.Context, p kit.Palette) {
	st := &a.subsystems.remotePicker
	if !st.open {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	windowW, windowH := c.Size()
	top, right, bottom, left := c.SafeArea()
	availableW, availableH := windowW-left-right, windowH-top-bottom
	compact := availableW < 580 || availableH < 540
	controlH := kit.WorkspaceControlSize(c, 26)
	iconSize := kit.WorkspaceControlSize(c, 22)
	_, _, cardColor, _, selectedColor, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	closeModal := func() {
		a.closeRemoteFolderPicker()
	}

	confirmChoice := func() {
		chosen := strings.TrimSpace(st.effectiveSelection())
		if chosen == "" {
			return
		}
		cb := st.onSelect
		sid := st.serverID
		a.closeRemoteFolderPicker()
		if cb != nil {
			cb(sid, chosen)
		}
	}

	ui.DialogBase(c.Key("remote-folder-picker"), &st.open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 540)
		if compact || sheet {
			panel.Gap(6)
			a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 12, topPad: 10, horizPad: 10, bottomPad: 10})
		} else {
			a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 12, topPad: 18, horizPad: 18, bottomPad: 18})
		}
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "remote-folder-picker", sheet: sheet, open: &st.open, onDismiss: closeModal, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeModal)

			// Header row
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kit.FolderIcon.StandardView(c, p.Accent)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, tx.RemotePickerTitle(a.serverLabel(st.serverID))).FontSize(14).FontWeight(600).
						TextColor(p.Text).SingleLine().Ellipsis("…")
					if st.currentPath != "" {
						ui.Text(c, st.currentPath).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
					}
				})
				closeSize := kit.WorkspaceControlSize(c, 24)
				closeBtn := ui.ButtonBase(c.Key("remote-picker-close")).Size(closeSize, closeSize).Radius(6).Center().Label(tx.ServerCancel())
				if closeBtn.Hovered() {
					closeBtn.Background(p.Hover)
				}
				closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
				closeBtn.OnClick(closeModal)
			})

			// Navigation + Path bar
			a.renderRemotePickerToolbar(c, p, tx, st, controlH, compact)

			// Optional New Folder inline bar
			if st.newFolderOpen {
				ui.Row(c.Key("remote-picker-mkdir-row")).FillWidth().Gap(6).AlignItems(ui.Center).
					Padding(8, 10).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.09)).Children(func() {
					kit.SettingsTextField(c, "remote-picker-mkdir-name", &st.newFolderName, tx.RemotePickerNewFolderPlaceholder(), tx.RemotePickerNewFolderPlaceholder(), 0).
						Grow(1).MinWidth(0).Height(controlH).AutoFocus().
						OnSubmit(a.createRemotePickerSubfolder)
					kit.SettingsPrimaryButton(c, "remote-picker-mkdir-create", p, tx.RemotePickerCreate()).
						Height(controlH).Disabled(st.creatingDir || strings.TrimSpace(st.newFolderName) == "").
						OnClick(a.createRemotePickerSubfolder)
				})
			}

			// Filter input
			ui.Row(c).FillWidth().Height(kit.WorkspaceControlSize(c, 28)).Padding(0, 9).Gap(6).AlignItems(ui.Center).Radius(7).
				Background(cardColor).Border(1, t.Text.Alpha(.10)).Children(func() {
				kit.SearchIcon.StandardView(c, p.Muted)
				ui.TextInput(c.Key("remote-picker-filter"), &st.filterQuery).
					Label(tx.RemotePickerFilterPlaceholder()).Placeholder(tx.RemotePickerFilterPlaceholder()).
					Grow(1).MinWidth(0).Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).FontSize(12.5)
				if st.filterQuery != "" {
					clearSize := kit.WorkspaceControlSize(c, 18)
					clr := ui.ButtonBase(c.Key("remote-picker-filter-clear")).Size(clearSize, clearSize).Radius(9).Center().Label(tx.SettingsClearSearch())
					if clr.Hovered() {
						clr.Background(p.Hover)
					}
					clr.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					clr.OnClick(func() { st.filterQuery = "" })
				}
			})

			// Directory entries list
			a.renderRemotePickerDirectoryList(c, st, remotePickerListOpts{
				p: p, tx: tx, cardColor: cardColor, selectedColor: selectedColor,
				borderColor: t.Text.Alpha(.09), iconSize: iconSize, compact: compact,
			})

			if st.errText != "" {
				serverErrorRow(c, "remote-picker-error", p, tx, st.errText, func() {
					st.errText = ""
					a.invalidateAllWindows()
				})
			}

			// Footer: selected target & Open button
			chosen := st.effectiveSelection()
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, chosen).Grow(1).MinWidth(0).FontSize(11.5).Font(a.monoFontFamily()).
					TextColor(p.Muted).SingleLine().Ellipsis("…")
				kit.SettingsButton(c, "remote-picker-cancel", p, tx.ServerCancel()).Height(kit.WorkspaceControlSize(c, 30)).OnClick(closeModal)
				kit.SettingsPrimaryButton(c, "remote-picker-select", p, tx.RemotePickerSelect()).
					Height(kit.WorkspaceControlSize(c, 30)).Disabled(chosen == "" || st.loading).
					OnClick(confirmChoice)
			})
		})
	})
}
