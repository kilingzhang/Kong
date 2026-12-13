package chat

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	sidebarui "kong/internal/ui/chat/sidebar"
	"kong/locales"
	"math"
	"strconv"
	"strings"

	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

func (a *Controller) renderAgentTurnMinimap(c *ui.Context, args agentTurnMinimapArgs) {
	p, tx, blockID, pv, colMaxW, lane :=
		args.P, args.Tx, args.BlockID, args.Pv, args.ColMaxW, args.lane
	if pv == nil || a.Host.UseTouchUI(c) {
		return
	}
	n := len(pv.turnMinimapY)
	if n < 2 {
		return
	}
	viewW := pv.MdLayout.ChatViewportBounds.W
	if viewW <= 0 || viewW < colMaxW+44 {
		return
	}
	// Keep the dot rail close to the reading column instead of floating at a
	// fixed fraction of the empty margin, so it reads as part of the page.
	colLeft := (viewW - colMaxW) / 2
	if lane.OffCenter() {
		if lane.Left < 28 {
			return
		}
		colLeft = lane.Left
	}
	gutterLeft := max(float32(10), colLeft-22)
	viewH := pv.MdLayout.ChatViewportBounds.H
	if viewH <= 0 {
		viewH = 720
	}

	probeY := pv.Scroll.Y + viewH*0.26
	activeIdx := 0
	for i, ty := range pv.turnMinimapY {
		if ty <= probeY+8 {
			activeIdx = i
		} else {
			break
		}
	}
	if pv.Creating.PinnedBottom || (pv.Scroll.MaxY > 0 && pv.Scroll.Y >= pv.Scroll.MaxY-2) {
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

	disableMotion := a.Host.AgentMotionDisabled(c)
	glideAnim := a.Host.AgentScrollGlideAnim()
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
				pv.ScrollAnchor.PinnedTopFollow = false
				pv.Creating.PinnedBottom = false
				pv.ScrollAnchor.HoldScrollFrames = 0
				if disableMotion {
					pv.Scroll.Y = targetY
				} else {
					pv.Scroll.ScrollTo(0, targetY, glideAnim)
				}
			})
		}
	})
}

func (a *Controller) renderAgentNewSessionPane(c *ui.Context, args agentNewSessionPaneArgs) {
	t, p, tones, tx, blk, pv, proj, sess, hasSession, paneW :=
		args.T, args.P, args.Tones, args.Tx, args.Blk, args.Pv, args.Proj, args.Sess, args.hasSession, args.PaneW
	if (proj.IsCreation() || sess.IsCreation()) && !a.creationEnabledForProject(proj.ID) {
		a.RenderAgentNoticeBanner(c, p, "creation-disabled-"+proj.ID, "info", tx.CreationModeDisabled())
		return
	}
	if !hasSession {
		a.ensurePaneComposerDraftRestored(blk, pv, proj.ID)
		a.syncDraftComposerSelection(blk, pv, proj.ID)
	} else if strings.TrimSpace(sess.EffectiveUserSelection().Model) == "" && strings.TrimSpace(sess.EffectiveUserSelection().Effort) == "" &&
		agentproto.NormalizeRuntimeMode(sess.RuntimeMode) != agentproto.RuntimeModeReadOnly {
		// An untouched empty session shows the same New Session surface as a
		// draft, so it can use the project's remembered model and effort.
		a.syncEmptySessionComposerSelection(blk, pv, proj.ID)
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	paneSID := a.Host.BlockWorkspaceServerID(blk)
	if proj.ID != "" && (blk == nil || blk.SessionID == "" || paneSID == gateway.LocalServerID) {
		paneSID, _ = kit.SplitServerEntityID(proj.ID)
	}
	effModel := pv.PickerUI.ModelOverride
	if effModel == "" && hasSession && effEngine == sess.EffectiveUserSelectionEngine() {
		effModel = sess.EffectiveUserSelection().Model
	}
	effEffort := pv.PickerUI.EffortOverride
	if effEffort == "" && hasSession && effEngine == sess.EffectiveUserSelectionEngine() {
		effEffort = sess.EffectiveUserSelection().Effort
	}
	shownEffort := effEffort
	if shownEffort == "" {
		shownEffort = a.Host.DefaultEffortForEngineModel(paneSID, effEngine, effModel)
	}
	effSandbox := pv.PickerUI.SandboxOverride
	if effSandbox == "" {
		if hasSession && sess.RuntimeMode != "" {
			effSandbox = agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			effSandbox = agentproto.RuntimeModeFullAccess
		}
	}

	submitPrompt := func(raw string) {
		if (strings.TrimSpace(raw) == "" && !agentHasSendableContent(pv)) || pv.Creating.CreatingSession {
			return
		}
		if !a.Host.AgentMotionDisabled(c) {
			pv.Cosmos.TriggerSubmitPulse(c.Now())
		}
		a.AgentSubmitOrSteer(blk.ID, AgentPrepareSubmitText(pv, raw))
	}

	disableMotion := a.Host.AgentMotionDisabled(c)
	surfaceHidden := a.Host.IsMainSurfaceHidden(c)
	darkTheme := t.Dark
	sidePad := float32(20)
	heroFont := float32(26)
	if a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() {
		sidePad = 12
		heroFont = 23
	} else if a.Host.Viewport().IsShort() {
		sidePad = 16
		heroFont = 21
	}
	heroLane := a.Host.ResolveTDChatLane(c, blk, paneW, sidePad, a.Host.AgentNewSessionMaxWidth(paneW))
	resizing := kit.WorkspaceResizeMoving(c)
	col := ui.Column(c.Key("new-sess-col-"+blk.ID)).Fill().Clip().Padding(16, sidePad+heroLane.InsetEnd, 20, sidePad+heroLane.InsetStart).AlignItems(ui.Center).MinWidth(0)
	// The sky holds still while the user works in another window, so an idle
	// Kong left open beside other apps redraws nothing.
	windowActive := c.WindowActive()
	if !disableMotion && !surfaceHidden && !resizing && windowActive {
		px, py, over := col.PointerPosition()
		pv.Cosmos.RecordPointer(c.Now(), px, py, over)
		col.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				pv.Cosmos.SummonStarfuryClick(ev.Time, a.State.CosmosSeedOverride, ev.X, ev.Y)
			}
			return false
		})
	}
	col.Draw(func(pt *ui.Painter, box ui.Rect) {
		kit.DrawNewSessionCosmos(pt, box, &pv.Cosmos, kit.NewSessionCosmosOpts{
			Dark:           darkTheme,
			Palette:        p,
			SeedOverride:   a.State.CosmosSeedOverride,
			Mode:           kit.MotionMode(a.Host.Motion()),
			MotionDisabled: disableMotion || surfaceHidden || kit.MobileBackdropFrozen(c) || resizing,
			Mobile:         !a.Host.IsDesktopPlatform(),
			Paused:         !windowActive,
		})
	}).Children(func() {
		// Golden-section vertical focal composition (38.2% top / 61.8% bottom).
		ui.Box(c).Grow(kit.GoldenMinor).MinHeight(4)

		ui.Column(c.Key("new-sess-center-" + blk.ID)).FillWidth().MaxWidth(a.Host.AgentNewSessionMaxWidth(paneW)).MinWidth(0).Gap(13).AlignItems(ui.Center).
			HandleInput(func(ui.InputEvent) bool { return false }).Children(func() {
			a.renderRuntimeSetupBanners(c, p, tones, tx, blk, effEngine, paneSID)

			// Hero Title
			ui.Column(c.Key("new-sess-hero-" + blk.ID)).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				greeting := tx.AgentEmptySessionReady()
				ui.Row(c.Key("new-sess-title-" + blk.ID)).Wrap().Justify(ui.Center).AlignItems(ui.Center).
					Role(ui.RoleHeading).Level(1).Label(greeting).Children(func() {
					ui.Text(c, greeting).FontSize(heroFont).FontWeight(500).TextColor(p.Text).TextAlign(ui.Center)
				})
			})

			a.renderAgentConnectionNotice(c, p, tx, paneSID, nil, false)
			if pv != nil && !hasSession {
				effSID := paneSID
				if !a.Host.IsDesktopPlatform() && (effSID == "" || effSID == kit.LocalServerID) {
					if projSID, _ := kit.SplitServerEntityID(proj.ID); projSID != "" && projSID != kit.LocalServerID {
						effSID = projSID
					}
				}
				pv.DevicePlacement.SelectHost(effSID)
				hostLabel := ""
				if effSID != "" && effSID != kit.LocalServerID {
					hostLabel = kit.FirstDisplayHostLabel(a.gwMgr.ServerLabelOrEmpty(effSID))
				}
				if hostLabel == "" && !a.Host.IsDesktopPlatform() && (effSID == "" || effSID == kit.LocalServerID) {
					hostLabel = kit.FirstDisplayHostLabel(a.gwMgr.ServerLabelOrEmpty(kit.LocalServerID))
				}
				localHostID := ""
				if a.Host.IsDesktopPlatform() {
					localHostID = strings.TrimSpace(a.Host.ServerHostID())
				}
				kit.RenderDevicePlacement(c, "new-session-placement-"+blk.ID, p, tx, &pv.DevicePlacement, kit.DevicePlacementOptions{
					HostLabel: hostLabel, Cards: a.gwMgr.DeviceNodeCards, Disabled: pv.Creating.CreatingSession,
					HideLocalDevice: !a.Host.IsDesktopPlatform(), LocalHostID: localHostID,
					OnOpenFSKitSettings: func(serverID string) {
						a.requestMountSetup(tx, &pv.DevicePlacement, serverID)
					},
					OnRefreshDevices: func() {
						a.gwMgr.RefreshServerStatus()
					},
				})
			}

			// Composer Card + Bottom Context Metadata Strip (unified with active chat)
			if pv != nil {
				a.Host.Translation().RenderComposerErrorBar(c, translationui.ComposerErrorBarOpts{
					Palette: p, Secondary: tones.Secondary, CardBorder: tones.CardBorder, Tx: tx,
					BlockID: blk.ID, SessionID: blk.SessionID, Draft: pv.Draft, Pane: &pv.TransUI,
				})
			}
			a.RenderAgentUnifiedComposer(c, AgentUnifiedComposerArgs{
				T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Proj: proj, HasProj: true,
				EffModel: effModel, ShownEffort: shownEffort, effSandbox: effSandbox,
				IsDraft: true, columnWidth: heroLane.Width, OnSubmit: submitPrompt,
			})
		})

		bottomSpacerMinH := float32(8)
		orbBottom := float32(22)
		if a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() {
			orbBottom = 12
		}
		if a.Host.Translation().SideOrbVisible(blk.SessionID, pv != nil, false) && !(a.Host.Viewport().IsShort() && a.Host.Viewport().KeyboardOpen) {
			bottomSpacerMinH = max(bottomSpacerMinH, orbBottom+translationui.SideOrbSize(c)+12-20)
		}
		ui.Box(c).Grow(kit.GoldenInv).MinHeight(bottomSpacerMinH)
		if pv != nil {
			a.Host.Translation().RenderSideOrb(c, translationui.SideOrbOpts{
				T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary, CardBorder: tones.CardBorder,
				Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, EffEngine: effEngine, Pane: &pv.TransUI, BottomOffset: orbBottom,
				HasMessages: false,
			})
		}
	})
}

func (a *Controller) composerMetaControlHeight(c *ui.Context) float32 {
	if a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() {
		return 34
	}
	return kit.WorkspaceControlSize(c, 26)
}

type agentBottomSheetOpenKey struct {
	tag string
	ptr *string
}

func (a *Controller) agentBottomProjectSelect(c *ui.Context, t *ui.Theme, p kit.Palette, tones kit.AgentTones, tx locales.Messages, selected *string, proj agentproto.Project) ui.Element {
	if proj.ID == "" {
		dirName := strings.TrimSpace(proj.Name)
		if dirName == "" {
			dirName = strings.TrimSpace(proj.RootPath)
		}
		tip := pathfmt.ShortenHome(proj.RootPath)
		if tip != "" {
			tip = tx.WorkbenchModeTempDirTag() + " · " + tip
		} else {
			tip = tx.WorkbenchModeTempDirTag()
		}
		b := ui.ButtonBase(c).
			Height(a.composerMetaControlHeight(c)).Padding(0, 4).Radius(6).Gap(3).AlignItems(ui.Center).
			Shrink(1).MinWidth(kit.WorkspaceControlSize(c, 0)).Label(dirName).Tooltip(tip)
		b.Children(func() {
			kit.AgentFolderIcon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, dirName).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(210).MinWidth(0)
		})
		return b
	}
	projSID, _ := kit.SplitServerEntityID(proj.ID)
	canRevealProj := proj.ID != "" && !proj.IsCreation() && a.gwMgr.CanOpenInLocalHostShell(projSID)
	projDisplay := kit.ProjectDisplayName(tx, proj)
	projLabel := projDisplay
	if a.gwMgr.HasRemoteHosts() && proj.ID != "" && !proj.IsCreation() {
		projLabel = a.gwMgr.ServerLabel(projSID) + " · " + projDisplay
	}
	shownText := projLabel
	maxLabelW := float32(210)
	metaPadX := float32(4)
	metaGap := float32(3)
	if a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() {
		shownText = projDisplay
		maxLabelW = 92
		metaPadX = 4
		metaGap = 3
	}

	surf := a.Host.AgentSurfaces(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	open := ui.Local(c.Root(), agentBottomSheetOpenKey{"bottom-project-sheet", selected}, func() bool { return false })
	b := ui.ButtonBase(c).
		Height(a.composerMetaControlHeight(c)).Padding(0, metaPadX).Radius(6).Gap(metaGap).AlignItems(ui.Center).
		Shrink(1).MinWidth(kit.WorkspaceControlSize(c, 0)).Role(ui.RolePopUpButton).
		Label(projLabel).Tooltip(pathfmt.ShortenHome(proj.RootPath))
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if *open {
		b.Background(surf.RowSelected)
	} else if kit.TouchHover(c, b) {
		b.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, b, 0.96, disableMotion)
	b.Children(func() {
		kit.AgentFolderIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, shownText).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(maxLabelW).MinWidth(0)
	})
	b.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		*open = !*open
	})

	folderServices := c.Services()
	revealIc := kit.FolderIcon
	copyPathIc := kit.CopyIcon
	var hdrProjItems []kit.ActionSheetItem
	if canRevealProj {
		rootPath := proj.RootPath
		hdrProjItems = append(hdrProjItems, kit.ActionSheetItem{
			Label: tx.FilePreviewRevealInFinder(),
			Icon:  &revealIc,
			Run: func() {
				if a.Host.RuntimeReady() && rootPath != "" {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(rootPath)
				}
			},
		})
	}
	if proj.RootPath != "" {
		rootPath := proj.RootPath
		hdrProjItems = append(hdrProjItems, kit.ActionSheetItem{
			Label: tx.AgentCopyPath(),
			Icon:  &copyPathIc,
			Run: func() {
				folderServices.WriteClipboard(rootPath)
			},
		})
	}
	a.Host.AttachAdaptiveContextMenu(c, p, b, "hdr-proj-actions-"+proj.ID, shownText, hdrProjItems)

	a.Host.SidebarUI().RenderProjectPickerPopover(c, t, p, tones, tx, b, sidebarui.ProjectPickerProps{
		KeyID:         fmt.Sprintf("bottom-proj-sheet-%p", selected),
		SheetTitle:    projLabel,
		Selected:      selected,
		Open:          open,
		CurrentProjID: proj.ID,
		AttachFrom:    ui.AnchorTopStart,
		AttachTo:      ui.AnchorBottomStart,
		OnOpenSheet:   func() { a.Host.BlurFocusedInputs(c) },
	})
	return b
}

func (a *Controller) RenderAgentEmptyPane(c *ui.Context, args AgentEmptyPaneArgs) {
	t, tones, p, m, tx, blk, pv := args.T, args.Tones, args.P, args.M, args.Tx, args.Blk, args.Pv
	if len(a.AgentUserProjects()) == 0 {
		disableMotion := a.Host.AgentMotionDisabled(c)
		surfaceHidden := a.Host.IsMainSurfaceHidden(c)
		darkTheme := t.Dark
		title, detail := tx.AgentEmptyNoProjectTitle(), tx.AgentEmptyNoProjectBody()
		projectAction := tx.AgentAddProject()
		if !a.Host.IsDesktopPlatform() && a.connectedProjectPickerServer(blk.ID) == "" {
			title, detail = tx.RemoteHostsTitle(), ""
			projectAction = tx.RemoteManageHosts()
		}
		col := ui.Column(c.Key("chat-empty-"+blk.ID)).Fill().Clip().Padding(12, 32, 16, 32).AlignItems(ui.Center).MinWidth(0)
		dragOver := false
		if a.Host.IsDesktopPlatform() {
			dragOver = col.FileDragOver()
			if dropped := col.DroppedFiles(); len(dropped) > 0 {
				a.agentAddDroppedProjectPaths(blk.ID, dropped)
			}
		}
		resizing := kit.WorkspaceResizeMoving(c)
		if !disableMotion && !resizing {
			px, py, over := col.PointerPosition()
			pv.EmptyFluid.SyncPointer(c.Now(), px, py, over)
			col.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					pv.EmptyFluid.EmitWave(ev.Time, ev.X, ev.Y, 220, 0.28, 0.78)
				}
				return false
			})
		}
		col.Draw(func(pt *ui.Painter, box ui.Rect) {
			kit.DrawEmptyProjectFluid(pt, box, darkTheme, p, &pv.EmptyFluid, a.Host.PixelFluidEnv(c, disableMotion), surfaceHidden || kit.MobileBackdropFrozen(c) || resizing)
		}).Children(func() {
			ui.Box(c).Grow(kit.GoldenMinor).MinHeight(0)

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
					kit.RenderPixelPlanetBadge(c, 20, darkTheme, p)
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
					if sc := a.Host.ShortcutDisplayFor("session.new"); sc != "" {
						btnTip += "  " + sc
					}
					btnH := a.Host.TouchControlSize(c, 36)
					narrowBtn := a.Host.Viewport().IsCompactOrShort()
					btn := ui.ButtonBase(c.Key("empty-add-project-"+blk.ID)).Height(btnH).Padding(0, 16).Radius(10).Gap(8).
						AlignItems(ui.Center).Justify(ui.Center).Label(btnLabel).Tooltip(btnTip)
					if narrowBtn {
						btn.FillWidth()
					}
					var bg, hoverBg ui.Color
					border := p.BorderStrong
					switch {
					case !darkTheme && a.Host.Material() != 0:
						bg = p.SurfaceRaised
						hoverBg = ui.Hex("#ffffff")
					case !darkTheme && a.Host.Material() == 0:
						bg = ui.RGBA(255, 255, 255, 0.88)
						hoverBg = ui.RGBA(255, 255, 255, 0.97)
					case darkTheme && a.Host.Material() != 0:
						bg = p.SurfaceRaised
						hoverBg = p.SurfaceRaised.Mix(ui.Hex("#ffffff"), 0.06)
					default:
						bg = ui.RGBA(36, 35, 34, 0.86)
						hoverBg = ui.RGBA(46, 44, 42, 0.92)
					}
					switch {
					case btn.Pressed():
						btn.Background(p.Pressed.Mix(bg, 0.55)).Border(1, p.Accent.Alpha(0.65))
						if !disableMotion && !kit.UsesTouchControls(c) {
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
						kit.AgentFolderPlusIcon.StandardView(c, p.Accent).Shrink(0)
						ui.Text(c, btnLabel).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					btn.OnClick(func() {
						a.AgentOpenProjectPicker(blk.ID)
					})
					if !a.Host.IsDesktopPlatform() && a.connectedProjectPickerServer(blk.ID) == "" {
						services := c.Services()
						qrBtn := kit.SettingsButton(c, "empty-scan-qr-"+blk.ID, p, tx.RemoteScanQR()).
							Height(btnH).Padding(0, 14).Radius(10).
							OnClick(a.Host.OpenMobileQRScanner)
						pasteBtn := kit.SettingsButton(c, "empty-paste-pair-"+blk.ID, p, tx.RemotePastePairing()).
							Height(btnH).Padding(0, 14).Radius(10).
							OnClick(func() {
								a.Host.PairRemoteHostFromInput(services.ReadClipboard())
							})
						if narrowBtn {
							qrBtn.FillWidth()
							pasteBtn.FillWidth()
						}
					}
				})
			})

			ui.Box(c).Grow(kit.GoldenInv).MinHeight(0)
		})
		return
	}

	renderTitle := func(title string) {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			kit.RenderPixelPlanetBadge(c, 18, c.Theme().Dark, p)
			ui.Text(c, title).FontSize(m.PageTitleFont).FontWeight(600).TextColor(p.Text)
		})
	}
	// Keep the empty-state card compact at the top of the pane so Y >= 210 stays bare surface.
	ui.Column(c.Key("chat-empty-"+blk.ID)).Padding(14, 18).Gap(6).MaxWidth(520).MinWidth(0).Shrink(0).Children(func() {
		proj, ok := a.AgentFindProject(a.State.SidebarSearch.SelectedProjectID)
		if !ok {
			proj, _ = a.AgentDefaultProject()
		}
		renderTitle(tx.AgentEmptyNoSessionTitle())
		ui.Text(c, tx.AgentEmptyNoSessionBody(kit.ProjectDisplayName(tx, proj))).FontSize(m.SmallFont).TextColor(tones.Secondary)
		ui.Row(c).Padding(4, 0, 0, 0).Gap(8).Wrap().Children(func() {
			emptyNewBtn := ui.ButtonBase(c.Key("empty-new-session-"+blk.ID)).
				Height(32).Padding(0, 14, 0, 12).Gap(7).
				AlignItems(ui.Center).Justify(ui.Center).Label(tx.AgentNewSession())
			disableEmptyPillMotion := a.Host.AgentMotionDisabled(c)
			kit.ApplyPillButtonSurface(emptyNewBtn, c, kit.PillButtonOpts{
				Palette:          p,
				Radius:           16,
				GlassMaterial:    a.Host.Material() == 0,
				DisableMotion:    disableEmptyPillMotion,
				PressScaleTarget: 0.94,
			})
			emptyWarpSt := kit.AttachPillStarshipWarp(emptyNewBtn, c, kit.PillWarpOpts{
				Palette:       p,
				Radius:        16,
				GlassMaterial: a.Host.Material() == 0,
				Motion:        kit.MotionMode(a.Host.Motion()),
				DisableMotion: disableEmptyPillMotion,
			})
			emptyNewBtn.Children(func() {
				kit.RenderPillPixelKongIcon(c, 14, 14, t.Dark, p, emptyWarpSt, disableEmptyPillMotion)
				ui.Text(c, tx.AgentNewSession()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			emptyNewBtn.OnClick(func() {
				a.AgentCreateSession(proj.ID, blk.ID)
			})
		})
	})
}
