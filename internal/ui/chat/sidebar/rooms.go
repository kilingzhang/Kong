package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RoomRow is a room as the sidebar shows it: the row of the chat it lives
// in, with its members inside it rather than under it (docs/specs/hive.md
// 7.3).
type RoomRow struct {
	// Key is the room's id in the app; Home is the session of the chat the
	// room lives in, whose row stands for the room.
	Key       string
	Home      string
	Title     string
	ProjectID string
	State     string
	// Looks are the characters of the members still in the room.
	Looks []agentproto.BotAvatar
	Busy  bool
	// BusySinceMs is when the member longest at work started its turn, and
	// ChangedMs when anything last happened in the room.
	BusySinceMs int64
	ChangedMs   int64
	Done, Total int
	Waiting     int
	// Status says in a few words how the room is doing, for the row's
	// second line.
	Status string
}

// noteRooms notes which chats a room lives in, so that their rows stand for it.
// An ended group hands its chat back: the row is the chat's own.
func (s *Controller) noteRooms() {
	clear(s.rooms)
	for _, r := range s.h.SidebarRooms() {
		if r.State == agentproto.RoomStateEnded {
			continue
		}
		if s.rooms == nil {
			s.rooms = make(map[string]RoomRow)
		}
		s.rooms[r.Home] = r
	}
}

// roomRow is the room a sidebar row stands for, if it stands for one.
func (s *Controller) roomRow(id string) (RoomRow, bool) {
	r, ok := s.rooms[id]
	return r, ok
}

// renderRoomRow draws the chat a group lives in: the group's picture, the
// chat's title, and how the group is doing. Its right end is that of any chat's
// row. A click opens the group.
func (s *Controller) renderRoomRow(c *ui.Context, spec agentSidebarSessionRowSpec, r RoomRow) {
	t, p, tx := spec.t, spec.p, spec.tx
	phoneRoot, compact := s.h.UsesPhoneSessionRoot(), s.activeRowDensity() == rowDensityCompact
	rowH := s.sidebarSessionRowHeightForDensity(c, s.activeRowDensity())
	radius := float32(9)
	padV, padH, rowGap := float32(4), float32(8), float32(0)
	titleSize, metaSize := kit.FontBody, kit.FontCaption
	picture, titleLineH, metaLineH := float32(24), float32(18), float32(15)
	switch {
	case phoneRoot:
		radius = kit.PhoneCardRadius
		padV, padH, rowGap = 9, 12, 3
		titleSize, metaSize = kit.FontHeading, kit.FontBody
		picture, titleLineH, metaLineH = 36, 22, 18
	case compact:
		padV, picture = 3, 22
		titleLineH = max(titleLineH, rowH-2*padV)
	}
	// The group is the chat it grew out of, so the row keeps the chat's title.
	title := kit.FirstNonEmptyString(spec.sess.Title, r.Title, tx.RoomOpenTitle())
	row := ui.Box(c.Key(spec.keyPrefix + "room-row-" + r.Key)).FillWidth().MinWidth(0).Shrink(0).Radius(radius)
	hovered := kit.TouchHover(c, row)
	// The room speaks for its members, so the row reads as one chat that works
	// as long as any of them does.
	sess := spec.sess
	sess.TurnStall, sess.BackgroundTaskStalledSinceMs = nil, 0
	sess.TurnStartedAt, sess.UpdatedAt = &r.BusySinceMs, max(sess.UpdatedAt, r.ChangedMs)
	s.scheduleSidebarRowTimer(c, spec.previews, sess, r.Busy, false)
	pinH := min(kit.WorkspaceControlSize(c, 16), 18)
	rc := &sidebarRowRenderCtx{t: t, p: p, tx: tx, surf: s.h.AgentSurfaces(t, p),
		sideTones: kit.AgentSidebarTextTones(t, p), statusColors: kit.SidebarSessionStatusColors(t.Dark),
		sess: sess, keyPrefix: spec.keyPrefix, devices: s.h.SessionDevices(tx, sess),
		titleLineH: titleLineH, metaLineH: metaLineH, pinW: pinH, pinH: pinH, pendingCount: r.Waiting, room: true,
		flags: sidebarRowFlags{active: spec.active, phoneRoot: phoneRoot, glass: s.h.Material() == 0},
		work:  sidebarRowWorkFlags{activelyRunning: r.Busy, hasPin: sess.PinnedAt != nil},
		frame: sidebarRowFrameFlags{rowHovered: hovered}}
	key := r.Key
	open := func() {
		s.h.TouchHapticSelection(c)
		s.h.SetCompactSidebarOpen(false)
		s.h.EnterPhoneThreadView()
		s.h.OpenRoom(key)
	}
	kit.HoldSelection(c, row, func() {
		if spec.active && !phoneRoot {
			sel := ui.Box(c.Key("sidebar-active-glide-" + spec.keyPrefix + r.Key)).Absolute().Fill().ZIndex(-1).Radius(radius).IgnoreInput(true)
			kit.PaintSidebarSelection(t, p, rc.flags.glass, sel)
			kit.ApplySharedSelectionMatch(c, sel, sidebarSelectionMatchKey{})
		}
		btn := ui.ButtonBase(c.Key(spec.keyPrefix+"room-btn-"+r.Key)).FillWidth().Height(rowH).Radius(radius).
			Padding(padV, padH).Gap(8).AlignItems(ui.Center).Label(title).AccessSelected(spec.active)
		s.h.AttachAdaptiveContextMenuLazy(c, p, btn, "room-actions-"+spec.keyPrefix+r.Key, title, func() []kit.ActionSheetItem {
			return s.roomMenuItems(tx, spec.sess, r, open)
		})
		s.styleSidebarRowSurface(c, btn, rc, btn.Pressed())
		kit.ApplyTouchPressScale(c, btn, 0.985, kit.MotionDisabled(s.h.Motion(), c))
		var pinSlot ui.Element
		titleTone, metaTone := rc.sideTones.TitleRecede, rc.sideTones.Meta
		if spec.active || hovered || phoneRoot || r.Waiting > 0 {
			titleTone = rc.sideTones.TitleActive
		}
		weight := kit.WeightRegular
		switch {
		case phoneRoot && (spec.active || r.Busy):
			weight = kit.WeightStrong
		case phoneRoot || spec.active || r.Waiting > 0:
			weight = kit.WeightMedium
		}
		if r.Waiting > 0 {
			metaTone = kit.WaitingColor(c.Theme().Dark)
		}
		titleText := func() {
			ui.Text(c, title).FontSize(titleSize).FontWeight(weight).TextColor(titleTone).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		}
		btn.Children(func() {
			kit.RenderHivePicture(c, r.Looks, picture)
			if compact {
				btn.Tooltip(r.Status)
				titleText()
				pinSlot = s.renderCompactRowEnd(c, rc, metaSize)
				return
			}
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().Justify(ui.Center).Gap(rowGap).Children(func() {
				ui.Row(c).FillWidth().Height(titleLineH).AlignItems(ui.Center).Gap(6).MinWidth(0).Children(func() {
					titleText()
					pinSlot = s.renderSidebarRowTitleEnd(c, rc, titleLineH, metaSize)
				})
				ui.Row(c).FillWidth().Height(metaLineH).Margin(1, 0, 0, 0).AlignItems(ui.Center).Gap(5).MinWidth(0).Children(func() {
					ui.Text(c, r.Status).FontSize(metaSize).TextColor(metaTone).SingleLine().Ellipsis("…").Tooltip(r.Status).
						Grow(1).Shrink(1).MinWidth(0).Translate(0, -0.75)
					if r.Waiting > 0 {
						s.renderSidebarPendingBadge(c, rc, 5, 3, 9)
					}
					s.renderSidebarRowDevices(c, rc, s.h.EngineDisplayLabel(tx, s.effectiveSessionEngine(sess)), metaSize, metaLineH)
				})
			})
		})
		btn.OnClick(open)
		s.renderSidebarRowPinAndSettle(c, pinSlot, rc, padV, padH)
	})
}

// roomMenuItems is the menu of a room's row.
func (s *Controller) roomMenuItems(tx locales.Messages, home agentproto.Session, r RoomRow, open func()) []kit.ActionSheetItem {
	leave := func(then func(string)) func() {
		return func() {
			s.h.SetCompactSidebarOpen(false)
			s.h.EnterPhoneThreadView()
			then(r.Key)
		}
	}
	trash := kit.AgentTrashIcon
	items := append([]kit.ActionSheetItem{{Label: tx.RoomOpenRoom(), Run: open}}, s.buildSidebarSessionPinMenuItems(home, tx)...)
	items = append(items, kit.ActionSheetItem{Separator: true})
	if r.State != agentproto.RoomStateEnded {
		items = append(items, kit.ActionSheetItem{Label: tx.RoomEnd(), Destructive: true, Run: leave(s.h.EndRoom)})
	}
	return append(items, kit.ActionSheetItem{Label: tx.RoomDelete(), Icon: &trash, Destructive: true, Run: leave(s.h.DeleteRoom)})
}
