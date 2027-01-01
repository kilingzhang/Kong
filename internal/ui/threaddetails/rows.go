package threaddetails

import (
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// renderRunContextRow names the computer the chat works on. It only informs:
// a chat stays where it began.
func (ctrl *Controller) renderRunContextRow(args ctrlArgs) {
	live.View(func() {
		c := ui.Current()
		p := args.p
		tones := args.tones
		tx := args.tx
		blk := live.Of(args.blk)
		sid := args.sid
		root := live.Of(args.root)
		devices := live.Of(func() kit.SessionDevices {
			if sess, ok := ctrl.host.FindSession(blk().SessionID); ok {
				return ctrl.host.SessionDevices(tx, sess)
			}
			return kit.SessionDevices{}
		})
		label := live.Of(func() string {
			if d := devices(); d.Sent() {
				return d.Tooltip(tx)
			}
			if sid == ctrl.host.LocalServerID() {
				return ctrl.host.LocalDeviceLabel()
			}
			return ctrl.host.ServerLabel(sid)
		})
		// The padding of the rows around it, which are buttons.
		row := ui.Row().Key("ws-row-env-"+blk().ID).Style(s.Width(s.Fill), s.MinHeight(kit.WorkspaceControlSize(34)), s.Padding(6, 10), s.Gap(10), s.Align(s.Center))
		if live.Read(func() bool { return args.hasProj() && root() != "" }) {
			row.Tooltip(live.Of(func() string { return pathfmt.ShortenHome(root()) }))
		}
		row.Children(func() {
			kit.WSDeviceIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
			live.From(devices, func(d kit.SessionDevices) {
				if d.Files == "" {
					ui.Text(label).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					return
				}
				kit.RenderSessionDevices(tx, kit.SessionDevicesOpts{
					Devices: d, Dark: args.t.Dark, FontSize: kit.FontBody, Color: p.Text, NameMaxWidth: 110,
				}).Style(s.Grow(1))
			})
		})
		live.Show(func() bool { return root() != "" }, func() {
			services := c
			copyIc := kit.CopyIcon
			ctrl.host.AttachAdaptiveContextMenu(p, row, live.Read(func() string { return "td-env-actions-" + blk().ID }), tx.TdRunOnLabel(), live.Just([]MenuActionItem{{
				Label: tx.TdCopyFullPath(),
				Icon:  &copyIc,
				Run: func() {
					services.WriteClipboard(root())
					ctrl.host.QueueToast("success", tx.TdPathCopied(), "")
				},
			}}))
		})
	})
}

func (ctrl *Controller) renderOpenInRow(args ctrlArgs) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		root := live.Of(args.root)
		defApp := live.Of(func() OpenInApp { return ctrl.host.SelectedOpenInApp() })
		openLbl := live.Of(func() string { return tx.WorkspaceOpenInApp(defApp().Name) })
		menuOpen := live.Of(func() bool { return st.MenusA.OpenInMenuOpen })

		rowH := kit.WorkspaceControlSize(32)
		moreW := kit.WorkspaceControlSize(28)
		splitWrap := ui.Row().Key("ws-row-openin-wrap-"+blk().ID).Style(s.Width(s.Fill), s.Height(rowH), s.Radius(8), s.Align(s.Center))
		splitWrap.Children(func() {
			openBtn := ui.ButtonBase().Key("ws-row-openin-"+blk().ID).Style(s.Grow(1), s.MinWidth(0), s.Height(rowH), s.Padding(0, 6, 0, 10), s.Radius(8), s.Gap(10), s.Align(s.Center)).Label(openLbl)
			openBtn.Style(s.Hover(s.Background(surf.RowHover)))
			openBtn.Style(s.Pressed(s.Background(p.Pressed)))
			openBtn.Children(func() {
				live.View(func() {
					live.Read(func() kit.IconRef { return defApp().Icon }).StandardView(tones.Secondary).Style(s.NoShrink(true))
				})
				ui.Text(openLbl).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			})
			openBtn.OnClick(func() {
				if err := ctrl.host.LaunchOpenInApp(defApp().ID, root()); err != nil {
					ctrl.host.QueueErrorToast(err)
				}
			})

			moreBtn := ui.ButtonBase().Key("ws-row-openin-more-"+blk().ID).Style(s.Width(moreW), s.Height(rowH), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(tx.WorkspaceChooseOpenInApp()).Tooltip(tx.WorkspaceChooseOpenInApp())
			moreBtn.Style(s.When(menuOpen, s.Background(surf.RowSelected)))
			moreBtn.Style(s.When(live.Of(func() bool { return !menuOpen() }), s.Hover(s.Background(surf.RowHover))))
			moreBtn.Style(s.When(live.Of(func() bool { return !menuOpen() }), s.Pressed(s.Background(p.Pressed))))
			moreBtn.Children(func() {
				kit.WSChevronDownIcon.StandardView(tones.Tertiary)
			})
			moreBtn.OnClick(func() {
				next := !st.MenusA.OpenInMenuOpen
				st.CloseAllMenus()
				st.MenusA.OpenInMenuOpen = next
			})
		})

		kit.AnchoredPopover(live.Read(func() string { return "td-openin-pop-" + blk().ID }), splitWrap, live.Field(func() *bool { return &st.MenusA.OpenInMenuOpen }), 228, surf, func() {
			live.View(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					curDefault := live.Of(func() string { return ctrl.host.SelectedOpenInApp().ID })
					optRowH := kit.WorkspaceControlSize(29)
					live.View(func() {
						for _, appOpt := range live.Read(func() []OpenInApp { return ctrl.host.ResolvedOpenInApps() }) {
							opt := appOpt
							isSel := live.Of(func() bool { return opt.ID == curDefault() })
							row := ui.ButtonBase().Key("ws-openin-opt-"+blk().ID+"-"+opt.ID).
								Style(s.Width(s.Fill), s.Height(optRowH), s.Padding(0, 9), s.Radius(7), s.Gap(9), s.Align(s.Center)).
								Label(opt.Name)
							row.Style(s.When(isSel, s.Background(surf.RowSelected)))
							row.Style(s.When(live.Of(func() bool { return !isSel() }), s.Hover(s.Background(surf.RowHover))))
							row.Children(func() {
								opt.Icon.StandardView(tones.Secondary).Style(s.NoShrink(true))
								ui.Text(opt.Name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1))
								live.Show(isSel, func() {
									kit.CheckIcon.StandardView(p.Accent).Style(s.NoShrink(true))
								})
							})
							row.OnClick(func() {
								ctrl.host.SetDefaultOpenInApp(opt.ID)
								st.CloseAllMenus()
								if err := ctrl.host.LaunchOpenInApp(opt.ID, root()); err != nil {
									ctrl.host.QueueErrorToast(err)
								}
							})
						}
					})
					ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(3, 0), s.Background(surf.PopoverBorder))
					filesRow := ui.ButtonBase().Key("ws-openin-files-"+blk().ID).
						Style(s.Width(s.Fill), s.Height(29), s.Padding(0, 9), s.Radius(7), s.Gap(9), s.Align(s.Center)).
						Label(tx.WorkspaceOpenInExplorer())
					filesRow.Style(s.Hover(s.Background(surf.RowHover)))
					filesRow.Children(func() {
						kit.RpFilesIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
						ui.Text(tx.WorkspaceOpenInExplorer()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1))
					})
					filesRow.OnClick(func() {
						st.DismissTransient()
						ctrl.host.OpenRightPanelSurface(blk().ID, rpKindFiles, "")
					})
				})
			})
		})
	})
}

type resolvedScriptChoice struct {
	ID         string
	Name       string
	Command    string
	Icon       string
	Source     string
	Configured *agentproto.ProjectScript
}

func (ctrl *Controller) renderScriptsRow(args ctrlArgs) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		proj := live.Of(args.proj)
		fileScripts := live.Of(args.fileScripts)
		allScripts := live.Of(func() []resolvedScriptChoice {
			var allScripts []resolvedScriptChoice
			seenNames := make(map[string]bool)
			for i := range proj().Scripts {
				sc := live.Of(func() agentproto.ProjectScript { return proj().Scripts[i] })
				scCopy := sc()
				seenNames[strings.ToLower(sc().Name)] = true
				allScripts = append(allScripts, resolvedScriptChoice{
					ID:         sc().ID,
					Name:       sc().Name,
					Command:    sc().Command,
					Icon:       agentproto.NormalizeProjectScriptIcon(sc().Icon),
					Configured: &scCopy,
				})
			}
			for _, fs := range fileScripts() {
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
			return allScripts
		})

		live.Show(func() bool { return len(allScripts()) == 0 }, func() {
			addBtn := ui.ButtonBase().Key("ws-row-add-script-" + blk().ID).Style(s.Width(s.Fill)).Label(tx.WorkspaceAddProjectScript())
			ctrl.styleRow(addBtn, p, surf, false, false)
			addBtn.Children(func() {
				kit.NewTabIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
				ui.Text(tx.WorkspaceAddProjectScript()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1))
			})
			addBtn.OnClick(func() {
				ctrl.openScriptModal(st, nil)
			})
		}, func() {

			prefID := live.Of(func() string { return ctrl.host.PreferredProjectScriptID(proj().ID) })
			primary := live.Of(func() resolvedScriptChoice {
				var allScripts []resolvedScriptChoice
				seenNames := make(map[string]bool)
				for i := range proj().Scripts {
					sc := live.Of(func() agentproto.ProjectScript { return proj().Scripts[i] })
					scCopy := sc()
					seenNames[strings.ToLower(sc().Name)] = true
					allScripts = append(allScripts, resolvedScriptChoice{
						ID:         sc().ID,
						Name:       sc().Name,
						Command:    sc().Command,
						Icon:       agentproto.NormalizeProjectScriptIcon(sc().Icon),
						Configured: &scCopy,
					})
				}
				for _, fs := range fileScripts() {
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
				primary := allScripts[0]
				if prefID() != "" {
					for _, cand := range allScripts {
						if cand.ID == prefID() {
							primary = cand
							break
						}
					}
				}
				return primary
			})

			menuOpen := live.Of(func() bool { return st.MenusA.ScriptsMenuOpen })
			rowH := kit.WorkspaceControlSize(32)
			moreW := kit.WorkspaceControlSize(28)
			splitWrap := ui.Row().Key("ws-row-scripts-wrap-"+blk().ID).Style(s.Width(s.Fill), s.Height(rowH), s.Radius(8), s.Align(s.Center))
			splitWrap.Children(func() {
				runBtn := ui.ButtonBase().Key("ws-script-primary-"+blk().ID).Style(s.Grow(1), s.MinWidth(0), s.Height(rowH), s.Padding(0, 6, 0, 10), s.Radius(8), s.Gap(10), s.Align(s.Center)).
					Label(live.Of(func() string { return primary().Name })).Tooltip(live.Of(func() string { return primary().Command }))
				runBtn.Style(s.Hover(s.Background(surf.RowHover)))
				runBtn.Style(s.Pressed(s.Background(p.Pressed)))
				runBtn.Children(func() {
					live.View(func() {
						live.Read(func() kit.IconRef { return ProjectScriptIconRef(primary().Icon) }).StandardView(tones.Secondary).Style(s.NoShrink(true))
					})
					ui.Text(live.Of(func() string { return primary().Name })).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
				})
				runBtn.OnClick(func() {
					st.DismissTransient()
					ctrl.host.SetPreferredProjectScriptID(proj().ID, primary().ID)
					ctrl.host.RunProjectScriptInTerminal(blk().ID, agentproto.ProjectScript{
						ID:      primary().ID,
						Name:    primary().Name,
						Command: primary().Command,
						Icon:    primary().Icon,
					})
				})

				moreBtn := ui.ButtonBase().Key("ws-script-more-"+blk().ID).Style(s.Width(moreW), s.Height(rowH), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
					Label(tx.TdItemScripts()).Tooltip(tx.TdItemScripts())
				moreBtn.Style(s.When(menuOpen, s.Background(surf.RowSelected)))
				moreBtn.Style(s.When(live.Of(func() bool { return !menuOpen() }), s.Hover(s.Background(surf.RowHover))))
				moreBtn.Style(s.When(live.Of(func() bool { return !menuOpen() }), s.Pressed(s.Background(p.Pressed))))
				moreBtn.Children(func() {
					kit.WSChevronDownIcon.StandardView(tones.Tertiary)
				})
				moreBtn.OnClick(func() {
					next := !st.MenusA.ScriptsMenuOpen
					st.CloseAllMenus()
					st.MenusA.ScriptsMenuOpen = next
				})
			})

			ctrl.renderScriptsPopover(args, splitWrap, allScripts)
		})
	})
}

func (ctrl *Controller) renderScriptsPopover(args ctrlArgs, splitWrap ui.Element, allScripts func() []resolvedScriptChoice) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		proj := live.Of(args.proj)
		kit.AnchoredPopover(live.Read(func() string { return "td-scripts-pop-" + blk().ID }), splitWrap, live.Field(func() *bool { return &st.MenusA.ScriptsMenuOpen }), 256, surf, func() {
			live.View(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					var lastSource string
					for _, item := range live.Read(allScripts) {
						sc := item
						if sc.Source != lastSource {
							lastSource = sc.Source
							if sc.Source != "" {
								live.Show(func() bool { return len(proj().Scripts) > 0 }, func() {
									ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(3, 0), s.Background(surf.PopoverBorder))
								})
								ui.Text(tx.TdScriptFromSource(sc.Source)).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.Padding(3, 8, 1, 8))
							}
						}
						ui.Row().Key("td-scr-menu-row-"+blk().ID+"-"+sc.ID).Style(s.Width(s.Fill), s.Gap(2), s.Align(s.Center)).Children(func() {
							playRow := ui.ButtonBase().Key("ws-script-run-"+blk().ID+"-"+sc.ID).
								Style(s.Grow(1), s.MinWidth(0), s.Height(29), s.Padding(0, 8), s.Radius(7), s.Gap(8), s.Align(s.Center)).
								Label(sc.Name).Tooltip(sc.Command)
							playRow.Style(s.Hover(s.Background(surf.RowHover)))
							playRow.Children(func() {
								ProjectScriptIconRef(sc.Icon).StandardView(tones.Secondary).Style(s.NoShrink(true))
								ui.Text(sc.Name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
							})
							playRow.OnClick(func() {
								st.CloseAllMenus()
								ctrl.host.SetPreferredProjectScriptID(proj().ID, sc.ID)
								ctrl.host.RunProjectScriptInTerminal(blk().ID, agentproto.ProjectScript{
									ID:      sc.ID,
									Name:    sc.Name,
									Command: sc.Command,
									Icon:    sc.Icon,
								})
							})

							if sc.Configured != nil {
								cfgCopy := *sc.Configured
								editBtn := ui.ButtonBase().Key("ws-script-edit-"+blk().ID+"-"+sc.ID).
									Style(s.Width(26), s.Height(26), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
									Label(tx.WorkspaceEditScript() + ": " + sc.Name).Tooltip(tx.WorkspaceEditScript())
								editBtn.Style(s.Hover(s.Background(surf.RowHover)))
								editBtn.Children(func() {
									kit.WSEditIcon.StandardView(tones.Secondary)
								})
								editBtn.OnClick(func() {
									ctrl.openScriptModal(st, &cfgCopy)
								})
							}
						})
					}

					ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(3, 0), s.Background(surf.PopoverBorder))
					addRow := ui.ButtonBase().Key("td-scr-menu-add-"+blk().ID).
						Style(s.Width(s.Fill), s.Height(29), s.Padding(0, 8), s.Radius(7), s.Gap(8), s.Align(s.Center)).
						Label(tx.WorkspaceAddProjectScript())
					addRow.Style(s.Hover(s.Background(surf.RowHover)))
					addRow.Children(func() {
						kit.NewTabIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
						ui.Text(tx.WorkspaceAddProjectScript()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1))
					})
					addRow.OnClick(func() {
						ctrl.openScriptModal(st, nil)
					})
				})
			})
		})
	})
}

func (ctrl *Controller) renderBranchRow(args ctrlArgs) {
	live.View(func() {
		t := args.t
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		sid := args.sid
		root := live.Of(args.root)
		sum := live.Of(args.sum)
		sumLoading := live.Of(args.sumLoading)
		if live.Read(func() bool { return !sum().IsRepo }) {
			if live.Read(sumLoading) {
				ui.Row().Style(s.Width(s.Fill), s.Height(32), s.Padding(0, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
					kit.RenderPixelOrbitSpinner(13, t.Dark, p, kit.MotionContextDisabled())
					ui.Text(tx.GitChangesLoading()).Style(s.FontSize(kit.FontBody), s.TextColor(tones.Secondary), s.SingleLine(true))
				})
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Height(32), s.Padding(0, 10), s.Gap(10), s.Align(s.Center)).Children(func() {
				kit.AgentBranchIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
				ui.Text(tx.WorkspaceNotGitRepo()).Style(s.FontSize(kit.FontBody), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"))
			})
			return
		}

		branchText := live.Of(func() string {
			st := args.st()
			branchText := sum().Branch
			if st.Branch != nil && strings.TrimSpace(st.Branch.BranchHold) != "" && time.Now().Before(st.Branch.BranchHoldUntil) {
				branchText = strings.TrimSpace(st.Branch.BranchHold)
			}
			if branchText == "" {
				branchText = "HEAD"
			}
			return branchText
		})
		live.Show(func() bool { return blk().ProjectID != "" }, func() {
			live.View(func() {
				if proj, ok := live.Pair(func() (agentproto.Project, bool) { return ctrl.host.FindProject(blk().ProjectID) }); ok && len(proj.TrackedRepos) >= 2 {
					live.View(func() {
						ctrl.host.RenderWorktreeRepoSwitcher(live.Read(func() WorktreeRepoSwitcherArgs {
							return WorktreeRepoSwitcherArgs{
								Palette: p, Tones: tones, Surface: surf, Tx: tx, BlockID: blk().ID, RepoPaths: proj.TrackedRepos,
							}
						}))
					})
				}
			})
		})
		menuOpen := live.Of(func() bool { return st.MenusA.BranchMenuOpen })
		branchBtn := ui.ButtonBase().Key("ws-row-branch-" + blk().ID).Style(s.Width(s.Fill)).Label(branchText)
		ctrl.styleRow(branchBtn, p, surf, live.Read(menuOpen), false)
		branchBtn.Children(func() {
			kit.AgentBranchIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
			ui.Text(branchText).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			live.Show(func() bool { return sum().Ahead > 0 }, func() {
				ui.Text(live.Of(func() string { return "↑" + strconv.Itoa(sum().Ahead) })).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
			})
			live.Show(func() bool { return sum().Behind > 0 }, func() {
				ui.Text(live.Of(func() string { return "↓" + strconv.Itoa(sum().Behind) })).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
			})
			kit.WSChevronDownIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
		})
		branchBtn.OnClick(func() {
			next := !st.MenusA.BranchMenuOpen
			st.CloseAllMenus()
			st.MenusA.BranchMenuOpen = next
			if next {
				ctrl.LoadWorkspacePopoverBranches(blk().ID, st, sid, root())
			}
		})

		ctrl.renderBranchPickerPopover(args, branchBtn)
	})
}
