package devices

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

// OpenRemoteFolderPicker opens the remote directory picker modal for serverID.
func (d *Controller) OpenRemoteFolderPicker(serverID string, onSelect func(serverID, chosenPath string)) {
	sid := kit.NormalizeServerID(serverID)
	st := &d.FolderPicker
	st.Gen++
	st.Open = true
	st.ServerID = sid
	st.CurrentPath = ""
	st.ParentPath = ""
	st.HomeDir = ""
	st.PathInput = "~"
	st.FilterQuery = ""
	st.Loading = false
	st.CreatingDir = false
	st.NewFolderOpen = false
	st.NewFolderName = ""
	st.SelectedPath = ""
	st.Entries = nil
	st.Truncated = false
	st.ErrText = ""
	st.OnSelect = onSelect
	d.LoadRemoteFolderPickerDir("~")
	d.host.InvalidateAllWindows()
}

// CloseRemoteFolderPicker closes the remote folder picker modal and clears selection callback.
func (d *Controller) CloseRemoteFolderPicker() {
	st := &d.FolderPicker
	st.Gen++
	st.Open = false
	st.Loading = false
	st.CreatingDir = false
	st.OnSelect = nil
	d.host.InvalidateAllWindows()
}

// LoadRemoteFolderPickerDir fetches remote directory entries for targetPath.
func (d *Controller) LoadRemoteFolderPickerDir(targetPath string) {
	st := &d.FolderPicker
	if !st.Open {
		return
	}
	if !d.host.HasControlBackendFor(st.ServerID) {
		st.Loading = false
		st.ErrText = d.host.Msg().RemoteHostNotConnected(d.host.ServerLabel(st.ServerID))
		d.host.InvalidateAllWindows()
		return
	}
	st.Gen++
	gen := st.Gen
	includeHidden := st.ShowHidden
	cleanTarget := strings.TrimSpace(targetPath)
	if cleanTarget == "" {
		cleanTarget = "~"
	}
	st.Loading = true
	st.ErrText = ""
	d.host.InvalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.FSListOutput
		_, err := d.host.CallServerNode(ctx, st.ServerID, "fs.list", kongrpc.FSListInput{
			Path:          cleanTarget,
			IncludeHidden: includeHidden,
			DirsOnly:      true,
		}, &out)
		apply := func() {
			if !st.Open || st.Gen != gen {
				return
			}
			st.Loading = false
			if err != nil {
				st.ErrText = err.Error()
				d.host.InvalidateAllWindows()
				return
			}
			st.CurrentPath = out.Path
			st.ParentPath = out.Parent
			if out.HomeDir != "" {
				st.HomeDir = out.HomeDir
			}
			st.PathInput = out.Path
			st.SelectedPath = ""
			st.Entries = out.Entries
			st.Truncated = out.Truncated
			st.ErrText = ""
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// CreateRemotePickerSubfolder creates a subfolder under the current remote directory.
func (d *Controller) CreateRemotePickerSubfolder() {
	st := &d.FolderPicker
	if !st.Open || st.CreatingDir {
		return
	}
	name := strings.TrimSpace(st.NewFolderName)
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		st.ErrText = d.host.Msg().RemotePickerInvalidFolderName()
		d.host.InvalidateAllWindows()
		return
	}
	if !d.host.HasControlBackendFor(st.ServerID) {
		st.ErrText = d.host.Msg().RemoteHostNotConnected(d.host.ServerLabel(st.ServerID))
		d.host.InvalidateAllWindows()
		return
	}
	base := st.CurrentPath
	if base == "" {
		base = "~"
	}
	fullPath := previewfs.JoinRemotePath(base, name)
	st.CreatingDir = true
	st.ErrText = ""
	gen := st.Gen
	d.host.InvalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var created struct {
			Path string `json:"path"`
		}
		_, err := d.host.CallServerNode(ctx, st.ServerID, "fs.mkdir", map[string]any{"path": fullPath}, &created)
		apply := func() {
			if !st.Open || st.Gen != gen {
				return
			}
			st.CreatingDir = false
			if err != nil {
				st.ErrText = err.Error()
				d.host.InvalidateAllWindows()
				return
			}
			st.NewFolderOpen = false
			st.NewFolderName = ""
			target := fullPath
			if created.Path != "" {
				target = created.Path
			}
			d.LoadRemoteFolderPickerDir(target)
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// EffectiveSelection returns the selected directory path or the current working directory.
func (st *RemoteFolderPickerState) EffectiveSelection() string {
	if strings.TrimSpace(st.SelectedPath) != "" {
		return st.SelectedPath
	}
	return st.CurrentPath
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

func (d *Controller) renderRemotePickerToolbar(c *ui.Context, p kit.Palette, tx locales.Messages, st *RemoteFolderPickerState, controlH float32, compact bool) {
	renderPath := func() {
		kit.SettingsTextField(c, "remote-picker-path", &st.PathInput, tx.RemotePickerPathLabel(), "/path/to/project", 0).
			Grow(1).MinWidth(0).Height(controlH).Font(d.host.MonoFontFamily()).
			OnSubmit(func() { d.LoadRemoteFolderPickerDir(st.PathInput) })
	}
	if compact {
		ui.Row(c).FillWidth().Shrink(0).Children(renderPath)
	}
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		canUp := st.ParentPath != "" && st.ParentPath != st.CurrentPath && !st.Loading
		kit.SettingsIconButton(c, "remote-picker-up", p, tx.RemotePickerUp(), kit.BackIcon).
			MinWidth(kit.WorkspaceControlSize(c, 0)).MinHeight(kit.WorkspaceControlSize(c, 0)).
			Tooltip(tx.RemotePickerUp()).Disabled(!canUp).
			OnClick(func() { d.LoadRemoteFolderPickerDir(st.ParentPath) })

		kit.SettingsButton(c, "remote-picker-home", p, "~").Height(controlH).MinWidth(kit.WorkspaceControlSize(c, 0)).Disabled(st.Loading).
			Tooltip(tx.RemotePickerHome()).
			OnClick(func() {
				target := "~"
				if st.HomeDir != "" {
					target = st.HomeDir
				}
				d.LoadRemoteFolderPickerDir(target)
			})

		if !compact {
			renderPath()
		}

		hiddenIcon := kit.EyeSlashIcon
		if st.ShowHidden {
			hiddenIcon = kit.EyeIcon
		}
		kit.SettingsIconButton(c, "remote-picker-hidden", p, tx.RemotePickerToggleHidden(), hiddenIcon).
			MinWidth(kit.WorkspaceControlSize(c, 0)).MinHeight(kit.WorkspaceControlSize(c, 0)).
			Tooltip(tx.RemotePickerToggleHidden()).Disabled(st.Loading).
			OnClick(func() {
				st.ShowHidden = !st.ShowHidden
				d.LoadRemoteFolderPickerDir(kit.FirstNonEmptyString(st.CurrentPath, st.PathInput, "~"))
			})

		kit.SettingsIconButton(c, "remote-picker-refresh", p, tx.RemotePickerRefresh(), kit.RefreshIcon).
			MinWidth(kit.WorkspaceControlSize(c, 0)).MinHeight(kit.WorkspaceControlSize(c, 0)).
			Tooltip(tx.RemotePickerRefresh()).Disabled(st.Loading).
			OnClick(func() {
				d.LoadRemoteFolderPickerDir(kit.FirstNonEmptyString(st.CurrentPath, st.PathInput, "~"))
			})

		kit.SettingsIconButton(c, "remote-picker-mkdir-toggle", p, tx.RemotePickerNewFolder(), kit.NewTabIcon).
			MinWidth(kit.WorkspaceControlSize(c, 0)).MinHeight(kit.WorkspaceControlSize(c, 0)).
			Tooltip(tx.RemotePickerNewFolder()).Disabled(st.Loading || st.CurrentPath == "").
			OnClick(func() {
				st.NewFolderOpen = !st.NewFolderOpen
				st.ErrText = ""
			})
	})
}

func (d *Controller) renderRemotePickerDirectoryList(c *ui.Context, st *RemoteFolderPickerState, opts remotePickerListOpts) {
	p, tx := opts.p, opts.tx
	filterLower := strings.ToLower(strings.TrimSpace(st.FilterQuery))
	list := ui.Box(c).FillWidth().Radius(8).Background(opts.cardColor).Border(1, opts.borderColor).Clip()
	if opts.compact {
		list.Grow(1).MinHeight(0)
	} else {
		list.Height(260)
	}
	list.Children(func() {
		if st.Loading {
			ui.Box(c).Fill().Center().Children(func() {
				ui.Text(c, tx.RemotePickerLoading()).FontSize(12.5).TextColor(p.Muted)
			})
			return
		}
		var visible []kongrpc.FSEntry
		for _, e := range st.Entries {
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
		sc := ui.Scroll(c.Key("remote-picker-scroll")).Fill().TrackScroll(&st.Scroll)
		scViewH := sc.LayoutBounds().H
		rowH := kit.WorkspaceControlSize(c, 28)
		sc.Children(func() {
			ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
				first, last, topH, botH, virtual := kit.VirtualRowRange(st.Scroll.Y, scViewH, 4, rowH, 2, len(visible), max(220, scViewH*0.6))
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
					isSel := st.SelectedPath == ent.Path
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
							if st.LastClickPath == ent.Path && now.Sub(st.LastClickAt) < 400*time.Millisecond {
								st.LastClickPath = ""
								d.LoadRemoteFolderPickerDir(ent.Path)
								return
							}
							st.SelectedPath = ent.Path
							st.LastClickPath = ent.Path
							st.LastClickAt = now
						})

						openBtn := ui.ButtonBase(c.Key("remote-dir-open-"+ent.Path)).Size(opts.iconSize, opts.iconSize).Radius(5).Center().
							Shrink(0).Label(tx.RemotePickerOpenDir()).Tooltip(tx.RemotePickerOpenDir())
						if openBtn.Hovered() {
							openBtn.Background(p.Hover)
						}
						openBtn.Children(func() { kit.ForwardIcon.StandardView(c, p.Muted) })
						openBtn.OnClick(func() {
							d.LoadRemoteFolderPickerDir(ent.Path)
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

// RenderRemoteFolderPickerOverlay renders the remote directory browser dialog when open.
func (d *Controller) RenderRemoteFolderPickerOverlay(c *ui.Context, p kit.Palette) {
	st := &d.FolderPicker
	if !st.Open {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	windowW, windowH := c.Size()
	top, right, bottom, left := c.SafeArea()
	availableW, availableH := windowW-left-right, windowH-top-bottom
	compact := availableW < 580 || availableH < 540
	controlH := kit.WorkspaceControlSize(c, 26)
	iconSize := kit.WorkspaceControlSize(c, 22)
	_, _, cardColor, _, selectedColor, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	closeModal := func() {
		d.CloseRemoteFolderPicker()
	}

	confirmChoice := func() {
		chosen := strings.TrimSpace(st.EffectiveSelection())
		if chosen == "" {
			return
		}
		cb := st.OnSelect
		sid := st.ServerID
		d.CloseRemoteFolderPicker()
		if cb != nil {
			cb(sid, chosen)
		}
	}

	ui.DialogBase(c.Key("remote-folder-picker"), &st.Open, func(backdrop, panel ui.Element) {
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
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 540)
		if compact || sheet {
			panel.Gap(6)
			d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 12, TopPad: 10, HorizPad: 10, BottomPad: 10})
		} else {
			d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 12, TopPad: 18, HorizPad: 18, BottomPad: 18})
		}
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "remote-folder-picker", Sheet: sheet, Open: &st.Open, OnDismiss: closeModal, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeModal)

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kit.FolderIcon.StandardView(c, p.Accent)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, tx.RemotePickerTitle(d.host.ServerLabel(st.ServerID))).FontSize(14).FontWeight(600).
						TextColor(p.Text).SingleLine().Ellipsis("…")
					if st.CurrentPath != "" {
						ui.Text(c, st.CurrentPath).FontSize(11.5).Font(d.host.MonoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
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

			d.renderRemotePickerToolbar(c, p, tx, st, controlH, compact)

			if st.NewFolderOpen {
				ui.Row(c.Key("remote-picker-mkdir-row")).FillWidth().Gap(6).AlignItems(ui.Center).
					Padding(8, 10).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.09)).Children(func() {
					kit.SettingsTextField(c, "remote-picker-mkdir-name", &st.NewFolderName, tx.RemotePickerNewFolderPlaceholder(), tx.RemotePickerNewFolderPlaceholder(), 0).
						Grow(1).MinWidth(0).Height(controlH).AutoFocus().
						OnSubmit(d.CreateRemotePickerSubfolder)
					kit.SettingsPrimaryButton(c, "remote-picker-mkdir-create", p, tx.RemotePickerCreate()).
						Height(controlH).Disabled(st.CreatingDir || strings.TrimSpace(st.NewFolderName) == "").
						OnClick(d.CreateRemotePickerSubfolder)
				})
			}

			ui.Row(c).FillWidth().Height(kit.WorkspaceControlSize(c, 28)).Padding(0, 9).Gap(6).AlignItems(ui.Center).Radius(7).
				Background(cardColor).Border(1, t.Text.Alpha(.10)).Children(func() {
				kit.SearchIcon.StandardView(c, p.Muted)
				ui.TextInput(c.Key("remote-picker-filter"), &st.FilterQuery).
					Label(tx.RemotePickerFilterPlaceholder()).Placeholder(tx.RemotePickerFilterPlaceholder()).
					Grow(1).MinWidth(0).Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).FontSize(12.5)
				if st.FilterQuery != "" {
					clearSize := kit.WorkspaceControlSize(c, 18)
					clr := ui.ButtonBase(c.Key("remote-picker-filter-clear")).Size(clearSize, clearSize).Radius(9).Center().Label(tx.SettingsClearSearch())
					if clr.Hovered() {
						clr.Background(p.Hover)
					}
					clr.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					clr.OnClick(func() { st.FilterQuery = "" })
				}
			})

			d.renderRemotePickerDirectoryList(c, st, remotePickerListOpts{
				p: p, tx: tx, cardColor: cardColor, selectedColor: selectedColor,
				borderColor: t.Text.Alpha(.09), iconSize: iconSize, compact: compact,
			})

			if st.ErrText != "" {
				kit.ServerErrorRow(c, "remote-picker-error", p, tx, st.ErrText, func() {
					st.ErrText = ""
					d.host.InvalidateAllWindows()
				})
			}

			chosen := st.EffectiveSelection()
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, chosen).Grow(1).MinWidth(0).FontSize(11.5).Font(d.host.MonoFontFamily()).
					TextColor(p.Muted).SingleLine().Ellipsis("…")
				kit.SettingsButton(c, "remote-picker-cancel", p, tx.ServerCancel()).Height(kit.WorkspaceControlSize(c, 30)).OnClick(closeModal)
				kit.SettingsPrimaryButton(c, "remote-picker-select", p, tx.RemotePickerSelect()).
					Height(kit.WorkspaceControlSize(c, 30)).Disabled(chosen == "" || st.Loading).
					OnClick(confirmChoice)
			})
		})
	})
}
