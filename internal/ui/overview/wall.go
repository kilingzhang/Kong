package overview

import (
	"fmt"
	"slices"
)

// overviewFrame is what the wall shows, looked at again whenever state changed
// (lay).
type overviewFrame struct {
	args  RenderArgs
	style wallStyle
	// sessions are all there are.
	sessions []SessionCard
	counts   map[StatusFilter]int
	// wall is every session on the wall, page those in view, rest the others.
	wall, page, rest []SessionCard
	pages            int
	// missed counts the sessions that wait for the user out of view.
	missed int
	// left, right and top keep free of the window controls.
	left, right, top float32
	w, h             float32
	rects            map[string]wallRect
	seams            []wallSeamAt
	// first and corner are the tiles in the two upper corners.
	first, corner string
	pillW         float32
	// pillLeft puts the pill into the left corner, away from window buttons at
	// the right.
	pillLeft bool
	// still is set while tiles have to be where they belong at once.
	still bool
}

func wantsUser(card SessionCard) bool {
	return card.StatusKind == StatusWaiting || card.StatusKind == StatusStalled || card.StatusKind == StatusFailed
}

// choose returns the sessions of the wall in their order, and the others.
//
// A session that is on the wall stays when its state changes: one that begins
// to wait for the user must not vanish from "Working". Only when room is short
// do those go first that are done and read.
func (ctrl *Controller) choose(sessions []SessionCard, room int) (wall, rest []SessionCard) {
	byID := make(map[string]SessionCard, len(sessions))
	for _, s := range sessions {
		byID[s.ID] = s
	}
	belongs := func(s SessionCard) bool {
		return ctrl.wall.put[s.ID] ||
			((ctrl.Project == "" || s.Project == ctrl.Project) && ctrl.Filter.Matches(s))
	}
	on := map[string]bool{}
	for _, id := range ctrl.wall.order {
		if s, ok := byID[id]; ok && !ctrl.wall.gone[id] {
			wall, on[id] = append(wall, s), true
		}
	}
	for _, s := range sessions {
		if !on[s.ID] && !ctrl.wall.gone[s.ID] && belongs(s) {
			wall, on[s.ID] = append(wall, s), true
		}
	}
	if len(wall) > room {
		wall = slices.DeleteFunc(wall, func(s SessionCard) bool {
			done := !belongs(s) && s.StatusKind == StatusIdle && !s.HasUnread
			if done {
				delete(on, s.ID)
			}
			return done
		})
	}
	for _, s := range sessions {
		if !on[s.ID] {
			rest = append(rest, s)
		}
	}
	ctrl.wall.order = cardIDs(wall)
	return wall, rest
}

func cardIDs(cards []SessionCard) []string {
	ids := make([]string, len(cards))
	for i := range cards {
		ids[i] = cards[i].ID
	}
	return ids
}

// lay brings f in line with the state.
func (ctrl *Controller) lay(f *overviewFrame) {
	*f = overviewFrame{args: f.args, style: f.style, sessions: f.args.Sessions()}
	f.left, f.right, f.top = overviewHeaderInsets(f.args.TitleBar())
	f.pillLeft = f.right > 0 && f.left <= 0
	f.w, f.h = max(0, f.args.WindowW()), max(0, f.args.WindowH()-f.top)

	if ctrl.Project != "" && len(filterByProject(f.sessions, ctrl.Project)) == 0 {
		ctrl.Project = ""
	}
	f.counts = filterCounts(filterByProject(f.sessions, ctrl.Project))
	f.wall, f.rest = ctrl.choose(f.sessions, wallCapacity(f.w, f.h))

	rows, size := wallShape(f.w, f.h, len(f.wall))
	f.pages = max(1, (len(f.wall)+size-1)/size)
	ctrl.Page = max(0, min(ctrl.Page, f.pages-1))
	from := ctrl.Page * size
	f.page = f.wall[min(len(f.wall), from):min(len(f.wall), from+size)]
	ids := cardIDs(f.page)
	for _, s := range f.wall {
		if wantsUser(s) && !slices.Contains(ids, s.ID) {
			f.missed++
		}
	}
	for _, s := range f.rest {
		if wantsUser(s) && !ctrl.wall.gone[s.ID] {
			f.missed++
		}
	}
	if !slices.Contains(ids, ctrl.MaximizedID) {
		ctrl.MaximizedID = ""
	}
	if !slices.Contains(ids, ctrl.ComposingID) {
		ctrl.ComposingID = ""
	}

	// A window of another size puts other sessions on a page.
	view := fmt.Sprintf("%d %s", ctrl.Filter, ctrl.Project)
	if f.pages > 1 {
		view += fmt.Sprintf(" %d of %d", ctrl.Page, size)
	}
	ctrl.arrange(view, ids, rows, f.w, f.h)
	f.still = f.args.MotionDisabled() || f.w != ctrl.wall.w || f.h != ctrl.wall.h || ctrl.seam != nil
	ctrl.wall.w, ctrl.wall.h = f.w, f.h
	f.place(ctrl)
	f.pillW = ctrl.pillWidth(f)
}

// arrange gives the tiles their places: anew when the view or the shape of the
// window changed, else only for those that came or went. What the user made of
// this view comes first, as long as every tile in it can be read.
func (ctrl *Controller) arrange(view string, ids []string, rows int, w, h float32) {
	wl := &ctrl.wall
	shape := [2]int{wallRowsFor(h), wallColsFor(w, wallMinTileW)}
	own := ctrl.own[view]
	if own != nil && len(ids) > 0 {
		own = own.keep(ids, w, h)
		ctrl.own[view] = own
	}
	if own != nil && own.fits(w, h) {
		wl.root = own
	} else {
		stay := wl.root != nil && wl.view == view && wl.shape == shape
		if stay {
			wl.root = wl.root.keep(ids, w, h)
		}
		if !stay || !wl.root.fits(w, h) {
			wl.root = ctrl.dealt(ids, rows, w, h)
		}
	}
	wl.view, wl.shape = view, shape
}

func (ctrl *Controller) dealt(ids []string, rows int, w, h float32) *wallNode {
	if ctrl.Arrange == ArrangeFocus && len(ids) > 2 && wallColsFor(w, wallMinTileW) > 1 {
		return wallDeal(ids[1:], max(rows, min(2, wallRowsFor(h)))).with1st(ids[0])
	}
	return wallDeal(ids, rows)
}

// with1st puts a tile at full height before all others.
func (n *wallNode) with1st(id string) *wallNode {
	root := &wallNode{Share: 1, Kids: []*wallNode{{ID: id, Share: wallFocusShare}, n}}
	n.Share = 1 - wallFocusShare
	return root.tidy()
}

// fits reports whether every tile is still big enough to read.
func (n *wallNode) fits(w, h float32) bool {
	rects := map[string]wallRect{}
	n.place(wallRect{0, 0, w, h}, rects, nil)
	for _, r := range rects {
		if r.W < wallLeastTileW-1 || r.H < wallLeastTileH-1 {
			return false
		}
	}
	return true
}

func (f *overviewFrame) place(ctrl *Controller) {
	f.rects, f.seams, f.first, f.corner = map[string]wallRect{}, nil, "", ""
	ctrl.wall.root.place(wallRect{0, 0, f.w, f.h}, f.rects, &f.seams)
	if id := ctrl.MaximizedID; id != "" {
		f.first, f.corner = id, id
		return
	}
	for id, r := range f.rects {
		if r.Y < 0.5 && r.X < 0.5 {
			f.first = id
		}
		if r.Y < 0.5 && r.X+r.W > f.w-0.5 {
			f.corner = id
		}
	}
}
