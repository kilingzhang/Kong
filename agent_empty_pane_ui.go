package main

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"math"
	"runtime"
	"strconv"
	"strings"
)

func (a *app) renderAgentTurnMinimap(c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages, blockID string, pv *agentPaneView, colMaxW float32, lane chatCanvasLane) {
	if pv == nil || a.useTouchUI(c) {
		return
	}
	n := len(pv.turnMinimapY)
	if n < 2 {
		return
	}
	viewW := pv.mdLayout.chatViewportBounds.W
	if viewW <= 0 || viewW < colMaxW+44 {
		return
	}
	gutterLeft := max(float32(10), (viewW-colMaxW)*0.25-6)
	if lane.InsetEnd > 0 {
		if lane.Left < 28 {
			return
		}
		gutterLeft = max(float32(10), lane.Left*0.5-6)
	}
	viewH := pv.mdLayout.chatViewportBounds.H
	if viewH <= 0 {
		viewH = 720
	}

	probeY := pv.scroll.Y + viewH*0.26
	activeIdx := 0
	for i, ty := range pv.turnMinimapY {
		if ty <= probeY+8 {
			activeIdx = i
		} else {
			break
		}
	}
	if pv.creating.pinnedBottom || (pv.scroll.MaxY > 0 && pv.scroll.Y >= pv.scroll.MaxY-2) {
		activeIdx = n - 1
	}

	// Sample evenly if there are many turns so the left-edge dot rail stays calm.
	const maxDots = 20
	var idxBuf [maxDots]int
	indices := idxBuf[:0]
	if n <= maxDots {
		for i := 0; i < n; i++ {
			indices = append(indices, i)
		}
	} else {
		for k := 0; k < maxDots; k++ {
			idx := int(math.Round(float64(k) * float64(n-1) / float64(maxDots-1)))
			if len(indices) == 0 || indices[len(indices)-1] != idx {
				indices = append(indices, idx)
			}
		}
	}

	disableMotion := a.agentMotionDisabled(c)
	glideAnim := a.agentScrollGlideAnim()
	ui.Column(c.Key("turn-minimap-"+blockID)).
		Absolute().Left(gutterLeft).TopPercent(48).TranslatePercent(0, -50).ZIndex(6).
		Gap(3).AlignItems(ui.Center).Children(func() {
		for slot, idx := range indices {
			isActive := idx == activeIdx
			if n > maxDots && !isActive && slot < len(indices)-1 {
				isActive = activeIdx >= idx && activeIdx < indices[slot+1]
			}
			tip := ""
			if idx < len(pv.turnMinimapLabels) {
				tip = pv.turnMinimapLabels[idx]
			}
			if tip == "" {
				tip = tx.AgentTurnJumpTooltip(idx + 1)
			}
			dotBtn := ui.ButtonBase(c.Key("turn-dot-"+blockID+"-"+strconv.Itoa(idx))).
				Size(12, 8).Center().Radius(4).Label(tip).Tooltip(tip)
			dotCol := p.Text.Alpha(0.26)
			dotSize := float32(3.8)
			if isActive {
				dotCol = p.Text.Alpha(0.86)
				dotSize = 4.5
			} else if dotBtn.Hovered() || dotBtn.Pressed() {
				dotCol = p.Text.Alpha(0.56)
				dotSize = 4.5
			}
			dotBtn.Children(func() {
				ui.Box(c).Size(dotSize, dotSize).Radius(dotSize / 2).Background(dotCol)
			})
			targetY := max(float32(0), pv.turnMinimapY[idx]-18)
			dotBtn.OnClick(func() {
				pv.creating.pinnedBottom = false
				pv.scrollAnchor.holdScrollFrames = 0
				if disableMotion {
					pv.scroll.Y = targetY
				} else {
					pv.scroll.ScrollTo(0, targetY, glideAnim)
				}
			})
		}
	})
}

func (a *app) renderAgentNewSessionPane(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, m UIMetrics, tx locales.Messages, blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, sess agentsvc.Session, hasSession bool, paneW float32) {
	if !hasSession {
		a.ensurePaneComposerDraftRestored(blk, pv, proj.ID)
		a.syncDraftComposerSelection(blk, pv, proj.ID)
	} else if strings.TrimSpace(sess.UserSelection.Model) == "" && strings.TrimSpace(sess.UserSelection.Effort) == "" &&
		agentsvc.NormalizeRuntimeMode(sess.RuntimeMode) != agentsvc.RuntimeModeReadOnly {
		// An untouched empty session shows the same New Session surface as a
		// draft, so it can use the project's remembered model and effort.
		a.syncEmptySessionComposerSelection(blk, pv, proj.ID)
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	paneSID := a.blockWorkspaceServerID(blk)
	if proj.ID != "" && (blk == nil || blk.SessionID == "" || paneSID == localServerID) {
		paneSID, _ = splitServerEntityID(proj.ID)
	}
	effModel := pv.pickerUI.modelOverride
	if effModel == "" && hasSession && effEngine == sess.EffectiveEngine() {
		effModel = sess.UserSelection.Model
	}
	effEffort := pv.pickerUI.effortOverride
	if effEffort == "" && hasSession && effEngine == sess.EffectiveEngine() {
		effEffort = sess.UserSelection.Effort
	}
	shownEffort := effEffort
	if shownEffort == "" {
		shownEffort = a.defaultEffortForEngineModel(paneSID, effEngine, effModel)
	}
	effSandbox := pv.pickerUI.sandboxOverride
	if effSandbox == "" {
		if hasSession && sess.RuntimeMode != "" {
			effSandbox = agentsvc.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			effSandbox = agentsvc.RuntimeModeFullAccess
		}
	}

	submitPrompt := func(raw string) {
		if (strings.TrimSpace(raw) == "" && !agentHasSendableContent(pv)) || pv.creating.creatingSession {
			return
		}
		if !a.agentMotionDisabled(c) {
			pv.cosmos.TriggerSubmitPulse(c.Now())
		}
		a.agentSubmitOrSteer(blk.ID, agentPrepareSubmitText(pv, raw))
	}

	disableMotion := a.agentMotionDisabled(c)
	surfaceHidden := a.isMainSurfaceHidden(c)
	darkTheme := t.Dark
	heroLane := a.resolveAgentChatLane(c, blk, pv, paneW, 20, a.agentNewSessionMaxWidth(paneW))
	col := ui.Column(c.Key("new-sess-col-"+blk.ID)).Fill().Clip().Padding(16, 20+heroLane.InsetEnd, 20, 20+heroLane.InsetStart).AlignItems(ui.Center).MinWidth(0)
	if !disableMotion && !surfaceHidden {
		px, py, over := col.PointerPosition()
		pv.cosmos.RecordPointer(c.Now(), px, py, over)
		col.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				pv.cosmos.SummonStarfuryClick(ev.Time, a.agent.cosmosSeedOverride, ev.X, ev.Y)
			}
			return false
		})
	}
	col.Draw(func(pt *ui.Painter, box ui.Rect) {
		a.drawAgentNewSessionCosmos(pt, box, darkTheme, p, pv, disableMotion || surfaceHidden)
	}).Children(func() {
		// Golden-section vertical focal composition (38.2% top / 61.8% bottom).
		ui.Box(c).Grow(goldenMinor).MinHeight(4)

		ui.Column(c.Key("new-sess-center-" + blk.ID)).FillWidth().MaxWidth(a.agentNewSessionMaxWidth(paneW)).MinWidth(0).Gap(13).AlignItems(ui.Center).
			HandleInput(func(ui.InputEvent) bool { return false }).Children(func() {
			a.renderRuntimeSetupBanners(c, p, tones, tx, blk, effEngine, paneSID)

			// Hero Title
			ui.Column(c.Key("new-sess-hero-" + blk.ID)).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				greeting := tx.AgentEmptySessionReady()
				ui.Row(c.Key("new-sess-title-" + blk.ID)).Wrap().Justify(ui.Center).AlignItems(ui.Center).
					Role(ui.RoleHeading).Level(1).Label(greeting).Children(func() {
					ui.Text(c, greeting).FontSize(26).FontWeight(500).TextColor(p.Text).TextAlign(ui.Center)
				})
			})

			if paneSID == localServerID {
				if a.serverConnectionLost() {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				}
			} else if conn, ok := a.remoteConnSnapshot(paneSID); !ok || !conn.connected {
				if conn.connecting {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				} else {
					a.renderAgentNoticeBanner(c, p, "warning", tx.RemoteHostNotConnected(a.serverLabel(paneSID)))
				}
			}

			// Composer Card + Bottom Context Metadata Strip (unified with active chat)
			a.renderComposerTranslationErrorBar(c, p, tones, tx, blk, pv)
			a.renderAgentUnifiedComposer(c, agentUnifiedComposerArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, proj: proj, hasProj: true, effModel: effModel, shownEffort: shownEffort, effSandbox: effSandbox, isDraft: true, onSubmit: submitPrompt})
		})

		bottomSpacerMinH := float32(8)
		orbBottom := float32(22)
		if a.viewport.DockedComposer && a.viewport.IsCompact() {
			orbBottom = 12
		}
		if a.translationSideOrbVisible(blk, pv) && !(a.viewport.IsShort() && a.viewport.KeyboardOpen) {
			bottomSpacerMinH = max(bottomSpacerMinH, orbBottom+translationSideOrbSize(c)+12-20)
		}
		ui.Box(c).Grow(goldenInv).MinHeight(bottomSpacerMinH)
		a.renderTranslationSideOrb(c, t, p, tones, tx, blk, pv, effEngine, orbBottom)
	})
}

func (a *app) composerMetaControlHeight(c *ui.Context) float32 {
	if a.viewport.DockedComposer && a.viewport.IsCompact() && a.viewport.KeyboardOpen {
		return 34
	}
	return workspaceControlSize(c, 26)
}

type agentBottomSheetOpenKey struct {
	tag string
	ptr *string
}

func (a *app) agentBottomProjectSelect(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, selected *string, proj agentsvc.Project) ui.Element {
	projSID, _ := splitServerEntityID(proj.ID)
	canRevealProj := proj.ID != "" && !proj.IsCreation() && a.canOpenInLocalHostShell(projSID)
	projDisplay := a.projectDisplayName(tx, proj)
	projLabel := projDisplay
	if a.hasRemoteHosts() && proj.ID != "" && !proj.IsCreation() {
		projLabel = a.serverLabel(projSID) + " · " + projDisplay
	}
	shownText := projLabel
	maxLabelW := float32(210)
	metaPadX := float32(4)
	metaGap := float32(3)
	if a.viewport.DockedComposer && a.viewport.IsCompact() {
		shownText = projDisplay
		maxLabelW = 92
		metaPadX = 4
		metaGap = 3
	}

	if isPhoneWorkspace(c) {
		surf := a.agentSurfaces(t, p)
		disableMotion := a.agentMotionDisabled(c)
		sheetOpen := ui.Local(c.Root(), agentBottomSheetOpenKey{"bottom-project-sheet", selected}, func() bool { return false })
		b := ui.ButtonBase(c).
			Height(a.composerMetaControlHeight(c)).Padding(0, metaPadX).Radius(6).Gap(metaGap).AlignItems(ui.Center).
			Shrink(1).MinWidth(workspaceControlSize(c, 0)).Role(ui.RolePopUpButton).
			Label(projLabel).Tooltip(displayHomePath(proj.RootPath))
		if b.Pressed() {
			b.Background(p.Pressed)
		} else if *sheetOpen {
			b.Background(surf.RowSelected)
		}
		applyTouchPressScale(c, b, 0.96, disableMotion)
		b.Children(func() {
			agentFolderIcon.standardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, shownText).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(maxLabelW).MinWidth(0)
			chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
		})
		b.OnClick(func() {
			a.touchHapticSelection(c)
			*sheetOpen = !*sheetOpen
		})
		multiHost := a.hasRemoteHosts()
		phonePopoverOrSheet(c, fmt.Sprintf("bottom-proj-sheet-%p", selected), b, sheetOpen, projLabel,
			surf.PopoverBg, surf.PopoverBorder, func() { a.blurFocusedInputs(c) }, func(panel ui.Element, _ bool) {
				ui.Scroll(c.Key("bottom-proj-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Gap(3).Padding(4, 0, 8, 0).Children(func() {
						userProjs := a.agentUserProjects()
						for _, pItem := range userProjs {
							itemProj := pItem
							isActive := itemProj.ID == proj.ID
							itemLabel := a.projectDisplayName(tx, itemProj)
							if multiHost {
								pSID, _ := splitServerEntityID(itemProj.ID)
								itemLabel = a.serverLabel(pSID) + " · " + itemLabel
							}
							row := ui.ButtonBase(c.Key("bottom-proj-opt-"+itemProj.ID)).FillWidth().Height(44).Padding(0, 12).Radius(10).
								Gap(10).AlignItems(ui.Center).Justify(ui.Start).Label(itemLabel).AccessSelected(isActive)
							if row.Pressed() {
								row.Background(p.Pressed)
							} else if isActive {
								row.Background(surf.RowSelected)
							}
							applyTouchPressScale(c, row, 0.98, disableMotion)
							row.Children(func() {
								renderProjectMonogram(c, t.Dark, p, itemProj.Name, 20, 5, 10.5, false)
								ui.Text(c, itemLabel).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								if itemProj.PinnedAt != nil {
									agentPinFillIcon.standardView(c, tones.Tertiary).Shrink(0)
								}
								if isActive {
									checkIcon.standardView(c, p.Accent).Shrink(0)
								}
							})
							row.OnClick(func() {
								a.touchHapticSelection(c)
								if selected != nil {
									*selected = itemProj.ID
								}
								*sheetOpen = false
								c.Invalidate()
							})
						}
						if len(userProjs) > 0 {
							ui.Box(c).Height(1).FillWidth().Margin(3, 4).Background(surf.PopoverBorder)
						}
						addRow := ui.ButtonBase(c.Key("bottom-proj-add")).FillWidth().Height(44).Padding(0, 12).Radius(10).
							Gap(10).AlignItems(ui.Center).Justify(ui.Start).Label(tx.AgentAddProject())
						if addRow.Pressed() {
							addRow.Background(p.Pressed)
						}
						applyTouchPressScale(c, addRow, 0.98, disableMotion)
						addRow.Children(func() {
							newTabIcon.standardView(c, p.Accent).Shrink(0)
							ui.Text(c, tx.AgentAddProject()).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Grow(1)
						})
						addRow.OnClick(func() {
							a.touchHapticSelection(c)
							if selected != nil {
								*selected = "__add_project__"
							}
							*sheetOpen = false
							c.Invalidate()
						})
						for _, rec := range a.remoteHostsSnapshot() {
							hostRec := rec
							if hostRec.Disabled {
								continue
							}
							conn, ok := a.remoteConnSnapshot(hostRec.ID)
							if !ok || !conn.connected {
								continue
							}
							rLbl := tx.RemoteOpenFolderOnHost(displayHostLabel(hostRec.Label))
							rRow := ui.ButtonBase(c.Key("bottom-proj-add-remote-"+hostRec.ID)).FillWidth().Height(44).Padding(0, 12).Radius(10).
								Gap(10).AlignItems(ui.Center).Justify(ui.Start).Label(rLbl)
							if rRow.Pressed() {
								rRow.Background(p.Pressed)
							}
							applyTouchPressScale(c, rRow, 0.98, disableMotion)
							rRow.Children(func() {
								newTabIcon.standardView(c, p.Accent).Shrink(0)
								ui.Text(c, rLbl).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
							})
							rRow.OnClick(func() {
								a.touchHapticSelection(c)
								if selected != nil {
									*selected = "__add_remote_project__:" + hostRec.ID
								}
								*sheetOpen = false
								c.Invalidate()
							})
						}
					})
				})
			})
		return b
	}

	sel := ui.SelectBase(c, selected)
	b := sel.Trigger
	b.Height(a.composerMetaControlHeight(c)).Padding(0, metaPadX).Radius(6).Gap(metaGap).AlignItems(ui.Center).Shrink(1).MinWidth(workspaceControlSize(c, 0)).
		Label(projLabel).Tooltip(displayHomePath(proj.RootPath))
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if touchHover(c, b) {
		b.Background(p.Hover)
	}
	b.Children(func() {
		agentFolderIcon.standardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, shownText).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(maxLabelW).MinWidth(0)
		chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
	})

	folderServices := c.Services()
	revealIc := folderIcon
	copyPathIc := copyIcon
	var hdrProjItems []phoneActionSheetItem
	if canRevealProj {
		rootPath := proj.RootPath
		hdrProjItems = append(hdrProjItems, phoneActionSheetItem{
			label: tx.FilePreviewRevealInFinder(),
			icon:  &revealIc,
			run: func() {
				if a.winLifecycle.runtimeReady && rootPath != "" {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(rootPath)
				}
			},
		})
	}
	if proj.RootPath != "" {
		rootPath := proj.RootPath
		hdrProjItems = append(hdrProjItems, phoneActionSheetItem{
			label: tx.AgentCopyPath(),
			icon:  &copyPathIc,
			run: func() {
				folderServices.WriteClipboard(rootPath)
			},
		})
	}
	a.attachAdaptiveContextMenu(c, p, b, "hdr-proj-actions-"+proj.ID, shownText, hdrProjItems)

	a.populateAgentProjectPopup(c, sel, t, p, tones, tx, proj.ID)
	return b
}

func (a *app) populateAgentProjectPopup(c *ui.Context, sel ui.SelectParts[string], t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, currentProjID string) {
	surf := a.agentSurfaces(t, p)
	multiHost := a.hasRemoteHosts()
	if isPhoneWorkspace(c) {
		b := sel.Trigger
		if b.Changed() {
			a.touchHapticSelection(c)
		}
		st := ui.Local(b, "phone-proj-select-sheet", func() phoneSelectSheetState { return phoneSelectSheetState{} })
		if sel.Open() != st.lastSelOpen {
			st.sheetOpen = sel.Open()
		}
		phonePopoverOrSheet(c, "hdr-proj-sheet-"+currentProjID, b, &st.sheetOpen, tx.PaletteSectionProjects(), surf.PopoverBg, surf.PopoverBorder, nil, func(_ ui.Element, _ bool) {
			ui.Scroll(c.Key("hdr-proj-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(4).Role(ui.RoleListBox).Children(func() {
					userProjs := a.agentUserProjects()
					for _, pItem := range userProjs {
						isActive := pItem.ID == currentProjID
						itemLabel := a.projectDisplayName(tx, pItem)
						if multiHost {
							pSID, _ := splitServerEntityID(pItem.ID)
							itemLabel = a.serverLabel(pSID) + " · " + itemLabel
						}
						item := sel.Item(pItem.ID).FillWidth().Row().AlignItems(ui.Center).Gap(10).
							MinHeight(46).Padding(8, 12).Radius(10).Label(itemLabel)
						switch {
						case item.Pressed():
							item.Background(p.Pressed)
						case isActive:
							item.Background(surf.RowSelected).Border(0.5, p.Accent.Alpha(0.35))
						}
						applyTouchPressScale(c, item, 0.985, a.agentMotionDisabled(c))
						item.Children(func() {
							renderProjectMonogram(c, t.Dark, p, pItem.Name, 22, 6, 10.5, false)
							txt := ui.Text(c, itemLabel).FontSize(14).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if isActive {
								txt.FontWeight(600).TextColor(p.Accent)
							}
							if pItem.PinnedAt != nil {
								agentPinFillIcon.standardView(c, tones.Tertiary).Shrink(0)
							}
							if isActive {
								checkIcon.standardView(c, p.Accent).Shrink(0)
							}
						})
					}
					if len(userProjs) > 0 {
						ui.Box(c).Height(0.5).FillWidth().Margin(3, 0).Background(surf.PopoverBorder)
					}
					addItem := sel.Item("__add_project__").FillWidth().Row().AlignItems(ui.Center).Gap(10).
						MinHeight(46).Padding(8, 12).Radius(10).Label(tx.AgentAddProject())
					if addItem.Pressed() {
						addItem.Background(p.Pressed)
					}
					applyTouchPressScale(c, addItem, 0.985, a.agentMotionDisabled(c))
					addItem.Children(func() {
						newTabIcon.standardView(c, p.Accent).Shrink(0)
						ui.Text(c, tx.AgentAddProject()).FontSize(14).FontWeight(500).TextColor(p.Accent).SingleLine()
					})
				})
			})
		})
		if !st.sheetOpen && sel.Open() {
			sel.SetOpen(false)
		}
		st.lastSelOpen = sel.Open()
		return
	}
	itemH := workspaceControlSize(c, 26)
	sel.Popup(func(panel ui.Element) {
		panel.Margin(4, 0, 0, 0).Padding(4).Radius(8).MinWidth(200).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.22))
		userProjs := a.agentUserProjects()
		for _, pItem := range userProjs {
			isActive := pItem.ID == currentProjID
			itemLabel := a.projectDisplayName(tx, pItem)
			if multiHost {
				pSID, _ := splitServerEntityID(pItem.ID)
				itemLabel = a.serverLabel(pSID) + " · " + itemLabel
			}
			item := sel.Item(pItem.ID).Row().AlignItems(ui.Center).Gap(8).
				Height(itemH).Padding(0, 10).Radius(5).Label(itemLabel)
			if item.Highlighted() {
				item.Background(surf.RowSelected)
			}
			item.Children(func() {
				renderProjectMonogram(c, t.Dark, p, pItem.Name, 17, 4, 9.5, false)
				ui.Text(c, itemLabel).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if pItem.PinnedAt != nil {
					agentPinFillIcon.standardView(c, tones.Tertiary).Shrink(0)
				}
				if isActive {
					checkIcon.standardView(c, p.Accent).Shrink(0)
				} else {
					ui.Box(c).Size(16, 16).Shrink(0)
				}
			})
		}
		if a.isDesktopPlatform() && runtime.GOOS == "darwin" && !a.hasCreationProject() {
			seLabel := tx.CreationSessionTitle()
			seItem := sel.Item(virtualCreationProjectID).Row().AlignItems(ui.Center).Gap(8).
				Height(itemH).Padding(0, 10).Radius(5).Label(seLabel)
			if seItem.Highlighted() {
				seItem.Background(surf.RowSelected)
			}
			seItem.Children(func() {
				renderProjectMonogram(c, t.Dark, p, agentsvc.CreationProjectName, 17, 4, 9.5, false)
				ui.Text(c, seLabel).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				ui.Box(c).Size(16, 16).Shrink(0)
			})
		}
		if len(userProjs) > 0 || (a.isDesktopPlatform() && runtime.GOOS == "darwin" && !a.hasCreationProject()) {
			ui.Box(c).Height(1).FillWidth().Margin(3, 4).Background(surf.PopoverBorder)
		}
		addItem := sel.Item("__add_project__").Row().AlignItems(ui.Center).Gap(8).
			Height(itemH).Padding(0, 10).Radius(5).Label(tx.AgentAddProject())
		if addItem.Highlighted() {
			addItem.Background(surf.RowSelected)
		}
		addItem.Children(func() {
			newTabIcon.standardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, tx.AgentAddProject()).FontSize(12).SingleLine().Grow(1)
		})
		for _, rec := range a.remoteHostsSnapshot() {
			hostRec := rec
			if hostRec.Disabled {
				continue
			}
			conn, ok := a.remoteConnSnapshot(hostRec.ID)
			if !ok || !conn.connected {
				continue
			}
			rLbl := tx.RemoteOpenFolderOnHost(displayHostLabel(hostRec.Label))
			rItem := sel.Item("__add_remote_project__:"+hostRec.ID).Row().AlignItems(ui.Center).Gap(8).
				Height(itemH).Padding(0, 10).Radius(5).Label(rLbl)
			if rItem.Highlighted() {
				rItem.Background(surf.RowSelected)
			}
			rItem.Children(func() {
				newTabIcon.standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, rLbl).FontSize(12).SingleLine().Ellipsis("…").Grow(1)
			})
		}
	})
}

func (a *app) renderAgentEmptyPane(c *ui.Context, t *ui.Theme, tones agentTones, p uiPalette, m UIMetrics, tx locales.Messages, blk *UIBlock, pv *agentPaneView) {
	if len(a.agentUserProjects()) == 0 {
		disableMotion := a.agentMotionDisabled(c)
		surfaceHidden := a.isMainSurfaceHidden(c)
		darkTheme := t.Dark
		title, detail := tx.AgentEmptyNoProjectTitle(), tx.AgentEmptyNoProjectBody()
		projectAction := tx.AgentAddProject()
		if !a.isDesktopPlatform() && a.connectedProjectPickerServer(blk.ID) == "" {
			title, detail = tx.RemoteHostsTitle(), ""
			projectAction = tx.RemoteManageHosts()
		}
		col := ui.Column(c.Key("chat-empty-"+blk.ID)).Fill().Clip().Padding(12, 32, 16, 32).AlignItems(ui.Center).MinWidth(0)
		dragOver := false
		if a.isDesktopPlatform() {
			dragOver = col.FileDragOver()
			if dropped := col.DroppedFiles(); len(dropped) > 0 {
				a.agentAddDroppedProjectPaths(blk.ID, dropped)
			}
		}
		if !disableMotion {
			px, py, over := col.PointerPosition()
			pv.emptyFluid.syncPointer(c.Now(), px, py, over)
			col.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					pv.emptyFluid.emitWave(ev.Time, ev.X, ev.Y, 220, 0.28, 0.78)
				}
				return false
			})
		}
		col.Draw(func(pt *ui.Painter, box ui.Rect) {
			a.drawEmptyProjectFluid(pt, box, darkTheme, p, &pv.emptyFluid, disableMotion, surfaceHidden)
		}).Children(func() {
			ui.Box(c).Grow(goldenMinor).MinHeight(0)

			hero := ui.Column(c.Key("chat-empty-hero-"+blk.ID)).FillWidth().MaxWidth(480).MinWidth(0).Padding(13, 21).Radius(13).Gap(8).AlignItems(ui.Center)
			if dragOver {
				if darkTheme {
					hero.Background(p.AccentContainer.Alpha(0.32)).Border(1.5, p.Accent)
				} else {
					hero.Background(p.AccentContainer.Alpha(0.42)).Border(1.5, p.Accent)
				}
			}
			hero.Children(func() {
				ui.Row(c).Justify(ui.Center).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					renderPixelPlanetBadge(c, 20, darkTheme, p)
					ui.Text(c, title).Role(ui.RoleHeading).Level(1).FontSize(m.PageTitleFont + 2).FontWeight(600).TextColor(p.Text)
				})
				if detail != "" {
					ui.Text(c, detail).FontSize(m.SmallFont + 0.5).TextColor(tones.Secondary).TextAlign(ui.Center)
				}
				actionsRow := ui.Row(c).FillWidth().Wrap().Gap(8).Padding(6, 0, 0, 0).Justify(ui.Center)
				actionsRow.Children(func() {
					btnLabel := projectAction
					if dragOver {
						btnLabel = tx.AgentEmptyDropFolderHint()
					}
					btnTip := projectAction
					if sc := a.shortcutDisplayFor("session.new"); sc != "" {
						btnTip += "  " + sc
					}
					btnH := a.touchControlSize(c, 36)
					narrowBtn := a.viewport.IsCompactOrShort()
					btn := ui.ButtonBase(c.Key("empty-add-project-"+blk.ID)).Height(btnH).Padding(0, 16).Radius(10).Gap(8).
						AlignItems(ui.Center).Justify(ui.Center).Label(btnLabel).Tooltip(btnTip)
					if narrowBtn {
						btn.FillWidth()
					}
					var bg, hoverBg ui.Color
					border := p.BorderStrong
					switch {
					case !darkTheme && a.material != 0:
						bg = p.SurfaceRaised
						hoverBg = ui.Hex("#ffffff")
					case !darkTheme && a.material == 0:
						bg = ui.RGBA(255, 255, 255, 0.88)
						hoverBg = ui.RGBA(255, 255, 255, 0.97)
					case darkTheme && a.material != 0:
						bg = p.SurfaceRaised
						hoverBg = p.SurfaceRaised.Mix(ui.Hex("#ffffff"), 0.06)
					default:
						bg = ui.RGBA(36, 35, 34, 0.86)
						hoverBg = ui.RGBA(46, 44, 42, 0.92)
					}
					switch {
					case btn.Pressed():
						btn.Background(p.Pressed.Mix(bg, 0.55)).Border(1, p.Accent.Alpha(0.65))
						if !disableMotion {
							btn.Scale(0.985, 0.985)
						}
					case btn.Hovered() || dragOver:
						btn.Background(hoverBg).Border(1, p.Accent.Alpha(0.58))
						if darkTheme {
							btn.Shadow(0, 6, 18, -2, ui.RGBA(0, 0, 0, 0.36))
						} else {
							btn.Shadow(0, 5, 16, -2, ui.RGBA(18, 16, 14, 0.11))
						}
					default:
						btn.Background(bg).Border(1, border)
						if darkTheme {
							btn.Shadow(0, 4, 12, -2, ui.RGBA(0, 0, 0, 0.28))
						} else {
							btn.Shadow(0, 3, 10, -2, ui.RGBA(18, 16, 14, 0.07))
						}
					}
					btn.Children(func() {
						agentFolderPlusIcon.standardView(c, p.Accent).Shrink(0)
						ui.Text(c, btnLabel).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					btn.OnClick(func() {
						a.agentOpenProjectPicker(blk.ID)
					})
					if !a.isDesktopPlatform() && a.connectedProjectPickerServer(blk.ID) == "" {
						services := c.Services()
						qrBtn := settingsButton(c, "empty-scan-qr-"+blk.ID, p, tx.RemoteScanQR()).
							Height(btnH).Padding(0, 14).Radius(10).
							OnClick(a.openMobileQRScanner)
						pasteBtn := settingsButton(c, "empty-paste-pair-"+blk.ID, p, tx.RemotePastePairing()).
							Height(btnH).Padding(0, 14).Radius(10).
							OnClick(func() {
								a.pairRemoteHostFromInput(services.ReadClipboard())
							})
						if narrowBtn {
							qrBtn.FillWidth()
							pasteBtn.FillWidth()
						}
					}
				})
			})

			ui.Box(c).Grow(goldenInv).MinHeight(0)
		})
		return
	}

	renderTitle := func(title string) {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			renderPixelPlanetBadge(c, 18, c.Theme().Dark, p)
			ui.Text(c, title).FontSize(m.PageTitleFont).FontWeight(600).TextColor(p.Text)
		})
	}
	// Keep the empty-state card compact at the top of the pane so Y >= 210 stays bare surface.
	ui.Column(c.Key("chat-empty-"+blk.ID)).Padding(14, 18).Gap(6).MaxWidth(520).MinWidth(0).Shrink(0).Children(func() {
		proj, ok := a.agentFindProject(a.agent.sidebarSearch.selectedProjectID)
		if !ok {
			proj, _ = a.agentDefaultProject()
		}
		renderTitle(tx.AgentEmptyNoSessionTitle())
		ui.Text(c, tx.AgentEmptyNoSessionBody(a.projectDisplayName(tx, proj))).FontSize(m.SmallFont).TextColor(tones.Secondary)
		ui.Row(c).Padding(4, 0, 0, 0).Gap(8).Wrap().Children(func() {
			emptyNewBtn := ui.ButtonBase(c.Key("empty-new-session-"+blk.ID)).
				Height(32).Padding(0, 14, 0, 12).Gap(7).
				AlignItems(ui.Center).Justify(ui.Center).Label(tx.AgentNewSession())
			disableEmptyPillMotion := a.pillMotionDisabled(c)
			a.applyPillButtonSurface(emptyNewBtn, c, p, 16, false, disableEmptyPillMotion, 0.94)
			emptyWarpSt := a.attachPillStarshipWarp(emptyNewBtn, c, p, 16, false, disableEmptyPillMotion)
			emptyNewBtn.Children(func() {
				renderPillPixelKongIcon(c, 14, 14, t.Dark, p, emptyWarpSt, disableEmptyPillMotion)
				ui.Text(c, tx.AgentNewSession()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			emptyNewBtn.OnClick(func() {
				a.agentCreateSession(proj.ID, blk.ID)
			})
		})
	})
}
