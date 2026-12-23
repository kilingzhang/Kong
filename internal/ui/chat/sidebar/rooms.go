package sidebar

import (
	"maps"
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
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
	// Agents are the agents of the members still in the room.
	Agents      []string
	Busy        bool
	Done, Total int
	Waiting     int
	// Status says in a few words how the room is doing, for the row's
	// second line.
	Status         string
	MemberSessions []string
}

// addRoomParents makes the chat a room lives in the parent of its other
// members' sessions, whatever groups those sessions were in before. The
// sidebar draws such a family as the one row of the room. It returns the
// members' sessions, which show nowhere else in the sidebar.
func (s *Controller) addRoomParents(allByID map[string]*agentproto.Session, pool []*agentproto.Session, overrides map[string]string) ([]*agentproto.Session, map[string]string, map[string]bool) {
	clear(s.rooms)
	rooms := s.h.SidebarRooms()
	if len(rooms) == 0 {
		return pool, overrides, nil
	}
	if s.rooms == nil {
		s.rooms = make(map[string]RoomRow, len(rooms))
	}
	inPool := make(map[string]bool, len(pool))
	for _, sess := range pool {
		inPool[sess.ID] = true
	}
	merged := make(map[string]string, len(overrides)+4*len(rooms))
	maps.Copy(merged, overrides)
	members := map[string]bool{}
	// A member's result is the room's: the person reads it in the room, so
	// its chat asks nobody to read it. Such members show as copies, since
	// the index is shared.
	var quiet map[string]*agentproto.Session
	for _, r := range rooms {
		if _, ok := allByID[r.Home]; !ok {
			continue
		}
		// An ended group hands its chat back: the row is the chat's own,
		// with the members' chats folded under it as ordinary children.
		ended := r.State == agentproto.RoomStateEnded
		if !ended {
			s.rooms[r.Home] = r
		}
		delete(merged, rawSessionID(r.Home))
		for _, sid := range r.MemberSessions {
			sess, ok := allByID[sid]
			if !ok || sid == r.Home {
				continue
			}
			members[sid] = true
			if !inPool[r.Home] {
				continue
			}
			merged[rawSessionID(sid)] = rawSessionID(r.Home)
			if sess.HasUnread && !ended {
				cp := *sess
				cp.HasUnread = false
				if quiet == nil {
					quiet = map[string]*agentproto.Session{}
				}
				quiet[sid], allByID[sid] = &cp, &cp
			}
		}
	}
	kept := pool[:0]
	for _, sess := range pool {
		if cp, ok := quiet[sess.ID]; ok {
			sess = cp
		}
		// The members of a room whose chat is not in the list stay out of it
		// too, rather than show as chats of their own.
		if members[sess.ID] && !inPool[homeOf(rooms, sess.ID)] {
			continue
		}
		kept = append(kept, sess)
	}
	return kept, merged, members
}

// homeOf is the chat of the room sessionID is a member of.
func homeOf(rooms []RoomRow, sessionID string) string {
	for _, r := range rooms {
		if slices.Contains(r.MemberSessions, sessionID) {
			return r.Home
		}
	}
	return ""
}

// roomRow is the room a sidebar row stands for, if it stands for one.
func (s *Controller) roomRow(id string) (RoomRow, bool) {
	r, ok := s.rooms[id]
	return r, ok
}

// showsAlone reports whether a family draws as one row: it has no children,
// or it is a room, whose members are inside its chat.
func (s *Controller) showsAlone(fam SessionFamily) bool {
	if len(fam.Children) == 0 {
		return true
	}
	_, room := s.roomRow(fam.Parent.ID)
	return room
}

// renderRoomRow draws the chat a group lives in: its members' agents, the
// chat's title, and how the group is doing. A click opens the group.
func (s *Controller) renderRoomRow(c *ui.Context, spec agentSidebarSessionRowSpec, r RoomRow) {
	t, p, m, tx := spec.t, spec.p, spec.m, spec.tx
	phoneRoot := s.h.UsesPhoneSessionRoot()
	density := s.activeRowDensity()
	rowH := s.sidebarSessionRowHeightForDensity(c, m, density)
	radius := float32(9)
	padV, padH := float32(4), float32(8)
	titleSize, metaSize := m.FontSize, max(float32(11), m.FontSize-2)
	if phoneRoot {
		radius = kit.PhoneCardRadius
		padV, padH = 9, 12
		titleSize, metaSize = max(15, m.FontSize+1.5), max(12.5, m.FontSize-0.5)
	}
	sideTones := kit.AgentSidebarTextTones(t, p)
	// The group is the chat it grew out of, so the row keeps the chat's title.
	title := kit.FirstNonEmptyString(spec.sess.Title, r.Title, tx.RoomOpenTitle())
	row := ui.Box(c.Key(spec.keyPrefix + "room-row-" + r.Key)).FillWidth().MinWidth(0).Shrink(0).Radius(radius)
	hovered := kit.TouchHover(c, row)
	rc := &sidebarRowRenderCtx{t: t, p: p, surf: s.h.AgentSurfaces(t, p),
		flags: sidebarRowFlags{active: spec.active, phoneRoot: phoneRoot, glass: s.h.Material() == 0},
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
		btn := ui.ButtonBase(c.Key(spec.keyPrefix+"room-btn-"+r.Key)).FillWidth().MinHeight(rowH).Radius(radius).
			Padding(padV, padH).Gap(8).AlignItems(ui.Center).Label(title).AccessSelected(spec.active)
		s.h.AttachAdaptiveContextMenuLazy(c, p, btn, "room-actions-"+spec.keyPrefix+r.Key, title, func() []kit.ActionSheetItem {
			trash := kit.AgentTrashIcon
			items := []kit.ActionSheetItem{{Label: tx.RoomOpenRoom(), Run: open}, {Separator: true}}
			if r.State != agentproto.RoomStateEnded {
				items = append(items, kit.ActionSheetItem{Label: tx.RoomEnd(), Destructive: true, Run: func() {
					s.h.SetCompactSidebarOpen(false)
					s.h.EnterPhoneThreadView()
					s.h.EndRoom(key)
				}})
			}
			return append(items, kit.ActionSheetItem{Label: tx.RoomDelete(), Icon: &trash, Destructive: true, Run: func() {
				s.h.SetCompactSidebarOpen(false)
				s.h.EnterPhoneThreadView()
				s.h.DeleteRoom(key)
			}})
		})
		s.styleSidebarRowSurface(c, btn, rc, btn.Pressed())
		kit.ApplyTouchPressScale(c, btn, 0.985, kit.MotionDisabled(s.h.Motion(), c))
		btn.Children(func() {
			s.renderRoomLogos(c, t, p, r.Agents, phoneRoot)
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
				tone := sideTones.TitleRecede
				if spec.active || hovered || r.Waiting > 0 {
					tone = sideTones.TitleActive
				}
				ui.Text(c, title).FontSize(titleSize).FontWeight(500).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
				metaTone := sideTones.Meta
				if r.Waiting > 0 {
					metaTone = p.Accent
				}
				ui.Text(c, r.Status).FontSize(metaSize).TextColor(metaTone).SingleLine().Ellipsis("…").MinWidth(0)
			})
			switch {
			case r.Waiting > 0:
				ui.Box(c).MinWidth(16).Height(16).Padding(0, 5).Radius(8).Center().Shrink(0).Background(p.Accent).Tooltip(tx.RoomSidebarWaitingFmt(r.Waiting)).Children(func() {
					ui.Text(c, strconv.Itoa(r.Waiting)).FontSize(10.5).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				})
			case r.Busy:
				ui.Box(c).Size(7, 7).Radius(4).Shrink(0).Background(p.Success)
			}
		})
		btn.OnClick(open)
	})
}

// renderRoomLogos overlaps the first few members' agent logos.
func (s *Controller) renderRoomLogos(c *ui.Context, t *ui.Theme, p kit.Palette, agents []string, phone bool) {
	size := float32(18)
	if phone {
		size = 22
	}
	shown := agents
	if len(shown) > 3 {
		shown = shown[:3]
	}
	if len(shown) == 0 {
		ui.Box(c).Size(size, size).Center().Shrink(0).Children(func() { kit.AgentCollabIcon.View(c, size*.7, p.Muted) })
		return
	}
	w := size + float32(len(shown)-1)*size*.55
	ui.Box(c).Size(w, size).Shrink(0).Children(func() {
		for i, agent := range shown {
			tint := kit.EngineBrandColor(agent, t.Dark, p.Accent, true, false)
			ui.Box(c.Key(i)).Absolute().Left(float32(i)*size*.55).Top(0).Size(size, size).Radius(size/2).Center().
				Background(p.Canvas.Mix(tint, .18)).Border(1.2, p.Canvas).Children(func() {
				kit.EngineBrandIcon(agent).View(c, kit.EngineBrandOpticalSize(agent, size*.52), tint)
			})
		}
	})
}
