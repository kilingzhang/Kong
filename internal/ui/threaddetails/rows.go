package threaddetails

import (
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

func (ctrl *Controller) renderRunContextRow(c *ui.Context, args ctrlArgs) {
	p, tones, surf, tx, blk, st, sid, root, proj, hasProj :=
		args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.sid, args.root, args.proj, args.hasProj
	localSID := ctrl.host.LocalServerID()
	envLabel := ctrl.host.ServerLabel(localSID)
	if sid == localSID {
		if opts := ctrl.host.EnvOptions(); len(opts) > 0 {
			envLabel = opts[0].Label
		}
	} else {
		envLabel = ctrl.host.ServerLabel(sid)
	}
	var devices kit.SessionDevices
	if sess, ok := ctrl.host.FindSession(blk.SessionID); ok {
		if devices = ctrl.host.SessionDevices(tx, sess); devices.Sent() {
			envLabel = devices.Tooltip(tx)
		}
	}
	menuOpen := st.MenusA.EnvMenuOpen
	envBtn := ui.ButtonBase(c.Key("ws-row-env-" + blk.ID)).FillWidth().Label(envLabel)
	if hasProj && root != "" {
		envBtn.Tooltip(pathfmt.ShortenHome(root))
	}
	ctrl.styleRow(c, envBtn, p, surf, menuOpen, false)
	envBtn.Children(func() {
		kit.WSDeviceIcon.StandardView(c, tones.Secondary).Shrink(0)
		if devices.Files != "" {
			kit.RenderSessionDevices(c, tx, kit.SessionDevicesOpts{
				Devices: devices, Dark: args.t.Dark, FontSize: kit.FontBody, Color: p.Text, NameMaxWidth: 110,
			}).Grow(1)
		} else {
			ui.Text(c, envLabel).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		}
		ctrl.host.FolderIcon().StandardView(c, tones.Tertiary).Shrink(0)
		kit.WSChevronDownIcon.StandardView(c, tones.Tertiary).Shrink(0)
	})
	envBtn.OnClick(func() {
		next := !st.MenusA.EnvMenuOpen
		st.CloseAllMenus()
		st.MenusA.EnvMenuOpen = next
	})
	if root != "" {
		services := c.Services()
		copyIc := kit.CopyIcon
		ctrl.host.AttachAdaptiveContextMenu(c, p, envBtn, "td-env-actions-"+blk.ID, tx.TdRunOnLabel(), []MenuActionItem{{
			Label: tx.TdCopyFullPath(),
			Icon:  &copyIc,
			Run: func() {
				services.WriteClipboard(root)
				ctrl.host.QueueToast("success", tx.TdPathCopied(), "")
			},
		}})
	}

	if menuOpen || kit.PhoneSheetShown(c, "td-env-pop-"+blk.ID) {
		ctrl.renderRunContextPopover(c, args, envBtn, proj, root)
	}
}

func (ctrl *Controller) renderRunContextPopover(
	c *ui.Context, args ctrlArgs, envBtn ui.Element, proj agentproto.Project, root string,
) {
	t, p, tones, surf, tx, blk, st := args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.st
	kit.AnchoredPopover(c, "td-env-pop-"+blk.ID, envBtn, &st.MenusA.EnvMenuOpen, 284, surf, func() {
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Text(c, tx.TdRunOnLabel()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).Padding(4, 8, 2, 8)
			userProjs := ctrl.host.UserProjects()
			if len(userProjs) > 6 {
				inBox := ui.Row(c.Key("ws-env-search-box-"+blk.ID)).FillWidth().Padding(5, 8).Radius(8).
					Margin(0, 4, 4, 4).AlignItems(ui.Center)
				kit.AgentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
				inBox.Children(func() {
					ui.TextInputBase(c.Key("ws-env-search-"+blk.ID), &st.Branch.EnvQuery).FillWidth().MinWidth(0).
						FontSize(kit.FontLabel).TextColor(p.Text).Placeholder(tx.SidebarSearchPlaceholder()).PlaceholderColor(tones.Tertiary)
				})
			}
			multiHost := ctrl.host.HasRemoteHosts()
			ql := strings.ToLower(strings.TrimSpace(st.Branch.EnvQuery))
			ui.Scroll(c.Key("ws-env-list-"+blk.ID)).FillWidth().MaxHeight(200).ScrollbarAxes(false, true).Children(func() {
				ui.Column(c).FillWidth().Gap(1).Children(func() {
					for _, pItem := range userProjs {
						pSID, _ := ctrl.host.SplitServerEntityID(pItem.ID)
						itemLabel := ctrl.host.ProjectDisplayName(tx, pItem)
						if multiHost {
							itemLabel = ctrl.host.ServerLabel(pSID) + " · " + itemLabel
						}
						if ql != "" && !strings.Contains(strings.ToLower(itemLabel), ql) && !strings.Contains(strings.ToLower(pItem.RootPath), ql) {
							continue
						}
						isActive := pItem.ID == proj.ID
						row := ui.ButtonBase(c.Key("ws-env-proj-"+blk.ID+"-"+pItem.ID)).
							FillWidth().Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
							Label(itemLabel).Tooltip(pathfmt.ShortenHome(pItem.RootPath))
						if isActive {
							row.Background(surf.RowSelected)
						} else if row.Hovered() {
							row.Background(surf.RowHover)
						}
						row.Children(func() {
							ctrl.host.RenderProjectMonogram(c, t.Dark, p, pItem.Name)
							ui.Text(c, itemLabel).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if isActive {
								kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
							}
						})
						targetID := pItem.ID
						row.OnClick(func() {
							ctrl.host.SelectProjectForPane(blk.ID, targetID)
							st.CloseAllMenus()
						})
					}
				})
			})

			addBtn := ui.ButtonBase(c.Key("ws-env-add-"+blk.ID)).
				FillWidth().Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
				Label(tx.AgentAddProject())
			if addBtn.Hovered() {
				addBtn.Background(surf.RowHover)
			}
			addBtn.Children(func() {
				kit.NewTabIcon.StandardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, tx.AgentAddProject()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Grow(1)
			})
			addBtn.OnClick(func() {
				st.CloseAllMenus()
				ctrl.host.OpenProjectPicker(blk.ID)
			})

			if root != "" {
				ui.Box(c).FillWidth().Height(0.5).Margin(4, 0).Background(surf.PopoverBorder)
				ui.Text(c, tx.TdWorkspaceLabel()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).Padding(2, 8)
				envItemH := ctrl.host.TouchControlSize(c, 28)
				ui.Row(c).FillWidth().Height(envItemH).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
					Background(surf.RowSelected).Children(func() {
					ctrl.host.FolderIcon().StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.TdCurrentCheckout()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Grow(1)
					kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
				})

				services := c.Services()
				copyBtn := ui.ButtonBase(c.Key("td-env-copy-path-"+blk.ID)).
					FillWidth().Height(envItemH).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
					Label(tx.TdCopyFullPath())
				if copyBtn.Hovered() {
					copyBtn.Background(surf.RowHover)
				}
				copyBtn.Children(func() {
					kit.CopyIcon.StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.TdCopyFullPath()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Grow(1)
				})
				copyBtn.OnClick(func() {
					services.WriteClipboard(root)
					ctrl.host.QueueToast("success", tx.TdPathCopied(), "")
					st.CloseAllMenus()
				})
			}
		})
	})
}

func (ctrl *Controller) renderOpenInRow(c *ui.Context, args ctrlArgs) {
	p, tones, surf, tx, blk, st, root := args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.root
	defApp := ctrl.host.SelectedOpenInApp()
	openLbl := tx.WorkspaceOpenInApp(defApp.Name)
	menuOpen := st.MenusA.OpenInMenuOpen

	rowH := ctrl.host.TouchControlSize(c, 32)
	moreW := ctrl.host.TouchControlSize(c, 28)
	splitWrap := ui.Row(c.Key("ws-row-openin-wrap-" + blk.ID)).FillWidth().Height(rowH).Radius(8).AlignItems(ui.Center)
	splitWrap.Children(func() {
		openBtn := ui.ButtonBase(c.Key("ws-row-openin-"+blk.ID)).Grow(1).MinWidth(0).Height(rowH).
			Padding(0, 6, 0, 10).Radius(8).Gap(10).AlignItems(ui.Center).Label(openLbl)
		if openBtn.Pressed() {
			openBtn.Background(p.Pressed)
		} else if openBtn.Hovered() {
			openBtn.Background(surf.RowHover)
		}
		openBtn.Children(func() {
			defApp.Icon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, openLbl).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		openBtn.OnClick(func() {
			if err := ctrl.host.LaunchOpenInApp(defApp.ID, root); err != nil {
				ctrl.host.QueueErrorToast(err)
			}
		})

		moreBtn := ui.ButtonBase(c.Key("ws-row-openin-more-"+blk.ID)).Size(moreW, rowH).Radius(8).Center().Shrink(0).
			Label(tx.WorkspaceChooseOpenInApp()).Tooltip(tx.WorkspaceChooseOpenInApp())
		if menuOpen {
			moreBtn.Background(surf.RowSelected)
		} else if moreBtn.Pressed() {
			moreBtn.Background(p.Pressed)
		} else if moreBtn.Hovered() {
			moreBtn.Background(surf.RowHover)
		}
		moreBtn.Children(func() {
			kit.WSChevronDownIcon.StandardView(c, tones.Tertiary)
		})
		moreBtn.OnClick(func() {
			next := !st.MenusA.OpenInMenuOpen
			st.CloseAllMenus()
			st.MenusA.OpenInMenuOpen = next
		})
	})

	if menuOpen || kit.PhoneSheetShown(c, "td-openin-pop-"+blk.ID) {
		kit.AnchoredPopover(c, "td-openin-pop-"+blk.ID, splitWrap, &st.MenusA.OpenInMenuOpen, 228, surf, func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				curDefault := ctrl.host.SelectedOpenInApp().ID
				optRowH := ctrl.host.TouchControlSize(c, 29)
				for _, appOpt := range ctrl.host.ResolvedOpenInApps() {
					opt := appOpt
					isSel := opt.ID == curDefault
					row := ui.ButtonBase(c.Key("ws-openin-opt-"+blk.ID+"-"+opt.ID)).
						FillWidth().Height(optRowH).Padding(0, 9).Radius(7).Gap(9).AlignItems(ui.Center).
						Label(opt.Name)
					if isSel {
						row.Background(surf.RowSelected)
					} else if row.Hovered() {
						row.Background(surf.RowHover)
					}
					row.Children(func() {
						opt.Icon.StandardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, opt.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
						if isSel {
							kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
						}
					})
					row.OnClick(func() {
						ctrl.host.SetDefaultOpenInApp(opt.ID)
						st.CloseAllMenus()
						if err := ctrl.host.LaunchOpenInApp(opt.ID, root); err != nil {
							ctrl.host.QueueErrorToast(err)
						}
					})
				}
				ui.Box(c).FillWidth().Height(0.5).Margin(3, 0).Background(surf.PopoverBorder)
				filesRow := ui.ButtonBase(c.Key("ws-openin-files-"+blk.ID)).
					FillWidth().Height(29).Padding(0, 9).Radius(7).Gap(9).AlignItems(ui.Center).
					Label(tx.WorkspaceOpenInExplorer())
				if filesRow.Hovered() {
					filesRow.Background(surf.RowHover)
				}
				filesRow.Children(func() {
					kit.RpFilesIcon.StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.WorkspaceOpenInExplorer()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Grow(1)
				})
				filesRow.OnClick(func() {
					st.DismissTransient()
					ctrl.host.OpenRightPanelSurface(blk.ID, rpKindFiles, "")
				})
			})
		})
	}
}

type resolvedScriptChoice struct {
	ID         string
	Name       string
	Command    string
	Icon       string
	Source     string
	Configured *agentproto.ProjectScript
}

func (ctrl *Controller) renderScriptsRow(c *ui.Context, args ctrlArgs) {
	p, tones, surf, tx, blk, st, proj, fileScripts :=
		args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.proj, args.fileScripts
	var allScripts []resolvedScriptChoice
	seenNames := make(map[string]bool)
	for i := range proj.Scripts {
		sc := proj.Scripts[i]
		scCopy := sc
		seenNames[strings.ToLower(sc.Name)] = true
		allScripts = append(allScripts, resolvedScriptChoice{
			ID:         sc.ID,
			Name:       sc.Name,
			Command:    sc.Command,
			Icon:       agentproto.NormalizeProjectScriptIcon(sc.Icon),
			Configured: &scCopy,
		})
	}
	for _, fs := range fileScripts {
		if seenNames[strings.ToLower(fs.Name)] {
			continue
		}
		allScripts = append(allScripts, resolvedScriptChoice{
			ID:      "file:" + fs.Source + ":" + fs.Name,
			Name:    fs.Name,
			Command: fs.Command,
			Icon:    agentproto.NormalizeProjectScriptIcon(fs.Icon),
			Source:  fs.Source,
		})
	}

	if len(allScripts) == 0 {
		addBtn := ui.ButtonBase(c.Key("ws-row-add-script-" + blk.ID)).FillWidth().Label(tx.WorkspaceAddProjectScript())
		ctrl.styleRow(c, addBtn, p, surf, false, false)
		addBtn.Children(func() {
			kit.NewTabIcon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, tx.WorkspaceAddProjectScript()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
		})
		addBtn.OnClick(func() {
			ctrl.openScriptModal(st, nil)
		})
		return
	}

	primary := allScripts[0]
	prefID := ctrl.host.PreferredProjectScriptID(proj.ID)
	if prefID != "" {
		for _, cand := range allScripts {
			if cand.ID == prefID {
				primary = cand
				break
			}
		}
	}

	menuOpen := st.MenusA.ScriptsMenuOpen
	rowH := ctrl.host.TouchControlSize(c, 32)
	moreW := ctrl.host.TouchControlSize(c, 28)
	splitWrap := ui.Row(c.Key("ws-row-scripts-wrap-" + blk.ID)).FillWidth().Height(rowH).Radius(8).AlignItems(ui.Center)
	splitWrap.Children(func() {
		runBtn := ui.ButtonBase(c.Key("ws-script-primary-"+blk.ID)).Grow(1).MinWidth(0).Height(rowH).
			Padding(0, 6, 0, 10).Radius(8).Gap(10).AlignItems(ui.Center).
			Label(primary.Name).Tooltip(primary.Command)
		if runBtn.Pressed() {
			runBtn.Background(p.Pressed)
		} else if runBtn.Hovered() {
			runBtn.Background(surf.RowHover)
		}
		runBtn.Children(func() {
			ProjectScriptIconRef(primary.Icon).StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, primary.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		runBtn.OnClick(func() {
			st.DismissTransient()
			ctrl.host.SetPreferredProjectScriptID(proj.ID, primary.ID)
			ctrl.host.RunProjectScriptInTerminal(blk.ID, agentproto.ProjectScript{
				ID:      primary.ID,
				Name:    primary.Name,
				Command: primary.Command,
				Icon:    primary.Icon,
			})
		})

		moreBtn := ui.ButtonBase(c.Key("ws-script-more-"+blk.ID)).Size(moreW, rowH).Radius(8).Center().Shrink(0).
			Label(tx.TdItemScripts()).Tooltip(tx.TdItemScripts())
		if menuOpen {
			moreBtn.Background(surf.RowSelected)
		} else if moreBtn.Pressed() {
			moreBtn.Background(p.Pressed)
		} else if moreBtn.Hovered() {
			moreBtn.Background(surf.RowHover)
		}
		moreBtn.Children(func() {
			kit.WSChevronDownIcon.StandardView(c, tones.Tertiary)
		})
		moreBtn.OnClick(func() {
			next := !st.MenusA.ScriptsMenuOpen
			st.CloseAllMenus()
			st.MenusA.ScriptsMenuOpen = next
		})
	})

	if menuOpen || kit.PhoneSheetShown(c, "td-scripts-pop-"+blk.ID) {
		ctrl.renderScriptsPopover(c, args, splitWrap, allScripts)
	}
}

func (ctrl *Controller) renderScriptsPopover(c *ui.Context, args ctrlArgs, splitWrap ui.Element, allScripts []resolvedScriptChoice) {
	p, tones, surf, tx, blk, st, proj := args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.proj
	kit.AnchoredPopover(c, "td-scripts-pop-"+blk.ID, splitWrap, &st.MenusA.ScriptsMenuOpen, 256, surf, func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			var lastSource string
			for _, item := range allScripts {
				sc := item
				if sc.Source != lastSource {
					lastSource = sc.Source
					if sc.Source != "" {
						if len(proj.Scripts) > 0 {
							ui.Box(c).FillWidth().Height(0.5).Margin(3, 0).Background(surf.PopoverBorder)
						}
						ui.Text(c, tx.TdScriptFromSource(sc.Source)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
							TextColor(tones.Tertiary).Padding(3, 8, 1, 8)
					}
				}
				ui.Row(c.Key("td-scr-menu-row-" + blk.ID + "-" + sc.ID)).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
					playRow := ui.ButtonBase(c.Key("ws-script-run-"+blk.ID+"-"+sc.ID)).
						Grow(1).MinWidth(0).Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
						Label(sc.Name).Tooltip(sc.Command)
					if playRow.Hovered() {
						playRow.Background(surf.RowHover)
					}
					playRow.Children(func() {
						ProjectScriptIconRef(sc.Icon).StandardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, sc.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					playRow.OnClick(func() {
						st.CloseAllMenus()
						ctrl.host.SetPreferredProjectScriptID(proj.ID, sc.ID)
						ctrl.host.RunProjectScriptInTerminal(blk.ID, agentproto.ProjectScript{
							ID:      sc.ID,
							Name:    sc.Name,
							Command: sc.Command,
							Icon:    sc.Icon,
						})
					})

					if sc.Configured != nil {
						cfgCopy := *sc.Configured
						editBtn := ui.ButtonBase(c.Key("ws-script-edit-"+blk.ID+"-"+sc.ID)).
							Size(26, 26).Radius(6).Center().Shrink(0).
							Label(tx.WorkspaceEditScript() + ": " + sc.Name).Tooltip(tx.WorkspaceEditScript())
						if editBtn.Hovered() {
							editBtn.Background(surf.RowHover)
						}
						editBtn.Children(func() {
							kit.WSEditIcon.StandardView(c, tones.Secondary)
						})
						editBtn.OnClick(func() {
							ctrl.openScriptModal(st, &cfgCopy)
						})
					}
				})
			}

			ui.Box(c).FillWidth().Height(0.5).Margin(3, 0).Background(surf.PopoverBorder)
			addRow := ui.ButtonBase(c.Key("td-scr-menu-add-"+blk.ID)).
				FillWidth().Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
				Label(tx.WorkspaceAddProjectScript())
			if addRow.Hovered() {
				addRow.Background(surf.RowHover)
			}
			addRow.Children(func() {
				kit.NewTabIcon.StandardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, tx.WorkspaceAddProjectScript()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Grow(1)
			})
			addRow.OnClick(func() {
				ctrl.openScriptModal(st, nil)
			})
		})
	})
}

func (ctrl *Controller) renderBranchRow(c *ui.Context, args ctrlArgs) {
	t, p, tones, surf, tx, blk, st, sid, root, sum, sumLoading :=
		args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.sid, args.root, args.sum, args.sumLoading
	if !sum.IsRepo {
		if sumLoading {
			ui.Row(c).FillWidth().Height(32).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, ctrl.host.MotionDisabled(c))
				ui.Text(c, tx.GitChangesLoading()).FontSize(kit.FontBody).TextColor(tones.Secondary).SingleLine()
			})
			return
		}
		ui.Row(c).FillWidth().Height(32).Padding(0, 10).Gap(10).AlignItems(ui.Center).Children(func() {
			kit.AgentBranchIcon.StandardView(c, tones.Tertiary).Shrink(0)
			ui.Text(c, tx.WorkspaceNotGitRepo()).FontSize(kit.FontBody).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
		})
		return
	}

	branchText := sum.Branch
	if st.Branch != nil && strings.TrimSpace(st.Branch.BranchHold) != "" && time.Now().Before(st.Branch.BranchHoldUntil) {
		branchText = strings.TrimSpace(st.Branch.BranchHold)
	}
	if branchText == "" {
		branchText = "HEAD"
	}
	if blk.ProjectID != "" {
		if proj, ok := ctrl.host.FindProject(blk.ProjectID); ok && len(proj.TrackedRepos) >= 2 {
			ctrl.host.RenderWorktreeRepoSwitcher(c, WorktreeRepoSwitcherArgs{
				Palette: p, Tones: tones, Surface: surf, Tx: tx, BlockID: blk.ID, RepoPaths: proj.TrackedRepos,
			})
		}
	}
	menuOpen := st.MenusA.BranchMenuOpen
	branchBtn := ui.ButtonBase(c.Key("ws-row-branch-" + blk.ID)).FillWidth().Label(branchText)
	ctrl.styleRow(c, branchBtn, p, surf, menuOpen, false)
	branchBtn.Children(func() {
		kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, branchText).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if sum.Ahead > 0 {
			ui.Text(c, "↑"+strconv.Itoa(sum.Ahead)).FontSize(kit.FontLabel).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
		}
		if sum.Behind > 0 {
			ui.Text(c, "↓"+strconv.Itoa(sum.Behind)).FontSize(kit.FontLabel).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
		}
		kit.WSChevronDownIcon.StandardView(c, tones.Tertiary).Shrink(0)
	})
	branchBtn.OnClick(func() {
		next := !st.MenusA.BranchMenuOpen
		st.CloseAllMenus()
		st.MenusA.BranchMenuOpen = next
		if next {
			ctrl.LoadWorkspacePopoverBranches(blk.ID, st, sid, root)
		}
	})

	if menuOpen || kit.PhoneSheetShown(c, "td-branch-pop-"+blk.ID) {
		ctrl.renderBranchPickerPopover(c, args, branchBtn)
	}
}
