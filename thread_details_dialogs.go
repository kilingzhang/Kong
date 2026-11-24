package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/egoist/mygo"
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

// cachedLocalDevServers inspects listening TCP ports whose working directory is
// inside the active project workspace on demand when ThreadDetailsPanel or Browser
// surface is visible. Zero background timers or subprocesses run when hidden or idle.
func (a *app) cachedLocalDevServers(chatBlk *UIBlock) []localDevServerEntry {
	if a == nil || chatBlk == nil || !a.runtimeReady || !a.isDesktopPlatform() {
		return nil
	}
	sid, root, _, _ := a.agentBlockEffectiveServerAndRoot(chatBlk)
	cleanRoot := strings.TrimSpace(root)
	if a.shouldUseRemoteFS(sid) || cleanRoot == "" {
		return nil
	}

	if a.localServersCache.rootKey == cleanRoot && !a.localServersCache.checkedAt.IsZero() && time.Since(a.localServersCache.checkedAt) < 8*time.Second {
		return a.localServersCache.servers
	}
	if a.localServersCache.loading {
		return a.localServersCache.servers
	}

	a.localServersCache.loading = true
	a.localServersCache.rootKey = cleanRoot
	go func() {
		found := discoverListeningWorkspacePorts(cleanRoot)
		mygo.RunOnMain(func() {
			a.localServersCache.loading = false
			a.localServersCache.checkedAt = time.Now()
			prevChanged := len(a.localServersCache.servers) != len(found)
			if !prevChanged {
				for i := range found {
					if a.localServersCache.servers[i] != found[i] {
						prevChanged = true
						break
					}
				}
			}
			a.localServersCache.servers = found
			if prevChanged {
				a.invalidateAllWindows()
			}
		})
	}()
	return a.localServersCache.servers
}

func discoverListeningWorkspacePorts(workspaceRoot string) []localDevServerEntry {
	if runtime.GOOS == "windows" {
		return nil
	}
	lsofBin, err := exec.LookPath("lsof")
	if err != nil || workspaceRoot == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Step 1: single batched pass of listening TCP sockets on this machine.
	var listenOut bytes.Buffer
	cmd := exec.CommandContext(ctx, lsofBin, "-Pan", "-iTCP", "-sTCP:LISTEN", "-Fpcn")
	cmd.Stdout = &listenOut
	_ = cmd.Run()

	type rawListener struct {
		pid  int
		comm string
		port int
	}
	var listeners []rawListener
	pidSet := make(map[int]bool)
	selfPID := os.Getpid()
	curPID := 0
	curComm := ""
	for _, line := range strings.Split(listenOut.String(), "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			curPID, _ = strconv.Atoi(line[1:])
			curComm = ""
		case 'c':
			curComm = line[1:]
		case 'n':
			if curPID <= 1 || curPID == selfPID || strings.EqualFold(curComm, "Kong") {
				continue
			}
			idx := strings.LastIndexByte(line, ':')
			if idx < 0 {
				continue
			}
			port, pErr := strconv.Atoi(line[idx+1:])
			if pErr != nil || port < 1024 || port > 65535 {
				continue
			}
			pidSet[curPID] = true
			listeners = append(listeners, rawListener{pid: curPID, comm: curComm, port: port})
		}
	}
	if len(listeners) == 0 {
		return nil
	}

	// Step 2: single batched cwd lookup for candidate listener PIDs.
	var pidArg strings.Builder
	first := true
	for pid := range pidSet {
		if !first {
			pidArg.WriteByte(',')
		}
		first = false
		pidArg.WriteString(strconv.Itoa(pid))
	}
	var cwdOut bytes.Buffer
	cwdCmd := exec.CommandContext(ctx, lsofBin, "-Pan", "-a", "-d", "cwd", "-p", pidArg.String(), "-Fn")
	cwdCmd.Stdout = &cwdOut
	_ = cwdCmd.Run()

	inWorkspace := make(map[int]bool)
	cleanRoot := strings.TrimRight(workspaceRoot, "/")
	curPID = 0
	for _, line := range strings.Split(cwdOut.String(), "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			curPID, _ = strconv.Atoi(line[1:])
		case 'n':
			dir := strings.TrimRight(line[1:], "/")
			if curPID > 0 && (dir == cleanRoot || strings.HasPrefix(dir, cleanRoot+"/")) {
				inWorkspace[curPID] = true
			}
		}
	}

	seenPorts := make(map[int]bool)
	var entries []localDevServerEntry
	for _, l := range listeners {
		if !inWorkspace[l.pid] || seenPorts[l.port] {
			continue
		}
		seenPorts[l.port] = true
		entries = append(entries, localDevServerEntry{
			PID:     l.pid,
			Port:    l.port,
			Command: path.Base(l.comm),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Port < entries[j].Port
	})
	return entries
}

func stopLocalDevServerProcess(pid int) {
	if pid <= 1 {
		return
	}
	if proc, err := os.FindProcess(pid); err == nil && proc != nil {
		if runtime.GOOS == "windows" {
			_ = proc.Kill()
			return
		}
		_ = proc.Signal(syscall.SIGTERM)
	}
}

func (a *app) openThreadDetailsScriptModal(pv *agentPaneView, editScript *agentsvc.ProjectScript) {
	if pv == nil {
		return
	}
	pv.closeAllTDMenus()
	pv.workspacePopoverOpen = false
	pv.wsScriptErr = ""
	pv.tdScriptDeleteConfirm = false
	if editScript != nil {
		pv.wsScriptEditID = editScript.ID
		pv.wsScriptName = editScript.Name
		pv.wsScriptCmd = editScript.Command
		pv.tdScriptIcon = agentsvc.NormalizeProjectScriptIcon(editScript.Icon)
		pv.tdScriptRunOnWorktreeCreate = editScript.RunOnWorktreeCreate
		pv.tdScriptAsync = editScript.Async
	} else {
		pv.wsScriptEditID = ""
		pv.wsScriptName = ""
		pv.wsScriptCmd = ""
		pv.tdScriptIcon = "play"
		pv.tdScriptRunOnWorktreeCreate = false
		pv.tdScriptAsync = false
	}
	pv.tdScriptModalOpen = true
	a.invalidateAllWindows()
}

func (a *app) openThreadDetailsCommitModal(blockID string, pv *agentPaneView, mode string, sid, root string, sum kongd.FSGitSummaryOutput) {
	if pv == nil {
		return
	}
	pv.closeAllTDMenus()
	pv.workspacePopoverOpen = false
	pv.wsGitActionMode = normalizeDefaultGitAction(mode)
	pv.tdCommitEditFiles = false
	pv.tdCommitExcluded = nil
	a.prepareWorkspaceGitActionForm(blockID, pv, sid, root, sum)
	pv.tdCommitDialogOpen = true
	a.invalidateAllWindows()
}

func (a *app) renderThreadDetailsModals(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sid, root string, proj agentsvc.Project, hasProj bool, sum kongd.FSGitSummaryOutput,
) {
	if pv == nil {
		return
	}
	if pv.tdScriptModalOpen && hasProj {
		a.renderThreadDetailsScriptModal(c, t, p, tones, surf, tx, blk, pv, proj)
	}
	if pv.tdCommitDialogOpen {
		a.renderThreadDetailsCommitModal(c, t, p, tones, surf, tx, blk, pv, sid, root, sum)
	}
}

func (a *app) renderThreadDetailsScriptModal(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, proj agentsvc.Project,
) {
	disableMotion := a.agentMotionDisabled(c)
	isEdit := pv.wsScriptEditID != ""
	title := tx.WorkspaceAddProjectScript()
	if isEdit {
		title = tx.WorkspaceEditScript()
	}

	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		if !pv.wsScriptBusy {
			pv.tdScriptModalOpen = false
			pv.tdScriptDeleteConfirm = false
			pv.wsScriptErr = ""
		}
	})

	saveScript := func() {
		if pv.wsScriptBusy {
			return
		}
		name := strings.TrimSpace(pv.wsScriptName)
		cmd := strings.TrimSpace(pv.wsScriptCmd)
		if name == "" || cmd == "" {
			pv.wsScriptErr = tx.WorkspaceScriptValidationErr()
			return
		}
		icon := agentsvc.NormalizeProjectScriptIcon(pv.tdScriptIcon)
		next := append([]agentsvc.ProjectScript(nil), proj.Scripts...)
		if isEdit {
			replaced := false
			for i := range next {
				if next[i].ID == pv.wsScriptEditID {
					next[i].Name = name
					next[i].Command = cmd
					next[i].Icon = icon
					next[i].RunOnWorktreeCreate = pv.tdScriptRunOnWorktreeCreate
					next[i].Async = pv.tdScriptRunOnWorktreeCreate && pv.tdScriptAsync
					replaced = true
					break
				}
			}
			if !replaced {
				next = append(next, agentsvc.ProjectScript{
					ID:                  pv.wsScriptEditID,
					Name:                name,
					Command:             cmd,
					Icon:                icon,
					RunOnWorktreeCreate: pv.tdScriptRunOnWorktreeCreate,
					Async:               pv.tdScriptRunOnWorktreeCreate && pv.tdScriptAsync,
				})
			}
		} else {
			next = append(next, agentsvc.ProjectScript{
				Name:                name,
				Command:             cmd,
				Icon:                icon,
				RunOnWorktreeCreate: pv.tdScriptRunOnWorktreeCreate,
				Async:               pv.tdScriptRunOnWorktreeCreate && pv.tdScriptAsync,
			})
		}
		pv.wsScriptBusy = true
		pv.wsScriptErr = ""
		a.agentSetProjectScripts(proj.ID, next, func(err error) {
			cur := a.agent.panes[blk.ID]
			if cur == nil {
				return
			}
			cur.wsScriptBusy = false
			if err != nil {
				cur.wsScriptErr = err.Error()
			} else {
				cur.wsScriptErr = ""
				cur.tdScriptModalOpen = false
				cur.tdScriptDeleteConfirm = false
			}
			a.invalidateAllWindows()
		})
	}

	ui.DialogBase(c.Key("td-script-modal-bg-"+blk.ID), &pv.tdScriptModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(0.36)
		backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 388)
		panel.Column().Gap(12).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().Label(title)
		a.styleAdaptiveDialogPanel(c, panel, sheet, surf.PopoverBorder, 16, 18, 18, 18)
		dismissScript := func() {
			if !pv.wsScriptBusy {
				pv.tdScriptModalOpen = false
				pv.tdScriptDeleteConfirm = false
				pv.wsScriptErr = ""
			}
		}
		if a.bindAdaptiveSheetGesture(c, "td-script-modal-"+blk.ID, sheet, &pv.tdScriptModalOpen, dismissScript, backdrop, panel, scrimAlpha, surf.PopoverBorder) {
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
							if !pv.wsScriptBusy {
								pv.tdScriptModalOpen = false
								pv.tdScriptDeleteConfirm = false
								pv.wsScriptErr = ""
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
						curIcon := agentsvc.NormalizeProjectScriptIcon(pv.tdScriptIcon)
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
									pv.tdScriptIcon = choice.id
								})
							}
						})
					})

					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.WorkspaceScriptNameLabel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
						nameBox := ui.Row(c.Key("ws-script-name-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(8).AlignItems(ui.Center)
						agentTrayFieldSurface(nameBox, t.Dark, p, tones, false, false)
						nameBox.Children(func() {
							in := ui.TextInputBase(c.Key("ws-script-name-in-"+blk.ID), &pv.wsScriptName).FillWidth().MinWidth(0).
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
							in := ui.TextInputBase(c.Key("ws-script-cmd-in-"+blk.ID), &pv.wsScriptCmd).FillWidth().MinWidth(0).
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
						renderToggleRow("ws-script-wt-create-"+blk.ID, tx.WtScriptRunOnCreate(), pv.tdScriptRunOnWorktreeCreate, func() {
							pv.tdScriptRunOnWorktreeCreate = !pv.tdScriptRunOnWorktreeCreate
							if !pv.tdScriptRunOnWorktreeCreate {
								pv.tdScriptAsync = false
							}
						})
						if pv.tdScriptRunOnWorktreeCreate {
							renderToggleRow("ws-script-wt-async-"+blk.ID, tx.WtScriptRunAsync(), pv.tdScriptAsync, func() {
								pv.tdScriptAsync = !pv.tdScriptAsync
							})
						}
					})

					if pv.wsScriptErr != "" {
						ui.Row(c).FillWidth().Padding(6, 8).Radius(8).Gap(6).AlignItems(ui.Center).
							Background(p.DangerContainer.Alpha(0.75)).Children(func() {
							statusErrorIcon.standardView(c, p.Danger).Shrink(0)
							ui.Text(c, displayHomeText(pv.wsScriptErr)).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
						})
					}

					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						if isEdit {
							delLbl := tx.WorkspaceDeleteScript()
							if pv.tdScriptDeleteConfirm {
								delLbl = tx.TdScriptDeleteConfirm(pv.wsScriptName)
							}
							delBtn := agentReqActionButton(c, p, tones, surf, "ws-script-del-"+blk.ID, delLbl, false, true, pv.wsScriptBusy, disableMotion, func() {
								if pv.wsScriptBusy {
									return
								}
								if !pv.tdScriptDeleteConfirm {
									pv.tdScriptDeleteConfirm = true
									return
								}
								next := make([]agentsvc.ProjectScript, 0, len(proj.Scripts))
								for _, sc := range proj.Scripts {
									if sc.ID != pv.wsScriptEditID {
										next = append(next, sc)
									}
								}
								pv.wsScriptBusy = true
								pv.wsScriptErr = ""
								a.agentSetProjectScripts(proj.ID, next, func(err error) {
									cur := a.agent.panes[blk.ID]
									if cur == nil {
										return
									}
									cur.wsScriptBusy = false
									if err != nil {
										cur.wsScriptErr = err.Error()
									} else {
										cur.tdScriptModalOpen = false
										cur.tdScriptDeleteConfirm = false
									}
									a.invalidateAllWindows()
								})
							})
							delBtn.Children(func() {
								wsTrashIcon.standardView(c, p.Danger)
								if pv.tdScriptDeleteConfirm {
									ui.Text(c, delLbl).FontSize(11.5).FontWeight(500).TextColor(p.Danger).SingleLine().MaxWidth(150).Ellipsis("…")
								}
							})
						}
						ui.Box(c).Grow(1)
						cancelBtn := agentReqGhostButton(c, p, surf, "ws-script-cancel-"+blk.ID, tx.AgentReqCancel(), pv.wsScriptBusy, disableMotion, func() {
							pv.wsScriptErr = ""
							pv.tdScriptModalOpen = false
							pv.tdScriptDeleteConfirm = false
						})
						cancelBtn.Children(func() {
							ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						})
						canSave := strings.TrimSpace(pv.wsScriptName) != "" && strings.TrimSpace(pv.wsScriptCmd) != "" && !pv.wsScriptBusy
						saveLbl := tx.ServerRelaySave()
						if isEdit {
							saveLbl = tx.TdScriptSave()
						}
						saveBtn := agentReqActionButton(c, p, tones, surf, "ws-script-save-"+blk.ID, saveLbl, true, false, !canSave, disableMotion, saveScript)
						saveBtn.Children(func() {
							if pv.wsScriptBusy {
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
	mode := normalizeDefaultGitAction(pv.wsGitActionMode)
	if mode == "" {
		mode = "commit_push"
	}

	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		if !pv.wsGitBusy {
			pv.tdCommitDialogOpen = false
			pv.wsGitErr = ""
		}
	})

	var selectedFiles []string
	for _, f := range sum.Files {
		if pv.tdCommitExcluded == nil || !pv.tdCommitExcluded[f.Path] {
			selectedFiles = append(selectedFiles, f.Path)
		}
	}
	totalFiles := len(sum.Files)
	selCount := len(selectedFiles)
	onDefaultBranch := sum.Branch != "" && sum.DefaultBranch != "" && sum.Branch == sum.DefaultBranch

	runCommitAction := func(featureBranch bool) {
		if pv.wsGitBusy {
			return
		}
		pv.wsGitBusy = true
		pv.wsGitErr = ""
		in := kongd.FSGitActionInput{
			Path:          root,
			Action:        mode,
			Message:       strings.TrimSpace(pv.wsGitMsg),
			PRTitle:       strings.TrimSpace(pv.wsPRTitle),
			PRBase:        strings.TrimSpace(pv.wsPRBase),
			PRDraft:       pv.wsPRDraft,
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
			cur.wsGitBusy = false
			if err != nil {
				cur.wsGitErr = err.Error()
			} else {
				cur.wsGitErr = ""
				cur.wsGitMsg = ""
				cur.wsGitMsgDirty = false
				cur.wsPRTitle = ""
				cur.tdCommitExcluded = nil
				cur.tdCommitEditFiles = false
				cur.tdCommitDialogOpen = false
				cur.workspacePopoverOpen = false
				a.toastGitActionSuccess(out, a.msg())
			}
			a.invalidateAllWindows()
		})
	}

	ui.DialogBase(c.Key("td-commit-modal-bg-"+blk.ID), &pv.tdCommitDialogOpen, func(backdrop, panel ui.Element) {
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
			if !pv.wsGitBusy {
				pv.tdCommitDialogOpen = false
				pv.wsGitErr = ""
			}
		}
		if a.bindAdaptiveSheetGesture(c, "td-commit-modal-"+blk.ID, sheet, &pv.tdCommitDialogOpen, dismissCommit, backdrop, panel, scrimAlpha, surf.PopoverBorder) {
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
								if !pv.wsGitBusy {
									pv.tdCommitDialogOpen = false
									pv.wsGitErr = ""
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
								if !pv.tdCommitEditFiles && selCount == totalFiles {
									ui.Text(c, "· "+tx.TdCommitAllFilesIncluded()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
								}
								ui.Box(c).Grow(1)
								if pv.tdCommitEditFiles {
									allBtn := ui.ButtonBase(c.Key("td-commit-selall-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().
										Label(tx.TdCommitSelectAll())
									if allBtn.Hovered() {
										allBtn.Background(surf.RowHover)
									}
									allBtn.Children(func() {
										ui.Text(c, tx.TdCommitSelectAll()).FontSize(11).TextColor(p.Accent).SingleLine()
									})
									allBtn.OnClick(func() { pv.tdCommitExcluded = nil })

									clrBtn := ui.ButtonBase(c.Key("td-commit-clr-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().
										Label(tx.TdCommitClearSelection())
									if clrBtn.Hovered() {
										clrBtn.Background(surf.RowHover)
									}
									clrBtn.Children(func() {
										ui.Text(c, tx.TdCommitClearSelection()).FontSize(11).TextColor(tones.Secondary).SingleLine()
									})
									clrBtn.OnClick(func() {
										pv.tdCommitExcluded = make(map[string]bool, totalFiles)
										for _, f := range sum.Files {
											pv.tdCommitExcluded[f.Path] = true
										}
									})
								}
								editLbl := tx.TdCommitEditFiles()
								if pv.tdCommitEditFiles {
									editLbl = tx.TdCommitDoneFiles()
								}
								editBtn := ui.ButtonBase(c.Key("td-commit-edit-files-"+blk.ID)).Height(22).Padding(0, 8).Radius(5).Center().
									Label(editLbl).Background(surf.SegmentTrackBg)
								editBtn.Children(func() {
									ui.Text(c, editLbl).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
								})
								editBtn.OnClick(func() {
									pv.tdCommitEditFiles = !pv.tdCommitEditFiles
								})
							})

							if pv.tdCommitEditFiles {
								ui.Scroll(c.Key("td-commit-files-list-"+blk.ID)).FillWidth().MaxHeight(156).
									TrackScroll(&pv.tdCommitFilesScroll).ScrollbarAxes(false, true).
									Radius(8).Background(surf.SegmentTrackBg.Alpha(0.55)).Border(0.5, surf.PopoverBorder.Alpha(0.65)).
									Children(func() {
										ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
											for i, f := range sum.Files {
												fileItem := f
												included := pv.tdCommitExcluded == nil || !pv.tdCommitExcluded[fileItem.Path]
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
													if pv.tdCommitExcluded == nil {
														pv.tdCommitExcluded = make(map[string]bool)
													}
													if pv.tdCommitExcluded[fileItem.Path] {
														delete(pv.tdCommitExcluded, fileItem.Path)
													} else {
														pv.tdCommitExcluded[fileItem.Path] = true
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
								AlignItems(ui.Center).Label(tx.WorkspaceGitGenerateMessage()).Disabled(pv.wsGitMsgGenLoading || pv.wsGitBusy || totalFiles == 0)
							if genBtn.Hovered() {
								genBtn.Background(surf.RowHover)
							}
							genBtn.Children(func() {
								if pv.wsGitMsgGenLoading {
									renderPixelOrbitSpinner(c, 10, t.Dark, p, disableMotion)
								} else {
									agentSparkIcon.standardView(c, p.Accent)
								}
								ui.Text(c, tx.WorkspaceGitGenerateMessage()).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
							})
							genBtn.OnClick(func() {
								// Keep existing draft visible until async generation returns so a
								// failed or accidental click never erases the user's typed message.
								pv.wsGitMsgDirty = false
								a.requestWorkspaceCommitMessage(blk.ID, pv, sid, root)
							})
						})

						msgBox := ui.Box(c.Key("ws-git-msg-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(9)
						agentTrayFieldSurface(msgBox, t.Dark, p, tones, false, false)
						msgBox.Children(func() {
							in := ui.TextAreaBase(c.Key("ws-git-msg-in-"+blk.ID), &pv.wsGitMsg).
								FillWidth().MinWidth(0).Lines(3, 5).
								FontSize(12.5).TextColor(p.Text).
								Placeholder(tx.TdCommitLeaveEmptyAuto()).PlaceholderColor(tones.Tertiary).
								Label(tx.WorkspaceGitMessageLabel())
							if in.Focused() {
								msgBox.Border(1, surf.ComposerFocusEdge)
							}
							in.OnChange(func() {
								pv.wsGitMsgDirty = true
							})
						})
					})

					if mode == "create_pr" {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.WorkspaceGitPRTitleLabel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
							prTitleBox := ui.Row(c.Key("ws-pr-title-box-"+blk.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center)
							agentTrayFieldSurface(prTitleBox, t.Dark, p, tones, false, false)
							prTitleBox.Children(func() {
								in := ui.TextInputBase(c.Key("ws-pr-title-in-"+blk.ID), &pv.wsPRTitle).FillWidth().MinWidth(0).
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
									ui.TextInputBase(c.Key("ws-pr-base-in-"+blk.ID), &pv.wsPRBase).FillWidth().MinWidth(0).
										FontSize(12).TextColor(p.Text).Placeholder(sum.DefaultBranch).PlaceholderColor(tones.Tertiary).
										Label(tx.WorkspaceGitPRBaseLabel())
								})
								draftBtn := ui.ButtonBase(c.Key("ws-pr-draft-"+blk.ID)).Height(26).Padding(0, 8).Radius(6).Gap(5).
									AlignItems(ui.Center).Shrink(0).Label(tx.WorkspaceGitPRDraft()).AccessSelected(pv.wsPRDraft)
								draftBtn.Children(func() {
									box := ui.Box(c).Size(14, 14).Radius(4).Center()
									if pv.wsPRDraft {
										box.Background(p.Accent).Children(func() { checkIcon.standardView(c, p.AccentOnSolid) })
									} else {
										box.Border(1, surf.PopoverBorder)
									}
									ui.Text(c, tx.WorkspaceGitPRDraft()).FontSize(12).TextColor(tones.Secondary).SingleLine()
								})
								draftBtn.OnClick(func() { pv.wsPRDraft = !pv.wsPRDraft })
							})
						})
					}

					if pv.wsGitErr != "" {
						ui.Row(c).FillWidth().Padding(6, 8).Radius(8).Gap(6).AlignItems(ui.Center).
							Background(p.DangerContainer.Alpha(0.75)).Children(func() {
							statusErrorIcon.standardView(c, p.Danger).Shrink(0)
							ui.Text(c, displayHomeText(pv.wsGitErr)).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
						})
					}

					canRun := !pv.wsGitBusy
					switch mode {
					case "commit":
						canRun = canRun && selCount > 0
					case "commit_push":
						canRun = canRun && (selCount > 0 || (totalFiles == 0 && (sum.Ahead > 0 || sum.Upstream == "")))
					case "create_pr":
						canRun = canRun && sum.HasGH
					}

					ui.Row(c).FillWidth().Justify(ui.End).Gap(8).AlignItems(ui.Center).Children(func() {
						cancelBtn := agentReqGhostButton(c, p, surf, "ws-git-cancel-"+blk.ID, tx.AgentReqCancel(), pv.wsGitBusy, disableMotion, func() {
							pv.wsGitErr = ""
							pv.tdCommitDialogOpen = false
						})
						cancelBtn.Children(func() {
							ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						})

						if onDefaultBranch && (mode == "commit" || mode == "commit_push") && selCount > 0 {
							newBrBtn := agentReqGhostButton(c, p, surf, "td-commit-new-branch-"+blk.ID, tx.TdCommitOnNewBranch(), !canRun, disableMotion, func() {
								runCommitAction(true)
							})
							newBrBtn.Background(surf.SegmentTrackBg).Padding(0, 10).Children(func() {
								ui.Text(c, tx.TdCommitOnNewBranch()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
							})
						}

						submitLbl := a.gitActionLabel(tx, mode)
						if pv.wsGitBusy {
							submitLbl = tx.WorkspaceGitRunning()
						}
						submitBtn := agentReqActionButton(c, p, tones, surf, "ws-git-submit-"+blk.ID, submitLbl, true, false, !canRun, disableMotion, func() {
							runCommitAction(false)
						})
						submitBtn.Children(func() {
							if pv.wsGitBusy {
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
