package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"
)

func (s *Controller) buildQuickPaletteSectionsCached(c *ui.Context, t *ui.Theme, tx locales.Messages, query string) ([]PaletteSection, []PaletteEntry) {
	winCount, blkCount, activeWinID, activeBlkID, activeSessID := s.h.PaletteCacheKey()
	ageMin := c.Now().Unix() / 30
	loc := s.h.EffectiveLocale(c)
	idxRev := s.h.IndexRevision()
	idxMutSeq := s.h.IndexMutationSeq()
	gwRev := s.h.GatewayStateRev()
	searchRev := s.h.SessionSearchRev()
	tasksRev := s.h.TasksRev()
	searchScope, openedBy := s.h.SessionSearchScope(), s.h.SessionSearchOpenedBy()
	semanticEnabled := s.h.SessionSearchSemanticEnabled()
	sessCount := len(s.h.IndexSessions())
	projCount := len(s.h.IndexProjects())
	creationEnabled := s.h.CreationModeEnabled()
	cache := &s.palette.PaletteCache
	if cache.valid &&
		cache.query == query &&
		cache.preferCommands == s.palette.PalettePreferCommands &&
		cache.creationEnabled == creationEnabled &&
		cache.dark == t.Dark &&
		cache.locale == loc &&
		cache.indexRev == idxRev &&
		cache.indexMutSeq == idxMutSeq &&
		cache.gwStateRev == gwRev &&
		cache.searchRev == searchRev &&
		cache.tasksRev == tasksRev &&
		cache.searchScope == searchScope &&
		cache.searchOpenedBy == openedBy &&
		cache.semanticEnabled == semanticEnabled &&
		cache.sessionCount == sessCount &&
		cache.projectCount == projCount &&
		cache.windowCount == winCount &&
		cache.blockCount == blkCount &&
		cache.activeWinID == activeWinID &&
		cache.activeBlkID == activeBlkID &&
		cache.activeSessID == activeSessID &&
		cache.ageMinute == ageMin {
		return cache.Sections, cache.flat
	}
	ws := s.h.PaletteWorkspaceState()
	sections, flat := s.buildQuickPaletteSectionsWithState(c, t, tx, ws, query)
	*cache = QuickPaletteCacheState{
		valid:           true,
		query:           query,
		preferCommands:  s.palette.PalettePreferCommands,
		creationEnabled: creationEnabled,
		dark:            t.Dark,
		locale:          loc,
		indexRev:        idxRev,
		indexMutSeq:     idxMutSeq,
		gwStateRev:      gwRev,
		searchRev:       searchRev,
		tasksRev:        tasksRev,
		searchScope:     searchScope,
		searchOpenedBy:  openedBy,
		semanticEnabled: semanticEnabled,
		sessionCount:    sessCount,
		projectCount:    projCount,
		windowCount:     winCount,
		blockCount:      blkCount,
		activeWinID:     activeWinID,
		activeBlkID:     activeBlkID,
		activeSessID:    activeSessID,
		ageMinute:       ageMin,
		Sections:        sections,
		flat:            flat,
	}
	return sections, flat
}

type quickPaletteRenderCtx struct {
	t             *ui.Theme
	p             kit.Palette
	tones         kit.AgentTones
	surf          kit.AgentSurfaceSpec
	tx            locales.Messages
	sections      []PaletteSection
	entries       []PaletteEntry
	runEntry      func(int)
	sheetMaxListH float32
	touch         bool
	sheet         bool
	unfiltered    bool
}

func (s *Controller) renderQuickPaletteSearchRow(c *ui.Context, qc quickPaletteRenderCtx) bool {
	t, p, tones, surf, tx := qc.t, qc.p, qc.tones, qc.surf, qc.tx
	entries, touch, sheet := qc.entries, qc.touch, qc.sheet
	total := len(entries)
	inputFocused := false
	prevQ := s.palette.PaletteQuery
	renderInputCore := func() {
		kit.AgentSearchIcon.StandardView(c, tones.Secondary).Shrink(0)
		in := ui.TextInputBase(c.Key("quick-palette-input"), &s.palette.PaletteQuery).
			Bind(&s.palette.PaletteInputHandle).
			Grow(1).MinWidth(0).FontSize(kit.FontReading).TextColor(p.Text).
			PlaceholderColor(tones.Tertiary).
			Placeholder(tx.PaletteSearchPlaceholder()).
			Label(tx.PaletteSearchPlaceholder())
		inputFocused = in.Focused()
		in.OnChange(func() {
			s.palette.PaletteHighlight = 0
			s.h.SessionSearchQueryChanged(paletteSessionSearchQuery(s.palette.PaletteQuery), in.Composing())
		})

		if s.palette.PalettePendingFocus {
			if !touch || sheet {
				s.palette.PaletteInputHandle.Focus(c)
			}
			s.palette.PalettePendingFocus = false
		}

		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Mods == ui.Cmd && k.Key >= ui.Key1 && k.Key <= ui.Key6 && strings.TrimSpace(k.Text()) == "" {
				idx := int(k.Key - ui.Key1)
				if idx >= 0 && idx < len(entries) {
					fn := entries[idx].Run
					k.SetText("")
					s.CloseQuickPalette()
					if fn != nil {
						fn()
					}
					return true
				}
			}
			switch k.Key {
			case ui.KeyDown:
				if total > 0 {
					s.palette.PaletteHighlight = (s.palette.PaletteHighlight + 1) % total
				}
				return true
			case ui.KeyUp:
				if total > 0 {
					s.palette.PaletteHighlight = (s.palette.PaletteHighlight - 1 + total) % total
				}
				return true
			case ui.KeyEnter:
				if k.Mods == 0 {
					curEntries := entries
					idx := s.palette.PaletteHighlight
					if curQ := k.Text(); curQ != s.palette.PaletteQuery {
						_, curEntries = s.buildQuickPaletteSections(c, t, tx, curQ)
						idx = 0
					}
					if idx >= 0 && idx < len(curEntries) {
						fn := curEntries[idx].Run
						k.SetText("")
						s.CloseQuickPalette()
						if fn != nil {
							fn()
						}
						return true
					}
				}
			case ui.KeyEscape:
				k.SetText("")
				s.CloseQuickPalette()
				return true
			}
			return false
		})

		if s.palette.PaletteQuery != "" {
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
			kit.ApplyTouchPressScale(c, clr, 0.92, kit.MotionDisabled(s.h.Motion(), c))
			clr.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
			kit.BindTouchClick(c, clr, func() {
				s.h.TouchHapticLight(c)
				s.palette.PaletteQuery = ""
				s.palette.PaletteHighlight = 0
				s.palette.PaletteInputHandle.Focus(c)
			})
		}
	}
	if sheet {
		// The field stands on the keyboard, under the results, where a thumb is.
		padBottom := float32(10)
		if vp := s.h.Viewport(); !vp.KeyboardOpen && vp.SafeBottom > 0 {
			padBottom = vp.SafeBottom + 4
		}
		ui.Row(c.Key("quick-palette-search-row")).FillWidth().Shrink(0).Padding(8, 14, padBottom, 14).Gap(8).AlignItems(ui.Center).Children(func() {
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
			kit.ApplyTouchPressScale(c, closeBtn, 0.92, kit.MotionDisabled(s.h.Motion(), c))
			closeBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
			kit.BindTouchClick(c, closeBtn, func() {
				s.h.TouchHapticLight(c)
				s.CloseQuickPalette()
			})
		})
	} else {
		ui.Row(c.Key("quick-palette-search-row")).Height(44).Padding(0, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			renderInputCore()
			if s.palette.PaletteQuery == "" && touch {
				closeBtn := ui.ButtonBase(c.Key("quick-palette-close")).Size(40, 40).Radius(8).Center().
					Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
				if closeBtn.Pressed() {
					closeBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, closeBtn, 0.92, kit.MotionDisabled(s.h.Motion(), c))
				closeBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
				kit.BindTouchClick(c, closeBtn, func() {
					s.h.TouchHapticLight(c)
					s.CloseQuickPalette()
				})
			}
		})
	}
	if !sheet {
		ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)
	}

	if s.palette.PaletteQuery != prevQ {
		s.palette.PaletteHighlight = 0
		s.palette.PaletteScroll = ui.ScrollState{}
	}

	return inputFocused
}

func (s *Controller) renderQuickPaletteSearchFilters(c *ui.Context, qc quickPaletteRenderCtx) {
	if strings.TrimSpace(paletteSessionSearchQuery(s.palette.PaletteQuery)) == "" {
		return
	}
	t, p, tones, surf, tx, touch := qc.t, qc.p, qc.tones, qc.surf, qc.tx, qc.touch
	scope := s.h.SessionSearchScope()
	scopeLabel := sessionSearchScopeLabel(tx, scope)
	scopeTip := tx.SidebarSearchScopeLabel()
	if scope != agentproto.SessionSearchScopeAll {
		next := tx.SidebarSearchIncludeUnarchived()
		if scope == agentproto.SessionSearchScopeUnarchived {
			next = tx.SidebarSearchIncludeArchived()
		}
		scopeTip += " · " + next
	}
	semanticEnabled := s.h.SessionSearchSemanticEnabled()
	semanticAvailable := s.h.SessionSearchSemanticAvailable()
	semanticTip := tx.SidebarSearchSemanticOn()
	if !semanticEnabled {
		semanticTip = tx.SidebarSearchSemanticOff()
	} else if !semanticAvailable {
		semanticTip = tx.SidebarSearchSemanticUnavailable()
	}
	rowH := kit.WorkspaceControlSize(c, 30)
	if touch {
		rowH = 38
	}
	buttonH := rowH - 8
	ui.Row(c.Key("quick-palette-search-filters")).FillWidth().Height(rowH).Shrink(0).
		Padding(0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
		chip := func(key, label, tip string, on bool, press func()) {
			btn := ui.ButtonBase(c.Key(key)).
				Height(buttonH).Radius(7).Padding(0, 9).Gap(4).AlignItems(ui.Center).Shrink(0).
				KeepFocus().Label(label).Tooltip(tip).AccessSelected(on)
			switch {
			case btn.Pressed():
				btn.Background(p.Pressed)
			case kit.TouchHover(c, btn):
				btn.Background(surf.RowHover)
			default:
				btn.Background(surf.SegmentTrackBg)
			}
			btn.Children(func() {
				ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
					TextColor(tones.Secondary).SingleLine()
			})
			btn.OnClick(press)
		}
		chip("quick-palette-scope", scopeLabel, scopeTip, scope != agentproto.SessionSearchScopeActive, func() {
			s.h.CycleSessionSearchScope(s.palette.PaletteQuery, false)
		})
		openedBy := s.h.SessionSearchOpenedBy()
		chip("quick-palette-opened-by", openedByLabel(tx, openedBy), tx.SidebarSearchOpenedBy(), openedBy != agentproto.OpenedByAll, func() {
			s.h.CycleSessionSearchOpenedBy(s.palette.PaletteQuery)
		})

		semanticBtn := ui.ButtonBase(c.Key("quick-palette-semantic")).
			Height(buttonH).Radius(7).Padding(0, 8).Gap(4).AlignItems(ui.Center).
			KeepFocus().Label(tx.SidebarSearchSemanticTag()).Tooltip(semanticTip).
			AccessSelected(semanticEnabled)
		semanticTone := tones.Tertiary
		switch {
		case semanticEnabled && semanticAvailable:
			semanticTone = p.Accent
			if semanticBtn.Pressed() {
				semanticBtn.Background(p.Accent.Alpha(0.22))
			} else if kit.TouchHover(c, semanticBtn) {
				semanticBtn.Background(p.Accent.Alpha(0.18))
			} else {
				semanticBtn.Background(p.Accent.Alpha(0.12))
			}
		case semanticBtn.Pressed():
			semanticBtn.Background(p.Pressed)
		case kit.TouchHover(c, semanticBtn):
			semanticBtn.Background(surf.RowHover)
		default:
			semanticBtn.Background(surf.SegmentTrackBg)
		}
		semanticBtn.Children(func() {
			kit.AgentSparkIcon.StandardView(c, semanticTone).Shrink(0)
			ui.Text(c, tx.SidebarSearchSemanticTag()).FontSize(kit.FontLabel).
				FontWeight(kit.WeightMedium).TextColor(semanticTone).SingleLine()
		})
		semanticBtn.OnClick(func() {
			s.h.ToggleSessionSearchSemantic(s.palette.PaletteQuery)
		})

		if notice := sessionSearchNoticeText(tx, s.h.SessionSearchNotice()); notice != "" {
			ui.Text(c, notice).FontSize(kit.FontCaption).TextColor(tones.Tertiary).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		}
		// After the notice, which stays put when the search starts.
		if s.h.SessionSearchBusy() {
			kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, kit.MotionDisabled(s.h.Motion(), c))
		}
	})
	ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)
}

func paletteSessionSearchQuery(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, ">") {
		return ""
	}
	return raw
}

func (s *Controller) renderQuickPaletteResultsList(c *ui.Context, qc quickPaletteRenderCtx) {
	t, p, tones, tx := qc.t, qc.p, qc.tones, qc.tx
	sections, entries := qc.sections, qc.entries
	sheet, sheetMaxListH, touch := qc.sheet, qc.sheetMaxListH, qc.touch
	total := len(entries)
	listMaxH := float32(340)
	listPadBot := float32(6)
	if sheet {
		if sheetMaxListH > 0 {
			listMaxH = max(float32(180), sheetMaxListH-52)
		}
		if strings.TrimSpace(s.palette.PaletteQuery) != "" {
			listMaxH = max(float32(180), listMaxH-38)
		}
	}
	palScroll := ui.Scroll(c.Key("quick-palette-scroll")).Grow(1).MinHeight(0).MaxHeight(listMaxH).TrackScroll(&s.palette.PaletteScroll).Clip()
	palViewH := palScroll.LayoutBounds().H
	if palViewH <= 0 {
		palViewH = listMaxH
	}
	palScrollY := s.palette.PaletteScroll.Y
	palScroll.Children(func() {
		const itemGap = float32(4)
		ui.Column(c).Padding(6, 6, listPadBot, 6).Gap(itemGap).MinWidth(0).Children(func() {
			if total == 0 {
				ui.Row(c.Key("quick-palette-empty")).Padding(16, 12).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					kit.RenderPixelPlanetBadge(c, 16, t.Dark, p)
					ui.Text(c, tx.PaletteNoMatches()).FontSize(kit.FontBody).TextColor(tones.Tertiary)
				})
				return
			}

			cache := &s.palette.PaletteCache
			var vrows []palVisualRow
			if cache.vrowsTouch == touch && len(cache.vrows) == total+len(sections) {
				vrows = cache.vrows
			} else {
				vrows = make([]palVisualRow, 0, total+len(sections))
				flatIdx := 0
				for _, sec := range sections {
					vrows = append(vrows, palVisualRow{isHeader: true, secKey: sec.key, secTitle: sec.title, h: 22})
					for _, entry := range sec.entries {
						rowH := float32(34)
						if entry.Kind == PaletteEntrySession {
							rowH = 36
						}
						if touch {
							rowH = 44
							if entry.Kind == PaletteEntrySession {
								rowH = 46
							}
						} else {
							rowH = kit.WorkspaceControlSize(c, rowH)
						}
						vrows = append(vrows, palVisualRow{entry: entry, flatIdx: flatIdx, h: rowH})
						flatIdx++
					}
				}
				cache.vrowsTouch = touch
				cache.vrows = vrows
			}

			// Virtualize long palettes (>24 rows on touch, >50 on desktop) so 100+ session lists stay 120 FPS.
			firstVis, lastVis := 0, len(vrows)
			var topPadH, botPadH float32
			if ((touch && len(vrows) > 24) || len(vrows) > 50) && palViewH > 0 {
				overscan := max(float32(220), palViewH*0.6)
				if touch {
					overscan = max(float32(140), palViewH*0.25)
				}
				bandTop := palScrollY - overscan
				bandBot := palScrollY + palViewH + overscan
				curY := float32(6)
				firstVis = len(vrows)
				lastVis = 0
				var firstY, afterLastY, totalEndY float32
				hlInWindow := s.palette.PaletteHighlight < 0 || s.palette.PaletteHighlight >= len(entries) ||
					s.palette.PaletteShown == entries[s.palette.PaletteHighlight].Key
				for i, vr := range vrows {
					rowEnd := curY + vr.h
					if rowEnd >= bandTop && curY <= bandBot {
						if i < firstVis {
							firstVis = i
							firstY = curY
						}
						lastVis = i + 1
						afterLastY = rowEnd
						if !hlInWindow && !vr.isHeader && vr.flatIdx == s.palette.PaletteHighlight {
							hlInWindow = true
						}
					}
					curY = rowEnd + itemGap
				}
				totalEndY = curY - itemGap
				if !hlInWindow {
					firstVis, lastVis, topPadH, botPadH = 0, len(vrows), 0, 0
				} else if firstVis >= lastVis {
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

			if topPadH > 0 {
				ui.Box(c.Key("palette-vpad-top")).FillWidth().Height(topPadH).Shrink(0)
			}
			for _, vr := range vrows[firstVis:lastVis] {
				if vr.isHeader {
					ui.Row(c.Key("palette-sec-"+vr.secKey)).Height(22).Padding(2, 10, 0, 10).AlignItems(ui.Center).Children(func() {
						ui.Text(c, vr.secTitle).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
							TextColor(tones.Tertiary).SingleLine()
					})
					continue
				}
				s.renderQuickPaletteEntryRow(c, qc, vr.entry, vr.flatIdx, vr.h)
			}
			if botPadH > 0 {
				ui.Box(c.Key("palette-vpad-bot")).FillWidth().Height(botPadH).Shrink(0)
			}
		})
	})
}

func (s *Controller) renderQuickPaletteEntryRow(c *ui.Context, qc quickPaletteRenderCtx, entry PaletteEntry, idx int, rowH float32) {
	t, p, tones, surf, tx := qc.t, qc.p, qc.tones, qc.surf, qc.tx
	touch, unfiltered, runEntry := qc.touch, qc.unfiltered, qc.runEntry
	highlighted := idx == s.palette.PaletteHighlight
	titleSize := kit.FontBody
	if touch {
		titleSize = kit.FontReading
	}
	titleLabel := entry.Title
	if entry.Kind == PaletteEntrySession {
		titleLabel = cleanAgentLabel(titleLabel)
	}
	btn := ui.ButtonBase(c.Key("palette-item-"+entry.Key)).
		Height(rowH).Radius(8).Padding(0, 12).Gap(9).
		AlignItems(ui.Center).Justify(ui.Start).
		Role(ui.RoleOption).Label(titleLabel).AccessSelected(highlighted)
	if entry.tooltip != "" {
		btn.Tooltip(entry.tooltip)
	}
	if highlighted && s.palette.PaletteShown != entry.Key {
		// The highlight moved to it: it scrolls into view
		// once, so the wheel scrolls on past it.
		s.palette.PaletteShown = entry.Key
		btn.ScrollIntoView()
	}
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if highlighted {
		btn.Background(surf.RowSelected)
	} else if kit.TouchHover(c, btn) {
		// A resting pointer must not read as a second selection while the
		// keyboard moves the highlight.
		btn.Background(surf.RowHover)
	}
	kit.ApplyTouchPressScale(c, btn, 0.985, kit.MotionDisabled(s.h.Motion(), c))
	if btn.Clicked() {
		s.h.TouchHapticSelection(c)
	}

	btn.Children(func() {
		switch entry.Kind {
		case PaletteEntrySession:
			chipName := entry.projectName
			if chipName == "" {
				chipName = cleanAgentLabel(entry.Title)
			}
			kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: chipName, Size: 20, Radius: 5, ErrState: entry.danger})
		case PaletteEntryTerminal:
			ui.Box(c).Size(20, 20).Center().Shrink(0).Children(func() {
				kit.TerminalIcon.StandardView(c, tones.Secondary)
			})
		case PaletteEntryTask:
			ui.Box(c).Size(20, 20).Center().Shrink(0).Children(func() {
				kit.TaskIcon.StandardView(c, tones.Secondary)
			})
		case PaletteEntryProject:
			if entry.Key == "proj-add" {
				kit.AgentFolderPlusIcon.StandardView(c, tones.Secondary).Shrink(0)
			} else {
				kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: entry.Title, Size: 20, Radius: 5})
			}
		default:
			kit.AgentSquarePenIcon.StandardView(c, tones.Secondary).Shrink(0)
		}

		titleWeight := kit.WeightRegular
		if highlighted || entry.active {
			titleWeight = kit.WeightStrong
		}
		var titleTxt ui.Element
		if entry.Kind == PaletteEntrySession && entry.sess != nil {
			titleTxt = s.h.RenderSessionTitleMarkdown(c, SessionTitleMarkdownOpts{
				Theme: t, Session: *entry.sess, Source: entry.Title,
				FontSize: titleSize, FontWeight: titleWeight, MaxLines: 1, TextColor: p.Text,
			})
		} else {
			titleTxt = ui.Text(c, entry.Title).FontSize(titleSize).SingleLine().Ellipsis("…").MinWidth(0).TextColor(p.Text)
			if titleWeight != 400 {
				titleTxt.FontWeight(titleWeight)
			}
		}
		if entry.owner != "" {
			in := tx.HelperInOwner(entry.owner)
			ui.Text(c, in).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").
				MaxWidthPercent(35).Shrink(0).Tooltip(in)
		}
		if entry.subtitle == "" && entry.owner != "" {
			titleTxt.Shrink(1)
			ui.Box(c).Grow(1)
		} else if entry.subtitle == "" {
			titleTxt.Grow(1)
		} else {
			titleTxt.Shrink(1)
			ui.Text(c, entry.subtitle).FontSize(kit.FontLabel).TextColor(tones.Tertiary).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		}

		if entry.tag != "" {
			ui.Box(c).Padding(1, 6).Radius(4).Background(surf.SegmentTrackBg).Shrink(0).Children(func() {
				ui.Text(c, entry.tag).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine()
			})
		} else if entry.Kind == PaletteEntrySession && entry.projectName != "" {
			ui.Box(c).Padding(1, 6).Radius(4).Background(surf.SegmentTrackBg).Shrink(0).Children(func() {
				ui.Text(c, entry.projectName).FontSize(kit.FontCaption).TextColor(tones.Tertiary).MaxWidth(110).SingleLine().Ellipsis("…")
			})
		}

		if entry.badge != "" && !(touch && entry.Kind == PaletteEntryCommand) {
			badgeCol := tones.Tertiary
			if entry.running {
				badgeCol = p.Accent
			}
			ui.Text(c, entry.badge).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(badgeCol).SingleLine().Shrink(0)
		}

		if !touch && unfiltered && idx < 6 {
			ui.Box(c).Padding(1, 5).Radius(4).
				Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Shrink(0).Children(func() {
				ui.Text(c, kit.PlatformCmdKeyText("⌘", "Ctrl+")+strconv.Itoa(idx+1)).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
			})
		}
	})

	btn.OnClick(func() {
		runEntry(idx)
	})
	if entry.sessionCopyID != "" {
		copyID := entry.sessionCopyID
		services := c.Services()
		menuTitle := entry.Title
		if entry.Kind == PaletteEntrySession {
			menuTitle = cleanAgentLabel(entry.Title)
		}
		s.h.AttachAdaptiveContextMenuLazy(c, p, btn, "palette-entry-actions-"+entry.Key, menuTitle, func() []kit.ActionSheetItem {
			copyIc := kit.CopyIcon
			return []kit.ActionSheetItem{{
				Label: tx.AgentCopySessionID(),
				Icon:  &copyIc,
				Run:   func() { services.WriteClipboard(copyID) },
			}}
		})
	}
}

func (s *Controller) RenderQuickPaletteOverlay(c *ui.Context, t *ui.Theme, p kit.Palette) {
	tx := s.h.Tx(c)
	tones := kit.AgentChatTones(s.h.Material(), t, p)
	surf := s.h.AgentSurfaces(t, p)

	kit.DialogBase(c.Key("quick-palette"), &s.palette.PaletteOpen, func(backdrop, panel ui.Element) {
		touch := s.h.UseTouchUI(c)
		sheet, sheetMaxListH := s.h.ConfigureAdaptiveDialog(c, backdrop, panel, 540)
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		if !sheet {
			vp := s.h.Viewport()
			backdrop.Justify(ui.Start).
				Padding(max(float32(56), vp.SafeTop+16), max(float32(16), vp.SafeRight+8), max(float32(16), vp.SafeBottom+8), max(float32(16), vp.SafeLeft+8))
		}
		panel.Column().Clip().
			Background(surf.PopoverBg).
			Label(tx.PaletteTitle())
		if !sheet {
			panel.Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.32))
		} else {
			panel.Shadow(0, -4, 20, 0, ui.RGBA(0, 0, 0, 0.24))
		}
		s.h.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 14})

		if !s.palette.PaletteOpen {
			kit.ClearPhoneModalUnderlayProgress(c, "dlg:quick-palette")
			return
		}
		if s.h.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "quick-palette", Sheet: sheet, Open: &s.palette.PaletteOpen, OnDismiss: s.CloseQuickPalette,
			BaseAlpha: 0.36, BorderColor: surf.PopoverBorder, DragHeaderHeight: 62, TrackUnderlay: true,
		}) {
			return
		}

		sections, entries := s.buildQuickPaletteSectionsCached(c, t, tx, s.palette.PaletteQuery)
		if s.palette.PaletteShownQuery != s.palette.PaletteQuery {
			s.palette.PaletteShownQuery = s.palette.PaletteQuery
			s.palette.PaletteShown = ""
		}
		total := len(entries)
		if total == 0 {
			s.palette.PaletteHighlight = 0
		} else if s.palette.PaletteHighlight < 0 {
			s.palette.PaletteHighlight = total - 1
		} else if s.palette.PaletteHighlight >= total {
			s.palette.PaletteHighlight = 0
		}

		runEntry := func(idx int) {
			if idx < 0 || idx >= len(entries) {
				return
			}
			fn := entries[idx].Run
			s.CloseQuickPalette()
			if fn != nil {
				fn()
			}
		}
		qc := quickPaletteRenderCtx{
			t: t, p: p, tones: tones, surf: surf, tx: tx,
			sections: sections, entries: entries, runEntry: runEntry,
			sheetMaxListH: sheetMaxListH, touch: touch, sheet: sheet,
			unfiltered: strings.TrimSpace(s.palette.PaletteQuery) == "",
		}

		panel.Children(func() {
			c.OnWindowShortcut(0, ui.KeyEscape, func() { s.CloseQuickPalette() })
			if qc.unfiltered {
				for i := 0; i < total && i < 6; i++ {
					idx := i
					c.OnWindowShortcut(ui.Cmd, ui.Key1+ui.Key(idx), func() { runEntry(idx) })
				}
			}
			if sheet {
				s.renderQuickPaletteResultsList(c, qc)
				ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)
				s.renderQuickPaletteSearchFilters(c, qc)
				s.renderQuickPaletteSearchRow(c, qc)
				return
			}
			inputFocused := s.renderQuickPaletteSearchRow(c, qc)
			s.renderQuickPaletteSearchFilters(c, qc)
			if !inputFocused {
				c.OnWindowShortcut(0, ui.KeyDown, func() {
					if total > 0 {
						s.palette.PaletteHighlight = (s.palette.PaletteHighlight + 1) % total
					}
				})
				c.OnWindowShortcut(0, ui.KeyUp, func() {
					if total > 0 {
						s.palette.PaletteHighlight = (s.palette.PaletteHighlight - 1 + total) % total
					}
				})
				c.OnWindowShortcut(0, ui.KeyEnter, func() {
					if total > 0 {
						runEntry(s.palette.PaletteHighlight)
					}
				})
			}
			s.renderQuickPaletteResultsList(c, qc)
			if !touch {
				ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)
				ui.Row(c.Key("quick-palette-footer")).Height(32).Padding(0, 14).Gap(8).
					AlignItems(ui.Center).Children(func() {
					for _, hint := range []string{tx.PaletteHintNavigate(), tx.PaletteHintConfirm(), tx.PaletteHintClose()} {
						ui.Box(c).Padding(2, 6).Radius(5).
							Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Shrink(0).Children(func() {
							ui.Text(c, hint).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine()
						})
					}
				})
			}
		})
	})
}
