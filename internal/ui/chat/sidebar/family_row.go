package sidebar

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type agentSidebarFamilyCardSpec struct {
	t               *ui.Theme
	p               kit.Palette
	m               kit.UIMetrics
	tx              locales.Messages
	fam             SessionFamily
	activeSessionID string
	keyPrefix       string
	compact         bool
	compactPinned   bool
	hideProjectMeta bool
	recentPosition  int
	previews        *sidebarPreviewRequests
	drag            *sidebarDragFrame
}

func familyCardChromeColors(t *ui.Theme, p kit.Palette, glass bool) (bg, border, div, rail ui.Color) {
	if !t.Dark {
		div = p.Text.Alpha(0.06)
		rail = p.Text.Alpha(0.11)
		if glass {
			return ui.RGBA(255, 255, 255, 0.36), p.Text.Alpha(0.08), div, rail
		}
		return p.Text.Alpha(0.028), p.Border.Alpha(0.75), div, rail
	}
	div = ui.RGBA(255, 255, 255, 0.07)
	rail = ui.RGBA(255, 255, 255, 0.14)
	if glass {
		return ui.RGBA(255, 255, 255, 0.04), ui.RGBA(255, 255, 255, 0.09), div, rail
	}
	return p.Text.Alpha(0.04), p.Border.Alpha(0.70), div, rail
}

func (s *Controller) renderAgentSessionFamilyCard(c *ui.Context, spec agentSidebarFamilyCardSpec) {
	t, p, m, tx := spec.t, spec.p, spec.m, spec.tx
	fam := spec.fam
	parent := fam.Parent
	keyPrefix := spec.keyPrefix
	phoneRoot := s.h.UsesPhoneSessionRoot()
	density := rowDensityFull
	if spec.compact {
		density = rowDensityCompactSettled
	} else if spec.compactPinned && !phoneRoot {
		density = rowDensityCompactPinned
	}
	compactChrome := density != rowDensityFull
	cardPad, childTopPad, childGap, _, rowH := s.familyCardMetricsForDensity(c, m, density)

	cardRadius := float32(8)
	if compactChrome {
		cardRadius = 6
		if phoneRoot {
			cardRadius = 10
		}
	} else if phoneRoot {
		cardRadius = 13
	}

	glass := s.h.Material() == 0
	cardBg, cardBorder, divColor, railColor := familyCardChromeColors(t, p, glass)
	expanded := s.isFamilyExpanded(fam, spec.activeSessionID)
	summary := s.summarizeFamilyChildren(fam)

	card := ui.Column(c.Key(keyPrefix+"fam-card-"+parent.ID)).
		FillWidth().MinWidth(0).Shrink(0).
		Padding(cardPad).Radius(cardRadius).
		Background(cardBg).Border(0.5, cardBorder)
	dropHover := s.attachFamilyCardDropTarget(c, card, fam, cardRadius, p, expanded, spec.drag)
	prog := kit.Progress(card, "fam-open-"+parent.ID, expanded, s.h.Motion(), c)

	card.Children(func() {
		s.renderAgentSessionRow(c, agentSidebarSessionRowSpec{
			t:               t,
			p:               p,
			m:               m,
			tx:              tx,
			sess:            parent,
			active:          parent.ID == spec.activeSessionID,
			keyPrefix:       keyPrefix,
			recentPosition:  spec.recentPosition,
			previews:        spec.previews,
			rowRole:         rowFamilyParent,
			familyRootID:    parent.ID,
			drag:            spec.drag,
			compactPinned:   spec.compactPinned,
			hideProjectMeta: spec.hideProjectMeta,
		})

		ui.Box(c).FillWidth().Height(2).Padding(0.5, 6, 1, 6).Children(func() {
			ui.Box(c).Fill().Background(divColor)
		})

		s.renderFamilyToggleBar(c, spec, summary, expanded, prog, dropHover)

		if expanded || prog > 0.005 {
			indentLeft := float32(10)
			if phoneRoot {
				indentLeft = 12
			}
			visibleChildren, foldedQuiet := s.splitFamilyVisibleChildren(fam, spec.activeSessionID)
			clip := ui.Column(c.Key(keyPrefix + "fam-children-" + parent.ID)).FillWidth().MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key(keyPrefix+"fam-content-"+parent.ID)).
					FillWidth().MinWidth(0).
					Padding(childTopPad, 0, 0, indentLeft).Shrink(0)
				content.Children(func() {
					ui.Box(c.Key(keyPrefix+"fam-rail-"+parent.ID)).
						Absolute().Left(4.5).Top(childTopPad+4).Bottom(6).
						Width(1.5).Radius(1).Background(railColor).IgnoreInput(true)
					ui.Column(c.Key(keyPrefix+"fam-rows-"+parent.ID)).
						FillWidth().MinWidth(0).Gap(childGap).Shrink(0).Children(func() {
						for i := range visibleChildren {
							child := visibleChildren[i]
							s.renderAgentSessionRow(c, agentSidebarSessionRowSpec{
								t:               t,
								p:               p,
								m:               m,
								tx:              tx,
								sess:            child,
								active:          child.ID == spec.activeSessionID,
								keyPrefix:       keyPrefix + "child-",
								recentPosition:  spec.recentPosition,
								previews:        spec.previews,
								rowRole:         rowFamilyChild,
								familyRootID:    parent.ID,
								drag:            spec.drag,
								compactPinned:   spec.compactPinned,
								hideProjectMeta: spec.hideProjectMeta,
							})
						}
						if foldedQuiet > 0 {
							s.renderFamilyQuietFoldRow(c, spec, parent.ID, foldedQuiet, compactChrome)
						}
					})
				})
			})
			if prog < 0.999 {
				childrenH := childTopPad + float32(len(visibleChildren))*rowH + float32(max(0, len(visibleChildren)-1))*childGap
				if foldedQuiet > 0 {
					childrenH += childGap + s.sidebarFamilyQuietBarHeight(c, m, compactChrome)
				}
				contentH := max(content.LayoutBounds().H, childrenH)
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!expanded)
			}
		}
	})
}

func (s *Controller) renderFamilyQuietFoldRow(
	c *ui.Context,
	spec agentSidebarFamilyCardSpec,
	parentID string,
	foldedQuiet int,
	compactChrome bool,
) {
	t, p, m, tx := spec.t, spec.p, spec.m, spec.tx
	sideTones := kit.AgentSidebarTextTones(t, p)
	surf := s.h.AgentSurfaces(t, p)
	barH := s.sidebarFamilyQuietBarHeight(c, m, compactChrome)
	label := tx.SidebarFamilyQuietFolded(foldedQuiet)
	btn := ui.ButtonBase(c.Key(spec.keyPrefix+"fam-quiet-"+parentID)).
		FillWidth().Height(barH).Radius(5).
		Padding(0, 8, 0, 8).Gap(4).
		AlignItems(ui.Center).Justify(ui.Start).
		Label(label)
	hovered := kit.TouchHover(c, btn)
	tone := sideTones.Meta
	if btn.Pressed() {
		btn.Background(p.Pressed)
		tone = p.Text
	} else if hovered {
		btn.Background(surf.RowHover)
		tone = sideTones.TitleRecede
	}
	kit.ApplyTouchPressScale(c, btn, 0.985, kit.MotionDisabled(s.h.Motion(), c))
	btn.Children(func() {
		ui.Text(c, label).FontSize(max(11, m.FontSize-2)).FontWeight(400).
			FontFeatures("tnum").TextColor(tone).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		kit.RenderDisclosureChevron(c, 10, 0.68, 0, tone)
	})
	btn.OnClick(func() {
		s.h.TouchHapticSelection(c)
		if s.shelves.Triage.FamilyQuietExpanded == nil {
			s.shelves.Triage.FamilyQuietExpanded = make(map[string]bool)
		}
		s.shelves.Triage.FamilyQuietExpanded[parentID] = true
	})
}

func (s *Controller) renderFamilyToggleBar(
	c *ui.Context,
	spec agentSidebarFamilyCardSpec,
	summary FamilyStatusSummary,
	expanded bool,
	prog float32,
	dropHover bool,
) {
	t, p, m, tx := spec.t, spec.p, spec.m, spec.tx
	parentID := spec.fam.Parent.ID
	phoneRoot := s.h.UsesPhoneSessionRoot()
	sideTones := kit.AgentSidebarTextTones(t, p)
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	surf := s.h.AgentSurfaces(t, p)
	disableMotion := kit.MotionDisabled(s.h.Motion(), c)

	compactChrome := spec.compact || (spec.compactPinned && !phoneRoot)
	barH := s.sidebarFamilyBarHeight(c, m, compactChrome)
	barRadius := float32(5)
	if compactChrome {
		barRadius = 4
		if phoneRoot {
			barRadius = 7
		}
	} else if phoneRoot {
		barRadius = 8
	}
	metaFontSize := max(float32(11), m.FontSize-2)
	badgeFontSize := max(float32(10.5), metaFontSize-0.5)
	if phoneRoot {
		metaFontSize = max(12, m.FontSize-1)
		badgeFontSize = max(11.5, metaFontSize-0.5)
	}

	tip := tx.SidebarFamilyExpandTooltip()
	if expanded {
		tip = tx.SidebarFamilyCollapseTooltip()
	}
	btn := ui.ButtonBase(c.Key(spec.keyPrefix+"fam-toggle-"+parentID)).
		FillWidth().Height(barH).Radius(barRadius).
		Padding(0, 6, 0, 6).Gap(4).
		AlignItems(ui.Center).Justify(ui.Start).
		Label(tip).Tooltip(tip)
	hovered := kit.TouchHover(c, btn)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if hovered {
		btn.Background(surf.RowHover)
	}
	kit.ApplyTouchPressScale(c, btn, 0.985, disableMotion)

	folderTone := sideTones.Section
	switch {
	case dropHover:
		folderTone = p.Accent
	case summary.Pending > 0:
		folderTone = statusColors.Pending
	case summary.Running > 0:
		folderTone = statusColors.Running
	case summary.Failed > 0:
		folderTone = statusColors.Failed
	case hovered || btn.Pressed():
		folderTone = p.Text
	}
	labelTone := sideTones.Section
	if dropHover {
		labelTone = p.Accent
	} else if hovered || btn.Pressed() {
		labelTone = sideTones.TitleRecede
	}

	btn.Children(func() {
		badgeCount := 0
		if summary.Pending > 0 {
			badgeCount++
		}
		if summary.Running > 0 {
			badgeCount++
		}
		if summary.Failed > 0 {
			badgeCount++
		}
		if summary.Unread > 0 && summary.Pending == 0 && summary.Failed == 0 {
			badgeCount++
		}
		barW := btn.LayoutBounds().W
		if barW <= 0 {
			winW, _ := c.Size()
			sideW := s.h.EffectiveSidebarWidth(winW)
			if sideW > 0 {
				barW = min(winW, sideW) - 20
			} else {
				barW = winW - 20
			}
		}
		countLabel := tx.SidebarFamilyChildrenCount(summary.Total)
		if barW > 0 && barW < 236 && badgeCount >= 2 {
			countLabel = strconv.Itoa(summary.Total)
		}

		ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(14, 14).Center().Scale(0.82, 0.82).Shrink(0).Children(func() {
				kit.AgentFolderIcon.StandardView(c, folderTone)
			})
			ui.Text(c, countLabel).
				FontSize(metaFontSize).FontWeight(500).FontFeatures("tnum").
				TextColor(labelTone).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		})

		ui.Row(c).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
			if dropHover {
				ui.Text(c, tx.SidebarFamilyDropHere()).
					FontSize(badgeFontSize).FontWeight(500).
					TextColor(p.Accent).SingleLine().Shrink(0)
			} else {
				s.renderFamilySummaryBadges(c, spec, summary, badgeFontSize)
			}
			kit.RenderDisclosureChevron(c, 12, 0.72, prog*90, sideTones.Meta)
		})
	})

	btn.OnClick(func() {
		s.h.TouchHapticSelection(c)
		if s.shelves.FamilyExpanded == nil {
			s.shelves.FamilyExpanded = make(map[string]bool)
		}
		s.shelves.FamilyExpanded[parentID] = !expanded
	})
}

func (s *Controller) renderFamilySummaryBadges(
	c *ui.Context,
	spec agentSidebarFamilyCardSpec,
	summary FamilyStatusSummary,
	badgeFont float32,
) {
	t, tx := spec.t, spec.tx
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	disableMotion := kit.MotionDisabled(s.h.Motion(), c)

	if summary.Pending > 0 {
		ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
			kit.RenderPixelPendingBeacon(c, 8, t.Dark, kit.SidebarStatusSpritePalette(statusColors.Pending))
			ui.Text(c, tx.SidebarFamilyPendingCount(summary.Pending)).
				FontSize(badgeFont).FontWeight(500).FontFeatures("tnum").
				TextColor(statusColors.Pending).SingleLine().Shrink(0)
		})
	}
	if summary.Running > 0 {
		ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 10, t.Dark, kit.SidebarStatusSpritePalette(statusColors.Running), disableMotion)
			ui.Text(c, tx.SidebarFamilyRunningCount(summary.Running)).
				FontSize(badgeFont).FontWeight(500).FontFeatures("tnum").
				TextColor(statusColors.Running).SingleLine().Shrink(0)
		})
	}
	if summary.Failed > 0 {
		ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(statusColors.Failed).Shrink(0)
			ui.Text(c, tx.SidebarFamilyFailedCount(summary.Failed)).
				FontSize(badgeFont).FontWeight(500).FontFeatures("tnum").
				TextColor(statusColors.Failed).SingleLine().Shrink(0)
		})
	}
	if summary.Unread > 0 && summary.Pending == 0 && summary.Failed == 0 {
		ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(statusColors.Completed).Shrink(0)
			ui.Text(c, tx.SidebarFamilyDoneCount(summary.Unread)).
				FontSize(badgeFont).FontWeight(500).FontFeatures("tnum").
				TextColor(statusColors.Completed).SingleLine().Shrink(0)
		})
	}
}
