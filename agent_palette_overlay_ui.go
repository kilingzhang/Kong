package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"
)

func (a *app) buildQuickPaletteSectionsCached(c *ui.Context, t *ui.Theme, tx locales.Messages, query string) ([]paletteSection, []paletteEntry) {
	wl := a.ensureLayout()
	activeBlkID := ""
	activeSessID := ""
	winCount := len(wl.Windows)
	blkCount := len(wl.Blocks)
	if win := wl.activeWindow(); win != nil {
		activeBlkID = win.FocusedBlockID
		if blk := wl.Blocks[activeBlkID]; blk != nil {
			if blk.Kind == blockKindAgentChat && blk.SessionID != "" {
				activeSessID = blk.SessionID
			} else if blk.AgentSessionID != "" {
				activeSessID = blk.AgentSessionID
			} else if chatBlk := a.primaryChatBlockInWindow(win); chatBlk != nil {
				activeSessID = chatBlk.SessionID
			}
		}
	}
	ageMin := c.Now().Unix() / 30
	loc := a.effectiveLocale(c)
	cache := &a.agent.paletteNav.paletteCache
	if cache.valid &&
		cache.query == query &&
		cache.preferCommands == a.agent.paletteNav.palettePreferCommands &&
		cache.dark == t.Dark &&
		cache.locale == loc &&
		cache.indexRev == a.agent.index.Revision &&
		cache.sessionCount == len(a.agent.index.Sessions) &&
		cache.projectCount == len(a.agent.index.Projects) &&
		cache.windowCount == winCount &&
		cache.blockCount == blkCount &&
		cache.activeBlkID == activeBlkID &&
		cache.activeSessID == activeSessID &&
		cache.ageMinute == ageMin {
		return cache.sections, cache.flat
	}
	sections, flat := a.buildQuickPaletteSections(c, t, tx, query)
	*cache = quickPaletteCacheState{
		valid:          true,
		query:          query,
		preferCommands: a.agent.paletteNav.palettePreferCommands,
		dark:           t.Dark,
		locale:         loc,
		indexRev:       a.agent.index.Revision,
		sessionCount:   len(a.agent.index.Sessions),
		projectCount:   len(a.agent.index.Projects),
		windowCount:    winCount,
		blockCount:     blkCount,
		activeBlkID:    activeBlkID,
		activeSessID:   activeSessID,
		ageMinute:      ageMin,
		sections:       sections,
		flat:           flat,
	}
	return sections, flat
}

type quickPaletteRenderCtx struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	surf          kit.AgentSurfaceSpec
	m             kit.UIMetrics
	tx            locales.Messages
	sections      []paletteSection
	entries       []paletteEntry
	runEntry      func(int)
	sheetMaxListH float32
	touch         bool
	sheet         bool
	unfiltered    bool
}

func (a *app) renderQuickPaletteSearchRow(c *ui.Context, qc quickPaletteRenderCtx) bool {
	t, p, tones, surf, tx := qc.t, qc.p, qc.tones, qc.surf, qc.tx
	entries, touch, sheet := qc.entries, qc.touch, qc.sheet
	total := len(entries)
	inputFocused := false
	prevQ := a.agent.paletteNav.paletteQuery
	renderInputCore := func() {
		agentSearchIcon.StandardView(c, tones.Secondary).Shrink(0)
		in := ui.TextInputBase(c.Key("quick-palette-input"), &a.agent.paletteNav.paletteQuery).
			Bind(&a.agent.paletteNav.paletteInputHandle).
			Grow(1).MinWidth(0).FontSize(14).TextColor(p.Text).
			PlaceholderColor(tones.Tertiary).
			Placeholder(tx.PaletteSearchPlaceholder()).
			Label(tx.PaletteSearchPlaceholder())
		inputFocused = in.Focused()

		if a.agent.paletteNav.palettePendingFocus {
			a.agent.paletteNav.paletteInputHandle.Focus(c)
			a.agent.paletteNav.palettePendingFocus = false
		}

		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Mods == ui.Cmd && k.Key >= ui.Key1 && k.Key <= ui.Key6 && strings.TrimSpace(k.Text()) == "" {
				idx := int(k.Key - ui.Key1)
				if idx >= 0 && idx < len(entries) {
					fn := entries[idx].run
					k.SetText("")
					a.closeQuickPalette()
					if fn != nil {
						fn()
					}
					return true
				}
			}
			switch k.Key {
			case ui.KeyDown:
				if total > 0 {
					a.agent.paletteNav.paletteHighlight = (a.agent.paletteNav.paletteHighlight + 1) % total
				}
				return true
			case ui.KeyUp:
				if total > 0 {
					a.agent.paletteNav.paletteHighlight = (a.agent.paletteNav.paletteHighlight - 1 + total) % total
				}
				return true
			case ui.KeyEnter:
				if k.Mods == 0 {
					curEntries := entries
					idx := a.agent.paletteNav.paletteHighlight
					if curQ := k.Text(); curQ != a.agent.paletteNav.paletteQuery {
						_, curEntries = a.buildQuickPaletteSections(c, t, tx, curQ)
						idx = 0
					}
					if idx >= 0 && idx < len(curEntries) {
						fn := curEntries[idx].run
						k.SetText("")
						a.closeQuickPalette()
						if fn != nil {
							fn()
						}
						return true
					}
				}
			case ui.KeyEscape:
				k.SetText("")
				a.closeQuickPalette()
				return true
			}
			return false
		})

		if a.agent.paletteNav.paletteQuery != "" {
			clearSize := float32(20)
			if touch {
				clearSize = 32
			}
			clr := ui.ButtonBase(c.Key("quick-palette-clear")).Size(clearSize, clearSize).Radius(clearSize / 2).Center().
				Label(tx.SidebarSearchClear())
			if clr.Pressed() {
				clr.Background(p.Pressed)
			} else if kit.TouchHover(c, clr) {
				clr.Background(surf.RowHover)
			}
			kit.ApplyTouchPressScale(c, clr, 0.92, a.agentMotionDisabled(c))
			clr.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
			clr.OnClick(func() {
				a.touchHapticLight(c)
				a.agent.paletteNav.paletteQuery = ""
				a.agent.paletteNav.paletteHighlight = 0
				a.agent.paletteNav.paletteInputHandle.Focus(c)
			})
		}
	}
	if sheet {
		ui.Row(c.Key("quick-palette-search-row")).FillWidth().Padding(2, 14, 10, 14).Gap(8).AlignItems(ui.Center).Children(func() {
			field := ui.Row(c.Key("quick-palette-search-field")).Grow(1).MinWidth(0).Height(40).
				Padding(0, 12).Radius(10).Gap(8).AlignItems(ui.Center).
				Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
			field.Children(renderInputCore)
			if inputFocused {
				field.Border(1, p.Accent.Alpha(0.75))
			}
			closeBtn := ui.ButtonBase(c.Key("quick-palette-close")).Size(40, 40).Radius(20).Center().Shrink(0).
				Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
				Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
			if closeBtn.Pressed() {
				closeBtn.Background(p.Pressed)
			}
			kit.ApplyTouchPressScale(c, closeBtn, 0.92, a.agentMotionDisabled(c))
			closeBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
			closeBtn.OnClick(func() {
				a.touchHapticLight(c)
				a.closeQuickPalette()
			})
		})
	} else {
		ui.Row(c.Key("quick-palette-search-row")).Height(44).Padding(0, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			renderInputCore()
			if a.agent.paletteNav.paletteQuery == "" && touch {
				closeBtn := ui.ButtonBase(c.Key("quick-palette-close")).Size(40, 40).Radius(8).Center().
					Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
				if closeBtn.Pressed() {
					closeBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, closeBtn, 0.92, a.agentMotionDisabled(c))
				closeBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
				closeBtn.OnClick(func() {
					a.touchHapticLight(c)
					a.closeQuickPalette()
				})
			}
		})
	}
	ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)

	if a.agent.paletteNav.paletteQuery != prevQ {
		a.agent.paletteNav.paletteHighlight = 0
	}

	return inputFocused
}

func (a *app) renderQuickPaletteResultsList(c *ui.Context, qc quickPaletteRenderCtx) {
	t, p, tones, m, tx := qc.t, qc.p, qc.tones, qc.m, qc.tx
	sections, entries := qc.sections, qc.entries
	sheet, sheetMaxListH, touch := qc.sheet, qc.sheetMaxListH, qc.touch
	total := len(entries)
	listMaxH := float32(340)
	listPadBot := float32(6)
	if sheet {
		if sheetMaxListH > 0 {
			listMaxH = max(float32(180), sheetMaxListH-52)
		}
		if !a.viewport.KeyboardOpen && a.viewport.SafeBottom > 0 {
			listPadBot = a.viewport.SafeBottom + 8
		}
	}
	palScroll := ui.Scroll(c.Key("quick-palette-scroll")).Grow(1).MinHeight(0).MaxHeight(listMaxH).TrackScroll(&a.agent.paletteNav.paletteScroll).Clip()
	palViewH := palScroll.LayoutBounds().H
	if palViewH <= 0 {
		palViewH = listMaxH
	}
	palScrollY := a.agent.paletteNav.paletteScroll.Y
	palScroll.Children(func() {
		const itemGap = float32(4)
		ui.Column(c).Padding(6, 6, listPadBot, 6).Gap(itemGap).MinWidth(0).Children(func() {
			if total == 0 {
				ui.Row(c.Key("quick-palette-empty")).Padding(16, 12).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					kit.RenderPixelPlanetBadge(c, 16, t.Dark, p)
					ui.Text(c, tx.PaletteNoMatches()).FontSize(12.5).TextColor(tones.Tertiary)
				})
				return
			}

			type palVisualRow struct {
				isHeader bool
				secKey   string
				secTitle string
				entry    paletteEntry
				flatIdx  int
				h        float32
			}
			vrows := make([]palVisualRow, 0, total+len(sections))
			flatIdx := 0
			for _, sec := range sections {
				vrows = append(vrows, palVisualRow{isHeader: true, secKey: sec.key, secTitle: sec.title, h: 22})
				for _, entry := range sec.entries {
					rowH := float32(34)
					if entry.kind == paletteEntrySession {
						rowH = 36
					}
					if touch {
						rowH = 44
						if entry.kind == paletteEntrySession {
							rowH = 46
						}
					} else {
						rowH = kit.WorkspaceControlSize(c, rowH)
					}
					vrows = append(vrows, palVisualRow{entry: entry, flatIdx: flatIdx, h: rowH})
					flatIdx++
				}
			}

			// Virtualize long palettes (>24 rows on touch, >50 on desktop) so 100+ session lists stay 120 FPS.
			firstVis, lastVis := 0, len(vrows)
			var topPadH, botPadH float32
			if ((touch && len(vrows) > 24) || len(vrows) > 50) && palViewH > 0 {
				overscan := max(float32(220), palViewH*0.6)
				bandTop := palScrollY - overscan
				bandBot := palScrollY + palViewH + overscan
				// Keep highlighted item mounted if it hasn't scrolled into view yet.
				needHighlightScroll := false
				if a.agent.paletteNav.paletteHighlight >= 0 && a.agent.paletteNav.paletteHighlight < len(entries) &&
					a.agent.paletteNav.paletteShown != entries[a.agent.paletteNav.paletteHighlight].key {
					needHighlightScroll = true
				}
				if !needHighlightScroll {
					curY := float32(6)
					firstVis = len(vrows)
					lastVis = 0
					var firstY, afterLastY, totalEndY float32
					for i, vr := range vrows {
						rowEnd := curY + vr.h
						if rowEnd >= bandTop && curY <= bandBot {
							if i < firstVis {
								firstVis = i
								firstY = curY
							}
							lastVis = i + 1
							afterLastY = rowEnd
						}
						curY = rowEnd + itemGap
					}
					totalEndY = curY - itemGap
					if firstVis >= lastVis {
						firstVis, lastVis = 0, min(len(vrows), 16)
					} else {
						if firstVis > 0 {
							topPadH = max(0, firstY-6-itemGap)
						}
						if lastVis < len(vrows) {
							botPadH = max(0, totalEndY-afterLastY-itemGap)
						}
					}
				}
			}

			if topPadH > 0 {
				ui.Box(c.Key("palette-vpad-top")).FillWidth().Height(topPadH).Shrink(0)
			}
			for _, vr := range vrows[firstVis:lastVis] {
				if vr.isHeader {
					ui.Row(c.Key("palette-sec-"+vr.secKey)).Height(22).Padding(2, 10, 0, 10).AlignItems(ui.Center).Children(func() {
						ui.Text(c, vr.secTitle).FontSize(max(10.5, m.FontSize-2.5)).FontWeight(600).
							TextColor(tones.Tertiary).SingleLine()
					})
					continue
				}
				a.renderQuickPaletteEntryRow(c, qc, vr.entry, vr.flatIdx, vr.h)
			}
			if botPadH > 0 {
				ui.Box(c.Key("palette-vpad-bot")).FillWidth().Height(botPadH).Shrink(0)
			}
		})
	})
}

func (a *app) renderQuickPaletteEntryRow(c *ui.Context, qc quickPaletteRenderCtx, entry paletteEntry, idx int, rowH float32) {
	t, p, tones, surf, tx := qc.t, qc.p, qc.tones, qc.surf, qc.tx
	touch, unfiltered, runEntry := qc.touch, qc.unfiltered, qc.runEntry
	highlighted := idx == a.agent.paletteNav.paletteHighlight
	titleSize := float32(13)
	if touch {
		titleSize = 13.5
	}
	btn := ui.ButtonBase(c.Key("palette-item-"+entry.key)).
		Height(rowH).Radius(8).Padding(0, 12).Gap(9).
		AlignItems(ui.Center).Justify(ui.Start).
		Role(ui.RoleOption).Label(entry.title).AccessSelected(highlighted)
	if entry.tooltip != "" {
		btn.Tooltip(entry.tooltip)
	}
	if highlighted && a.agent.paletteNav.paletteShown != entry.key {
		// The highlight moved to it: it scrolls into view
		// once, so the wheel scrolls on past it.
		a.agent.paletteNav.paletteShown = entry.key
		btn.ScrollIntoView()
	}
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if highlighted || kit.TouchHover(c, btn) {
		btn.Background(surf.RowSelected)
	}
	kit.ApplyTouchPressScale(c, btn, 0.985, a.agentMotionDisabled(c))
	if btn.Clicked() {
		a.touchHapticSelection(c)
	}

	btn.Children(func() {
		switch entry.kind {
		case paletteEntrySession:
			chipName := entry.projectName
			if chipName == "" {
				chipName = entry.title
			}
			renderProjectMonogram(c, projectMonogramOpts{dark: t.Dark, p: p, name: chipName, size: 20, radius: 5, fontSize: 9.5, errState: entry.danger})
		case paletteEntryTerminal:
			ui.Box(c).Size(20, 20).Center().Shrink(0).Children(func() {
				kit.TerminalIcon.StandardView(c, tones.Secondary)
			})
		case paletteEntryProject:
			if entry.key == "proj-add" {
				agentFolderPlusIcon.StandardView(c, tones.Secondary).Shrink(0)
			} else {
				renderProjectMonogram(c, projectMonogramOpts{dark: t.Dark, p: p, name: entry.title, size: 20, radius: 5, fontSize: 9.5})
			}
		default:
			agentSquarePenIcon.StandardView(c, tones.Secondary).Shrink(0)
		}

		titleTxt := ui.Text(c, entry.title).FontSize(titleSize).SingleLine().Ellipsis("…").MinWidth(0).TextColor(p.Text)
		if entry.subtitle == "" {
			titleTxt.Grow(1)
		} else {
			titleTxt.Shrink(1)
			ui.Text(c, entry.subtitle).FontSize(11.5).TextColor(tones.Tertiary).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		}
		if highlighted || entry.active {
			titleTxt.FontWeight(600)
		}

		if entry.tag != "" {
			ui.Box(c).Padding(1, 6).Radius(4).Background(surf.SegmentTrackBg).Shrink(0).Children(func() {
				ui.Text(c, entry.tag).FontSize(10.5).TextColor(tones.Secondary).SingleLine()
			})
		} else if entry.kind == paletteEntrySession && entry.projectName != "" {
			ui.Box(c).Padding(1, 6).Radius(4).Background(surf.SegmentTrackBg).Shrink(0).Children(func() {
				ui.Text(c, entry.projectName).FontSize(10.5).TextColor(tones.Tertiary).MaxWidth(110).SingleLine().Ellipsis("…")
			})
		}

		if entry.badge != "" && !(touch && entry.kind == paletteEntryCommand) {
			badgeCol := tones.Tertiary
			if entry.running {
				badgeCol = p.Accent
			}
			ui.Text(c, entry.badge).FontSize(11).FontFeatures("tnum").TextColor(badgeCol).SingleLine().Shrink(0)
		}

		if !touch && unfiltered && idx < 6 {
			ui.Box(c).Padding(1, 5).Radius(4).
				Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Shrink(0).Children(func() {
				ui.Text(c, kit.PlatformCmdKeyText("⌘", "Ctrl+")+strconv.Itoa(idx+1)).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
			})
		}
	})

	btn.OnClick(func() {
		runEntry(idx)
	})
	if entry.sessionCopyID != "" {
		copyID := entry.sessionCopyID
		services := c.Services()
		a.attachAdaptiveContextMenuLazy(c, p, btn, "palette-entry-actions-"+entry.key, entry.title, func() []phoneActionSheetItem {
			copyIc := kit.CopyIcon
			return []phoneActionSheetItem{{
				label: tx.AgentCopySessionID(),
				icon:  &copyIc,
				run:   func() { services.WriteClipboard(copyID) },
			}}
		})
	}
}

func (a *app) quickPaletteOverlay(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)

	ui.DialogBase(c.Key("quick-palette"), &a.agent.paletteNav.paletteOpen, func(backdrop, panel ui.Element) {
		touch := a.useTouchUI(c)
		sheet, sheetMaxListH := a.configureAdaptiveDialog(c, backdrop, panel, 540)
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		if !sheet {
			vp := a.viewport
			backdrop.Justify(ui.Start).
				Padding(max(float32(56), vp.SafeTop+16), max(float32(16), vp.SafeRight+8), max(float32(16), vp.SafeBottom+8), max(float32(16), vp.SafeLeft+8))
		}
		panel.Column().Clip().
			Background(surf.PopoverBg).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.32)).
			Label(tx.PaletteTitle())
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: surf.PopoverBorder, desktopRadius: 14})

		if !a.agent.paletteNav.paletteOpen {
			return
		}
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "quick-palette", sheet: sheet, open: &a.agent.paletteNav.paletteOpen, onDismiss: a.closeQuickPalette, baseAlpha: 0.36, borderColor: surf.PopoverBorder}) {
			return
		}

		sections, entries := a.buildQuickPaletteSectionsCached(c, t, tx, a.agent.paletteNav.paletteQuery)
		if a.agent.paletteNav.paletteShownQuery != a.agent.paletteNav.paletteQuery {
			a.agent.paletteNav.paletteShownQuery = a.agent.paletteNav.paletteQuery
			a.agent.paletteNav.paletteShown = ""
		}
		total := len(entries)
		if total == 0 {
			a.agent.paletteNav.paletteHighlight = 0
		} else if a.agent.paletteNav.paletteHighlight < 0 {
			a.agent.paletteNav.paletteHighlight = total - 1
		} else if a.agent.paletteNav.paletteHighlight >= total {
			a.agent.paletteNav.paletteHighlight = 0
		}

		runEntry := func(idx int) {
			if idx < 0 || idx >= len(entries) {
				return
			}
			fn := entries[idx].run
			a.closeQuickPalette()
			if fn != nil {
				fn()
			}
		}
		qc := quickPaletteRenderCtx{
			t: t, p: p, tones: tones, surf: surf, m: m, tx: tx,
			sections: sections, entries: entries, runEntry: runEntry,
			sheetMaxListH: sheetMaxListH, touch: touch, sheet: sheet,
			unfiltered: strings.TrimSpace(a.agent.paletteNav.paletteQuery) == "",
		}

		panel.Children(func() {
			c.OnWindowShortcut(0, ui.KeyEscape, func() { a.closeQuickPalette() })
			if qc.unfiltered {
				for i := 0; i < total && i < 6; i++ {
					idx := i
					c.OnWindowShortcut(ui.Cmd, ui.Key1+ui.Key(idx), func() { runEntry(idx) })
				}
			}
			inputFocused := a.renderQuickPaletteSearchRow(c, qc)
			if !inputFocused {
				c.OnWindowShortcut(0, ui.KeyDown, func() {
					if total > 0 {
						a.agent.paletteNav.paletteHighlight = (a.agent.paletteNav.paletteHighlight + 1) % total
					}
				})
				c.OnWindowShortcut(0, ui.KeyUp, func() {
					if total > 0 {
						a.agent.paletteNav.paletteHighlight = (a.agent.paletteNav.paletteHighlight - 1 + total) % total
					}
				})
				c.OnWindowShortcut(0, ui.KeyEnter, func() {
					if total > 0 {
						runEntry(a.agent.paletteNav.paletteHighlight)
					}
				})
			}
			a.renderQuickPaletteResultsList(c, qc)
			if !touch {
				ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)
				ui.Row(c.Key("quick-palette-footer")).Height(32).Padding(0, 14).Gap(8).
					AlignItems(ui.Center).Children(func() {
					for _, hint := range []string{tx.PaletteHintNavigate(), tx.PaletteHintConfirm(), tx.PaletteHintClose()} {
						ui.Box(c).Padding(2, 6).Radius(5).
							Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Shrink(0).Children(func() {
							ui.Text(c, hint).FontSize(10.5).TextColor(tones.Secondary).SingleLine()
						})
					}
				})
			}
		})
	})
}
