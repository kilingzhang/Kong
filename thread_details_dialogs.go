package main

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type localDevServerEntry struct {
	PID     int
	Port    int
	Command string
}

type localServersCacheState struct {
	loading   bool
	checkedAt time.Time
	rootKey   string
	servers   []localDevServerEntry
}

func projectScriptIconRef(icon string) kit.IconRef {
	switch agentproto.NormalizeProjectScriptIcon(icon) {
	case "test":
		return kit.ScriptTestIcon
	case "lint":
		return kit.ScriptLintIcon
	case "configure":
		return kit.ScriptConfigIcon
	case "build":
		return kit.ScriptBuildIcon
	case "debug":
		return kit.ScriptDebugIcon
	default:
		return kit.ScriptPlayIcon
	}
}

// cachedLocalDevServers queries listening TCP ports on the target session's
// owning node via workspace.ports.list RPC on demand when ThreadDetailsPanel or
// Browser surface is visible. Zero client-side lsof subprocesses and zero
// background timers run when hidden or idle.
func (a *app) cachedLocalDevServers(chatBlk *UIBlock) []localDevServerEntry {
	if a == nil || chatBlk == nil {
		return nil
	}
	sid, root, _, _ := a.agentBlockEffectiveServerAndRoot(chatBlk)
	cleanRoot := strings.TrimSpace(root)
	if cleanRoot == "" || a.gateway() == nil {
		return nil
	}
	cacheKey := normalizeServerID(sid) + "\x00" + cleanRoot
	if a.paneMaps.localServersCache.rootKey == cacheKey && !a.paneMaps.localServersCache.checkedAt.IsZero() && time.Since(a.paneMaps.localServersCache.checkedAt) < 8*time.Second {
		return a.paneMaps.localServersCache.servers
	}
	if a.paneMaps.localServersCache.loading {
		return a.paneMaps.localServersCache.servers
	}

	a.paneMaps.localServersCache.loading = true
	a.paneMaps.localServersCache.rootKey = cacheKey
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		var out kongrpc.WorkspacePortsListOutput
		_, err := a.callNode(ctx, sid, "workspace.ports.list", kongrpc.WorkspacePortsListInput{RootPath: cleanRoot}, &out)
		cancel()
		var found []localDevServerEntry
		if err == nil {
			found = make([]localDevServerEntry, 0, len(out.Ports))
			for _, p := range out.Ports {
				found = append(found, localDevServerEntry{
					PID:     p.PID,
					Port:    p.Port,
					Command: p.Command,
				})
			}
		}
		a.postHubUIUpdate(func() {
			a.paneMaps.localServersCache.loading = false
			a.paneMaps.localServersCache.checkedAt = time.Now()
			prevChanged := len(a.paneMaps.localServersCache.servers) != len(found)
			if !prevChanged {
				for i := range found {
					if a.paneMaps.localServersCache.servers[i] != found[i] {
						prevChanged = true
						break
					}
				}
			}
			a.paneMaps.localServersCache.servers = found
			if prevChanged {
				a.invalidateAllWindows()
			}
		})
	}()
	return a.paneMaps.localServersCache.servers
}

func (a *app) stopWorkspaceDevServer(chatBlk *UIBlock, pid int) {
	if a == nil || chatBlk == nil || pid <= 1 {
		return
	}
	sid, root, _, _ := a.agentBlockEffectiveServerAndRoot(chatBlk)
	cleanRoot := strings.TrimSpace(root)
	if cleanRoot == "" || a.gateway() == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		_, _, _ = a.callNodeRaw(ctx, sid, "workspace.ports.stop", kongrpc.WorkspacePortStopInput{
			RootPath: cleanRoot,
			PID:      pid,
		})
		cancel()
		a.postHubUIUpdate(func() {
			a.paneMaps.localServersCache.checkedAt = time.Time{}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) openThreadDetailsScriptModal(pv *agentPaneView, editScript *agentproto.ProjectScript) {
	if pv == nil {
		return
	}
	pv.closeAllTDMenus()
	pv.wsGitA.workspacePopoverOpen = false
	pv.wsGitA.wsScriptErr = ""
	pv.tdMenusB.tdScriptDeleteConfirm = false
	if editScript != nil {
		pv.wsGitA.wsScriptEditID = editScript.ID
		pv.wsGitA.wsScriptName = editScript.Name
		pv.wsGitA.wsScriptCmd = editScript.Command
		pv.tdMenusB.tdScriptIcon = agentproto.NormalizeProjectScriptIcon(editScript.Icon)
		pv.tdMenusB.tdScriptRunOnWorktreeCreate = editScript.RunOnWorktreeCreate
		pv.tdMenusB.tdScriptAsync = editScript.Async
	} else {
		pv.wsGitA.wsScriptEditID = ""
		pv.wsGitA.wsScriptName = ""
		pv.wsGitA.wsScriptCmd = ""
		pv.tdMenusB.tdScriptIcon = "play"
		pv.tdMenusB.tdScriptRunOnWorktreeCreate = false
		pv.tdMenusB.tdScriptAsync = false
	}
	pv.tdMenusB.tdScriptModalOpen = true
	a.invalidateAllWindows()
}

func (a *app) openThreadDetailsCommitModal(blockID string, pv *agentPaneView, mode string, sid, root string, sum kongrpc.FSGitSummaryOutput) {
	if pv == nil {
		return
	}
	pv.closeAllTDMenus()
	pv.wsGitA.workspacePopoverOpen = false
	pv.wsGitB.wsGitActionMode = prefs.NormalizeDefaultGitAction(mode)
	pv.tdLayout.tdCommitEditFiles = false
	pv.tdLayout.tdCommitExcluded = nil
	a.prepareWorkspaceGitActionForm(blockID, pv, sid, root, sum)
	pv.tdLayout.tdCommitDialogOpen = true
	a.invalidateAllWindows()
}

func (a *app) renderThreadDetailsModals(c *ui.Context, args threadDetailsCtrlArgs) {
	pv := args.pv
	if pv == nil {
		return
	}
	if pv.tdMenusB.tdScriptModalOpen && args.hasProj {
		a.renderThreadDetailsScriptModal(c, args)
	}
	if pv.tdLayout.tdCommitDialogOpen {
		a.renderThreadDetailsCommitModal(c, threadDetailsCommitModalArgs{
			t: args.t, p: args.p, tones: args.tones, surf: args.surf, tx: args.tx,
			blk: args.blk, pv: pv, sid: args.sid, root: args.root, sum: args.sum,
		})
	}
}

func (a *app) saveThreadDetailsScript(args threadDetailsCtrlArgs, isEdit bool) {
	tx, blk, pv, proj := args.tx, args.blk, args.pv, args.proj
	if pv.wsGitA.wsScriptBusy {
		return
	}
	name := strings.TrimSpace(pv.wsGitA.wsScriptName)
	cmd := strings.TrimSpace(pv.wsGitA.wsScriptCmd)
	if name == "" || cmd == "" {
		pv.wsGitA.wsScriptErr = tx.WorkspaceScriptValidationErr()
		return
	}
	icon := agentproto.NormalizeProjectScriptIcon(pv.tdMenusB.tdScriptIcon)
	next := append([]agentproto.ProjectScript(nil), proj.Scripts...)
	if isEdit {
		replaced := false
		for i := range next {
			if next[i].ID == pv.wsGitA.wsScriptEditID {
				next[i].Name = name
				next[i].Command = cmd
				next[i].Icon = icon
				next[i].RunOnWorktreeCreate = pv.tdMenusB.tdScriptRunOnWorktreeCreate
				next[i].Async = pv.tdMenusB.tdScriptRunOnWorktreeCreate && pv.tdMenusB.tdScriptAsync
				replaced = true
				break
			}
		}
		if !replaced {
			next = append(next, agentproto.ProjectScript{
				ID:                  pv.wsGitA.wsScriptEditID,
				Name:                name,
				Command:             cmd,
				Icon:                icon,
				RunOnWorktreeCreate: pv.tdMenusB.tdScriptRunOnWorktreeCreate,
				Async:               pv.tdMenusB.tdScriptRunOnWorktreeCreate && pv.tdMenusB.tdScriptAsync,
			})
		}
	} else {
		next = append(next, agentproto.ProjectScript{
			Name:                name,
			Command:             cmd,
			Icon:                icon,
			RunOnWorktreeCreate: pv.tdMenusB.tdScriptRunOnWorktreeCreate,
			Async:               pv.tdMenusB.tdScriptRunOnWorktreeCreate && pv.tdMenusB.tdScriptAsync,
		})
	}
	pv.wsGitA.wsScriptBusy = true
	pv.wsGitA.wsScriptErr = ""
	a.agentSetProjectScripts(proj.ID, next, func(err error) {
		cur := a.agent.panes[blk.ID]
		if cur == nil {
			return
		}
		cur.wsGitA.wsScriptBusy = false
		if err != nil {
			cur.wsGitA.wsScriptErr = err.Error()
		} else {
			cur.wsGitA.wsScriptErr = ""
			cur.tdMenusB.tdScriptModalOpen = false
			cur.tdMenusB.tdScriptDeleteConfirm = false
		}
		a.invalidateAllWindows()
	})
}

func renderThreadDetailsScriptIconPicker(c *ui.Context, args threadDetailsCtrlArgs) {
	p, tones, surf, tx, blk, pv := args.p, args.tones, args.surf, args.tx, args.blk, args.pv
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.TdScriptIconLabel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
		iconChoices := []struct {
			id    string
			label string
		}{
			{"play", tx.TdScriptIconPlay()},
			{"test", tx.TdScriptIconTest()},
			{"lint", tx.TdScriptIconLint()},
			{"configure", tx.TdScriptIconConfigure()},
			{"build", tx.TdScriptIconBuild()},
			{"debug", tx.TdScriptIconDebug()},
		}
		curIcon := agentproto.NormalizeProjectScriptIcon(pv.tdMenusB.tdScriptIcon)
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			for _, ch := range iconChoices {
				choice := ch
				sel := curIcon == choice.id
				icBtn := ui.ButtonBase(c.Key("td-scr-icon-"+blk.ID+"-"+choice.id)).
					Size(34, 34).Radius(8).Center().Label(choice.label).Tooltip(choice.label).AccessSelected(sel)
				if sel {
					icBtn.Background(p.AccentContainer).Border(1, p.Accent)
				} else if icBtn.Hovered() {
					icBtn.Background(surf.RowHover).Border(0.5, surf.PopoverBorder)
				} else {
					icBtn.Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder.Alpha(0.6))
				}
				fg := tones.Secondary
				if sel {
					fg = p.Accent
				}
				icBtn.Children(func() {
					projectScriptIconRef(choice.id).StandardView(c, fg)
				})
				icBtn.OnClick(func() {
					pv.tdMenusB.tdScriptIcon = choice.id
				})
			}
		})
	})
}

func (a *app) renderThreadDetailsScriptFields(c *ui.Context, args threadDetailsCtrlArgs, saveScript func()) {
	t, p, tones, surf, tx, blk, pv := args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.pv
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.WorkspaceScriptNameLabel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
		nameBox := ui.Row(c.Key("ws-script-name-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(8).AlignItems(ui.Center)
		kit.AgentTrayFieldSurface(nameBox, t.Dark, p, tones, false, false)
		nameBox.Children(func() {
			in := ui.TextInputBase(c.Key("ws-script-name-in-"+blk.ID), &pv.wsGitA.wsScriptName).FillWidth().MinWidth(0).
				FontSize(13).TextColor(p.Text).Placeholder(tx.WorkspaceScriptNamePlaceholder()).
				PlaceholderColor(tones.Tertiary).Label(tx.WorkspaceScriptNameLabel())
			if in.Focused() {
				nameBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnSubmit(saveScript)
		})
	})

	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.WorkspaceScriptCommandLabel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
		cmdBox := ui.Row(c.Key("ws-script-cmd-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(8).AlignItems(ui.Center)
		kit.AgentTrayFieldSurface(cmdBox, t.Dark, p, tones, false, false)
		cmdBox.Children(func() {
			in := ui.TextInputBase(c.Key("ws-script-cmd-in-"+blk.ID), &pv.wsGitA.wsScriptCmd).FillWidth().MinWidth(0).
				Font(a.monoFontFamily()).FontSize(12.5).TextColor(p.Text).
				Placeholder(tx.WorkspaceScriptCommandPlaceholder()).PlaceholderColor(tones.Tertiary).
				Label(tx.WorkspaceScriptCommandLabel())
			if in.Focused() {
				cmdBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnSubmit(saveScript)
		})
	})

	// Worktree lifecycle script toggles
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		renderToggleRow := func(key, label string, checked bool, onToggle func()) {
			row := ui.ButtonBase(c.Key(key)).FillWidth().Padding(5, 8).Radius(7).Gap(8).
				AlignItems(ui.Center).Label(label).AccessSelected(checked)
			if row.Hovered() {
				row.Background(surf.RowHover)
			}
			row.Children(func() {
				ui.Text(c, label).FontSize(12.5).TextColor(p.Text).Grow(1).SingleLine()
				trackCol := surf.SegmentTrackBg
				if checked {
					trackCol = p.Accent
				}
				ui.Box(c).Size(28, 16).Radius(8).Background(trackCol).Padding(2).AlignItems(ui.Center).Children(func() {
					knob := ui.Box(c).Size(12, 12).Radius(6).Background(ui.RGB(255, 255, 255))
					if checked {
						knob.Margin(0, 0, 0, 12)
					}
				})
			})
			row.OnClick(onToggle)
		}
		renderToggleRow("ws-script-wt-create-"+blk.ID, tx.WtScriptRunOnCreate(), pv.tdMenusB.tdScriptRunOnWorktreeCreate, func() {
			pv.tdMenusB.tdScriptRunOnWorktreeCreate = !pv.tdMenusB.tdScriptRunOnWorktreeCreate
			if !pv.tdMenusB.tdScriptRunOnWorktreeCreate {
				pv.tdMenusB.tdScriptAsync = false
			}
		})
		if pv.tdMenusB.tdScriptRunOnWorktreeCreate {
			renderToggleRow("ws-script-wt-async-"+blk.ID, tx.WtScriptRunAsync(), pv.tdMenusB.tdScriptAsync, func() {
				pv.tdMenusB.tdScriptAsync = !pv.tdMenusB.tdScriptAsync
			})
		}
	})

	if pv.wsGitA.wsScriptErr != "" {
		ui.Row(c).FillWidth().Padding(6, 8).Radius(8).Gap(6).AlignItems(ui.Center).
			Background(p.DangerContainer.Alpha(0.75)).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, pathfmt.ShortenHomeInText(pv.wsGitA.wsScriptErr)).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
		})
	}
}

func (a *app) renderThreadDetailsScriptFooter(c *ui.Context, args threadDetailsCtrlArgs, isEdit, disableMotion bool, saveScript func()) {
	t, p, tones, surf, tx, blk, pv, proj := args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.pv, args.proj
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if isEdit {
			delLbl := tx.WorkspaceDeleteScript()
			if pv.tdMenusB.tdScriptDeleteConfirm {
				delLbl = tx.TdScriptDeleteConfirm(pv.wsGitA.wsScriptName)
			}
			delBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "ws-script-del-" + blk.ID, Label: delLbl,
				Danger: true, Disabled: pv.wsGitA.wsScriptBusy, DisableMotion: disableMotion,
				OnClick: func() {
					if pv.wsGitA.wsScriptBusy {
						return
					}
					if !pv.tdMenusB.tdScriptDeleteConfirm {
						pv.tdMenusB.tdScriptDeleteConfirm = true
						return
					}
					next := make([]agentproto.ProjectScript, 0, len(proj.Scripts))
					for _, sc := range proj.Scripts {
						if sc.ID != pv.wsGitA.wsScriptEditID {
							next = append(next, sc)
						}
					}
					pv.wsGitA.wsScriptBusy = true
					pv.wsGitA.wsScriptErr = ""
					a.agentSetProjectScripts(proj.ID, next, func(err error) {
						cur := a.agent.panes[blk.ID]
						if cur == nil {
							return
						}
						cur.wsGitA.wsScriptBusy = false
						if err != nil {
							cur.wsGitA.wsScriptErr = err.Error()
						} else {
							cur.tdMenusB.tdScriptModalOpen = false
							cur.tdMenusB.tdScriptDeleteConfirm = false
						}
						a.invalidateAllWindows()
					})
				},
			})
			delBtn.Children(func() {
				kit.WSTrashIcon.StandardView(c, p.Danger)
				if pv.tdMenusB.tdScriptDeleteConfirm {
					ui.Text(c, delLbl).FontSize(11.5).FontWeight(500).TextColor(p.Danger).SingleLine().MaxWidth(150).Ellipsis("…")
				}
			})
		}
		ui.Box(c).Grow(1)
		cancelBtn := kit.AgentReqGhostButton(c, kit.AgentReqButtonOpts{
			Palette: p, Surface: surf,
			Key: "ws-script-cancel-" + blk.ID, Label: tx.AgentReqCancel(),
			Disabled: pv.wsGitA.wsScriptBusy, DisableMotion: disableMotion,
			OnClick: func() {
				pv.wsGitA.wsScriptErr = ""
				pv.tdMenusB.tdScriptModalOpen = false
				pv.tdMenusB.tdScriptDeleteConfirm = false
			},
		})
		cancelBtn.Children(func() {
			ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})
		canSave := strings.TrimSpace(pv.wsGitA.wsScriptName) != "" && strings.TrimSpace(pv.wsGitA.wsScriptCmd) != "" && !pv.wsGitA.wsScriptBusy
		saveLbl := tx.ServerRelaySave()
		if isEdit {
			saveLbl = tx.TdScriptSave()
		}
		saveBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
			Palette: p, Tones: tones, Surface: surf,
			Key: "ws-script-save-" + blk.ID, Label: saveLbl,
			Primary: true, Disabled: !canSave, DisableMotion: disableMotion, OnClick: saveScript,
		})
		saveBtn.Children(func() {
			if pv.wsGitA.wsScriptBusy {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
			}
			ui.Text(c, saveLbl).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
		})
	})
}

func (a *app) renderThreadDetailsScriptModal(c *ui.Context, args threadDetailsCtrlArgs) {
	p, tones, surf, tx, blk, pv := args.p, args.tones, args.surf, args.tx, args.blk, args.pv
	disableMotion := a.agentMotionDisabled(c)
	isEdit := pv.wsGitA.wsScriptEditID != ""
	title := tx.WorkspaceAddProjectScript()
	if isEdit {
		title = tx.WorkspaceEditScript()
	}

	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		if !pv.wsGitA.wsScriptBusy {
			pv.tdMenusB.tdScriptModalOpen = false
			pv.tdMenusB.tdScriptDeleteConfirm = false
			pv.wsGitA.wsScriptErr = ""
		}
	})

	saveScript := func() {
		a.saveThreadDetailsScript(args, isEdit)
	}

	ui.DialogBase(c.Key("td-script-modal-bg-"+blk.ID), &pv.tdMenusB.tdScriptModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(0.36)
		backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 388)
		panel.Column().Gap(12).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().Label(title)
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: surf.PopoverBorder, desktopRadius: 16, topPad: 18, horizPad: 18, bottomPad: 18})
		dismissScript := func() {
			if !pv.wsGitA.wsScriptBusy {
				pv.tdMenusB.tdScriptModalOpen = false
				pv.tdMenusB.tdScriptDeleteConfirm = false
				pv.wsGitA.wsScriptErr = ""
			}
		}
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "td-script-modal-" + blk.ID, sheet: sheet, open: &pv.tdMenusB.tdScriptModalOpen, onDismiss: dismissScript, baseAlpha: scrimAlpha, borderColor: surf.PopoverBorder}) {
			return
		}
		panel.Children(func() {
			renderCard := func() {
				card := ui.Column(c.Key("td-script-modal-card-" + blk.ID)).FillWidth().Gap(12)
				card.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()
						closeBtn := ui.ButtonBase(c.Key("td-script-modal-x-"+blk.ID)).Size(24, 24).Radius(6).Center().
							Label(tx.AgentReqCancel())
						if closeBtn.Hovered() {
							closeBtn.Background(p.Hover)
						}
						closeBtn.Children(func() { kit.CloseIcon.ActionView(c, tones.Secondary) })
						closeBtn.OnClick(func() {
							if !pv.wsGitA.wsScriptBusy {
								pv.tdMenusB.tdScriptModalOpen = false
								pv.tdMenusB.tdScriptDeleteConfirm = false
								pv.wsGitA.wsScriptErr = ""
							}
						})
					})

					// 6-Icon Picker (play, test, lint, configure, build, debug)
					renderThreadDetailsScriptIconPicker(c, args)
					a.renderThreadDetailsScriptFields(c, args, saveScript)
					a.renderThreadDetailsScriptFooter(c, args, isEdit, disableMotion, saveScript)
				})
			}
			if sheet {
				ui.Scroll(c.Key("td-script-modal-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(renderCard)
			} else {
				renderCard()
			}
		})
	})
}

func (a *app) renderThreadDetailsCommitModal(c *ui.Context, args threadDetailsCommitModalArgs) {
	p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
	blk, pv, sum := args.blk, args.pv, args.sum
	disableMotion := a.agentMotionDisabled(c)
	mode := prefs.NormalizeDefaultGitAction(pv.wsGitB.wsGitActionMode)
	if mode == "" {
		mode = "commit_push"
	}

	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		if !pv.wsGitB.wsGitBusy {
			pv.tdLayout.tdCommitDialogOpen = false
			pv.wsGitB.wsGitErr = ""
		}
	})

	var selectedFiles []string
	for _, f := range sum.Files {
		if pv.tdLayout.tdCommitExcluded == nil || !pv.tdLayout.tdCommitExcluded[f.Path] {
			selectedFiles = append(selectedFiles, f.Path)
		}
	}
	onDefaultBranch := sum.Branch != "" && sum.DefaultBranch != "" && sum.Branch == sum.DefaultBranch
	runCommitAction := a.buildThreadDetailsCommitRunner(args, mode, selectedFiles)

	ui.DialogBase(c.Key("td-commit-modal-bg-"+blk.ID), &pv.tdLayout.tdCommitDialogOpen, func(backdrop, panel ui.Element) {
		dialogTitle := tx.TdCommitDialogTitle()
		if mode == "create_pr" {
			dialogTitle = tx.WorkspaceGitActionCreatePR()
		}
		scrimAlpha := float32(0.36)
		backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 432)
		panel.Column().Gap(12).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().Label(dialogTitle)
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: surf.PopoverBorder, desktopRadius: 16, topPad: 18, horizPad: 18, bottomPad: 18})
		dismissCommit := func() {
			if !pv.wsGitB.wsGitBusy {
				pv.tdLayout.tdCommitDialogOpen = false
				pv.wsGitB.wsGitErr = ""
			}
		}
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "td-commit-modal-" + blk.ID, sheet: sheet, open: &pv.tdLayout.tdCommitDialogOpen, onDismiss: dismissCommit, baseAlpha: scrimAlpha, borderColor: surf.PopoverBorder}) {
			return
		}
		panel.Children(func() {
			renderCard := func() {
				card := ui.Column(c.Key("td-commit-modal-card-" + blk.ID)).FillWidth().Gap(12)
				card.Children(func() {
					ui.Column(c).FillWidth().Gap(3).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
							ui.Text(c, dialogTitle).FontSize(15.5).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()
							closeBtn := ui.ButtonBase(c.Key("td-commit-x-"+blk.ID)).Size(24, 24).Radius(6).Center().
								Label(tx.AgentReqCancel())
							if closeBtn.Hovered() {
								closeBtn.Background(p.Hover)
							}
							closeBtn.Children(func() { kit.CloseIcon.ActionView(c, tones.Secondary) })
							closeBtn.OnClick(dismissCommit)
						})
						ui.Text(c, tx.TdCommitDialogSubtitle()).FontSize(12).TextColor(tones.Secondary)
					})

					ui.Row(c.Key("td-commit-branch-"+blk.ID)).FillWidth().Height(36).Padding(0, 10).Radius(9).Gap(8).
						AlignItems(ui.Center).Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder.Alpha(0.65)).Children(func() {
						kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
						brName := firstNonEmptyString(sum.Branch, "HEAD")
						ui.Text(c, brName).Font(a.monoFontFamily()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if onDefaultBranch {
							kit.AgentReqPillBadge(c, p.WarningContainer, ui.Color{}, p.WarningOnContainer, tx.TdCommitDefaultBranchBadge(), false)
						}
					})

					a.renderThreadDetailsCommitFilesSection(c, args, selectedFiles)
					a.renderThreadDetailsCommitMessageAndPR(c, args, mode, disableMotion)
					a.renderThreadDetailsCommitFooter(c, args, mode, len(selectedFiles), runCommitAction)
				})
			}
			if sheet {
				ui.Scroll(c.Key("td-commit-modal-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(renderCard)
			} else {
				renderCard()
			}
		})
	})
}
