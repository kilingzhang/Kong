package main

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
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

func projectScriptIconRef(icon string) iconRef {
	switch agentsvc.NormalizeProjectScriptIcon(icon) {
	case "test":
		return scriptTestIcon
	case "lint":
		return scriptLintIcon
	case "configure":
		return scriptConfigIcon
	case "build":
		return scriptBuildIcon
	case "debug":
		return scriptDebugIcon
	default:
		return scriptPlayIcon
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
		var out kongd.WorkspacePortsListOutput
		_, err := a.callNode(ctx, sid, "workspace.ports.list", kongd.WorkspacePortsListInput{RootPath: cleanRoot}, &out)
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
		_, _, _ = a.callNodeRaw(ctx, sid, "workspace.ports.stop", kongd.WorkspacePortStopInput{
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

func (a *app) openThreadDetailsScriptModal(pv *agentPaneView, editScript *agentsvc.ProjectScript) {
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
		pv.tdMenusB.tdScriptIcon = agentsvc.NormalizeProjectScriptIcon(editScript.Icon)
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

func (a *app) openThreadDetailsCommitModal(blockID string, pv *agentPaneView, mode string, sid, root string, sum kongd.FSGitSummaryOutput) {
	if pv == nil {
		return
	}
	pv.closeAllTDMenus()
	pv.wsGitA.workspacePopoverOpen = false
	pv.wsGitB.wsGitActionMode = normalizeDefaultGitAction(mode)
	pv.tdLayout.tdCommitEditFiles = false
	pv.tdLayout.tdCommitExcluded = nil
	a.prepareWorkspaceGitActionForm(blockID, pv, sid, root, sum)
	pv.tdLayout.tdCommitDialogOpen = true
	a.invalidateAllWindows()
}

func (a *app) renderThreadDetailsModals(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sid, root string, proj agentsvc.Project, hasProj bool, sum kongd.FSGitSummaryOutput,
) {
	if pv == nil {
		return
	}
	if pv.tdMenusB.tdScriptModalOpen && hasProj {
		a.renderThreadDetailsScriptModal(c, t, p, tones, surf, tx, blk, pv, proj)
	}
	if pv.tdLayout.tdCommitDialogOpen {
		a.renderThreadDetailsCommitModal(c, t, p, tones, surf, tx, blk, pv, sid, root, sum)
	}
}

func (a *app) renderThreadDetailsScriptModal(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, proj agentsvc.Project,
) {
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
		if pv.wsGitA.wsScriptBusy {
			return
		}
		name := strings.TrimSpace(pv.wsGitA.wsScriptName)
		cmd := strings.TrimSpace(pv.wsGitA.wsScriptCmd)
		if name == "" || cmd == "" {
			pv.wsGitA.wsScriptErr = tx.WorkspaceScriptValidationErr()
			return
		}
		icon := agentsvc.NormalizeProjectScriptIcon(pv.tdMenusB.tdScriptIcon)
		next := append([]agentsvc.ProjectScript(nil), proj.Scripts...)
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
				next = append(next, agentsvc.ProjectScript{
					ID:                  pv.wsGitA.wsScriptEditID,
					Name:                name,
					Command:             cmd,
					Icon:                icon,
					RunOnWorktreeCreate: pv.tdMenusB.tdScriptRunOnWorktreeCreate,
					Async:               pv.tdMenusB.tdScriptRunOnWorktreeCreate && pv.tdMenusB.tdScriptAsync,
				})
			}
		} else {
			next = append(next, agentsvc.ProjectScript{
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

	ui.DialogBase(c.Key("td-script-modal-bg-"+blk.ID), &pv.tdMenusB.tdScriptModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(0.36)
		backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 388)
		panel.Column().Gap(12).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().Label(title)
		a.styleAdaptiveDialogPanel(c, panel, sheet, surf.PopoverBorder, 16, 18, 18, 18)
		dismissScript := func() {
			if !pv.wsGitA.wsScriptBusy {
				pv.tdMenusB.tdScriptModalOpen = false
				pv.tdMenusB.tdScriptDeleteConfirm = false
				pv.wsGitA.wsScriptErr = ""
			}
		}
		if a.bindAdaptiveSheetGesture(c, "td-script-modal-"+blk.ID, sheet, &pv.tdMenusB.tdScriptModalOpen, dismissScript, backdrop, panel, scrimAlpha, surf.PopoverBorder) {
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
						closeBtn.Children(func() { closeIcon.actionView(c, tones.Secondary) })
						closeBtn.OnClick(func() {
							if !pv.wsGitA.wsScriptBusy {
								pv.tdMenusB.tdScriptModalOpen = false
								pv.tdMenusB.tdScriptDeleteConfirm = false
								pv.wsGitA.wsScriptErr = ""
							}
						})
					})

					// 6-Icon Picker (play, test, lint, configure, build, debug)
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
						curIcon := agentsvc.NormalizeProjectScriptIcon(pv.tdMenusB.tdScriptIcon)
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
									projectScriptIconRef(choice.id).standardView(c, fg)
								})
								icBtn.OnClick(func() {
									pv.tdMenusB.tdScriptIcon = choice.id
								})
							}
						})
					})

					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.WorkspaceScriptNameLabel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
						nameBox := ui.Row(c.Key("ws-script-name-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(8).AlignItems(ui.Center)
						agentTrayFieldSurface(nameBox, t.Dark, p, tones, false, false)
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
						agentTrayFieldSurface(cmdBox, t.Dark, p, tones, false, false)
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
							statusErrorIcon.standardView(c, p.Danger).Shrink(0)
							ui.Text(c, displayHomeText(pv.wsGitA.wsScriptErr)).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
						})
					}

					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						if isEdit {
							delLbl := tx.WorkspaceDeleteScript()
							if pv.tdMenusB.tdScriptDeleteConfirm {
								delLbl = tx.TdScriptDeleteConfirm(pv.wsGitA.wsScriptName)
							}
							delBtn := agentReqActionButton(c, agentReqButtonOpts{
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
									next := make([]agentsvc.ProjectScript, 0, len(proj.Scripts))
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
								wsTrashIcon.standardView(c, p.Danger)
								if pv.tdMenusB.tdScriptDeleteConfirm {
									ui.Text(c, delLbl).FontSize(11.5).FontWeight(500).TextColor(p.Danger).SingleLine().MaxWidth(150).Ellipsis("…")
								}
							})
						}
						ui.Box(c).Grow(1)
						cancelBtn := agentReqGhostButton(c, agentReqButtonOpts{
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
						saveBtn := agentReqActionButton(c, agentReqButtonOpts{
							Palette: p, Tones: tones, Surface: surf,
							Key: "ws-script-save-" + blk.ID, Label: saveLbl,
							Primary: true, Disabled: !canSave, DisableMotion: disableMotion, OnClick: saveScript,
						})
						saveBtn.Children(func() {
							if pv.wsGitA.wsScriptBusy {
								renderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
							}
							ui.Text(c, saveLbl).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
						})
					})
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

func (a *app) renderThreadDetailsCommitModal(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sid, root string, sum kongd.FSGitSummaryOutput,
) {
	disableMotion := a.agentMotionDisabled(c)
	mode := normalizeDefaultGitAction(pv.wsGitB.wsGitActionMode)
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
	totalFiles := len(sum.Files)
	selCount := len(selectedFiles)
	onDefaultBranch := sum.Branch != "" && sum.DefaultBranch != "" && sum.Branch == sum.DefaultBranch

	runCommitAction := func(featureBranch bool) {
		if pv.wsGitB.wsGitBusy {
			return
		}
		pv.wsGitB.wsGitBusy = true
		pv.wsGitB.wsGitErr = ""
		in := kongd.FSGitActionInput{
			Path:          root,
			Action:        mode,
			Message:       strings.TrimSpace(pv.wsGitB.wsGitMsg),
			PRTitle:       strings.TrimSpace(pv.wsGitB.wsPRTitle),
			PRBase:        strings.TrimSpace(pv.wsGitB.wsPRBase),
			PRDraft:       pv.wsGitB.wsPRDraft,
			FeatureBranch: featureBranch,
		}
		if totalFiles > 0 && selCount < totalFiles {
			in.Files = selectedFiles
		} else {
			in.StageAll = true
		}
		a.execGitActionForServer(sid, in, func(out kongd.FSGitActionOutput, err error) {
			cur := a.agent.panes[blk.ID]
			if cur == nil {
				return
			}
			cur.wsGitB.wsGitBusy = false
			if err != nil {
				cur.wsGitB.wsGitErr = err.Error()
			} else {
				cur.wsGitB.wsGitErr = ""
				cur.wsGitB.wsGitMsg = ""
				cur.wsGitB.wsGitMsgDirty = false
				cur.wsGitB.wsPRTitle = ""
				cur.tdLayout.tdCommitExcluded = nil
				cur.tdLayout.tdCommitEditFiles = false
				cur.tdLayout.tdCommitDialogOpen = false
				cur.wsGitA.workspacePopoverOpen = false
				a.toastGitActionSuccess(out, a.msg())
			}
			a.invalidateAllWindows()
		})
	}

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
		a.styleAdaptiveDialogPanel(c, panel, sheet, surf.PopoverBorder, 16, 18, 18, 18)
		dismissCommit := func() {
			if !pv.wsGitB.wsGitBusy {
				pv.tdLayout.tdCommitDialogOpen = false
				pv.wsGitB.wsGitErr = ""
			}
		}
		if a.bindAdaptiveSheetGesture(c, "td-commit-modal-"+blk.ID, sheet, &pv.tdLayout.tdCommitDialogOpen, dismissCommit, backdrop, panel, scrimAlpha, surf.PopoverBorder) {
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
							closeBtn.Children(func() { closeIcon.actionView(c, tones.Secondary) })
							closeBtn.OnClick(func() {
								if !pv.wsGitB.wsGitBusy {
									pv.tdLayout.tdCommitDialogOpen = false
									pv.wsGitB.wsGitErr = ""
								}
							})
						})
						ui.Text(c, tx.TdCommitDialogSubtitle()).FontSize(12).TextColor(tones.Secondary)
					})

					// Branch row + Default branch warning badge
					ui.Row(c.Key("td-commit-branch-"+blk.ID)).FillWidth().Height(36).Padding(0, 10).Radius(9).Gap(8).
						AlignItems(ui.Center).Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder.Alpha(0.65)).Children(func() {
						agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
						brName := sum.Branch
						if brName == "" {
							brName = "HEAD"
						}
						ui.Text(c, brName).Font(a.monoFontFamily()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if onDefaultBranch {
							agentReqPillBadge(c, p.WarningContainer, ui.Color{}, p.WarningOnContainer, tx.TdCommitDefaultBranchBadge(), false)
						}
					})

					// Files (M of N) selector
					if totalFiles > 0 {
						ui.Column(c.Key("td-commit-files-sec-" + blk.ID)).FillWidth().Gap(6).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, tx.TdCommitFilesHeader(selCount, totalFiles)).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine()
								if !pv.tdLayout.tdCommitEditFiles && selCount == totalFiles {
									ui.Text(c, "· "+tx.TdCommitAllFilesIncluded()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
								}
								ui.Box(c).Grow(1)
								if pv.tdLayout.tdCommitEditFiles {
									allBtn := ui.ButtonBase(c.Key("td-commit-selall-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().
										Label(tx.TdCommitSelectAll())
									if allBtn.Hovered() {
										allBtn.Background(surf.RowHover)
									}
									allBtn.Children(func() {
										ui.Text(c, tx.TdCommitSelectAll()).FontSize(11).TextColor(p.Accent).SingleLine()
									})
									allBtn.OnClick(func() { pv.tdLayout.tdCommitExcluded = nil })

									clrBtn := ui.ButtonBase(c.Key("td-commit-clr-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().
										Label(tx.TdCommitClearSelection())
									if clrBtn.Hovered() {
										clrBtn.Background(surf.RowHover)
									}
									clrBtn.Children(func() {
										ui.Text(c, tx.TdCommitClearSelection()).FontSize(11).TextColor(tones.Secondary).SingleLine()
									})
									clrBtn.OnClick(func() {
										pv.tdLayout.tdCommitExcluded = make(map[string]bool, totalFiles)
										for _, f := range sum.Files {
											pv.tdLayout.tdCommitExcluded[f.Path] = true
										}
									})
								}
								editLbl := tx.TdCommitEditFiles()
								if pv.tdLayout.tdCommitEditFiles {
									editLbl = tx.TdCommitDoneFiles()
								}
								editBtn := ui.ButtonBase(c.Key("td-commit-edit-files-"+blk.ID)).Height(22).Padding(0, 8).Radius(5).Center().
									Label(editLbl).Background(surf.SegmentTrackBg)
								editBtn.Children(func() {
									ui.Text(c, editLbl).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
								})
								editBtn.OnClick(func() {
									pv.tdLayout.tdCommitEditFiles = !pv.tdLayout.tdCommitEditFiles
								})
							})

							if pv.tdLayout.tdCommitEditFiles {
								ui.Scroll(c.Key("td-commit-files-list-"+blk.ID)).FillWidth().MaxHeight(156).
									TrackScroll(&pv.tdLayout.tdCommitFilesScroll).ScrollbarAxes(false, true).
									Radius(8).Background(surf.SegmentTrackBg.Alpha(0.55)).Border(0.5, surf.PopoverBorder.Alpha(0.65)).
									Children(func() {
										ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
											for i, f := range sum.Files {
												fileItem := f
												included := pv.tdLayout.tdCommitExcluded == nil || !pv.tdLayout.tdCommitExcluded[fileItem.Path]
												row := ui.ButtonBase(c.Key("td-commit-file-"+blk.ID+"-"+strconv.Itoa(i))).
													FillWidth().Height(26).Padding(0, 8).Radius(6).Gap(7).AlignItems(ui.Center).
													Label(fileItem.Path).AccessSelected(included)
												if row.Hovered() {
													row.Background(surf.RowHover)
												}
												row.Children(func() {
													chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
													if included {
														chk.Background(p.Accent).Children(func() { checkIcon.standardView(c, p.AccentOnSolid) })
													} else {
														chk.Border(1, surf.PopoverBorder)
													}
													ui.Text(c, fileItem.Path).Font(a.monoFontFamily()).FontSize(11.5).TextColor(p.Text).
														SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
													if fileItem.Additions > 0 {
														ui.Text(c, "+"+formatGitStatCount(fileItem.Additions)).FontSize(10.5).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
													}
													if fileItem.Deletions > 0 {
														ui.Text(c, "-"+formatGitStatCount(fileItem.Deletions)).FontSize(10.5).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
													}
												})
												row.OnClick(func() {
													if pv.tdLayout.tdCommitExcluded == nil {
														pv.tdLayout.tdCommitExcluded = make(map[string]bool)
													}
													if pv.tdLayout.tdCommitExcluded[fileItem.Path] {
														delete(pv.tdLayout.tdCommitExcluded, fileItem.Path)
													} else {
														pv.tdLayout.tdCommitExcluded[fileItem.Path] = true
													}
												})
											}
										})
									})
							}
						})
					}

					// Commit message (optional — leave empty to auto-generate)
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Children(func() {
							ui.Text(c, tx.WorkspaceGitMessageLabel()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
							ui.Text(c, tx.TdCommitOptionalBadge()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
							ui.Box(c).Grow(1)
							genBtn := ui.ButtonBase(c.Key("ws-git-gen-"+blk.ID)).Height(22).Padding(0, 7).Radius(5).Gap(4).
								AlignItems(ui.Center).Label(tx.WorkspaceGitGenerateMessage()).Disabled(pv.wsGitB.wsGitMsgGenLoading || pv.wsGitB.wsGitBusy || totalFiles == 0)
							if genBtn.Hovered() {
								genBtn.Background(surf.RowHover)
							}
							genBtn.Children(func() {
								if pv.wsGitB.wsGitMsgGenLoading {
									renderPixelOrbitSpinner(c, 10, t.Dark, p, disableMotion)
								} else {
									agentSparkIcon.standardView(c, p.Accent)
								}
								ui.Text(c, tx.WorkspaceGitGenerateMessage()).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
							})
							genBtn.OnClick(func() {
								// Keep existing draft visible until async generation returns so a
								// failed or accidental click never erases the user's typed message.
								pv.wsGitB.wsGitMsgDirty = false
								a.requestWorkspaceCommitMessage(blk.ID, pv, sid, root)
							})
						})

						msgBox := ui.Box(c.Key("ws-git-msg-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(9)
						agentTrayFieldSurface(msgBox, t.Dark, p, tones, false, false)
						msgBox.Children(func() {
							in := ui.TextAreaBase(c.Key("ws-git-msg-in-"+blk.ID), &pv.wsGitB.wsGitMsg).
								FillWidth().MinWidth(0).Lines(3, 5).
								FontSize(12.5).TextColor(p.Text).
								Placeholder(tx.TdCommitLeaveEmptyAuto()).PlaceholderColor(tones.Tertiary).
								Label(tx.WorkspaceGitMessageLabel())
							if in.Focused() {
								msgBox.Border(1, surf.ComposerFocusEdge)
							}
							in.OnChange(func() {
								pv.wsGitB.wsGitMsgDirty = true
							})
						})
					})

					if mode == "create_pr" {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.WorkspaceGitPRTitleLabel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
							prTitleBox := ui.Row(c.Key("ws-pr-title-box-"+blk.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center)
							agentTrayFieldSurface(prTitleBox, t.Dark, p, tones, false, false)
							prTitleBox.Children(func() {
								in := ui.TextInputBase(c.Key("ws-pr-title-in-"+blk.ID), &pv.wsGitB.wsPRTitle).FillWidth().MinWidth(0).
									FontSize(12.5).TextColor(p.Text).Placeholder(tx.WorkspaceGitPRTitlePlaceholder()).
									PlaceholderColor(tones.Tertiary).Label(tx.WorkspaceGitPRTitleLabel())
								if in.Focused() {
									prTitleBox.Border(1, surf.ComposerFocusEdge)
								}
							})
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
								prBaseBox := ui.Row(c.Key("ws-pr-base-box-"+blk.ID)).Grow(1).MinWidth(0).Padding(6, 9).Radius(8).AlignItems(ui.Center)
								agentTrayFieldSurface(prBaseBox, t.Dark, p, tones, false, false)
								prBaseBox.Children(func() {
									ui.TextInputBase(c.Key("ws-pr-base-in-"+blk.ID), &pv.wsGitB.wsPRBase).FillWidth().MinWidth(0).
										FontSize(12).TextColor(p.Text).Placeholder(sum.DefaultBranch).PlaceholderColor(tones.Tertiary).
										Label(tx.WorkspaceGitPRBaseLabel())
								})
								draftBtn := ui.ButtonBase(c.Key("ws-pr-draft-"+blk.ID)).Height(26).Padding(0, 8).Radius(6).Gap(5).
									AlignItems(ui.Center).Shrink(0).Label(tx.WorkspaceGitPRDraft()).AccessSelected(pv.wsGitB.wsPRDraft)
								draftBtn.Children(func() {
									box := ui.Box(c).Size(14, 14).Radius(4).Center()
									if pv.wsGitB.wsPRDraft {
										box.Background(p.Accent).Children(func() { checkIcon.standardView(c, p.AccentOnSolid) })
									} else {
										box.Border(1, surf.PopoverBorder)
									}
									ui.Text(c, tx.WorkspaceGitPRDraft()).FontSize(12).TextColor(tones.Secondary).SingleLine()
								})
								draftBtn.OnClick(func() { pv.wsGitB.wsPRDraft = !pv.wsGitB.wsPRDraft })
							})
						})
					}

					if pv.wsGitB.wsGitErr != "" {
						ui.Row(c).FillWidth().Padding(6, 8).Radius(8).Gap(6).AlignItems(ui.Center).
							Background(p.DangerContainer.Alpha(0.75)).Children(func() {
							statusErrorIcon.standardView(c, p.Danger).Shrink(0)
							ui.Text(c, displayHomeText(pv.wsGitB.wsGitErr)).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
						})
					}

					canRun := !pv.wsGitB.wsGitBusy
					switch mode {
					case "commit":
						canRun = canRun && selCount > 0
					case "commit_push":
						canRun = canRun && (selCount > 0 || (totalFiles == 0 && (sum.Ahead > 0 || sum.Upstream == "")))
					case "create_pr":
						canRun = canRun && sum.HasGH
					}

					ui.Row(c).FillWidth().Justify(ui.End).Gap(8).AlignItems(ui.Center).Children(func() {
						cancelBtn := agentReqGhostButton(c, agentReqButtonOpts{
							Palette: p, Surface: surf,
							Key: "ws-git-cancel-" + blk.ID, Label: tx.AgentReqCancel(),
							Disabled: pv.wsGitB.wsGitBusy, DisableMotion: disableMotion,
							OnClick: func() {
								pv.wsGitB.wsGitErr = ""
								pv.tdLayout.tdCommitDialogOpen = false
							},
						})
						cancelBtn.Children(func() {
							ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						})

						if onDefaultBranch && (mode == "commit" || mode == "commit_push") && selCount > 0 {
							newBrBtn := agentReqGhostButton(c, agentReqButtonOpts{
								Palette: p, Surface: surf,
								Key: "td-commit-new-branch-" + blk.ID, Label: tx.TdCommitOnNewBranch(),
								Disabled: !canRun, DisableMotion: disableMotion,
								OnClick: func() {
									runCommitAction(true)
								},
							})
							newBrBtn.Background(surf.SegmentTrackBg).Padding(0, 10).Children(func() {
								ui.Text(c, tx.TdCommitOnNewBranch()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
							})
						}

						submitLbl := a.gitActionLabel(tx, mode)
						if pv.wsGitB.wsGitBusy {
							submitLbl = tx.WorkspaceGitRunning()
						}
						submitBtn := agentReqActionButton(c, agentReqButtonOpts{
							Palette: p, Tones: tones, Surface: surf,
							Key: "ws-git-submit-" + blk.ID, Label: submitLbl,
							Primary: true, Disabled: !canRun, DisableMotion: disableMotion,
							OnClick: func() {
								runCommitAction(false)
							},
						})
						submitBtn.Children(func() {
							if pv.wsGitB.wsGitBusy {
								renderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
							}
							ui.Text(c, submitLbl).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
						})
					})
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
