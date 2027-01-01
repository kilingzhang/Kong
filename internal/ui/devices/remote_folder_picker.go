package devices

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
		st.ErrText = d.host.Tx().RemoteHostNotConnected(d.host.ServerLabel(st.ServerID))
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
		ctx := context.Background()
		var out kongrpc.FSListOutput
		err := d.host.CallServerNode(ctx, st.ServerID, "fs.list", kongrpc.FSListInput{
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
		st.ErrText = d.host.Tx().RemotePickerInvalidFolderName()
		d.host.InvalidateAllWindows()
		return
	}
	if !d.host.HasControlBackendFor(st.ServerID) {
		st.ErrText = d.host.Tx().RemoteHostNotConnected(d.host.ServerLabel(st.ServerID))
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
		ctx := context.Background()
		var created struct {
			Path string `json:"path"`
		}
		err := d.host.CallServerNode(ctx, st.ServerID, "fs.mkdir", map[string]any{"path": fullPath}, &created)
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
	cardColor     s.Color
	selectedColor s.Color
	borderColor   s.Color
	iconSize      float32
	compact       func() bool
}

func (d *Controller) renderRemotePickerToolbar(p kit.Palette, tx locales.Messages, st *RemoteFolderPickerState, controlH float32, compact func() bool) {
	renderPath := func() {
		kit.SettingsTextField("remote-picker-path", live.Field(func() *string { return &st.PathInput }), tx.RemotePickerPathLabel(), "/path/to/project", 0).
			OnSubmit(func() { d.LoadRemoteFolderPickerDir(st.PathInput) }).
			Style(s.Grow(1), s.MinWidth(0), s.Height(controlH), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }))
	}
	live.Show(compact, func() {
		ui.Row().Style(s.Width(s.Fill), s.NoShrink(true)).Children(renderPath)
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		canUp := live.Of(func() bool { return st.ParentPath != "" && st.ParentPath != st.CurrentPath && !st.Loading })
		kit.SettingsIconButton("remote-picker-up", p, tx.RemotePickerUp(), kit.BackIcon).
			Style(s.MinWidth(kit.WorkspaceControlSize(0)), s.MinHeight(kit.WorkspaceControlSize(0))).
			Tooltip(tx.RemotePickerUp()).Disabled(live.Of(func() bool { return !canUp() })).
			OnClick(func() { d.LoadRemoteFolderPickerDir(st.ParentPath) })

		kit.SettingsButton("remote-picker-home", p, "~").Style(s.Height(controlH), s.MinWidth(kit.WorkspaceControlSize(0))).Disabled(live.Of(func() bool { return st.Loading })).
			Tooltip(tx.RemotePickerHome()).
			OnClick(func() {
				target := "~"
				if st.HomeDir != "" {
					target = st.HomeDir
				}
				d.LoadRemoteFolderPickerDir(target)
			})

		live.Show(func() bool { return !compact() }, func() {
			renderPath()
		})

		hiddenIcon := live.Of(func() kit.IconRef {
			if st.ShowHidden {
				return kit.EyeIcon
			}
			return kit.EyeSlashIcon
		})
		live.View(func() {
			kit.SettingsIconButton("remote-picker-hidden", p, tx.RemotePickerToggleHidden(), live.Read(hiddenIcon)).
				Style(s.MinWidth(kit.WorkspaceControlSize(0)), s.MinHeight(kit.WorkspaceControlSize(0))).
				Tooltip(tx.RemotePickerToggleHidden()).Disabled(live.Of(func() bool { return st.Loading })).
				OnClick(func() {
					st.ShowHidden = !st.ShowHidden
					d.LoadRemoteFolderPickerDir(kit.FirstNonEmptyString(st.CurrentPath, st.PathInput, "~"))
				})
		})

		kit.SettingsIconButton("remote-picker-refresh", p, tx.RemotePickerRefresh(), kit.RefreshIcon).
			Style(s.MinWidth(kit.WorkspaceControlSize(0)), s.MinHeight(kit.WorkspaceControlSize(0))).
			Tooltip(tx.RemotePickerRefresh()).Disabled(live.Of(func() bool { return st.Loading })).
			OnClick(func() {
				d.LoadRemoteFolderPickerDir(kit.FirstNonEmptyString(st.CurrentPath, st.PathInput, "~"))
			})

		kit.SettingsIconButton("remote-picker-mkdir-toggle", p, tx.RemotePickerNewFolder(), kit.NewTabIcon).
			Style(s.MinWidth(kit.WorkspaceControlSize(0)), s.MinHeight(kit.WorkspaceControlSize(0))).
			Tooltip(tx.RemotePickerNewFolder()).Disabled(live.Of(func() bool { return st.Loading || st.CurrentPath == "" })).
			OnClick(func() {
				st.NewFolderOpen = !st.NewFolderOpen
				st.ErrText = ""
			})
	})
}

func (d *Controller) renderRemotePickerDirectoryList(st *RemoteFolderPickerState, opts remotePickerListOpts) {
	p, tx := opts.p, opts.tx
	filterLower := live.Of(func() string { return strings.ToLower(strings.TrimSpace(st.FilterQuery)) })
	list := ui.Box().Style(s.Width(s.Fill), s.Radius(8), s.Background(opts.cardColor), s.BorderWidth(1), s.BorderColor(opts.borderColor), s.Overflow(s.Clip))
	list.Style(live.Style(func() s.Attr {
		if opts.compact() {
			return s.Of(s.Grow(1), s.MinHeight(0))
		}
		return s.Height(260)
	}))
	list.Children(func() {
		live.Show(func() bool { return st.Loading }, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(tx.RemotePickerLoading()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
			})
		}, func() {
			visible := live.Memo(func() []kongrpc.FSEntry {
				var visible []kongrpc.FSEntry
				for _, e := range st.Entries {
					if !e.IsDir {
						continue
					}
					if filterLower() != "" && !strings.Contains(strings.ToLower(e.Name), filterLower()) {
						continue
					}
					visible = append(visible, e)
				}
				return visible
			})
			live.Show(func() bool { return len(visible()) == 0 }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(tx.RemotePickerEmpty()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
				})
			}, func() {
				live.List(visible, func(e kongrpc.FSEntry) string { return e.Path }, func(ent kongrpc.FSEntry, _ ui.ListRow) {
					isSel := live.Of(func() bool { return st.SelectedPath == ent.Path })
					row := ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 8), s.Gap(8), s.Radius(6), s.Align(s.Center))
					row.Style(s.When(isSel, s.Background(opts.selectedColor)))
					row.Style(s.When(live.Of(func() bool { return !isSel() }), s.Hover(s.Background(p.Hover))))
					row.Children(func() {
						pickBtn := ui.ButtonBase().Key("remote-dir-pick-"+ent.Path).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Gap(7), s.Align(s.Center), s.Justify(s.Start)).Label(ent.Name)
						pickBtn.Children(func() {
							kit.FolderIcon.StandardView(p.Accent)
							ui.Text(ent.Name).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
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

						openBtn := ui.ButtonBase().Key("remote-dir-open-"+ent.Path).Style(s.Width(opts.iconSize), s.Height(opts.iconSize), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(tx.RemotePickerOpenDir()).Tooltip(tx.RemotePickerOpenDir())
						openBtn.Style(s.Hover(s.Background(p.Hover)))
						openBtn.Children(func() { kit.ForwardIcon.StandardView(p.Muted) })
						openBtn.OnClick(func() {
							d.LoadRemoteFolderPickerDir(ent.Path)
						})
					})
				}).RowHeight(kit.WorkspaceControlSize(28)).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(4), s.Gap(2)).
					Key("remote-picker-scroll").TrackScroll(&st.Scroll)
			})
		})
	})
}

func (d *Controller) RenderRemoteFolderPickerOverlay(p kit.Palette) {
	c := ui.Current()
	st := &d.FolderPicker
	tx := d.host.Tx()
	t := kit.Theme()
	windowW := func() float32 { return c.Size().Get().Width }
	windowH := func() float32 { return c.Size().Get().Height }
	top := func() float32 { return c.SafeArea().Get().Top }
	right := func() float32 { return c.SafeArea().Get().Right }
	bottom := func() float32 { return c.SafeArea().Get().Bottom }
	left := func() float32 { return c.SafeArea().Get().Left }
	availableW := live.Of(func() float32 { return windowW() - left() - right() })
	availableH := live.Of(func() float32 { return windowH() - top() - bottom() })
	compact := live.Of(func() bool { return availableW() < 580 || availableH() < 540 })
	controlH := kit.WorkspaceControlSize(26)
	iconSize := kit.WorkspaceControlSize(22)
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

	scrimAlpha := float32(.30)
	shadowAlpha := float32(.26)
	borderAlpha := float32(.13)
	if t.Dark {
		scrimAlpha = .58
		shadowAlpha = .54
		borderAlpha = .18
	}
	pad, gap := float32(18), float32(12)
	if kit.IsPhoneWorkspace() {
		pad, gap = 10, 6
	}
	kit.Dialog(live.Field(func() *bool { return &st.Open }), kit.DialogOpts{
		Key:   "remote-folder-picker",
		Width: 540, Top: pad, Side: pad, Bottom: pad, Gap: gap,
		Ground: popupColor, Edge: s.Palette.Text.Alpha(borderAlpha), Shade: scrimAlpha, Shadow: s.BoxShadow{X: 0, Y: 20, Blur: 52, Spread: 0, Color: s.Hex("#000000").Alpha(shadowAlpha)},
		Shut: closeModal,
	}, func(panel ui.Element, room kit.DialogRoom) {
		if !room.Sheet {
			panel.Style(live.Style(func() s.Attr {
				if compact() {
					return s.Of(s.Padding(10), s.Gap(6))
				}
				return s.Of()
			}))
		}
		ui.Shortcut(0, ui.KeyEscape, closeModal)

		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			kit.FolderIcon.StandardView(p.Accent)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(live.Of(func() string { return tx.RemotePickerTitle(d.host.ServerLabel(st.ServerID)) })).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
				live.Show(func() bool { return st.CurrentPath != "" }, func() {
					ui.Text(live.Of(func() string { return st.CurrentPath })).Style(s.FontSize(kit.FontLabel), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				})
			})
			closeSize := kit.WorkspaceControlSize(24)
			closeBtn := ui.ButtonBase().Key("remote-picker-close").Style(s.Width(closeSize), s.Height(closeSize), s.Radius(6), s.Align(s.Center), s.Justify(s.Center)).Label(tx.ServerCancel())
			closeBtn.Style(s.Hover(s.Background(p.Hover)))
			closeBtn.Children(func() { kit.CloseIcon.StandardView(p.Muted) })
			closeBtn.OnClick(closeModal)
		})

		d.renderRemotePickerToolbar(p, tx, st, controlH, compact)

		live.Show(func() bool { return st.NewFolderOpen }, func() {
			ui.Row().Key("remote-picker-mkdir-row").Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Padding(8, 10), s.Radius(8), s.Background(trackColor), s.BorderWidth(1), s.BorderColor(s.Palette.
				Text.Alpha(.09))).Children(func() {
				kit.SettingsTextField("remote-picker-mkdir-name", live.Field(func() *string { return &st.NewFolderName }), tx.RemotePickerNewFolderPlaceholder(), tx.RemotePickerNewFolderPlaceholder(), 0).
					OnSubmit(d.CreateRemotePickerSubfolder).
					Style(s.Grow(1), s.MinWidth(0), s.Height(controlH)).AutoFocus()
				kit.SettingsPrimaryButton("remote-picker-mkdir-create", p, tx.RemotePickerCreate()).
					Style(s.Height(controlH)).Disabled(live.Of(func() bool { return st.CreatingDir || strings.TrimSpace(st.NewFolderName) == "" })).
					OnClick(d.CreateRemotePickerSubfolder)
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Height(kit.WorkspaceControlSize(28)), s.Padding(0, 9), s.Gap(6), s.Align(s.Center), s.Radius(7), s.Background(cardColor), s.BorderWidth(1), s.BorderColor(s.Palette.
			Text.Alpha(.10))).Children(func() {
			kit.SearchIcon.StandardView(p.Muted)
			ui.TextInput(live.Field(func() *string { return &st.FilterQuery })).
				Placeholder(tx.RemotePickerFilterPlaceholder()).Key("remote-picker-filter").
				Label(tx.RemotePickerFilterPlaceholder()).
				Style(s.Grow(1), s.MinWidth(0), s.Background(s.Transparent), s.BorderWidth(0), s.BorderColor(s.Transparent), s.Padding(0), s.FontSize(kit.FontBody))
			live.Show(func() bool { return st.FilterQuery != "" }, func() {
				clearSize := kit.WorkspaceControlSize(18)
				clr := ui.ButtonBase().Key("remote-picker-filter-clear").Style(s.Width(clearSize), s.Height(clearSize), s.Radius(9), s.Align(s.Center), s.Justify(s.Center)).Label(tx.SettingsClearSearch())
				clr.Style(s.Hover(s.Background(p.Hover)))
				clr.Children(func() { kit.CloseIcon.StandardView(p.Muted) })
				clr.OnClick(func() { st.FilterQuery = "" })
			})
		})

		d.renderRemotePickerDirectoryList(st, remotePickerListOpts{
			p: p, tx: tx, cardColor: cardColor, selectedColor: selectedColor,
			borderColor: s.Palette.Text.Alpha(.09), iconSize: iconSize, compact: compact,
		})

		live.Show(func() bool { return st.ErrText != "" }, func() {
			live.View(func() {
				kit.ServerErrorRow("remote-picker-error", p, tx, live.Read(func() string { return st.ErrText }), func() {
					st.ErrText = ""
					d.host.InvalidateAllWindows()
				})
			})
		})

		chosen := live.Of(func() string { return st.EffectiveSelection() })
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(chosen).Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontLabel), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
			kit.SettingsButton("remote-picker-cancel", p, tx.ServerCancel()).Style(s.Height(kit.WorkspaceControlSize(30))).OnClick(closeModal)
			kit.SettingsPrimaryButton("remote-picker-select", p, tx.RemotePickerSelect()).
				Style(s.Height(kit.WorkspaceControlSize(30))).Disabled(live.Of(func() bool { return chosen() == "" || st.Loading })).
				OnClick(confirmChoice)
		})
	})

}
