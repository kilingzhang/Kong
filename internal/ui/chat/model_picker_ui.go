package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

func (a *Controller) renderModelPickerEmptyState(c *ui.Context, fc *modelEffortFrameCtx, scopeLoading bool, viewH float32) {
	p, tones, surf, tx, st := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.st
	keyID, popSID, scope, q := fc.KeyID, fc.popSID, fc.Scope, fc.q
	if scopeLoading {
		ui.Row(c.Key("model-loading-"+keyID)).FillWidth().Padding(14, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ExplorerLoading()).FontSize(kit.FontLabel).TextColor(tones.Tertiary)
		})
		return
	}
	if scope == ComposerScopeFavorites && q == "" {
		ui.Column(c.Key("model-fav-empty-"+keyID)).FillWidth().MinHeight(max(float32(48), viewH)).
			Padding(0, 10).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, tx.AgentModelFavoritesEmpty()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).TextAlign(ui.Center)
			ui.Text(c, tx.ComposerPickerFavSubtitle()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).TextAlign(ui.Center)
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
				ui.Text(c, browseLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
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
		ui.Column(c.Key("model-claude-empty-"+keyID)).FillWidth().MinHeight(max(float32(48), viewH)).
			Padding(0, 10).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			msg := tx.ClaudeStatusAuthRequired()
			if !clSt.Installed {
				msg = tx.ClaudeStatusMissingBinary()
			}
			ui.Text(c, msg).FontSize(kit.FontLabel).TextColor(tones.Secondary).TextAlign(ui.Center)
			emptyBtnH := a.Host.TouchControlSize(c, 26)
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if !clSt.Installed && popSID == kit.LocalServerID {
					instBtn := ui.ButtonBase(c.Key("model-claude-install-"+keyID)).
						Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
						Background(p.Accent).Label(tx.ClaudeBannerInstallAction())
					kit.ApplyTouchPressScale(c, instBtn, 0.96, fc.DisableMotion)
					instBtn.Children(func() {
						ui.Text(c, tx.ClaudeBannerInstallAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.AccentOnSolid).SingleLine()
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
						ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.AccentOnSolid).SingleLine()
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
					ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
				setBtn.OnClick(func() {
					a.Host.TouchHapticSelection(c)
					*st.Open = false
					*st.ListOpen = false
					a.Host.OpenDeviceSettingsForHost(popSID, "agents")
				})
			})
		})
		return
	}
	if scope == agentproto.EngineAntigravity && q == "" {
		agySt, _ := a.AntigravityStatusForServer(popSID)
		ui.Column(c.Key("model-agy-empty-"+keyID)).FillWidth().MinHeight(max(float32(48), viewH)).
			Padding(0, 10).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			msg := tx.AgyStatusAuthRequired()
			if !agySt.Installed {
				msg = tx.AgyStatusMissingBinary()
			}
			ui.Text(c, msg).FontSize(kit.FontLabel).TextColor(tones.Secondary).TextAlign(ui.Center)
			emptyBtnH := a.Host.TouchControlSize(c, 26)
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				if agySt.Installed && !agySt.Account.SignedIn {
					signBtn := ui.ButtonBase(c.Key("model-agy-signin-"+keyID)).
						Height(emptyBtnH).Padding(0, 12).Radius(8).Center().
						Background(p.Accent).Label(tx.AgyBannerSignInAction())
					kit.ApplyTouchPressScale(c, signBtn, 0.96, fc.DisableMotion)
					signBtn.Children(func() {
						ui.Text(c, tx.AgyBannerSignInAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.AccentOnSolid).SingleLine()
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
					ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
				setBtn.OnClick(func() {
					a.Host.TouchHapticSelection(c)
					*st.Open = false
					*st.ListOpen = false
					a.Host.OpenDeviceSettingsForHost(popSID, "agents")
				})
			})
		})
		return
	}
	if scope == agentproto.EngineCodex && q == "" {
		if inst, known := a.Host.EngineInstalledStatusForServer(popSID, agentproto.EngineCodex); known && !inst {
			ui.Column(c.Key("model-codex-empty-"+keyID)).FillWidth().Padding(14, 10).Gap(8).
				AlignItems(ui.Start).Children(func() {
				ui.Text(c, tx.CodexStatusMissingBinary()).FontSize(kit.FontLabel).TextColor(tones.Secondary)
				setBtn := ui.ButtonBase(c.Key("model-codex-settings-"+keyID)).
					Height(a.Host.TouchControlSize(c, 26)).Padding(0, 12).Radius(8).Center().
					Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
					Label(tx.AgyBannerSettingsAction())
				kit.ApplyTouchPressScale(c, setBtn, 0.96, fc.DisableMotion)
				setBtn.Children(func() {
					ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
				setBtn.OnClick(func() {
					a.Host.TouchHapticSelection(c)
					*st.Open = false
					*st.ListOpen = false
					a.Host.OpenDeviceSettingsForHost(popSID, "agents")
				})
			})
			return
		}
	}
	ui.Row(c.Key("model-no-matches-" + keyID)).FillWidth().MinHeight(max(float32(48), viewH)).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, tx.AgentModelNoMatches()).FontSize(kit.FontLabel).TextColor(tones.Tertiary)
	})
}

func (a *Controller) renderModelPickerRowsFooter(c *ui.Context, fc *modelEffortFrameCtx, scopeLoading bool) {
	p, tones, surf, tx, st := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.st
	keyID, scope := fc.KeyID, fc.Scope
	if scopeLoading && len(fc.visibleRows) == 1 && fc.visibleRows[0].Value == "" {
		ui.Row(c.Key("model-loading-footer-"+keyID+"-"+scope)).FillWidth().Padding(6, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ExplorerLoading()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine()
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
		moreBtn.Children(func() { ui.Text(c, moreLbl).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine() })
		moreBtn.OnClick(func() {
			a.Host.TouchHapticSelection(c)
			*st.Expanded = !*st.Expanded
		})
	}
}

// modelPickerRefreshEngine reports the canonical engine a model picker scope can
// refresh. Favorites and orchestration scopes have no provider model catalog.
func modelPickerRefreshEngine(scope string) (string, bool) {
	eng, ok := agentproto.ParseEngine(scope)
	if !ok {
		return "", false
	}
	switch eng {
	case agentproto.EngineCodex, agentproto.EngineClaude, agentproto.EngineAntigravity:
		return eng, true
	}
	if kit.IsSecondaryOptionalCLIDriver(eng) {
		return eng, true
	}
	return "", false
}

func modelPickerCanRefresh(scope, query string) (string, bool) {
	if strings.TrimSpace(query) != "" {
		return "", false
	}
	return modelPickerRefreshEngine(scope)
}

func (a *Controller) refreshModelPickerScope(c *ui.Context, popSID, engine string) {
	switch engine {
	case agentproto.EngineCodex:
		a.RefreshCodexStatusForServerAsync(popSID)
	case agentproto.EngineClaude:
		a.Host.RefreshClaudeStatusForServerAsync(popSID, true)
	case agentproto.EngineAntigravity:
		a.RefreshAntigravityModelsForServerAsync(popSID)
	default:
		if kit.IsSecondaryOptionalCLIDriver(engine) {
			a.gwMgr.RefreshExternalEngineModelsAsync(popSID, engine, true)
		}
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) renderModelPickerRefreshFooter(c *ui.Context, fc *modelEffortFrameCtx, keySuffix string) {
	if _, ok := modelPickerCanRefresh(fc.Scope, fc.q); !ok {
		return
	}
	ui.Column(c.Key("model-picker-refresh-footer-"+fc.KeyID+"-"+keySuffix)).
		FillWidth().Shrink(0).Padding(6, 0, 0, 0).
		BorderWidth(1, 0, 0, 0).BorderColor(fc.Surf.PopoverBorder).
		Children(func() {
			a.renderModelPickerRefreshAction(c, fc, keySuffix)
		})
}

func (a *Controller) renderModelPickerRefreshAction(c *ui.Context, fc *modelEffortFrameCtx, keySuffix string) {
	p, tones, surf, tx := fc.P, fc.Tones, fc.Surf, fc.Tx
	engine, ok := modelPickerCanRefresh(fc.Scope, fc.q)
	if !ok {
		return
	}
	loading := a.Host.ModelCatalogLoadingForEngine(fc.popSID, engine)
	label := tx.ExtCliRefreshModelsAction()
	btn := ui.ButtonBase(c.Key("model-refresh-"+fc.KeyID+"-"+engine+"-"+keySuffix)).
		FillWidth().Height(a.Host.TouchControlSize(c, 26)).Padding(0, 8).Radius(8).Center().
		Label(label).Disabled(loading)
	if loading {
		btn.Opacity(0.5)
	} else if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(surf.RowHover)
	}
	kit.ApplyTouchPressScale(c, btn, 0.97, fc.DisableMotion)
	btn.Children(func() {
		ui.Text(c, label).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine()
	})
	btn.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		a.refreshModelPickerScope(c, fc.popSID, engine)
	})
}

func renderModelPickerIconSlot(c *ui.Context, draw func()) {
	ui.Box(c).Size(kit.UIIconSize, kit.UIIconSize).Center().Shrink(0).Children(draw)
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
				ui.Text(c, backLbl).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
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
			renderModelPickerIconSlot(c, func() {
				favIcon.StandardView(c, favIconCol)
			})
			lbl := ui.Text(c, tx.AgentModelFavorites()).FontSize(kit.FontLabel).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(favTxtCol)
			if favActive {
				lbl.FontWeight(kit.WeightStrong)
			}
			ui.Box(c).Grow(1)
			if len(fc.favRows) > 0 {
				ui.Text(c, strconv.Itoa(len(fc.favRows))).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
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
				renderModelPickerIconSlot(c, func() {
					kit.AgentPlanRunIcon.StandardView(c, orchIconCol)
				})
				lbl := ui.Text(c, tx.ComposerPickerOrchestration()).FontSize(kit.FontLabel).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(orchTxtCol)
				if orchActiveTab {
					lbl.FontWeight(kit.WeightStrong)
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
			ui.Text(c, tx.ComposerPickerAgentsSection()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).SingleLine()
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
						renderModelPickerIconSlot(c, func() {
							agSpec.Icon.DrawView(c, 13, iconCol, 0, false)
						})
						lbl := ui.Text(c, agSpec.Label).FontSize(kit.FontLabel).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(txtCol)
						if agSelected {
							lbl.FontWeight(kit.WeightStrong)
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
		agentsLen    int
		firstAgent   string
		rowsLen      int
		firstRow     string
		lastRow      string
		hasOrc       bool
		hasConfigOrc bool
		railW        float32
		rawPanelW    float32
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
			w, _ := c.MeasureText(0, ui.Span{Text: lbl, Size: kit.FontLabel, Weight: kit.WeightStrong})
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
			lblW, _ := c.MeasureText(0, ui.Span{Text: row.Label, Size: kit.FontBody, Weight: kit.WeightStrong})
			textW := lblW
			if row.Subtitle != "" {
				if subW, _ := c.MeasureText(0, ui.Span{Text: row.Subtitle, Size: kit.FontCaption}); subW > textW {
					textW = subW
				}
			}
			rowNeed := railW + 122 + textW
			if row.IsOrchestration && hasCfgOrc {
				rowNeed += 28
			}
			if row.ShowAgent && row.AgentLabel != "" {
				agW, _ := c.MeasureText(0, ui.Span{Text: row.AgentLabel, Size: kit.FontCaption})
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
		refreshFooterH := float32(0)
		if _, ok := modelPickerCanRefresh(fc.Scope, fc.q); ok {
			refreshFooterH = a.Host.TouchControlSize(c, 26) + 13
		}
		scrollMaxH := max(float32(96), panelMaxH-52-refreshFooterH)
		deskScrollSt := ui.Local(c.Root(), "model-picker-desk-scroll-st-"+fc.KeyID, func() ui.ScrollState { return ui.ScrollState{} })
		ui.Scroll(c.Key("model-picker-scroll-" + fc.KeyID)).FillWidth().Grow(1).MinHeight(0).MaxHeight(scrollMaxH).TrackScroll(deskScrollSt).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() { a.renderModelPickerRows(c, fc, deskScrollSt.Y, scrollMaxH) })
		})
		a.renderModelPickerRefreshFooter(c, fc, "desktop")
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
	dragHdrH := float32(156)
	if *searchFocused || strings.TrimSpace(*st.Query) != "" {
		dragHdrH = 72
	}
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key: "model-effort-sheet-" + keyID, Open: st.Open, Title: tx.AgentModelPickerLabel(),
		SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, DragHeaderHeight: dragHdrH,
		OnOpenSheet: func() {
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

		popSID := props.ServerID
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
			effEngine: props.Engine, EffModel: props.Model, ShownEffort: props.ShownEffort,
			sheet: sheet, CanSwitchEngine: props.CanSwitchEngine,
			DisableMotion: disableMotion, searchFocused: searchFocused, setScope: setScope,
		}
		a.populateModelEffortPopoverCached(c, fc)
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
