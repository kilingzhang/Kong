package chat

import (
	"kong/internal/client/gateway"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

func (a *Controller) renderModelPickerEmptyState(c *ui.Context, fc *modelEffortFrameCtx, scopeLoading bool) {
	p, tones, surf, tx, st := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.st
	keyID, popSID, scope, q := fc.KeyID, fc.popSID, fc.Scope, fc.q
	if scopeLoading {
		ui.Row(c.Key("model-loading-"+keyID)).FillWidth().Padding(14, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ExplorerLoading()).FontSize(12).TextColor(tones.Tertiary)
		})
		return
	}
	if scope == ComposerScopeFavorites && q == "" {
		ui.Column(c.Key("model-fav-empty-"+keyID)).FillWidth().Padding(14, 10).Gap(8).
			AlignItems(ui.Start).Children(func() {
			ui.Text(c, tx.AgentModelFavoritesEmpty()).FontSize(12.5).FontWeight(500).TextColor(tones.Secondary)
			ui.Text(c, tx.ComposerPickerFavSubtitle()).FontSize(11.5).TextColor(tones.Tertiary)
			browseLbl := tx.ComposerPickerBrowseCurrentFmt(fc.activeAgentLabel)
			browseBtn := ui.ButtonBase(c.Key("model-fav-browse-agent-"+keyID)).
				Height(a.Host.TouchControlSize(c, 26)).Padding(0, 12).Radius(8).Gap(5).
				AlignItems(ui.Center).Justify(ui.Center).
				Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
				Label(browseLbl)
			if browseBtn.Pressed() {
				browseBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, browseBtn) {
				browseBtn.Background(surf.RowHover)
			}
			kit.ApplyTouchPressScale(c, browseBtn, 0.96, fc.DisableMotion)
			browseBtn.Children(func() {
				kit.EngineBrandIcon(fc.effEngine).DrawView(c, 12, p.Accent, 0, false).Shrink(0)
				ui.Text(c, browseLbl).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				kit.AgentChevronRight.StandardView(c, tones.Tertiary).Shrink(0)
			})
			browseBtn.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				fc.setScope(fc.effEngine, true)
			})
		})
		return
	}
	if scope == agentproto.EngineClaude && q == "" {
		clSt, _ := a.Host.ClaudeStatusForServer(popSID)
		ui.Column(c.Key("model-claude-empty-"+keyID)).FillWidth().Padding(14, 10).Gap(8).
			AlignItems(ui.Start).Children(func() {
			msg := tx.ClaudeStatusAuthRequired()
			if !clSt.Installed {
				msg = tx.ClaudeStatusMissingBinary()
			}
			ui.Text(c, msg).FontSize(12).TextColor(tones.Secondary)
			emptyBtnH := a.Host.TouchControlSize(c, 26)
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				if !clSt.Installed && popSID == gateway.LocalServerID {
					instBtn := ui.ButtonBase(c.Key("model-claude-install-"+keyID)).
						Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
						Background(p.Accent).Label(tx.ClaudeBannerInstallAction())
					kit.ApplyTouchPressScale(c, instBtn, 0.96, fc.DisableMotion)
					instBtn.Children(func() {
						ui.Text(c, tx.ClaudeBannerInstallAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
					})
					instBtn.OnClick(func() {
						a.Host.TouchHapticSelection(c)
						a.gwMgr.InstallExternalCLIBinaryAsync(agentproto.EngineClaude)
					})
				} else if clSt.Installed && clSt.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated {
					signBtn := ui.ButtonBase(c.Key("model-claude-signin-"+keyID)).
						Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
						Background(p.Accent).Label(tx.ClaudeBannerSignInAction())
					kit.ApplyTouchPressScale(c, signBtn, 0.96, fc.DisableMotion)
					signBtn.Children(func() {
						ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
					})
					signBtn.OnClick(func() {
						a.Host.TouchHapticSelection(c)
						a.Host.RunClaudeRPCForServer(popSID, "provider.auth.login", map[string]any{"driver": agentproto.EngineClaude}, 20*time.Second)
					})
				}
				setBtn := ui.ButtonBase(c.Key("model-claude-settings-"+keyID)).
					Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
					Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
					Label(tx.AgyBannerSettingsAction())
				kit.ApplyTouchPressScale(c, setBtn, 0.96, fc.DisableMotion)
				setBtn.Children(func() {
					ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				setBtn.OnClick(func() {
					a.Host.TouchHapticSelection(c)
					*st.Open = false
					*st.ListOpen = false
					a.Host.OpenDeviceSettingsForHost(popSID, "integrations")
				})
			})
		})
		return
	}
	if scope == agentproto.EngineAntigravity && q == "" {
		agySt, _ := a.AntigravityStatusForServer(popSID)
		ui.Column(c.Key("model-agy-empty-"+keyID)).FillWidth().Padding(14, 10).Gap(8).
			AlignItems(ui.Start).Children(func() {
			msg := tx.AgyStatusAuthRequired()
			if !agySt.Installed {
				msg = tx.AgyStatusMissingBinary()
			}
			ui.Text(c, msg).FontSize(12).TextColor(tones.Secondary)
			emptyBtnH := a.Host.TouchControlSize(c, 26)
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				if agySt.Installed && !agySt.Account.SignedIn {
					signBtn := ui.ButtonBase(c.Key("model-agy-signin-"+keyID)).
						Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
						Background(p.Accent).Label(tx.AgyBannerSignInAction())
					kit.ApplyTouchPressScale(c, signBtn, 0.96, fc.DisableMotion)
					signBtn.Children(func() {
						ui.Text(c, tx.AgyBannerSignInAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
					})
					signBtn.OnClick(func() {
						a.Host.TouchHapticSelection(c)
						a.Host.RunAntigravityAuthRPCForServer(popSID, "provider.auth.login", map[string]any{"driver": agentproto.EngineAntigravity}, 20*time.Second)
					})
				}
				setBtn := ui.ButtonBase(c.Key("model-agy-settings-"+keyID)).
					Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
					Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
					Label(tx.AgyBannerSettingsAction())
				kit.ApplyTouchPressScale(c, setBtn, 0.96, fc.DisableMotion)
				setBtn.Children(func() {
					ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				setBtn.OnClick(func() {
					a.Host.TouchHapticSelection(c)
					*st.Open = false
					*st.ListOpen = false
					a.Host.OpenDeviceSettingsForHost(popSID, "integrations")
				})
			})
		})
		return
	}
	if scope == agentproto.EngineCodex && q == "" {
		if inst, known := a.Host.EngineInstalledStatusForServer(popSID, agentproto.EngineCodex); known && !inst {
			ui.Column(c.Key("model-codex-empty-"+keyID)).FillWidth().Padding(14, 10).Gap(8).
				AlignItems(ui.Start).Children(func() {
				ui.Text(c, tx.CodexStatusMissingBinary()).FontSize(12).TextColor(tones.Secondary)
				setBtn := ui.ButtonBase(c.Key("model-codex-settings-"+keyID)).
					Height(a.Host.TouchControlSize(c, 26)).Padding(0, 12).Radius(8).Center().
					Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
					Label(tx.AgyBannerSettingsAction())
				kit.ApplyTouchPressScale(c, setBtn, 0.96, fc.DisableMotion)
				setBtn.Children(func() {
					ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				setBtn.OnClick(func() {
					a.Host.TouchHapticSelection(c)
					*st.Open = false
					*st.ListOpen = false
					a.Host.OpenDeviceSettingsForHost(popSID, "integrations")
				})
			})
			return
		}
	}
	ui.Row(c).Padding(12, 8).Children(func() {
		ui.Text(c, tx.AgentModelNoMatches()).FontSize(12).TextColor(tones.Tertiary)
	})
}

func (a *Controller) renderModelPickerRowsFooter(c *ui.Context, fc *modelEffortFrameCtx, scopeLoading bool) {
	p, tones, surf, tx, st := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.st
	keyID, popSID, scope := fc.KeyID, fc.popSID, fc.Scope
	if scopeLoading && len(fc.visibleRows) == 1 && fc.visibleRows[0].Value == "" {
		ui.Row(c.Key("model-loading-footer-"+keyID+"-"+scope)).FillWidth().Padding(6, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ExplorerLoading()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
		})
	}
	if fc.canCollapse {
		moreLbl := tx.AgentModelShowMore() + " ›"
		if *st.Expanded {
			moreLbl = "‹ " + tx.AgentModelShowLess()
		}
		moreBtn := ui.ButtonBase(c.Key("model-show-more-"+keyID)).
			FillWidth().MinHeight(a.Host.TouchControlSize(c, 26)).Radius(8).Padding(0, 8).
			AlignItems(ui.Center).Justify(ui.Center).Label(moreLbl)
		if moreBtn.Pressed() {
			moreBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, moreBtn) {
			moreBtn.Background(surf.RowHover)
		}
		kit.ApplyTouchPressScale(c, moreBtn, 0.97, fc.DisableMotion)
		moreBtn.Children(func() { ui.Text(c, moreLbl).FontSize(11.5).TextColor(tones.Secondary).SingleLine() })
		moreBtn.OnClick(func() {
			a.Host.TouchHapticSelection(c)
			*st.Expanded = !*st.Expanded
		})
	}
	if fc.q == "" && kit.IsSecondaryOptionalCLIDriver(scope) {
		a.gwMgr.EnsureExtCLIMaps()
		loadingKey := a.gwMgr.ExternalEngineModelsKey(popSID, scope)
		isLoading := a.State.BinExtB.ExtModelsLoading[loadingKey]
		refreshLbl := tx.ExtCliRefreshModelsAction()
		refreshBtn := ui.ButtonBase(c.Key("model-ext-refresh-"+keyID+"-"+scope)).
			FillWidth().MinHeight(a.Host.TouchControlSize(c, 26)).Radius(8).Padding(0, 8).
			AlignItems(ui.Center).Justify(ui.Center).Label(refreshLbl).Disabled(isLoading)
		if isLoading {
			refreshBtn.Opacity(0.5)
		} else if refreshBtn.Pressed() {
			refreshBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, refreshBtn) {
			refreshBtn.Background(surf.RowHover)
		}
		kit.ApplyTouchPressScale(c, refreshBtn, 0.97, fc.DisableMotion)
		refreshBtn.Children(func() { ui.Text(c, refreshLbl).FontSize(11.5).TextColor(tones.Tertiary).SingleLine() })
		refreshBtn.OnClick(func() {
			a.Host.TouchHapticSelection(c)
			a.gwMgr.RefreshExternalEngineModelsAsync(popSID, scope, true)
		})
	}
}

func (a *Controller) renderModelPickerRows(c *ui.Context, fc *modelEffortFrameCtx) {
	p, tones, surf, tx, props, st := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.props, fc.st
	keyID, scope, q := fc.KeyID, fc.Scope, fc.q
	scopeLoading := q == "" && scope != ComposerScopeFavorites && scope != ComposerScopeOrchestration && a.Host.ModelCatalogLoadingForEngine(fc.popSID, scope)
	if len(fc.visibleRows) == 0 {
		a.renderModelPickerEmptyState(c, fc, scopeLoading)
		return
	}
	rowH, starSize, rowPadEnd, itemRadius, itemPadX, itemGap := float32(30), float32(26), float32(12), float32(6), float32(8), float32(6)
	labelFontSize, subFontSize := float32(12.5), float32(11)
	if fc.sheet {
		rowH, starSize, rowPadEnd, itemRadius, itemPadX, itemGap = 46, 44, 8, 10, 10, 8
		labelFontSize, subFontSize = 14, 12
	}
	maxHotkeys := 4
	if scope == ComposerScopeFavorites || q != "" {
		maxHotkeys = 9
	}
	hotkeyIdx := 0
	for _, row := range fc.visibleRows {
		isActive := false
		if row.IsOrchestration {
			isActive = row.Value == props.activeOrchestrationID
		} else {
			isActive = props.activeOrchestrationID == "" && row.Engine == fc.effEngine && row.Value == fc.EffModel
		}
		isFav := a.gwMgr.IsFavoriteEngineModelForServer(fc.popSID, row.Engine, row.Value)
		slugSuffix := row.Value
		if slugSuffix == "" {
			slugSuffix = "default"
		}
		keySuffix := row.Engine + "-" + slugSuffix
		rEng, rVal, lockedRow := row.Engine, row.Value, row.LockedOther
		showShortcut := ""
		if !fc.sheet && !lockedRow && hotkeyIdx < maxHotkeys {
			showShortcut = kit.PlatformCmdKeyText("⌘", "Ctrl+") + strconv.Itoa(hotkeyIdx+1)
			hotkeyIdx++
		}
		curRowH := rowH
		if row.Subtitle != "" {
			curRowH = 44
			if fc.sheet {
				curRowH = 56
			}
		}
		ui.Row(c.Key("model-row-" + keyID + "-" + keySuffix)).FillWidth().MinHeight(curRowH).PaddingEnd(rowPadEnd).Gap(2).AlignItems(ui.Center).Children(func() {
			item := ui.ButtonBase(c.Key("model-opt-"+keyID+"-"+keySuffix)).
				MinHeight(curRowH).Grow(1).MinWidth(0).Radius(itemRadius).Padding(0, itemPadX).Gap(itemGap).
				AlignItems(ui.Center).Justify(ui.Start).
				Role(ui.RoleOption).Label(row.Label).AccessSelected(isActive).Disabled(lockedRow)
			if lockedRow {
				item.Opacity(0.42).Tooltip(tx.ComposerPickerAgentLockedFmt(fc.activeAgentLabel))
			} else if item.Pressed() {
				item.Background(p.Pressed)
				if !fc.DisableMotion && !kit.UsesTouchControls(c) {
					item.Scale(0.99, 0.99)
				}
			} else if isActive {
				item.Background(surf.RowSelected)
				if fc.sheet {
					item.Border(0.5, p.Accent.Alpha(0.28))
				}
			} else if kit.TouchHover(c, item) {
				item.Background(surf.RowSelected)
			}
			item.Children(func() {
				iconCol := tones.Secondary
				if isActive {
					iconCol = p.Accent
				}
				if row.IsOrchestration {
					row.AgentIcon.StandardView(c, iconCol).Shrink(0)
				} else if row.ShowAgent {
					row.AgentIcon.DrawView(c, 13, iconCol, 0, false).Shrink(0)
				} else if row.Value == "" {
					kit.AgentSparkIcon.StandardView(c, p.Accent).Shrink(0)
				} else {
					row.AgentIcon.DrawView(c, 12.5, iconCol, 0, false).Shrink(0)
				}
				if row.Subtitle != "" {
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
							lbl := ui.Text(c, row.Label).FontSize(labelFontSize).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.Text)
							if isActive {
								lbl.FontWeight(600)
								kit.AgentCheckIcon.StandardView(c, p.Accent).Shrink(0)
							}
						})
						ui.Text(c, row.Subtitle).FontSize(subFontSize).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
					})
				} else {
					lbl := ui.Text(c, row.Label).FontSize(labelFontSize).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.Text)
					if isActive {
						lbl.FontWeight(600)
						kit.AgentCheckIcon.StandardView(c, p.Accent).Shrink(0)
					}
					ui.Box(c).Grow(1).MinWidth(4)
				}
				if row.ShowAgent {
					ui.Text(c, row.AgentLabel).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				}
				if agentSliceHasModality(row.Modalities, "image") {
					ui.Box(c.Key("model-mod-vis-" + keyID + "-" + keySuffix)).Shrink(0).
						Label(tx.AgentModalityVision()).Tooltip(tx.AgentModalityVision()).Children(func() { kit.AgentVisionIcon.StandardView(c, tones.Tertiary) })
				}
				if agentSliceHasModality(row.Modalities, "audio") {
					ui.Box(c.Key("model-mod-aud-" + keyID + "-" + keySuffix)).Shrink(0).
						Label(tx.AgentModalityAudio()).Tooltip(tx.AgentModalityAudio()).Children(func() { kit.AudioWaveIcon.StandardView(c, tones.Tertiary) })
				}
				if showShortcut != "" {
					ui.Text(c, showShortcut).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
				}
			})
			item.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				*fc.searchFocused = false
				if props.OnSelectModel != nil {
					props.OnSelectModel(rEng, rVal, fc.sheet)
				}
			})
			if row.IsOrchestration && props.onConfigureOrchestration != nil {
				cfgBtn := ui.ButtonBase(c.Key("model-orch-cfg-"+keyID+"-"+keySuffix)).
					Size(starSize, starSize).Radius(8).Center().Shrink(0).
					Label(tx.SchedOrcConfigureRolesAction()).Tooltip(tx.SchedOrcConfigureRolesAction())
				if cfgBtn.Pressed() {
					cfgBtn.Background(p.Pressed)
				} else if kit.TouchHover(c, cfgBtn) {
					cfgBtn.Background(surf.RowHover)
				}
				kit.ApplyTouchPressScale(c, cfgBtn, 0.90, fc.DisableMotion)
				cfgBtn.Children(func() { kit.SettingsIcon.StandardView(c, tones.Tertiary) }).OnClick(func() {
					a.Host.TouchHapticSelection(c)
					*st.Open = false
					*st.ListOpen = false
					*st.Query = ""
					props.onConfigureOrchestration()
				})
			}
			starLbl, starIcon, starCol := tx.AgentModelFavoriteAdd(), kit.AgentStarOutlineIcon, tones.Tertiary
			if isFav {
				starLbl, starIcon, starCol = tx.AgentModelFavoriteRemove(), kit.AgentStarFilledIcon, p.Accent
			}
			starBtn := ui.ButtonBase(c.Key("model-star-"+keyID+"-"+keySuffix)).
				Size(starSize, starSize).Radius(8).Center().Shrink(0).
				Label(starLbl).Tooltip(starLbl).AccessSelected(isFav)
			if starBtn.Pressed() {
				starBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, starBtn) {
				starBtn.Background(surf.RowHover)
			}
			kit.ApplyTouchPressScale(c, starBtn, 0.88, fc.DisableMotion)
			starBtn.Children(func() { starIcon.StandardView(c, starCol) })
			starBtn.OnClick(func() {
				a.Host.TouchHapticLight(c)
				a.gwMgr.ToggleFavoriteEngineModelForServer(fc.popSID, rEng, rVal)
			})
		})
	}
	a.renderModelPickerRowsFooter(c, fc, scopeLoading)
}

func (a *Controller) renderModelEffortMobileSheet(c *ui.Context, fc *modelEffortFrameCtx, anchor, panel ui.Element) {
	p, tones, surf, tx, props, st := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.props, fc.st
	keyID := fc.KeyID
	renderSheetScopePills := func() {
		scopeScrollSt := ui.Local(c.Root(), "model-sheet-scope-st-"+keyID, func() ui.ScrollState { return ui.ScrollState{} })
		sc := ui.ScrollHorizontal(c.Key("model-sheet-scope-scroll-"+keyID)).FillWidth().Margin(0, -14).
			TrackScroll(scopeScrollSt).ScrollbarAxes(false, false)
		kit.ApplyHorizontalScrollFadeMask(sc, scopeScrollSt)
		sc.Children(func() {
			ui.Row(c).Gap(6).Padding(2, 14).AlignItems(ui.Center).Children(func() {
				renderSheetPill := func(pillKey, scopeID, label string, icon kit.IconRef, isStar bool, badge int, locked bool) {
					active := fc.Scope == scopeID && fc.q == ""
					pill := ui.ButtonBase(c.Key(pillKey)).Height(34).Padding(0, 12).Radius(17).Gap(5).
						Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
						Label(label).AccessSelected(active).Disabled(locked)
					iconCol, txtCol := tones.Tertiary, tones.Secondary
					if locked {
						pill.Opacity(0.42)
					} else if pill.Pressed() {
						pill.Background(p.Pressed)
						txtCol = p.Text
					} else if active {
						pill.Background(surf.SegmentActiveBg).Border(1, p.Accent.Alpha(0.35))
						iconCol, txtCol = p.Accent, p.Text
					} else {
						pill.Background(surf.SegmentTrackBg)
					}
					if !locked {
						kit.ApplyTouchPressScale(c, pill, 0.95, fc.DisableMotion)
					}
					pill.Children(func() {
						if isStar {
							icon.StandardView(c, iconCol).Shrink(0)
						} else {
							icon.DrawView(c, 13, iconCol, 0, false).Shrink(0)
						}
						lbl := ui.Text(c, label).FontSize(12.5).SingleLine().TextColor(txtCol)
						if active {
							lbl.FontWeight(600)
						}
						if badge > 0 {
							ui.Text(c, strconv.Itoa(badge)).FontSize(11).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine()
						}
					})
					pill.OnClick(func() {
						a.Host.TouchHapticSelection(c)
						*st.Query = ""
						*fc.searchFocused = false
						fc.setScope(scopeID, true)
					})
				}
				favStar := kit.AgentStarOutlineIcon
				if fc.usableFavCount > 0 || fc.Scope == ComposerScopeFavorites {
					favStar = kit.AgentStarFilledIcon
				}
				renderSheetPill("model-sheet-fav-"+keyID, ComposerScopeFavorites, tx.AgentModelFavorites(), favStar, true, len(fc.favRows), false)
				if fc.hasOrchestrations {
					renderSheetPill("model-sheet-orch-"+keyID, ComposerScopeOrchestration, tx.ComposerPickerOrchestration(), kit.AgentPlanRunIcon, true, len(props.orchestrations), false)
				}
				orderedAgents := make([]ComposerAgentSpec, 0, len(fc.agents))
				for _, ag := range fc.agents {
					if ag.ID == fc.effEngine {
						orderedAgents = append(orderedAgents, ag)
					}
				}
				for _, ag := range fc.agents {
					if ag.ID != fc.effEngine {
						orderedAgents = append(orderedAgents, ag)
					}
				}
				for _, ag := range orderedAgents {
					locked := !fc.CanSwitchEngine && ag.ID != fc.effEngine
					renderSheetPill("model-sheet-ag-"+keyID+"-"+ag.ID, ag.ID, ag.Label, ag.Icon, false, 0, locked)
				}
			})
		})
	}

	if a.Host.Viewport().IsShort() && a.Host.Viewport().UsableW >= 540 {
		ui.Row(c.Key("model-effort-sheet-landscape-" + keyID)).FillWidth().Grow(1).MinHeight(0).Gap(14).Children(func() {
			ui.Scroll(c.Key("model-effort-land-left-" + keyID)).WidthPercent(44).FillHeight().MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Gap(8).Padding(0, 0, 8, 0).Children(func() { a.renderModelEffortSection(c, fc, anchor, panel, false) })
			})
			ui.Box(c).Width(0.5).FillHeight().Shrink(0).Background(surf.PopoverBorder)
			ui.Column(c.Key("model-effort-land-right-" + keyID)).Grow(1).MinWidth(0).FillHeight().MinHeight(0).Gap(8).Children(func() {
				renderSheetScopePills()
				a.renderModelPickerSearchBar(c, fc)
				ui.Scroll(c.Key("model-effort-land-rows-" + keyID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Gap(3).Padding(0, 0, 8, 0).Children(func() { a.renderModelPickerRows(c, fc) })
				})
			})
		})
		return
	}

	ui.Column(c.Key("model-effort-sheet-top-" + keyID)).FillWidth().Shrink(0).Gap(8).Children(func() {
		if !fc.sheetSearchActive {
			a.renderModelEffortSection(c, fc, anchor, panel, false)
			ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder)
			renderSheetScopePills()
		}
		a.renderModelPickerSearchBar(c, fc)
	})
	ui.Scroll(c.Key("model-effort-sheet-scroll-"+keyID)).FillWidth().Grow(1).MinHeight(0).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Gap(4).Padding(2, 0, 14, 0).Children(func() { a.renderModelPickerRows(c, fc) })
	})
}

func (a *Controller) renderModelPickerAgentRail(c *ui.Context, fc *modelEffortFrameCtx, railW, panelMaxH float32) {
	p, tones, surf, tx, props, st := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.props, fc.st
	keyID := fc.KeyID
	ui.Column(c.Key("model-picker-rail-"+keyID)).Width(railW).Shrink(0).
		Padding(7, 6).Gap(4).
		Background(p.SurfaceSubtle.Alpha(0.45)).
		BorderWidth(0, 1, 0, 0).BorderColor(surf.PopoverBorder).Children(func() {
		if props.activeOrchestrationID == "" {
			backLbl := tx.ComposerPickerBackEffort()
			if effortShort := kit.AgentEffortLabel(tx, fc.ShownEffort); effortShort != "" {
				backLbl = tx.ComposerPickerBackEffortFmt(effortShort)
			}
			backBtn := ui.ButtonBase(c.Key("model-back-effort-"+keyID)).
				FillWidth().Height(26).Padding(0, 6).Radius(6).Gap(3).
				AlignItems(ui.Center).Justify(ui.Start).Label(backLbl)
			if backBtn.Pressed() {
				backBtn.Background(p.Pressed)
			} else if backBtn.Hovered() {
				backBtn.Background(surf.RowHover)
			}
			backBtn.Children(func() {
				kit.RenderDisclosureChevron(c, 11, 0.85, 180, tones.Tertiary)
				ui.Text(c, backLbl).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
			backBtn.OnClick(func() {
				*st.ListOpen = false
				*st.Query = ""
			})
			ui.Box(c).Height(1).FillWidth().Margin(1, 2).Background(surf.PopoverBorder)
		}

		favActive := fc.Scope == ComposerScopeFavorites && fc.q == ""
		favBtn := ui.ButtonBase(c.Key("model-tab-fav-"+keyID)).
			FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).
			AlignItems(ui.Center).Justify(ui.Start).
			Label(tx.AgentModelFavorites()).AccessSelected(favActive)
		favIcon, favIconCol, favTxtCol := kit.AgentStarOutlineIcon, tones.Tertiary, tones.Secondary
		if len(fc.favRows) > 0 || favActive {
			favIcon = kit.AgentStarFilledIcon
		}
		if favActive {
			favBtn.Background(surf.SegmentActiveBg)
			favIconCol, favTxtCol = p.Accent, p.Text
		} else if len(fc.favRows) > 0 {
			favIconCol = p.Accent.Alpha(0.85)
		}
		if !favActive && favBtn.Pressed() {
			favBtn.Background(p.Pressed)
		} else if !favActive && favBtn.Hovered() {
			favBtn.Background(surf.RowHover)
		}
		favBtn.Children(func() {
			favIcon.StandardView(c, favIconCol).Shrink(0)
			lbl := ui.Text(c, tx.AgentModelFavorites()).FontSize(12).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(favTxtCol)
			if favActive {
				lbl.FontWeight(600)
			}
			ui.Box(c).Grow(1)
			if len(fc.favRows) > 0 {
				ui.Text(c, strconv.Itoa(len(fc.favRows))).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
		})
		favBtn.OnClick(func() {
			*st.Query = ""
			fc.setScope(ComposerScopeFavorites, true)
		})

		if fc.hasOrchestrations {
			orchActiveTab := fc.Scope == ComposerScopeOrchestration && fc.q == ""
			orchBound := props.activeOrchestrationID != ""
			orchBtn := ui.ButtonBase(c.Key("model-tab-orch-"+keyID)).
				FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).
				AlignItems(ui.Center).Justify(ui.Start).
				Label(tx.ComposerPickerOrchestration()).AccessSelected(orchActiveTab)
			orchIconCol, orchTxtCol := tones.Secondary, tones.Secondary
			if orchActiveTab {
				orchBtn.Background(surf.SegmentActiveBg)
				orchIconCol, orchTxtCol = p.Accent, p.Text
			} else if orchBtn.Pressed() {
				orchBtn.Background(p.Pressed)
			} else if orchBtn.Hovered() {
				orchBtn.Background(surf.RowHover)
			}
			orchBtn.Children(func() {
				kit.AgentPlanRunIcon.StandardView(c, orchIconCol).Shrink(0)
				lbl := ui.Text(c, tx.ComposerPickerOrchestration()).FontSize(12).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(orchTxtCol)
				if orchActiveTab {
					lbl.FontWeight(600)
				}
				ui.Box(c).Grow(1)
				if orchBound {
					ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent).Shrink(0)
				}
			})
			orchBtn.OnClick(func() {
				*st.Query = ""
				fc.setScope(ComposerScopeOrchestration, true)
			})
		}

		ui.Row(c).FillWidth().Padding(5, 8, 1, 8).Children(func() {
			ui.Text(c, tx.ComposerPickerAgentsSection()).FontSize(10.5).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
		})
		railMaxH := max(float32(84), panelMaxH-106)
		if fc.hasOrchestrations {
			railMaxH = max(float32(72), panelMaxH-138)
		}
		ui.Scroll(c.Key("model-picker-agent-scroll-" + keyID)).FillWidth().Grow(1).MinHeight(0).MaxHeight(railMaxH).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, ag := range fc.agents {
					agSpec := ag
					agSelected := fc.Scope == agSpec.ID && fc.q == ""
					agBound := props.activeOrchestrationID == "" && agSpec.ID == fc.effEngine
					locked := !fc.CanSwitchEngine && agSpec.ID != fc.effEngine
					agBtn := ui.ButtonBase(c.Key("composer-agent-rail-"+keyID+"-"+agSpec.ID)).
						FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).
						AlignItems(ui.Center).Justify(ui.Start).
						Label(agSpec.Label).AccessSelected(agSelected).Disabled(locked)
					iconCol, txtCol := tones.Secondary, tones.Secondary
					if locked {
						agBtn.Opacity(0.40).Tooltip(tx.ComposerPickerAgentLockedFmt(fc.activeAgentLabel))
					} else if agSelected {
						agBtn.Background(surf.SegmentActiveBg)
						iconCol, txtCol = p.Accent, p.Text
					} else if agBtn.Pressed() {
						agBtn.Background(p.Pressed)
					} else if agBtn.Hovered() {
						agBtn.Background(surf.RowHover)
					}
					agBtn.Children(func() {
						agSpec.Icon.DrawView(c, 13, iconCol, 0, false).Shrink(0)
						lbl := ui.Text(c, agSpec.Label).FontSize(12).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(txtCol)
						if agSelected {
							lbl.FontWeight(600)
						}
						ui.Box(c).Grow(1)
						if agBound {
							ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent).Shrink(0)
						}
					})
					agBtn.OnClick(func() {
						*st.Query = ""
						fc.setScope(agSpec.ID, true)
					})
				}
			})
		})
	})
}

func (a *Controller) renderModelPickerDesktopSplit(c *ui.Context, fc *modelEffortFrameCtx, anchor, panel ui.Element) {
	surf, tx, props, st := fc.Surf, fc.Tx, fc.props, fc.st
	winW, winH := c.Size()
	type modelSplitWidthCacheKey struct{ keyID string }
	type modelSplitWidthCache struct {
		agentsLen     int
		firstAgent    string
		rowsLen       int
		firstRow      string
		lastRow       string
		hasOrc        bool
		hasConfigOrc  bool
		railW         float32
		rawPanelW     float32
	}
	wCache := ui.Local(c.Root(), modelSplitWidthCacheKey{keyID: fc.KeyID}, func() modelSplitWidthCache {
		return modelSplitWidthCache{}
	})
	firstAg, firstRow, lastRow := "", "", ""
	if len(fc.agents) > 0 {
		firstAg = fc.agents[0].Label
	}
	if len(fc.visibleRows) > 0 {
		firstRow = fc.visibleRows[0].Label
		lastRow = fc.visibleRows[len(fc.visibleRows)-1].Label
	}
	hasCfgOrc := props.onConfigureOrchestration != nil
	if wCache.rawPanelW <= 0 ||
		wCache.agentsLen != len(fc.agents) ||
		wCache.firstAgent != firstAg ||
		wCache.rowsLen != len(fc.visibleRows) ||
		wCache.firstRow != firstRow ||
		wCache.lastRow != lastRow ||
		wCache.hasOrc != fc.hasOrchestrations ||
		wCache.hasConfigOrc != hasCfgOrc {
		railW := float32(138)
		measureRailLabel := func(lbl string) {
			if lbl == "" {
				return
			}
			w, _ := c.MeasureText(0, ui.Span{Text: lbl, Size: 12, Weight: 600})
			if need := w + 70; need > railW {
				railW = need
			}
		}
		measureRailLabel(tx.AgentModelFavorites())
		if fc.hasOrchestrations {
			measureRailLabel(tx.ComposerPickerOrchestration())
		}
		for _, ag := range fc.agents {
			measureRailLabel(ag.Label)
		}
		if railW > 180 {
			railW = 180
		}

		rawPanelW := max(float32(512), railW+374)
		for _, row := range fc.visibleRows {
			lblW, _ := c.MeasureText(0, ui.Span{Text: row.Label, Size: 12.5, Weight: 600})
			textW := lblW
			if row.Subtitle != "" {
				if subW, _ := c.MeasureText(0, ui.Span{Text: row.Subtitle, Size: 11}); subW > textW {
					textW = subW
				}
			}
			rowNeed := railW + 122 + textW
			if row.IsOrchestration && hasCfgOrc {
				rowNeed += 28
			}
			if row.ShowAgent && row.AgentLabel != "" {
				agW, _ := c.MeasureText(0, ui.Span{Text: row.AgentLabel, Size: 10.5})
				rowNeed += agW + 6
			}
			if agentSliceHasModality(row.Modalities, "image") {
				rowNeed += 20
			}
			if agentSliceHasModality(row.Modalities, "audio") {
				rowNeed += 20
			}
			rowNeed += 26
			if rowNeed > rawPanelW {
				rawPanelW = rowNeed
			}
		}
		*wCache = modelSplitWidthCache{
			agentsLen:    len(fc.agents),
			firstAgent:   firstAg,
			rowsLen:      len(fc.visibleRows),
			firstRow:     firstRow,
			lastRow:      lastRow,
			hasOrc:       fc.hasOrchestrations,
			hasConfigOrc: hasCfgOrc,
			railW:        railW,
			rawPanelW:    rawPanelW,
		}
	}
	railW := wCache.railW
	panelMaxH := min(float32(396), max(float32(256), winH*0.58))
	panelMaxW := max(float32(512), min(float32(840), winW-24))
	panelW := min(wCache.rawPanelW, panelMaxW)
	panel.Row().Width(panelW).MaxWidthPercent(95).MaxHeight(panelMaxH).AlignItems(ui.Stretch).Margin(4, 0, 4, 0).Padding(0).Gap(0).Radius(14).Clip().
		Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
		Shadow(0, 8, 26, 0, ui.RGBA(0, 0, 0, 0.24)).AttachEdgeMargin(10).
		AttachTo(anchor, fc.AttachFrom, fc.AttachTo).
		Label(tx.AgentModelPickerLabel())
	now := c.Now()

	a.renderModelPickerAgentRail(c, fc, railW, panelMaxH)

	rightPane := ui.Column(c.Key("model-picker-right-"+fc.KeyID)).Grow(1).MinWidth(0).Padding(7, 6, 7, 8).Gap(6)
	if !fc.DisableMotion && !(*st.StageChangedAt).IsZero() {
		elapsed := now.Sub(*st.StageChangedAt).Seconds()
		if elapsed >= 0 && elapsed < 0.11 {
			tFrac := float32(1 - math.Pow(1-elapsed/0.11, 2))
			rightPane.Opacity(0.76 + 0.24*tFrac)
			c.AnimationFrame()
		} else {
			*st.StageChangedAt = time.Time{}
		}
	}
	rightPane.Children(func() {
		a.renderModelPickerSearchBar(c, fc)
		scrollMaxH := max(float32(96), panelMaxH-52)
		ui.Scroll(c.Key("model-picker-scroll-" + fc.KeyID)).FillWidth().Grow(1).MinHeight(0).MaxHeight(scrollMaxH).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() { a.renderModelPickerRows(c, fc) })
		})
	})
}

func (a *Controller) RenderModelEffortPopoverCore(
	c *ui.Context, t *ui.Theme, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	anchor ui.Element, props ModelEffortPickerProps,
) {
	st := props.State
	if st.Open == nil || st.ListOpen == nil || st.Query == nil || st.Scope == nil || st.FavOnly == nil || st.Expanded == nil || st.OpenedAt == nil || st.StageChangedAt == nil || st.EffortSlider == nil {
		return
	}
	surf := a.Host.AgentSurfaces(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	keyID := props.KeyID
	attachFrom, attachTo := props.AttachFrom, props.AttachTo
	if attachFrom == 0 && attachTo == 0 {
		attachFrom, attachTo = ui.AnchorTopEnd, ui.AnchorBottomEnd
	}
	searchFocused := ui.Local(c.Root(), "model-picker-search-focus-"+keyID, func() bool { return false })
	if !*st.Open {
		*searchFocused = false
	}
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: "model-effort-sheet-" + keyID, Open: st.Open, Title: tx.AgentModelPickerLabel(),
		SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, OnOpenSheet: func() {
			*searchFocused = false
			a.Host.BlurFocusedInputs(c)
		}}, func(panel ui.Element, sheet bool) {
		if !*st.Open {
			*searchFocused = false
		}
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			*st.Open = false
			*st.ListOpen = false
			*st.Query = ""
			*searchFocused = false
		})

		effEngine, effModel, shownEffort := props.Engine, props.Model, props.ShownEffort
		canSwitchEngine, popSID := props.CanSwitchEngine, props.ServerID
		agents := a.AvailableComposerAgents(tx, popSID)
		if effEngine != "" {
			hasEff := false
			for _, ag := range agents {
				if ag.ID == effEngine {
					hasEff = true
					break
				}
			}
			if !hasEff {
				allowUnlisted := !canSwitchEngine || strings.HasPrefix(props.KeyID, "profile-") || props.KeyID == "sched-task"
				if !allowUnlisted {
					inst, known := a.Host.EngineInstalledStatusForServer(popSID, effEngine)
					allowUnlisted = inst || (!known && !kit.IsSecondaryOptionalCLIDriver(effEngine))
				}
				if allowUnlisted {
					agents = append(agents, ComposerAgentSpec{
						ID: effEngine, Label: a.Host.EngineDisplayLabel(tx, effEngine),
						Icon: kit.EngineBrandIcon(effEngine), Installed: true,
					})
				}
			}
		}
		extraByID := make(map[string]ComposerAgentSpec, len(props.extraAgents))
		for _, ex := range props.extraAgents {
			dup := false
			for _, ag := range agents {
				if ag.ID == ex.ID {
					dup = true
					break
				}
			}
			if !dup {
				agents = append(agents, ex)
			}
			extraByID[ex.ID] = ex
		}
		activeAgentLabel := a.Host.EngineDisplayLabel(tx, effEngine)
		if ex, ok := extraByID[effEngine]; ok && ex.Label != "" {
			activeAgentLabel = ex.Label
		}
		hasOrchestrations := len(props.orchestrations) > 0
		favRows := a.FavoriteComposerModelRows(tx, popSID, canSwitchEngine, effEngine)
		if hasOrchestrations {
			for _, orow := range props.orchestrations {
				if a.gwMgr.IsFavoriteEngineModelForServer(popSID, ComposerScopeOrchestration, orow.Value) {
					orow.ShowAgent = true
					orow.LockedOther = false
					favRows = append(favRows, orow)
				}
			}
		}
		if props.agentModelsFn != nil && len(props.extraAgents) > 0 {
			for _, ex := range props.extraAgents {
				for _, row := range props.agentModelsFn(ex.ID) {
					if a.gwMgr.IsFavoriteEngineModelForServer(popSID, row.Engine, row.Value) {
						row.ShowAgent = true
						row.LockedOther = !canSwitchEngine && row.Engine != effEngine
						favRows = append(favRows, row)
					}
				}
			}
		}
		usableFavCount := 0
		for _, fr := range favRows {
			if !fr.LockedOther {
				usableFavCount++
			}
		}
		setScope := func(nextScope string, viaPointer bool) {
			a.EnsureModelCatalogForScopeAsync(popSID, nextScope)
			if *st.Scope == nextScope {
				return
			}
			*st.Scope = nextScope
			*st.FavOnly = nextScope == ComposerScopeFavorites
			*st.Expanded = false
			if viaPointer && !disableMotion {
				*st.StageChangedAt = c.Now()
			} else {
				*st.StageChangedAt = time.Time{}
			}
		}

		fc := &modelEffortFrameCtx{
			T: t, P: p, Tones: tones, Surf: surf, Tx: tx,
			props: props, st: st,
			AttachFrom: attachFrom, AttachTo: attachTo, KeyID: keyID, popSID: popSID,
			effEngine: effEngine, EffModel: effModel, ShownEffort: shownEffort,
			activeAgentLabel: activeAgentLabel, sheet: sheet,
			CanSwitchEngine: canSwitchEngine, hasOrchestrations: hasOrchestrations,
			DisableMotion: disableMotion, usableFavCount: usableFavCount,
			agents: agents, extraByID: extraByID, favRows: favRows,
			searchFocused: searchFocused, setScope: setScope,
		}
		a.resolveModelEffortCandidates(c, fc)
		a.bindModelEffortShortcuts(c, fc)

		if sheet {
			a.renderModelEffortMobileSheet(c, fc, anchor, panel)
			return
		}
		if !*st.ListOpen && props.activeOrchestrationID == "" {
			a.renderModelEffortSection(c, fc, anchor, panel, true)
			return
		}
		a.renderModelPickerDesktopSplit(c, fc, anchor, panel)
	})
}

func FirstSingleLine(s string) string {
	for _, rawLine := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if trimmed == "" {
			continue
		}
		return strings.Join(strings.Fields(trimmed), " ")
	}
	return ""
}

func formatDurationSeconds(ms int64) string {
	if ms <= 0 {
		return "0"
	}
	sec := int(math.Round(float64(ms) / 1000.0))
	if sec < 1 {
		sec = 1
	}
	return strconv.Itoa(sec)
}
