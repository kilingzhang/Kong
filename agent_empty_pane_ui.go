package main

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	sidebarui "kong/internal/ui/chat/sidebar"
	"kong/locales"
	"math"
	"strconv"
	"strings"

	"kong/internal/pathfmt"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

func (a *app) renderAgentTurnMinimap(c *ui.Context, args agentTurnMinimapArgs) {
	p, tx, blockID, pv, colMaxW, lane :=
		args.p, args.tx, args.blockID, args.pv, args.colMaxW, args.lane
	if pv == nil || a.wsCtrl().UseTouchUI(c) {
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

func (a *app) renderAgentNewSessionPane(c *ui.Context, args agentNewSessionPaneArgs) {
	t, p, tones, tx, blk, pv, proj, sess, hasSession, paneW :=
		args.t, args.p, args.tones, args.tx, args.blk, args.pv, args.proj, args.sess, args.hasSession, args.paneW
	if !hasSession {
		a.ensurePaneComposerDraftRestored(blk, pv, proj.ID)
		a.syncDraftComposerSelection(blk, pv, proj.ID)
	} else if strings.TrimSpace(sess.UserSelection.Model) == "" && strings.TrimSpace(sess.UserSelection.Effort) == "" &&
		agentproto.NormalizeRuntimeMode(sess.RuntimeMode) != agentproto.RuntimeModeReadOnly {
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
		shownEffort = a.settingsCtrl().DefaultEffortForEngineModel(paneSID, effEngine, effModel)
	}
	effSandbox := pv.pickerUI.sandboxOverride
	if effSandbox == "" {
		if hasSession && sess.RuntimeMode != "" {
			effSandbox = agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			effSandbox = agentproto.RuntimeModeFullAccess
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
	sidePad := float32(20)
	heroFont := float32(26)
	if a.viewport.DockedComposer && a.viewport.IsCompact() {
		sidePad = 12
		heroFont = 23
	} else if a.viewport.IsShort() {
		sidePad = 16
		heroFont = 21
	}
	heroLane := a.threadDetails().ResolveChatLane(c, tdBlockRef(blk), pv.tdState(), paneW, sidePad, a.agentNewSessionMaxWidth(paneW))
	col := ui.Column(c.Key("new-sess-col-"+blk.ID)).Fill().Clip().Padding(16, sidePad+heroLane.InsetEnd, 20, sidePad+heroLane.InsetStart).AlignItems(ui.Center).MinWidth(0)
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
		kit.DrawNewSessionCosmos(pt, box, &pv.cosmos, kit.NewSessionCosmosOpts{
			Dark:           darkTheme,
			Palette:        p,
			SeedOverride:   a.agent.cosmosSeedOverride,
			Mode:           kit.MotionMode(a.motion),
			MotionDisabled: disableMotion || surfaceHidden,
		})
	}).Children(func() {
		// Golden-section vertical focal composition (38.2% top / 61.8% bottom).
		ui.Box(c).Grow(kit.GoldenMinor).MinHeight(4)

		ui.Column(c.Key("new-sess-center-" + blk.ID)).FillWidth().MaxWidth(a.agentNewSessionMaxWidth(paneW)).MinWidth(0).Gap(13).AlignItems(ui.Center).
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

			if paneSID == localServerID {
				if a.gwMgr().ServerConnectionLost() {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				}
			} else if conn, ok := a.gwMgr().RemoteConnSnapshot(paneSID); !ok || !conn.Connected {
				if conn.Connecting {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				} else {
					a.renderAgentNoticeBanner(c, p, "warning", tx.RemoteHostNotConnected(a.gwMgr().ServerLabel(paneSID)))
				}
			}

			// Composer Card + Bottom Context Metadata Strip (unified with active chat)
			if pv != nil {
				a.translation().RenderComposerErrorBar(c, translationui.ComposerErrorBarOpts{
					Palette: p, Secondary: tones.Secondary, CardBorder: tones.CardBorder, Tx: tx,
					BlockID: blk.ID, SessionID: blk.SessionID, Draft: pv.draft, Pane: &pv.transUI,
				})
			}
			a.renderAgentUnifiedComposer(c, agentUnifiedComposerArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, proj: proj, hasProj: true, effModel: effModel, shownEffort: shownEffort, effSandbox: effSandbox, isDraft: true, onSubmit: submitPrompt})
		})

		bottomSpacerMinH := float32(8)
		orbBottom := float32(22)
		if a.viewport.DockedComposer && a.viewport.IsCompact() {
			orbBottom = 12
		}
		if a.translation().SideOrbVisible(blk.SessionID, pv != nil) && !(a.viewport.IsShort() && a.viewport.KeyboardOpen) {
			bottomSpacerMinH = max(bottomSpacerMinH, orbBottom+translationui.SideOrbSize(c)+12-20)
		}
		ui.Box(c).Grow(kit.GoldenInv).MinHeight(bottomSpacerMinH)
		if pv != nil {
			a.translation().RenderSideOrb(c, translationui.SideOrbOpts{
				T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary, CardBorder: tones.CardBorder,
				Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, EffEngine: effEngine, Pane: &pv.transUI, BottomOffset: orbBottom,
			})
		}
	})
}

func (a *app) composerMetaControlHeight(c *ui.Context) float32 {
	if a.viewport.DockedComposer && a.viewport.IsCompact() && a.viewport.KeyboardOpen {
		return 34
	}
	return kit.WorkspaceControlSize(c, 26)
}

type agentBottomSheetOpenKey struct {
	tag string
	ptr *string
}

func (a *app) agentBottomProjectSelect(c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages, selected *string, proj agentproto.Project) ui.Element {
	projSID, _ := splitServerEntityID(proj.ID)
	canRevealProj := proj.ID != "" && !proj.IsCreation() && a.gwMgr().CanOpenInLocalHostShell(projSID)
	projDisplay := kit.ProjectDisplayName(tx, proj)
	projLabel := projDisplay
	if a.gwMgr().HasRemoteHosts() && proj.ID != "" && !proj.IsCreation() {
		projLabel = a.gwMgr().ServerLabel(projSID) + " · " + projDisplay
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

	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)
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
		agentFolderIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, shownText).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(maxLabelW).MinWidth(0)
		kit.ChevronUpDown.StandardView(c, tones.Tertiary).Shrink(0)
	})
	b.OnClick(func() {
		a.wsCtrl().TouchHapticSelection(c)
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
				if a.winLifecycle.runtimeReady && rootPath != "" {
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
	a.wsCtrl().AttachAdaptiveContextMenu(c, p, b, "hdr-proj-actions-"+proj.ID, shownText, hdrProjItems)

	a.sidebarUI().RenderProjectPickerPopover(c, t, p, tones, tx, b, sidebarui.ProjectPickerProps{
		KeyID:         fmt.Sprintf("bottom-proj-sheet-%p", selected),
		SheetTitle:    projLabel,
		Selected:      selected,
		Open:          open,
		CurrentProjID: proj.ID,
		AttachFrom:    ui.AnchorTopStart,
		AttachTo:      ui.AnchorBottomStart,
		OnOpenSheet:   func() { a.wsCtrl().BlurFocusedInputs(c) },
	})
	return b
}

func (a *app) renderAgentEmptyPane(c *ui.Context, args agentEmptyPaneArgs) {
	t, tones, p, m, tx, blk, pv := args.t, args.tones, args.p, args.m, args.tx, args.blk, args.pv
	if len(a.agentUserProjects()) == 0 {
		disableMotion := a.agentMotionDisabled(c)
		surfaceHidden := a.isMainSurfaceHidden(c)
		darkTheme := t.Dark
		title, detail := tx.AgentEmptyNoProjectTitle(), tx.AgentEmptyNoProjectBody()
		projectAction := tx.AgentAddProject()
		if !a.wsCtrl().IsDesktopPlatform() && a.connectedProjectPickerServer(blk.ID) == "" {
			title, detail = tx.RemoteHostsTitle(), ""
			projectAction = tx.RemoteManageHosts()
		}
		col := ui.Column(c.Key("chat-empty-"+blk.ID)).Fill().Clip().Padding(12, 32, 16, 32).AlignItems(ui.Center).MinWidth(0)
		dragOver := false
		if a.wsCtrl().IsDesktopPlatform() {
			dragOver = col.FileDragOver()
			if dropped := col.DroppedFiles(); len(dropped) > 0 {
				a.agentAddDroppedProjectPaths(blk.ID, dropped)
			}
		}
		if !disableMotion {
			px, py, over := col.PointerPosition()
			pv.emptyFluid.SyncPointer(c.Now(), px, py, over)
			col.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					pv.emptyFluid.EmitWave(ev.Time, ev.X, ev.Y, 220, 0.28, 0.78)
				}
				return false
			})
		}
		col.Draw(func(pt *ui.Painter, box ui.Rect) {
			kit.DrawEmptyProjectFluid(pt, box, darkTheme, p, &pv.emptyFluid, a.pixelFluidEnv(c, disableMotion), surfaceHidden)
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
					if sc := a.shortcutDisplayFor("session.new"); sc != "" {
						btnTip += "  " + sc
					}
					btnH := a.wsCtrl().TouchControlSize(c, 36)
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
						agentFolderPlusIcon.StandardView(c, p.Accent).Shrink(0)
						ui.Text(c, btnLabel).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					btn.OnClick(func() {
						a.agentOpenProjectPicker(blk.ID)
					})
					if !a.wsCtrl().IsDesktopPlatform() && a.connectedProjectPickerServer(blk.ID) == "" {
						services := c.Services()
						qrBtn := kit.SettingsButton(c, "empty-scan-qr-"+blk.ID, p, tx.RemoteScanQR()).
							Height(btnH).Padding(0, 14).Radius(10).
							OnClick(a.openMobileQRScanner)
						pasteBtn := kit.SettingsButton(c, "empty-paste-pair-"+blk.ID, p, tx.RemotePastePairing()).
							Height(btnH).Padding(0, 14).Radius(10).
							OnClick(func() {
								a.subsystems.devices.PairRemoteHostFromInput(services.ReadClipboard())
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
		proj, ok := a.agentFindProject(a.agent.sidebarSearch.SelectedProjectID)
		if !ok {
			proj, _ = a.agentDefaultProject()
		}
		renderTitle(tx.AgentEmptyNoSessionTitle())
		ui.Text(c, tx.AgentEmptyNoSessionBody(kit.ProjectDisplayName(tx, proj))).FontSize(m.SmallFont).TextColor(tones.Secondary)
		ui.Row(c).Padding(4, 0, 0, 0).Gap(8).Wrap().Children(func() {
			emptyNewBtn := ui.ButtonBase(c.Key("empty-new-session-"+blk.ID)).
				Height(32).Padding(0, 14, 0, 12).Gap(7).
				AlignItems(ui.Center).Justify(ui.Center).Label(tx.AgentNewSession())
			disableEmptyPillMotion := a.agentMotionDisabled(c)
			kit.ApplyPillButtonSurface(emptyNewBtn, c, kit.PillButtonOpts{
				Palette:          p,
				Radius:           16,
				GlassMaterial:    a.material == 0,
				DisableMotion:    disableEmptyPillMotion,
				PressScaleTarget: 0.94,
			})
			emptyWarpSt := kit.AttachPillStarshipWarp(emptyNewBtn, c, kit.PillWarpOpts{
				Palette:       p,
				Radius:        16,
				GlassMaterial: a.material == 0,
				Motion:        kit.MotionMode(a.motion),
				DisableMotion: disableEmptyPillMotion,
			})
			emptyNewBtn.Children(func() {
				kit.RenderPillPixelKongIcon(c, 14, 14, t.Dark, p, emptyWarpSt, disableEmptyPillMotion)
				ui.Text(c, tx.AgentNewSession()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			emptyNewBtn.OnClick(func() {
				a.agentCreateSession(proj.ID, blk.ID)
			})
		})
	})
}
