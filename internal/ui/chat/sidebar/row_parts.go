package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"
)

type sidebarSelectionMatchKey struct{}

type sidebarRowDensity uint8

const (
	rowDensityFull sidebarRowDensity = iota
	rowDensityCompactSettled
	rowDensityCompact
)

type sidebarRowFlags struct {
	active            bool
	phoneRoot         bool
	glass             bool
	searchHighlighted bool
	hasProj           bool
	hideProjectMeta   bool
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
	t                *ui.Theme
	p                kit.Palette
	m                kit.UIMetrics
	tx               locales.Messages
	surf             kit.AgentSurfaceSpec
	sideTones        kit.AgentSidebarTones
	statusColors     kit.SidebarSessionColors
	sess             agentproto.Session
	proj             agentproto.Project
	previews         *sidebarPreviewRequests
	keyPrefix        string
	title            string
	projLabel        string
	projText         string
	devices          kit.SessionDevices
	statusLabel      string
	statusTip        string
	actionLabel      string
	actionIcon       kit.IconRef
	statusTone       ui.Color
	fgBacking        ui.Color
	labelColor       ui.Color
	sessRowH         float32
	sessRadius       float32
	monogramSize     float32
	monogramRadius   float32
	titleLineH       float32
	metaLineH        float32
	pinW             float32
	pinH             float32
	reopenSize       float32
	pendingCount     int
	pendingApprovals int
	recentPosition   int
	searchSubtitle   string
	searchSemantic   bool
	titleWeight      int
	rowRole          sidebarRowRole
	density          sidebarRowDensity
	familyRootID     string
	drag             *sidebarDragFrame
	flags            sidebarRowFlags
	work             sidebarRowWorkFlags
	frame            sidebarRowFrameFlags
}

func (s *Controller) renderSidebarSessionRenameRow(
	c *ui.Context, m kit.UIMetrics, tx locales.Messages,
	sess agentproto.Session, keyPrefix, renameSource string, sessRowH float32,
) {
	if s.shelves.HoverCard.SessionID == sess.ID {
		s.shelves.HoverCard = SidebarHoverCardState{}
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
	active, phoneRoot, hasProj := rc.flags.active, rc.flags.phoneRoot, rc.flags.hasProj
	compactSettled := rc.density == rowDensityCompactSettled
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
		if s.shelves.HoverCard.SessionID != sess.ID {
			s.shelves.HoverCard = SidebarHoverCardState{
				SessionID:  sess.ID,
				Since:      c.Now(),
				RowHovered: true,
			}
		} else {
			s.shelves.HoverCard.RowHovered = true
			s.shelves.HoverCard.CloseAt = time.Time{}
		}
		if elapsed := c.Now().Sub(s.shelves.HoverCard.Since); elapsed < HoverCardDelay {
			c.After(HoverCardDelay - elapsed)
		}
		rc.previews.bindHoverAnchor(s, sess.ID, row)
		rc.previews.hover = &sidebarHoverCardRequest{session: sess}
	} else if s.shelves.HoverCard.SessionID == sess.ID {
		s.shelves.HoverCard.RowHovered = false
		if c.Now().Sub(s.shelves.HoverCard.Since) < HoverCardDelay {
			s.shelves.HoverCard = SidebarHoverCardState{}
		} else {
			rc.previews.bindHoverAnchor(s, sess.ID, row)
			if !s.shelves.HoverCard.CardHovered && s.shelves.HoverCard.CloseAt.IsZero() {
				s.shelves.HoverCard.CloseAt = c.Now().Add(hoverCardCloseGrace)
				c.After(hoverCardCloseGrace)
			}
		}
	}
	rc.fgBacking = fgBacking
	rc.frame = sidebarRowFrameFlags{
		rowHovered: rowHovered,
		// A bot chat is never settled: it stays the bot's one conversation.
		showAction: hoverExtras && !turnRunning && !sess.IsBotChat(),
	}
	s.h.AttachAdaptiveContextMenuLazy(c, p, row, "session-actions-"+keyPrefix+sess.ID, cleanAgentLabel(title), func() []kit.ActionSheetItem {
		if sess.IsBotChat() {
			// A bot chat lives as long as its bot: no settle, pin, fork, or archive.
			if e, ok := s.h.Bots().FindByChat(sess.ID); ok {
				return s.botContextMenuItems(sidebarSectionArgs{tx: rc.tx}, e)
			}
			return nil
		}
		return s.buildSidebarSessionMenuItems(c, rc)
	})
	dropHover := false
	if rc.rowRole == rowStandalone && rc.drag != nil {
		dropHover = s.attachStandaloneRowDropTarget(c, row, sess, rc.sessRadius, p)
	}

	row.Children(func() {
		if active && !phoneRoot {
			selBg := ui.Box(c.Key("sidebar-active-glide-" + keyPrefix + sess.ID)).
				Absolute().Fill().ZIndex(-1).Radius(rc.sessRadius).IgnoreInput(true)
			s.paintDesktopActiveRowSurface(rc, selBg)
			kit.ApplySharedSelectionMatch(c, selBg, sidebarSelectionMatchKey{})
		}
		openSession := func() {
			if suppressClick != nil && suppressClick() {
				return
			}
			s.h.TouchHapticSelection(c)
			s.h.SetCompactSidebarOpen(false)
			if rc.recentPosition >= 0 {
				s.shelves.SidebarRecentSessionID = sess.ID
				s.shelves.SidebarRecentPosition = rc.recentPosition
			}
			s.h.EnterPhoneThreadView()
			if sess.ArchivedAt != nil || sess.Status == "archived" {
				s.h.OpenSessionFromSearch(sess.ID)
			} else {
				s.h.BindActivePaneToSession(sess.ID)
			}
		}
		urgentUnread := rc.statusLabel != ""
		isError := sess.Status == "error"
		shouldRecede := !phoneRoot && !active && !searchHighlighted && rc.pendingCount == 0 && !urgentUnread && !isError
		titleWeight := 500
		if phoneRoot && (active || urgentUnread || activelyRunning) {
			titleWeight = 600
		} else if shouldRecede {
			titleWeight = 400
		}
		var labelColor ui.Color
		switch {
		case rowHovered || searchHighlighted || active || rc.pendingCount > 0:
			labelColor = sideTones.TitleActive
		case compactSettled && urgentUnread:
			labelColor = sideTones.Section
		case urgentUnread:
			labelColor = sideTones.TitleActive
		case isError:
			labelColor = sideTones.TitleFailed
		case compactSettled:
			labelColor = sideTones.Meta
		case phoneRoot:
			labelColor = sideTones.TitleActive
		default:
			labelColor = sideTones.TitleRecede
		}
		rc.titleWeight = titleWeight
		rc.labelColor = labelColor
		switch rc.density {
		case rowDensityCompactSettled:
			press = s.renderCompactSidebarSessionRow(c, row, rc, openSession)
		case rowDensityCompact:
			press = s.renderCompactActiveSidebarSessionRow(c, row, rc, openSession)
		default:
			projBranch := ""
			if strings.TrimSpace(sess.WorktreePath) == "" && strings.TrimSpace(sess.Branch) == "" &&
				hasProj && strings.TrimSpace(proj.RootPath) != "" {
				if sess.SettledAt == nil && (phoneRoot || rc.work.activelyRunning || rc.work.waitingBackground || sess.HasUnread || rc.pendingCount > 0) {
					projBranch, _ = s.h.ActiveGitBranchForProject(proj)
				} else {
					projBranch, _ = s.h.CachedGitBranchForProject(proj)
				}
			}
			checkout := kit.ResolveSessionCheckoutDisplay(sess, projBranch)
			press = s.renderFullSidebarSessionRow(c, row, rc, checkout, openSession)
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
			// The field edits the title the user reads. It keeps the stored
			// value as the unchanged baseline, so confirming a legacy title
			// that still carries wire text stores the readable form.
			s.search.RenameOriginalTitle = sess.Title
			s.search.RenameDraft = s.h.SessionTitleText(sess.Title)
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
	fgBacking := rc.fgBacking
	active, phoneRoot, glass, searchHighlighted := rc.flags.active, rc.flags.phoneRoot, rc.flags.glass, rc.flags.searchHighlighted
	rowHovered := rc.frame.rowHovered
	if active {
		if !phoneRoot {
			// Active desktop surface is painted by the shared-element Match
			// layer inside row so selection glides smoothly between sessions.
			return
		}
		cardBg := surf.RowSelected
		cardBorder := p.BorderStrong.Alpha(0.55)
		if !t.Dark {
			cardBg = p.SurfaceRaised
			if cardBg.A == 0 || p.Canvas != ui.Hex("#f6f7fb") {
				cardBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.90)
			}
			cardBg.A = 255
		} else {
			cardBg = p.Text.Alpha(0.075)
			cardBorder = p.Text.Alpha(0.14)
		}
		el.Background(cardBg).Border(1, cardBorder)
	} else if pressed {
		if phoneRoot || fgBacking.A > 0 {
			if fgBacking.A > 0 {
				// Keep sliding swipe cards crisp and opaque; never let the
				// underlying action tiles bleed through a translucent press tint.
				el.Background(fgBacking)
				if phoneRoot {
					_, cardBorder := kit.PhoneCardSurface(t.Dark, p)
					el.Border(0.5, cardBorder)
				}
			} else {
				_, cardBorder := kit.PhoneCardSurface(t.Dark, p)
				el.Background(kit.PhoneCardPressedSurface(t.Dark, p)).Border(0.5, cardBorder)
			}
		} else {
			el.Background(p.Pressed)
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
		cardBg, cardBorder := kit.PhoneCardSurface(t.Dark, p)
		if t.Dark && fgBacking.A > 0 {
			cardBg = fgBacking
		}
		el.Background(cardBg).Border(0.5, cardBorder)
		if fgBacking.A == 0 {
			kit.ApplyPhoneCardElevation(el, t.Dark)
		}
	}
	if !phoneRoot && fgBacking.A == 0 {
		kit.ApplyHoverColorTransition(c, el)
	}
}

func (s *Controller) paintDesktopActiveRowSurface(rc *sidebarRowRenderCtx, el ui.Element) {
	t, p := rc.t, rc.p
	if rc.flags.glass {
		el.Border(kit.SelectionRimWidth(t.Dark), ui.Color{}).
			LinearGradient(kit.SelectionCapsule(t.Dark)).
			BorderLinearGradient(kit.SelectionRim(t.Dark))
		return
	}
	var cardBg, cardBorder ui.Color
	if !t.Dark {
		cardBg = p.SurfaceRaised
		if cardBg.A == 0 || p.Canvas != ui.Hex("#f6f7fb") {
			cardBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.90)
			cardBg.A = 255
		}
		cardBorder = p.Text.Alpha(0.06)
		el.Shadow(0, 1, 3, 0, ui.RGBA(15, 18, 30, 0.055))
	} else {
		cardBg = p.Text.Alpha(0.11)
		if p.Canvas == ui.Hex("#10131e") {
			cardBg = ui.Hex("#23293e")
		}
		cardBorder = p.Text.Alpha(0.07)
	}
	el.Background(cardBg).Border(1, cardBorder)
}

func (s *Controller) renderFullSidebarSessionRow(c *ui.Context, row ui.Element, rc *sidebarRowRenderCtx, checkout kit.SessionCheckoutDisplay, openSession func()) ui.Element {
	t, p, m, tx := rc.t, rc.p, rc.m, rc.tx
	sess, proj := rc.sess, rc.proj
	keyPrefix, title, projLabel := rc.keyPrefix, rc.title, rc.projLabel
	statusTip, statusTone := rc.statusTip, rc.statusTone
	sessRowH, sessRadius := rc.sessRowH, rc.sessRadius
	titleLineH, pinW, pinH := rc.titleLineH, rc.pinW, rc.pinH
	sideTones := rc.sideTones
	titleWeight, labelColor := rc.titleWeight, rc.labelColor
	active, phoneRoot, glass := rc.flags.active, rc.flags.phoneRoot, rc.flags.glass
	activelyRunning, hasPin, hasFork := rc.work.activelyRunning, rc.work.hasPin, rc.work.hasFork
	rowHovered, showAction := rc.frame.rowHovered, rc.frame.showAction
	effEngine := s.effectiveSessionEngine(sess)
	engineLabel := s.h.EngineDisplayLabel(tx, effEngine)
	var btn, content ui.Element
	sessionButton := func() ui.Element {
		b := ui.ButtonBase(c.Key(keyPrefix + "btn-" + sess.ID)).Label(cleanAgentLabel(title)).AccessSelected(active).OnClick(openSession)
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
	}
	btn = sessionButton().Height(sessRowH).Radius(sessRadius)
	if !s.h.UseTouchUI(c) {
		ref := s.h.BuildSessionReference(sess, strings.TrimSpace(proj.Name))
		btn.Drag(ref)
		s.trackDraggingRow(row, btn, rc)
	}
	content = btn
	content.Column().FillWidth().Shrink(0).MinWidth(0).Padding(rowPadV, rowPadH, rowPadV, rowPadH).
		Gap(rowGap).AlignItems(ui.Start).Justify(ui.Center)
	var pinSlot ui.Element
	renderRowBody := func() {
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
				lbl := s.h.RenderSessionTitleMarkdown(c, SessionTitleMarkdownOpts{
					Theme: t, Session: sess, Source: title,
					FontSize: titleFontSize, FontWeight: titleWeight, MaxLines: 1, TextColor: labelColor,
				}).
					Shrink(1).MinWidth(0)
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

		s.renderFullSidebarSessionRowMeta(c, rc, checkout, engineLabel, metaFontSize, monogram)
	}
	content.Children(func() {
		if phoneRoot && rc.fgBacking.A == 0 {
			inner := ui.Column(c).FillWidth().MinWidth(0).Gap(rowGap).AlignItems(ui.Start).Justify(ui.Center)
			kit.ApplyTouchPressScaleTarget(c, btn, inner, 0.988, kit.MotionDisabled(s.h.Motion(), c))
			inner.Children(renderRowBody)
			return
		}
		renderRowBody()
	})
	if glass {
		row.Border(kit.SelectionRimWidth(t.Dark), ui.Color{})
	}
	styleSidebarRowSurface(row, btn.Pressed())
	s.renderSidebarRowPinAndSettle(c, pinSlot, rc, rowPadV, rowPadH)
	return btn
}

func (s *Controller) renderFullSidebarSessionRowMeta(
	c *ui.Context,
	rc *sidebarRowRenderCtx,
	checkout kit.SessionCheckoutDisplay,
	engineLabel string,
	metaFontSize float32,
	monogram func(size, radius, fontSize float32),
) {
	t, p, tx := rc.t, rc.p, rc.tx
	sess := rc.sess
	keyPrefix, projText := rc.keyPrefix, rc.projText
	metaLineH, pinW := rc.metaLineH, rc.pinW
	sideTones := rc.sideTones
	pendingCount := rc.pendingCount
	active, phoneRoot, rowHovered := rc.flags.active, rc.flags.phoneRoot, rc.frame.rowHovered
	if phoneRoot {
		metaLineH = max(18, metaLineH+2)
	}
	effEngine := s.effectiveSessionEngine(sess)
	checkoutTag := func(shrink float32) {
		kit.RenderSessionCheckoutTag(c, kit.SessionCheckoutTagOpts{
			Dark:           t.Dark,
			Palette:        p,
			Display:        checkout,
			FontSize:       metaFontSize,
			IconSize:       max(10, metaFontSize-1),
			BadgeFontSize:  max(9.5, metaFontSize-2),
			PillHeight:     max(14, metaFontSize+3),
			LabelColor:     sideTones.Meta,
			Shrink:         shrink,
			TextTranslateY: -0.75,
			Tooltip:        kit.SessionCheckoutTooltip(tx, checkout),
		})
	}
	semanticTag := func() {
		if !rc.searchSemantic {
			return
		}
		ui.Box(c.Key(keyPrefix+"search-semantic-"+sess.ID)).
			Padding(0, 4).Radius(4).Background(p.Accent.Alpha(0.14)).Shrink(0).
			Children(func() {
				ui.Text(c, tx.SidebarSearchSemanticTag()).
					FontSize(max(9.5, metaFontSize-2)).FontWeight(600).
					TextColor(p.Accent).SingleLine()
			})
	}

	meta := ui.Row(c.Key(keyPrefix+"meta-"+sess.ID)).FillWidth().Height(metaLineH).
		Margin(1, 0, 0, 0).AlignItems(ui.Center).Gap(5).MinWidth(0)
	// Two computers take up much of a narrow row. The branch gives way first,
	// then the project.
	projShrink, checkoutShrink := float32(0), float32(1)
	if rc.devices.Sent() {
		projShrink, checkoutShrink = 1, 8
	}
	meta.Children(func() {
		ui.Row(c).Grow(1).Shrink(20).MinWidth(0).Height(metaLineH).Clip().AlignItems(ui.Center).Gap(5).Children(func() {
			if subtitle := strings.TrimSpace(rc.searchSubtitle); subtitle != "" {
				monogram(rc.monogramSize, rc.monogramRadius, func() float32 {
					if phoneRoot {
						return 8.5
					}
					return 7.5
				}())
				semanticTag()
				ui.Text(c, subtitle).FontSize(metaFontSize).FontWeight(400).
					TextColor(sideTones.Meta).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).
					Tooltip(subtitle).Translate(0, -0.75)
			} else if rc.flags.hideProjectMeta {
				if checkout.Label != "" || checkout.IsWorktree {
					checkoutTag(1)
				}
			} else {
				monogram(rc.monogramSize, rc.monogramRadius, func() float32 {
					if phoneRoot {
						return 8.5
					}
					return 7.5
				}())
				semanticTag()
				hasCheckout := checkout.Label != "" || checkout.IsWorktree
				projTxt := ui.Text(c, projText).FontSize(metaFontSize).FontWeight(400).
					TextColor(sideTones.Meta).SingleLine().Ellipsis("…").MinWidth(0).
					Translate(0, -0.75)
				if hasCheckout {
					projTxt.MaxWidth(116).Shrink(projShrink)
					checkoutTag(checkoutShrink)
				} else {
					projTxt.Shrink(1)
				}
			}
		})
		if pendingCount > 0 {
			s.renderSidebarPendingBadge(c, rc, 5, 3, 9)
		}
		if rc.devices.Files != "" {
			nameMaxW, devicesShrink := float32(112), float32(0)
			if rc.devices.Sent() {
				nameMaxW = 76
			} else if pendingCount > 0 {
				nameMaxW, devicesShrink = 60, 1
			}
			kit.RenderSessionDevices(c, tx, kit.SessionDevicesOpts{
				Devices: rc.devices, Dark: t.Dark, FontSize: metaFontSize, Color: sideTones.Meta, NameMaxWidth: nameMaxW, TextOffsetY: -0.75,
				// One whole name next to the pending badge says more than two cut ones.
				AgentOnly: pendingCount > 0,
			}).Shrink(devicesShrink)
		}
		if rc.devices.Sent() {
			return // The capsule shows the agent's logo.
		}
		brandCol := EngineBrandColor(effEngine, t.Dark, sideTones.Meta, active || rowHovered, false)
		ui.Box(c).Size(pinW, metaLineH).Center().Shrink(0).Children(func() {
			kit.EngineBrandIcon(effEngine).DrawView(c, 13.5, brandCol, 0, false).
				Label(engineLabel).Tooltip(engineLabel).Translate(0, 0.25)
		})
	})
}

func (s *Controller) renderSidebarPendingBadge(c *ui.Context, rc *sidebarRowRenderCtx, padH, gap, beaconSize float32) {
	t, m, tx, sess := rc.t, rc.m, rc.tx, rc.sess
	statusColors := rc.statusColors
	badge := tx.AgentSidebarPendingBadge(rc.pendingCount)
	badgeBg := statusColors.PendingBackground
	badgeFg := statusColors.Pending
	if kit.SessionHasPendingUserInput(sess, rc.pendingCount, rc.pendingApprovals) {
		badgeFg = statusColors.AwaitingInput
		badgeBg = statusColors.AwaitingInput.Alpha(0.14)
		if rc.pendingCount == 1 {
			badge = tx.SidebarStatusAwaitingInput()
		}
	} else if sess.TopPending != nil && sess.TopPending.RiskLevel == agentproto.ApprovalRiskHigh {
		badgeBg = statusColors.Failed.Alpha(0.14)
		badgeFg = statusColors.Failed
	}
	ui.Row(c.Key(rc.keyPrefix+"pending-"+sess.ID)).
		Padding(1, padH).Radius(99).Gap(gap).AlignItems(ui.Center).Shrink(0).
		Background(badgeBg).Border(0.5, badgeFg.Alpha(0.26)).
		Tooltip(badge).Children(func() {
		kit.RenderPixelPendingBeacon(c, beaconSize, t.Dark, kit.SidebarStatusSpritePalette(badgeFg))
		ui.Text(c, badge).FontSize(max(10, m.FontSize-3)).FontWeight(500).FontFeatures("tnum").
			TextColor(badgeFg).SingleLine()
	})
}

func (s *Controller) renderSidebarRowStatusBadge(c *ui.Context, rc *sidebarRowRenderCtx, metaFontSize float32) {
	t, tx, sess := rc.t, rc.tx, rc.sess
	keyPrefix, statusLabel, statusTone := rc.keyPrefix, rc.statusLabel, rc.statusTone
	pinW, pinH := rc.pinW, rc.pinH
	sideTones, statusColors := rc.sideTones, rc.statusColors
	activelyRunning, waitingBackground := rc.work.activelyRunning, rc.work.waitingBackground
	if sess.RunningSubagentCount > 0 {
		ui.Text(c, tx.SidebarSubagentsRunningCount(sess.RunningSubagentCount)).
			FontSize(max(10, metaFontSize-1)).FontWeight(500).FontFeatures("tnum").
			TextColor(statusColors.Running).SingleLine().Shrink(0)
	}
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
