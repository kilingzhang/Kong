package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"
)

type sidebarRowFlags struct {
	active            bool
	phoneRoot         bool
	compact           bool
	glass             bool
	searchHighlighted bool
	hasProj           bool
}

type sidebarRowWorkFlags struct {
	singleProjFiltered bool
	activelyRunning    bool
	waitingBackground  bool
	turnRunning        bool
	hasPin             bool
	hasFork            bool
}

type sidebarRowFrameFlags struct {
	rowHovered bool
	showAction bool
}

type sidebarRowRenderCtx struct {
	t              *ui.Theme
	p              kit.Palette
	m              kit.UIMetrics
	tx             locales.Messages
	surf           kit.AgentSurfaceSpec
	sideTones      kit.AgentSidebarTones
	statusColors   kit.SidebarSessionColors
	sess           agentproto.Session
	proj           agentproto.Project
	previews       *sidebarPreviewRequests
	keyPrefix      string
	title          string
	projLabel      string
	projText       string
	hostLabel      string
	statusLabel    string
	statusTip      string
	actionLabel    string
	actionIcon     kit.IconRef
	statusTone     ui.Color
	fgBacking      ui.Color
	labelColor     ui.Color
	sessRowH       float32
	sessRadius     float32
	monogramSize   float32
	monogramRadius float32
	titleLineH     float32
	metaLineH      float32
	pinW           float32
	pinH           float32
	reopenSize     float32
	pendingCount   int
	recentPosition int
	titleWeight    int
	rowRole        sidebarRowRole
	familyRootID   string
	drag           *sidebarDragFrame
	flags          sidebarRowFlags
	work           sidebarRowWorkFlags
	frame          sidebarRowFrameFlags
}

func (s *Controller) renderSidebarSessionRenameRow(
	c *ui.Context, m kit.UIMetrics, tx locales.Messages,
	sess agentproto.Session, keyPrefix, renameSource string, sessRowH float32,
) {
	if s.shelves.SidebarHoverCardID == sess.ID {
		s.shelves.SidebarHoverCardID = ""
		s.shelves.SidebarHoverCardSince = time.Time{}
	}
	finish := func(title string) {
		if s.search.RenamingSessionID != sess.ID || s.search.RenamingSessionSource != renameSource {
			return
		}
		s.search.RenamingSessionID = ""
		s.search.RenamingSessionSource = ""
		title = strings.TrimSpace(title)
		if title != "" && title != strings.TrimSpace(s.search.RenameOriginalTitle) && title != strings.TrimSpace(sess.Title) {
			s.h.RenameSession(sess.ID, title)
		}
	}
	ui.Row(c.Key(keyPrefix+"rename-"+sess.ID)).Height(sessRowH).Shrink(0).
		Padding(0, 4, 0, 8).AlignItems(ui.Center).MinWidth(0).Children(func() {
		in := ui.TextInput(c.Key("rename-in-"+sess.ID), &s.search.RenameDraft).
			Grow(1).MinWidth(0).Height(sessRowH).FontSize(m.FontSize).FontWeight(500).
			AutoFocus().
			Placeholder(tx.AgentRenamePlaceholder()).
			Label(tx.AgentRenamePlaceholder())
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEnter && k.Mods == 0 {
				finish(k.Text())
				return true
			}
			if k.Key == ui.KeyEscape {
				finish("")
				return true
			}
			return false
		})
		in.OnUnmount(func() {
			finish(s.search.RenameDraft)
		})
		if in.FocusLeft() {
			// Apply pending text input before reading the draft on blur.
			in.Changed()
			finish(s.search.RenameDraft)
		}
	})
}

func (s *Controller) buildSidebarSessionRowElement(
	c *ui.Context, rc *sidebarRowRenderCtx, fgBacking ui.Color, suppressClick func() bool,
) (ui.Element, ui.Element) {
	p := rc.p
	sess, proj := rc.sess, rc.proj
	keyPrefix, title := rc.keyPrefix, rc.title
	active, phoneRoot, compact, hasProj := rc.flags.active, rc.flags.phoneRoot, rc.flags.compact, rc.flags.hasProj
	searchHighlighted := rc.flags.searchHighlighted
	activelyRunning, turnRunning := rc.work.activelyRunning, rc.work.turnRunning
	sideTones := rc.sideTones

	// press is the row's session button, the element that takes presses. Phone
	// swipe drags attach to it so a mouse drag and a touch drag both reach the
	// swipe tray instead of the button's click target.
	var press ui.Element
	row := ui.Column(c.Key(keyPrefix + "row-" + sess.ID)).MinHeight(rc.sessRowH).Radius(rc.sessRadius).MinWidth(0).Shrink(0)
	if fgBacking.A > 0 {
		row.Background(fgBacking)
	}
	if searchHighlighted && s.search.SearchShown != sess.ID {
		s.search.SearchShown = sess.ID
		row.ScrollIntoView()
	}
	rowHovered := kit.TouchHover(c, row)
	draggingAny := rc.drag != nil && (rc.drag.isDraggingAny || rc.drag.activeSessionID != "")
	// Hover extras stay in the docked sidebar: the phone list is a full-width
	// page with no room for the preview card, and its actions live in the
	// swipe tray. The row still highlights under a mouse.
	hoverExtras := rowHovered && !kit.IsPhoneWorkspace(c) && !draggingAny
	if hoverExtras {
		s.shelves.HoveredSessionID = sess.ID
		if s.shelves.SidebarHoverCardID != sess.ID {
			s.shelves.SidebarHoverCardID = sess.ID
			s.shelves.SidebarHoverCardSince = c.Now()
		}
		if elapsed := c.Now().Sub(s.shelves.SidebarHoverCardSince); elapsed < HoverCardDelay {
			c.After(HoverCardDelay - elapsed)
		}
		row.Bind(&s.shelves.SidebarHoverCardAnchor)
		rc.previews.hover = &sidebarHoverCardRequest{session: sess}
	} else if s.shelves.SidebarHoverCardID == sess.ID {
		s.shelves.SidebarHoverCardID = ""
		s.shelves.SidebarHoverCardSince = time.Time{}
	}
	rc.fgBacking = fgBacking
	rc.frame = sidebarRowFrameFlags{
		rowHovered: rowHovered,
		showAction: hoverExtras && !turnRunning,
	}
	s.h.AttachAdaptiveContextMenuLazy(c, p, row, "session-actions-"+keyPrefix+sess.ID, title, func() []kit.ActionSheetItem {
		return s.buildSidebarSessionMenuItems(c, rc)
	})
	dropHover := false
	if rc.rowRole == rowStandalone && rc.drag != nil {
		dropHover = s.attachStandaloneRowDropTarget(c, row, sess, rc.sessRadius, p)
	}

	row.Children(func() {
		openSession := func() {			if suppressClick != nil && suppressClick() {
				return
			}
			s.h.TouchHapticSelection(c)
			s.h.SetCompactSidebarOpen(false)
			if rc.recentPosition >= 0 {
				s.shelves.SidebarRecentSessionID = sess.ID
				s.shelves.SidebarRecentPosition = rc.recentPosition
			}
			s.h.EnterPhoneThreadView()
			s.h.BindActivePaneToSession(sess.ID)
		}
		hasUnread := rc.statusLabel != ""
		isError := sess.Status == "error"
		shouldRecede := !phoneRoot && !active && !searchHighlighted && rc.pendingCount == 0 && !hasUnread && !isError
		titleWeight := 500
		if phoneRoot && (active || hasUnread || activelyRunning) {
			titleWeight = 600
		} else if shouldRecede {
			titleWeight = 400
		}
		var labelColor ui.Color
		switch {
		case rowHovered || searchHighlighted || active || rc.pendingCount > 0:
			labelColor = sideTones.TitleActive
		case compact && hasUnread:
			labelColor = sideTones.Section
		case hasUnread:
			labelColor = sideTones.TitleActive
		case isError:
			labelColor = sideTones.TitleFailed
		case compact:
			labelColor = sideTones.Meta
		case phoneRoot:
			labelColor = sideTones.TitleActive
		default:
			labelColor = sideTones.TitleRecede
		}
		rc.titleWeight = titleWeight
		rc.labelColor = labelColor
		if compact {
			press = s.renderCompactSidebarSessionRow(c, row, rc, openSession)
		} else {
			branch := strings.TrimSpace(sess.Branch)
			if wtLbl := s.h.WorktreeSidebarLabel(sess); wtLbl != "" {
				branch = wtLbl
			} else if branch == "" && hasProj && strings.TrimSpace(proj.RootPath) != "" {
				branch, _ = s.h.CachedGitBranchForProject(proj)
			}
			press = s.renderFullSidebarSessionRow(c, row, rc, branch, openSession)
		}
		if dropHover {
			s.renderSidebarStandaloneDropBadge(c, rc.t, p, rc.m, rc.tx, rc.sessRowH)
		}
	})
	return row, press
}

func (s *Controller) buildSidebarSessionPinMenuItems(sess agentproto.Session, tx locales.Messages) []kit.ActionSheetItem {
	pinLbl := tx.AgentPinSession()
	pinMenuIc := kit.AgentPinIcon
	if sess.PinnedAt != nil {
		pinLbl = tx.AgentUnpinSession()
		pinMenuIc = kit.AgentPinSlashIcon
	}
	items := []kit.ActionSheetItem{{
		Label: pinLbl,
		Icon:  &pinMenuIc,
		Run:   func() { s.h.ToggleSessionPin(sess.ID) },
	}}
	if sess.PinnedAt == nil {
		return items
	}
	canUp, canDown := s.h.PinnedSessionMoveBounds(sess.ID)
	moveUpIc := kit.RDChevronUpIcon
	moveDownIc := kit.RDChevronDownIcon
	return append(items,
		kit.ActionSheetItem{
			Label: tx.AgentMovePinUp(),
			Icon:  &moveUpIc,
			Run: func() {
				if canUp {
					s.h.MovePinnedSession(sess.ID, -1)
				} else {
					s.h.ShowActionBlockedToast(tx.AgentMovePinUp(), tx.AgentPinMoveBlockedTop())
				}
			},
		},
		kit.ActionSheetItem{
			Label: tx.AgentMovePinDown(),
			Icon:  &moveDownIc,
			Run: func() {
				if canDown {
					s.h.MovePinnedSession(sess.ID, 1)
				} else {
					s.h.ShowActionBlockedToast(tx.AgentMovePinDown(), tx.AgentPinMoveBlockedBottom())
				}
			},
		},
	)
}

func (s *Controller) buildSidebarSessionMenuItems(c *ui.Context, rc *sidebarRowRenderCtx) []kit.ActionSheetItem {
	tx, sess, proj := rc.tx, rc.sess, rc.proj
	keyPrefix := rc.keyPrefix
	hasProj := rc.flags.hasProj
	singleProjFiltered, turnRunning := rc.work.singleProjFiltered, rc.work.turnRunning
	services := c.Services()
	settleIc := kit.AgentSettleCheckIcon
	if sess.SettledAt != nil {
		settleIc = kit.AgentResetIcon
	}
	filterIc := kit.AgentListFilterIcon
	copyMenuIc := kit.CopyIcon
	renameIc := kit.WSEditIcon
	regenIc := kit.AgentSparkIcon
	forkIc := kit.AgentForkIcon
	archiveIc := kit.AgentArchiveIcon
	sessionMenuItems := s.buildSidebarSessionPinMenuItems(sess, tx)
	var unreadIDs []string
	if rc.rowRole == rowFamilyParent {
		unreadIDs = agentproto.ResolveSessionFamilyUnreadIDs(s.h.IndexSessions(), s.h.SidebarSessionGroups(), sess.ID)
	}
	hasUnreadChildren := rc.rowRole == rowFamilyParent && (len(unreadIDs) > 1 || (len(unreadIDs) == 1 && unreadIDs[0] != sess.ID))
	addMarkFamilyRead := func() {
		markReadIc := kit.AgentMarkReadIcon
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: tx.AgentMarkFamilyRead(),
			Icon:  &markReadIc,
			Run: func() {
				s.h.SetSessionUnread(sess.ID, false)
			},
		})
	}
	if !turnRunning {
		settleLbl := tx.AgentSettleSession()
		if sess.SettledAt != nil {
			settleLbl = tx.AgentReopenSession()
		}
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: settleLbl,
			Icon:  &settleIc,
			Run: func() {
				s.h.ToggleSessionSettled(sess.ID)
			},
		})
		if hasUnreadChildren {
			addMarkFamilyRead()
			if !sess.HasUnread {
				unreadIc := kit.AgentMarkUnreadIcon
				sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
					Label: tx.AgentMarkSessionUnread(),
					Icon:  &unreadIc,
					Run: func() {
						s.h.SetSessionUnread(sess.ID, true)
					},
				})
			}
		} else {
			unreadLbl := tx.AgentMarkSessionUnread()
			unreadIc := kit.AgentMarkUnreadIcon
			if sess.HasUnread {
				unreadLbl = tx.AgentMarkSessionRead()
				unreadIc = kit.AgentMarkReadIcon
			}
			sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
				Label: unreadLbl,
				Icon:  &unreadIc,
				Run: func() {
					s.h.ToggleSessionUnread(sess.ID)
				},
			})
		}
	} else if hasUnreadChildren {
		addMarkFamilyRead()
	}
	if _, isGrouped := s.isGroupedChildSession(sess.ID); isGrouped {
		removeFolderIc := kit.AgentFolderRemoveIcon
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: tx.SidebarFamilyRemoveFromFolder(),
			Icon:  &removeFolderIc,
			Run: func() {
				s.h.SetSidebarSessionGroup(sess.ID, "")
			},
		})
	}
	if hasProj {
		filterLbl := tx.SidebarFilterByProject(kit.ProjectDisplayName(tx, proj))
		if singleProjFiltered {
			filterLbl = tx.SidebarShowAllProjects()
		}
		projID := proj.ID
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: filterLbl,
			Icon:  &filterIc,
			Run: func() {
				if singleProjFiltered {
					s.h.ClearProjectFilter()
				} else {
					s.h.SetSingleProjectFilter(projID)
				}
			},
		})
	}
	if hasProj && proj.RootPath != "" {
		rootPath := proj.RootPath
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: tx.AgentCopyPath(),
			Icon:  &copyMenuIc,
			Run: func() {
				services.WriteClipboard(rootPath)
				s.h.QueueToast("success", tx.ServerCopied(), "")
			},
		})
	}
	if copyID := s.h.SessionCopyID(sess); copyID != "" {
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: tx.AgentCopySessionID(),
			Icon:  &copyMenuIc,
			Run: func() {
				services.WriteClipboard(copyID)
				s.h.QueueToast("success", tx.ServerCopied(), "")
			},
		})
	}
	sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
		Label: tx.AgentRenameSession(),
		Icon:  &renameIc,
		Run: func() {
			s.search.RenamingSessionID = sess.ID
			s.search.RenamingSessionSource = keyPrefix
			s.search.RenameOriginalTitle = sess.Title
			s.search.RenameDraft = sess.Title
		},
	})
	regenLbl := tx.AgentRegenerateTitle()
	if sess.TitlePending {
		regenLbl = tx.AgentRegeneratingTitle()
	}
	sessionMenuItems = append(sessionMenuItems,
		kit.ActionSheetItem{
			Label: regenLbl,
			Icon:  &regenIc,
			Run: func() {
				if reason := s.h.TitleRegenBlockedReason(tx, sess, turnRunning); reason != "" {
					s.h.ShowActionBlockedToast(tx.AgentRegenerateTitle(), reason)
				} else {
					s.h.RegenerateSessionTitle(sess.ID)
				}
			},
		},
		kit.ActionSheetItem{
			Label: tx.AgentTurnForkAction(),
			Icon:  &forkIc,
			Run: func() {
				s.h.ForkSession(sess.ID, "")
			},
		},
	)
	if !turnRunning {
		sessionMenuItems = append(sessionMenuItems,
			kit.ActionSheetItem{Separator: true},
			kit.ActionSheetItem{
				Label:       tx.AgentArchiveSession(),
				Icon:        &archiveIc,
				Destructive: true,
				Run: func() {
					s.h.RequestArchiveWithCheck(sess.ID)
				},
			},
		)
	}
	return sessionMenuItems
}

func (s *Controller) styleSidebarRowSurface(c *ui.Context, el ui.Element, rc *sidebarRowRenderCtx, pressed bool) {
	t, p, surf := rc.t, rc.p, rc.surf
	sessRadius, fgBacking := rc.sessRadius, rc.fgBacking
	active, phoneRoot, glass, searchHighlighted := rc.flags.active, rc.flags.phoneRoot, rc.flags.glass, rc.flags.searchHighlighted
	rowHovered := rc.frame.rowHovered
	if active {
		if glass && !phoneRoot {
			el.LinearGradient(kit.SelectionCapsule(t.Dark)).BorderLinearGradient(kit.SelectionRim(t.Dark))
		} else {
			cardBg := surf.RowSelected
			cardBorder := p.BorderStrong.Alpha(0.75)
			if !t.Dark {
				cardBg = p.SurfaceRaised
				if cardBg.A == 0 || p.Canvas != ui.Hex("#f6f7fb") {
					cardBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.90)
					cardBg.A = 255
				}
				cardBorder = p.Text.Alpha(0.06)
				if phoneRoot {
					cardBg.A = 255
					cardBorder = p.BorderStrong.Alpha(0.55)
				}
			} else {
				cardBg = p.Text.Alpha(0.11)
				if p.Canvas == ui.Hex("#10131e") {
					cardBg = ui.Hex("#23293e")
				}
				cardBorder = p.Text.Alpha(0.07)
				if phoneRoot {
					cardBg = p.Text.Alpha(0.075)
					cardBorder = p.Text.Alpha(0.14)
				}
			}
			el.Background(cardBg)
			ui.Box(c).Absolute().Fill().Radius(sessRadius).Border(1, cardBorder).IgnoreInput(true)
		}
	} else if pressed {
		el.Background(p.Pressed)
		if phoneRoot {
			ui.Box(c).Absolute().Fill().Radius(sessRadius).Border(0.5, p.Border.Alpha(0.55)).IgnoreInput(true)
		}
	} else if searchHighlighted {
		el.Background(surf.RowSelected).Border(1, p.Accent.Alpha(0.45))
	} else if rowHovered {
		hoverBg := surf.RowHover
		if !t.Dark {
			if glass {
				hoverBg = ui.RGBA(255, 255, 255, 0.62)
			} else {
				hoverBg = p.SurfaceRaised.Alpha(0.68)
			}
		} else if glass {
			hoverBg = ui.RGBA(255, 255, 255, 0.08)
		} else {
			hoverBg = p.Text.Alpha(0.08)
		}
		el.Background(hoverBg)
	} else if phoneRoot {
		cardBg := p.Text.Alpha(0.045)
		cardBorder := p.Text.Alpha(0.075)
		if !t.Dark {
			cardBg = p.SurfaceRaised
			if cardBg.A == 0 {
				cardBg = ui.Hex("#ffffff")
			}
			cardBorder = p.Text.Alpha(0.07)
		} else if fgBacking.A > 0 {
			cardBg = fgBacking
		}
		el.Background(cardBg)
		ui.Box(c).Absolute().Fill().Radius(sessRadius).Border(0.5, cardBorder).IgnoreInput(true)
	}
}

func (s *Controller) renderCompactSidebarSessionRow(c *ui.Context, row ui.Element, rc *sidebarRowRenderCtx, openSession func()) ui.Element {
	t, p, m, tx := rc.t, rc.p, rc.m, rc.tx
	sess, proj := rc.sess, rc.proj
	keyPrefix, title, projLabel, projText, hostLabel := rc.keyPrefix, rc.title, rc.projLabel, rc.projText, rc.hostLabel
	statusTip, statusTone := rc.statusTip, rc.statusTone
	sessRowH, sessRadius, monogramSize, monogramRadius, pinW, pinH, reopenSize := rc.sessRowH, rc.sessRadius, rc.monogramSize, rc.monogramRadius, rc.pinW, rc.pinH, rc.reopenSize
	sideTones, labelColor, titleWeight := rc.sideTones, rc.labelColor, rc.titleWeight
	active, glass := rc.flags.active, rc.flags.glass
	hasFork := rc.work.hasFork
	rowHovered := rc.frame.rowHovered
	effEngine := sess.EffectiveEngine()
	engineLabel := s.h.EngineDisplayLabel(tx, effEngine)
	ref := s.h.BuildSessionReference(sess, strings.TrimSpace(proj.Name))
	var btn, content ui.Element
	sessionButton := func() ui.Element {
		b := ui.ButtonBase(c.Key(keyPrefix + "btn-" + sess.ID)).Label(title).AccessSelected(active).OnClick(openSession)
		b.Description(engineLabel)
		kit.ApplyTouchPressScale(c, b, 0.985, kit.MotionDisabled(s.h.Motion(), c))
		return b
	}
	monogram := func(size, radius, fontSize float32) {
		kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: projLabel, Size: size, Radius: radius, FontSize: fontSize})
	}
	styleSidebarRowSurface := func(el ui.Element, pressed bool) {
		s.styleSidebarRowSurface(c, el, rc, pressed)
	}
	btn = sessionButton().Height(sessRowH).Radius(sessRadius)
	if !s.h.UseTouchUI(c) {
		btn.Drag(ref)
		s.trackDraggingRow(row, btn, rc)
	}
	content = btn
	content.FillWidth().Shrink(0).MinWidth(0).Padding(0, 8, 0, 8).
		Gap(6).AlignItems(ui.Center).Justify(ui.Start).Tooltip(projText)
	showReopen := rowHovered || btn.Focused() || s.h.UseTouchUI(c)
	metaFontSize := max(float32(11), m.FontSize-2)
	compactHostLabel := ""
	if hostLabel != "" && len(s.search.MachineFilterIDs) != 1 {
		compactHostLabel = hostLabel
	}
	tsMs := max(sess.UpdatedAt, sess.CreatedAt)
	age := ""
	if !s.h.UseTouchUI(c) {
		age = kit.FormatRelativeAge(tx, c.Now(), tsMs)
	}
	ageSlotMinW := max(reopenSize-4, metaFontSize*2.1)
	var sepEl, ageSlot ui.Element
	hasSep := false
	content.Children(func() {
		if active || rowHovered {
			monogram(monogramSize, monogramRadius, 7.5)
		} else {
			kit.RenderMutedProjectMonogram(c, p, projLabel, monogramSize, monogramRadius, 7.5)
		}
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
			if statusTip != "" {
				ui.Box(c.Key(keyPrefix+"unread-"+sess.ID)).Size(5, 5).Radius(1.5).
					Background(statusTone).Label(statusTip).Tooltip(statusTip).Shrink(0)
			}
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(max(12, m.FontSize-0.5)).FontWeight(titleWeight).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(labelColor)
			})
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4).Children(func() {
				if hasFork {
					forkTone := sideTones.Section
					if active || rowHovered {
						forkTone = sideTones.TitleRecede
					}
					ui.Box(c.Key(keyPrefix+"fork-"+sess.ID)).Size(pinW, pinH).Center().Shrink(0).Children(func() {
						kit.AgentForkIcon.StandardView(c, forkTone)
					})
				}
				if compactHostLabel != "" {
					displayHost := kit.DisplayHostLabel(compactHostLabel)
					ui.Row(c).MaxWidth(84).MinWidth(0).Shrink(0).
						AlignItems(ui.Center).Tooltip(tx.SidebarMachineScope(compactHostLabel)).Children(func() {
						ui.Text(c, displayHost).FontSize(metaFontSize).FontWeight(400).
							TextColor(sideTones.Meta).SingleLine().Ellipsis("…").MinWidth(0)
					})
					if age != "" {
						sepEl = ui.Text(c, "·").FontSize(metaFontSize).FontWeight(400).
							TextColor(sideTones.Meta.Alpha(0.55)).SingleLine().Shrink(0)
						hasSep = true
					}
				}
				ageSlot = ui.Row(c).MinWidth(ageSlotMinW).Shrink(0).
					AlignItems(ui.Center).Justify(ui.End)
				ageSlot.Children(func() {
					if age != "" {
						ui.Text(c, age).FontSize(metaFontSize).FontWeight(400).FontFeatures("tnum").
							TextColor(sideTones.Meta).SingleLine().Shrink(0)
					}
				})
			})
		})
	})
	if glass {
		row.Border(kit.SelectionRimWidth(t.Dark), ui.Color{})
	}
	styleSidebarRowSurface(row, btn.Pressed())
	reopen := ui.ButtonBase(c.Key(keyPrefix+"reopen-"+sess.ID)).
		Absolute().Right(4).Top((sessRowH-reopenSize)/2).Size(reopenSize, reopenSize).
		Radius(5).Center().Label(tx.AgentReopenSession()).Tooltip(tx.AgentReopenSession())
	if reopen.Pressed() {
		reopen.Background(p.Pressed)
	} else if reopen.Hovered() {
		reopen.Background(p.Hover)
	}
	reopenVisible := showReopen || reopen.Focused()
	if reopenVisible {
		if hasSep {
			sepEl.Opacity(0).AccessHidden(true)
		}
		ageSlot.Opacity(0).AccessHidden(true)
	} else {
		reopen.Opacity(0)
	}
	reopen.Children(func() { kit.AgentResetIcon.StandardView(c, sideTones.Section) })
	reopen.OnClick(func() { s.h.SetSessionSettled(sess.ID, false) })
	return btn
}

func (s *Controller) renderFullSidebarSessionRow(c *ui.Context, row ui.Element, rc *sidebarRowRenderCtx, branch string, openSession func()) ui.Element {
	t, p, m, tx := rc.t, rc.p, rc.m, rc.tx
	sess, proj := rc.sess, rc.proj
	keyPrefix, title, projLabel, projText, hostLabel := rc.keyPrefix, rc.title, rc.projLabel, rc.projText, rc.hostLabel
	statusTip, statusTone := rc.statusTip, rc.statusTone
	sessRowH, sessRadius, monogramSize, monogramRadius := rc.sessRowH, rc.sessRadius, rc.monogramSize, rc.monogramRadius
	titleLineH, metaLineH, pinW, pinH := rc.titleLineH, rc.metaLineH, rc.pinW, rc.pinH
	sideTones, statusColors := rc.sideTones, rc.statusColors
	pendingCount, titleWeight, labelColor := rc.pendingCount, rc.titleWeight, rc.labelColor
	active, phoneRoot, glass := rc.flags.active, rc.flags.phoneRoot, rc.flags.glass
	activelyRunning, hasPin, hasFork := rc.work.activelyRunning, rc.work.hasPin, rc.work.hasFork
	rowHovered, showAction := rc.frame.rowHovered, rc.frame.showAction
	effEngine := sess.EffectiveEngine()
	engineLabel := s.h.EngineDisplayLabel(tx, effEngine)
	ref := s.h.BuildSessionReference(sess, strings.TrimSpace(proj.Name))
	var btn, content ui.Element
	sessionButton := func() ui.Element {
		b := ui.ButtonBase(c.Key(keyPrefix + "btn-" + sess.ID)).Label(title).AccessSelected(active).OnClick(openSession)
		b.Description(engineLabel)
		kit.ApplyTouchPressScale(c, b, 0.985, kit.MotionDisabled(s.h.Motion(), c))
		return b
	}
	monogram := func(size, radius, fontSize float32) {
		kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: projLabel, Size: size, Radius: radius, FontSize: fontSize})
	}
	styleSidebarRowSurface := func(el ui.Element, pressed bool) {
		s.styleSidebarRowSurface(c, el, rc, pressed)
	}
	rowPadV, rowPadH := float32(4), float32(8)
	rowGap := float32(0)
	titleFontSize := m.FontSize
	metaFontSize := max(float32(11), m.FontSize-2)
	if phoneRoot {
		rowPadV, rowPadH = 9, 12
		rowGap = 3
		titleFontSize = max(15, m.FontSize+1.5)
		metaFontSize = max(12.5, m.FontSize-0.5)
		titleLineH = max(22, titleLineH+2)
		metaLineH = max(18, metaLineH+2)
	}
	btn = sessionButton().Height(sessRowH).Radius(sessRadius)
	if !s.h.UseTouchUI(c) {
		btn.Drag(ref)
		s.trackDraggingRow(row, btn, rc)
	}
	content = btn
	content.Column().FillWidth().Shrink(0).MinWidth(0).Padding(rowPadV, rowPadH, rowPadV, rowPadH).
		Gap(rowGap).AlignItems(ui.Start).Justify(ui.Center)
	var pinSlot ui.Element
	content.Children(func() {
		renderStatus := func() { s.renderSidebarRowStatusBadge(c, rc, metaFontSize) }

		titleRow := ui.Row(c.Key(keyPrefix + "title-" + sess.ID)).FillWidth().Height(titleLineH).
			AlignItems(ui.Center).Gap(6).MinWidth(0)
		if showAction {
			rightPad := float32(68)
			if hasPin {
				rightPad += pinW + 4
			}
			titleRow.Padding(0, rightPad, 0, 0)
		}
		titleRow.Children(func() {
			if statusTip != "" {
				ui.Box(c.Key(keyPrefix+"unread-"+sess.ID)).Size(6, 6).Radius(3).
					Background(statusTone).Label(statusTip).Tooltip(statusTip).Shrink(0)
			}
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
				lbl := ui.Text(c, title).FontSize(titleFontSize).FontWeight(titleWeight).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(labelColor)
				if sess.TitlePending {
					lbl.Opacity(0.55)
				}
			})
			statusSlot := ui.Row(c.Key(keyPrefix + "status-slot-" + sess.ID)).Height(titleLineH).
				Shrink(0).AlignItems(ui.Center).Justify(ui.End).Gap(4)
			statusSlot.Children(func() {
				if showAction {
					return
				}
				statusBadge := func() {
					ui.Row(c.Key(keyPrefix + "status-" + sess.ID)).Shrink(0).
						AlignItems(ui.Center).Gap(4).Justify(ui.End).Children(renderStatus)
				}
				if !activelyRunning {
					statusBadge()
				}
				if hasFork {
					forkTone := sideTones.Section
					if active || rowHovered {
						forkTone = sideTones.TitleRecede
					}
					ui.Box(c.Key(keyPrefix+"fork-"+sess.ID)).Size(pinW, pinH).Center().Shrink(0).Children(func() {
						kit.AgentForkIcon.StandardView(c, forkTone)
					})
				}
				if hasPin {
					pinSlot = ui.Box(c).Size(pinW, pinH).Shrink(0)
				} else if phoneRoot {
					ui.Box(c).Size(pinW, pinH).Center().Shrink(0).Children(func() {
						kit.RenderDisclosureChevron(c, 12, 0.72, 0, sideTones.Meta.Alpha(0.55))
					})
				}
				if activelyRunning {
					statusBadge()
				}
			})
		})

		meta := ui.Row(c.Key(keyPrefix+"meta-"+sess.ID)).FillWidth().Height(metaLineH).
			Margin(1, 0, 0, 0).AlignItems(ui.Center).Gap(5).MinWidth(0)
		meta.Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(5).Children(func() {
				monogram(monogramSize, monogramRadius, func() float32 {
					if phoneRoot {
						return 8.5
					}
					return 7.5
				}())
				ui.Text(c, projText).FontSize(metaFontSize).FontWeight(400).
					TextColor(sideTones.Meta).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).
					Translate(0, -0.75)
				if branch != "" {
					ui.Text(c, "·").FontSize(metaFontSize).FontWeight(400).
						TextColor(sideTones.Meta.Alpha(0.7)).SingleLine().Shrink(0).
						Translate(0, -0.75)
					ui.Text(c, branch).FontSize(metaFontSize).FontWeight(400).TextColor(sideTones.Meta).
						SingleLine().Ellipsis("…").Shrink(2).MinWidth(0).
						Translate(0, -0.75)
				}
			})
			if pendingCount > 0 {
				badge := tx.AgentSidebarPendingBadge(pendingCount)
				ui.Row(c.Key(keyPrefix+"pending-"+sess.ID)).
					Padding(1, 5).Radius(99).Gap(3).AlignItems(ui.Center).Shrink(0).
					Background(statusColors.PendingBackground).Border(0.5, statusColors.Pending.Alpha(0.26)).
					Tooltip(badge).Children(func() {
					kit.RenderPixelPendingBeacon(c, 9, t.Dark, kit.SidebarStatusSpritePalette(statusColors.Pending))
					ui.Text(c, badge).FontSize(max(10, m.FontSize-3)).FontWeight(500).FontFeatures("tnum").
						TextColor(statusColors.Pending).SingleLine()
				})
			}
			if hostLabel != "" {
				displayHost := kit.DisplayHostLabel(hostLabel)
				hostMaxW := float32(128)
				if pendingCount > 0 {
					hostMaxW = 76
				}
				ui.Row(c).Shrink(0).MaxWidth(hostMaxW).AlignItems(ui.Center).Gap(2).
					Tooltip(tx.SidebarMachineScope(hostLabel)).Children(func() {
					kit.SidebarMachineIcon.StandardView(c, sideTones.Meta).Shrink(0).
						Label(tx.SidebarMachineScope(hostLabel)).Translate(0, 0.25)
					ui.Text(c, displayHost).FontSize(metaFontSize).FontWeight(400).
						TextColor(sideTones.Meta).SingleLine().Ellipsis("…").MinWidth(0).
						Translate(0, -0.75)
				})
			}
			brandCol := EngineBrandColor(effEngine, t.Dark, sideTones.Meta, active || rowHovered, false)
			ui.Box(c).Size(pinW, metaLineH).Center().Shrink(0).Children(func() {
				kit.EngineBrandIcon(effEngine).DrawView(c, 13.5, brandCol, 0, false).
					Label(engineLabel).Tooltip(engineLabel).Translate(0, 0.25)
			})
		})
	})
	if glass {
		row.Border(kit.SelectionRimWidth(t.Dark), ui.Color{})
	}
	styleSidebarRowSurface(row, btn.Pressed())
	s.renderSidebarRowPinAndSettle(c, pinSlot, rc, rowPadV, rowPadH)
	return btn
}

func (s *Controller) renderSidebarRowStatusBadge(c *ui.Context, rc *sidebarRowRenderCtx, metaFontSize float32) {
	t, tx, sess := rc.t, rc.tx, rc.sess
	keyPrefix, statusLabel, statusTone := rc.keyPrefix, rc.statusLabel, rc.statusTone
	pinW, pinH := rc.pinW, rc.pinH
	sideTones, statusColors := rc.sideTones, rc.statusColors
	activelyRunning, waitingBackground := rc.work.activelyRunning, rc.work.waitingBackground
	if activelyRunning {
		startMs := max(sess.UpdatedAt, sess.CreatedAt)
		if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			startMs = *sess.TurnStartedAt
		}
		var elapsed time.Duration
		if startMs > 0 {
			elapsed = max(0, c.Now().Sub(time.UnixMilli(startMs)))
		}
		goal := sess.Schedulers.Goal
		if info := s.h.SessionViewInfo(sess.ID); info.Goal != nil {
			goal = info.Goal
		}
		ui.Text(c, kit.FormatSidebarDuration(tx, elapsed)).
			FontSize(metaFontSize).FontWeight(500).FontFeatures("tnum").
			TextColor(statusColors.Running).SingleLine().Shrink(0)
		if goal != nil && agentproto.NormalizeThreadGoalStatus(goal.Status) == "active" {
			kit.AgentGoalIcon.StandardView(c, statusColors.Running).
				Label(tx.AgentGoalTitle()).Tooltip(tx.AgentGoalTitle()).Shrink(0)
		}
		ui.Box(c).Size(pinW, pinH).Center().Shrink(0).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 11, t.Dark, kit.SidebarStatusSpritePalette(statusColors.Running), kit.MotionDisabled(s.h.Motion(), c))
		})
	} else if waitingBackground {
		// Match T3 Code Sidebar.logic.ts: background work awaiting completion renders
		// a non-pulsing muted Waiting badge (amber when output has stalled).
		waitColor := sideTones.Meta
		waitTip := tx.AgentBackgroundTasksRunning(sess.BackgroundTaskCount)
		if sess.BackgroundTaskStalledSinceMs > 0 {
			silentFor := max(time.Minute, c.Now().Sub(time.UnixMilli(sess.BackgroundTaskStalledSinceMs)))
			waitColor = statusColors.Pending
			waitTip = tx.AgentBackgroundTaskStalledTooltip(kit.FormatSidebarDuration(tx, silentFor))
		}
		ui.Row(c.Key(keyPrefix + "bg-wait-" + sess.ID)).AlignItems(ui.Center).Gap(4).Shrink(0).Tooltip(waitTip).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(waitColor).Shrink(0)
			ui.Text(c, tx.SidebarWaiting()).
				FontSize(metaFontSize).FontWeight(500).
				TextColor(waitColor).SingleLine().Shrink(0)
		})
	} else if kit.SessionHasActiveTurnStall(sess) {
		stallColor := statusColors.Pending
		stallTip := s.h.FormatTurnStallText(tx, c.Now(), sess.TurnStall)
		ui.Row(c.Key(keyPrefix + "turn-stall-" + sess.ID)).AlignItems(ui.Center).Gap(4).Shrink(0).Tooltip(stallTip).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(stallColor).Shrink(0)
			ui.Text(c, tx.SidebarStalled()).
				FontSize(metaFontSize).FontWeight(500).
				TextColor(stallColor).SingleLine().Shrink(0)
		})
	} else if statusLabel != "" {
		age := kit.FormatRelativeAge(tx, c.Now(), max(sess.UpdatedAt, sess.CreatedAt))
		ui.Text(c, statusLabel).
			FontSize(metaFontSize).FontWeight(500).TextColor(statusTone).
			SingleLine().Shrink(0).Tooltip(age)
	} else {
		tsMs := max(sess.UpdatedAt, sess.CreatedAt)
		if age := kit.FormatRelativeAge(tx, c.Now(), tsMs); age != "" {
			ui.Text(c, age).
				FontSize(metaFontSize).FontWeight(400).FontFeatures("tnum").
				TextColor(sideTones.Meta).SingleLine().Shrink(0)
		}
	}
}

func (s *Controller) renderSidebarRowPinAndSettle(c *ui.Context, pinSlot ui.Element, rc *sidebarRowRenderCtx, rowPadV, rowPadH float32) {
	p, m, tx, sess := rc.p, rc.m, rc.tx, rc.sess
	keyPrefix, actionLabel, actionIcon := rc.keyPrefix, rc.actionLabel, rc.actionIcon
	titleLineH, pinW, pinH := rc.titleLineH, rc.pinW, rc.pinH
	sideTones := rc.sideTones
	active := rc.flags.active
	activelyRunning, hasPin := rc.work.activelyRunning, rc.work.hasPin
	rowHovered, showAction := rc.frame.rowHovered, rc.frame.showAction
	if hasPin {
		pb := ui.ButtonBase(c.Key(keyPrefix+"pin-"+sess.ID)).Size(pinW, pinH).Radius(4).Center().
			Label(tx.AgentUnpinSession()).Tooltip(tx.AgentUnpinSession())
		if activelyRunning {
			// Keep the pin accessible as a separate button while the slot sets its position.
			pb.AttachTo(pinSlot, ui.AnchorCenter, ui.AnchorCenter).AttachEdgeMargin(0)
		} else {
			pb.Absolute().Right(rowPadH).Top(rowPadV + (titleLineH-pinH)/2)
		}
		if pb.Pressed() {
			pb.Background(p.Pressed)
		} else if pb.Hovered() {
			pb.Background(p.Hover)
		}
		pinIcon := kit.AgentPinIcon
		pinTone := sideTones.Section
		if active || rowHovered {
			pinTone = sideTones.TitleRecede
		}
		if pb.Hovered() || pb.Pressed() {
			pinIcon = kit.AgentPinSlashIcon
			pinTone = p.Text
		}
		pb.Children(func() { pinIcon.StandardView(c, pinTone) })
		pb.OnClick(func() { s.h.SetSessionPinned(sess.ID, false) })
	}

	if showAction {
		actionRight := rowPadH
		if hasPin {
			actionRight += pinW + 4
		}
		action := ui.ButtonBase(c.Key(keyPrefix+"settle-"+sess.ID)).
			Absolute().Right(actionRight).Top(rowPadV).Height(titleLineH).Padding(0, 5).Radius(5).Gap(3).
			AlignItems(ui.Center).Justify(ui.Center).Label(actionLabel)
		if action.Pressed() {
			action.Background(p.Pressed)
		} else if action.Hovered() {
			action.Background(p.Hover)
		}
		tone := sideTones.Section
		if action.Hovered() || action.Pressed() {
			tone = p.Text
		}
		action.Children(func() {
			actionIcon.StandardView(c, tone).Shrink(0)
			ui.Text(c, actionLabel).FontSize(max(11, m.FontSize-2)).FontWeight(400).
				TextColor(tone).SingleLine().Shrink(0)
		})
		action.OnClick(func() { s.h.ToggleSessionSettled(sess.ID) })
	}
}
