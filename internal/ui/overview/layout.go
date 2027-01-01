package overview

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// wallSeam is the line between two tiles, as between Kong's split panes.
	wallSeam    = float32(1)
	wallHeaderH = float32(34)
	// wallWindowGrip is the free place beside window buttons at the right by
	// which the window is moved. At the left, the traffic lights have room for it.
	wallWindowGrip = float32(44)
	wallReplyH     = float32(38)

	// A tile is never narrower or lower than this; what does not fit goes to
	// the next page.
	wallMinTileW = float32(310)
	wallMinTileH = float32(240)
	// The user can pull a tile down to this size.
	wallLeastTileW = float32(220)
	wallLeastTileH = float32(150)
	// wallPagedTileW is the least width of a tile once there are pages anyway.
	wallPagedTileW = float32(380)
	// wallTallTileW is the width from which tiles stand side by side at full
	// height instead of in two rows.
	wallTallTileW = float32(440)
	wallMaxCols   = 6
	// wallFocusShare is the part of the wall a tile at full height gets.
	wallFocusShare = float32(0.36)
)

type wallRect struct{ X, Y, W, H float32 }

func (r wallRect) has(x, y float32) bool { return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H }

// place puts an element where r is.
func (r wallRect) place() s.Attr {
	return s.Of(s.Left(r.X), s.Top(r.Y), s.Width(max(0, r.W)), s.Height(max(0, r.H)))
}

// wallNode is a tile, or a split of its room among its kids: side by side, or
// one below the other with Down.
type wallNode struct {
	ID    string
	Down  bool
	Kids  []*wallNode
	Share float32
}

// wallSeamAt is the line after kid I of a split, which can be dragged.
type wallSeamAt struct {
	Node *wallNode
	I    int
	// Room is what the two kids beside the line share.
	Room wallRect
	Line wallRect
}

// name tells a seam from the others, as long as it lies between the same tiles.
func (s wallSeamAt) name() string {
	return fmt.Sprintf("%s %v", s.Node.Kids[s.I].ids()[0], s.Node.Down)
}

func wallRowsFor(h float32) int {
	switch {
	case h >= 1200:
		return 3
	case h >= 2*wallMinTileH+wallSeam:
		return 2
	default:
		return 1
	}
}

func wallColsFor(w, tileW float32) int {
	return min(wallMaxCols, max(1, int((w+wallSeam)/(tileW+wallSeam))))
}

// wallCapacity is how many tiles fit the window at once.
func wallCapacity(w, h float32) int { return wallColsFor(w, wallMinTileW) * wallRowsFor(h) }

// wallShape is how many rows n tiles stand in, and how many tiles a page has.
func wallShape(w, h float32, n int) (rows, page int) {
	rows = wallRowsFor(h)
	if n > wallCapacity(w, h) {
		return rows, wallColsFor(w, wallPagedTileW) * rows
	}
	if n <= wallColsFor(w, wallTallTileW) {
		return 1, max(1, n)
	}
	most := wallColsFor(w, wallMinTileW)
	return min(rows, max(2, (n+most-1)/most)), n
}

// wallDeal puts the tiles into rows from left to right. Every row fills the
// width, so a row with fewer tiles has wider ones and no place stays empty.
func wallDeal(ids []string, rows int) *wallNode {
	if len(ids) == 0 {
		return nil
	}
	rows = min(max(1, rows), len(ids))
	root := &wallNode{Down: true, Share: 1}
	next := 0
	for r := range rows {
		n := len(ids) / rows
		if r < len(ids)%rows {
			n++
		}
		row := &wallNode{Share: 1}
		for _, id := range ids[next : next+n] {
			row.Kids = append(row.Kids, &wallNode{ID: id, Share: 1})
		}
		next += n
		root.Kids = append(root.Kids, row)
	}
	return root.tidy()
}

// tidy drops splits of one kid and joins splits of the same direction.
func (n *wallNode) tidy() *wallNode {
	if n == nil || n.ID != "" {
		return n
	}
	var kids []*wallNode
	for _, k := range n.Kids {
		k = k.tidy()
		switch {
		case k == nil:
		case k.ID == "" && k.Down == n.Down:
			sum := k.sum()
			for _, kk := range k.Kids {
				kk.Share = kk.Share / sum * k.Share
				kids = append(kids, kk)
			}
		default:
			kids = append(kids, k)
		}
	}
	n.Kids = kids
	switch len(kids) {
	case 0:
		return nil
	case 1:
		kids[0].Share = n.Share
		return kids[0]
	}
	return n
}

func (n *wallNode) sum() float32 {
	s := float32(0)
	for _, k := range n.Kids {
		s += k.Share
	}
	return max(s, 0.0001)
}

func (n *wallNode) ids() []string {
	if n == nil {
		return nil
	}
	if n.ID != "" {
		return []string{n.ID}
	}
	var out []string
	for _, k := range n.Kids {
		out = append(out, k.ids()...)
	}
	return out
}

func (n *wallNode) find(id string) (node, parent *wallNode) {
	if n == nil {
		return nil, nil
	}
	if n.ID == id {
		return n, nil
	}
	for _, k := range n.Kids {
		if got, up := k.find(id); got != nil {
			if up == nil {
				up = n
			}
			return got, up
		}
	}
	return nil, nil
}

// place gives every tile its room in r and collects the seams between them.
func (n *wallNode) place(r wallRect, rects map[string]wallRect, seams *[]wallSeamAt) {
	if n == nil {
		return
	}
	if n.ID != "" {
		rects[n.ID] = r
		return
	}
	length := r.W
	if n.Down {
		length = r.H
	}
	room, sum, at := length-float32(len(n.Kids)-1)*wallSeam, n.sum(), float32(0)
	boxes := make([]wallRect, len(n.Kids))
	for i, k := range n.Kids {
		size := room * k.Share / sum
		if i == len(n.Kids)-1 {
			size = length - at
		}
		if n.Down {
			boxes[i] = wallRect{r.X, r.Y + at, r.W, size}
		} else {
			boxes[i] = wallRect{r.X + at, r.Y, size, r.H}
		}
		at += size + wallSeam
	}
	for i, k := range n.Kids {
		k.place(boxes[i], rects, seams)
		if seams == nil || i+1 == len(n.Kids) {
			continue
		}
		a, b := boxes[i], boxes[i+1]
		seam := wallSeamAt{Node: n, I: i, Room: wallRect{a.X, a.Y, b.X + b.W - a.X, b.Y + b.H - a.Y}}
		if n.Down {
			seam.Line = wallRect{a.X, a.Y + a.H, a.W, wallSeam}
		} else {
			seam.Line = wallRect{a.X + a.W, a.Y, wallSeam, a.H}
		}
		*seams = append(*seams, seam)
	}
}

// without takes a tile out. Only the tiles that shared its split grow.
func (n *wallNode) without(id string) *wallNode {
	if n == nil || n.ID == id {
		return nil
	}
	if _, up := n.find(id); up != nil {
		up.Kids = slices.DeleteFunc(up.Kids, func(k *wallNode) bool { return k.ID == id })
	}
	return n.tidy()
}

// with puts a new tile beside or below the biggest one, and leaves every other
// tile where it is.
func (n *wallNode) with(id string, w, h float32) *wallNode {
	fresh := &wallNode{ID: id, Share: 1}
	if n == nil {
		return fresh
	}
	rects := map[string]wallRect{}
	n.place(wallRect{0, 0, w, h}, rects, nil)
	big := ""
	for _, at := range n.ids() {
		if r, b := rects[at], rects[big]; big == "" || r.W*r.H >= b.W*b.H-1 {
			big = at
		}
	}
	leaf, up := n.find(big)
	r := rects[big]
	down := r.H > r.W && r.H >= 2*wallMinTileH+wallSeam
	if up != nil && up.Down == down {
		at := slices.Index(up.Kids, leaf)
		fresh.Share = up.sum() / float32(len(up.Kids))
		up.Kids = slices.Insert(up.Kids, at+1, fresh)
		return n
	}
	*leaf = wallNode{Down: down, Share: leaf.Share, Kids: []*wallNode{{ID: leaf.ID, Share: 1}, fresh}}
	return n.tidy()
}

// keep brings the wall in line with the sessions that belong on it now.
func (n *wallNode) keep(ids []string, w, h float32) *wallNode {
	for _, id := range n.ids() {
		if !slices.Contains(ids, id) {
			n = n.without(id)
		}
	}
	have := n.ids()
	for _, id := range ids {
		if !slices.Contains(have, id) {
			n = n.with(id, w, h)
		}
	}
	return n
}

func (n *wallNode) swap(a, b string) {
	na, _ := n.find(a)
	nb, _ := n.find(b)
	if na != nil && nb != nil {
		na.ID, nb.ID = nb.ID, na.ID
	}
}

// stand gives a tile the full height at the left or right end of the wall.
func (n *wallNode) stand(id string, right bool) *wallNode {
	if leaf, _ := n.find(id); leaf == nil || leaf == n {
		return n
	}
	rest := n.without(id)
	own := &wallNode{ID: id}
	if rest.ID != "" || rest.Down {
		own.Share, rest.Share = wallFocusShare, 1-wallFocusShare
		rest = &wallNode{Share: 1, Kids: []*wallNode{rest}}
	} else {
		own.Share = rest.sum() / float32(len(rest.Kids))
	}
	if right {
		rest.Kids = append(rest.Kids, own)
	} else {
		rest.Kids = slices.Insert(rest.Kids, 0, own)
	}
	return rest.tidy()
}

// least is the room a part of the wall needs so that every tile in it stays
// readable: its height with down, else its width.
func (n *wallNode) least(down bool) float32 {
	if n.ID != "" {
		if down {
			return wallLeastTileH
		}
		return wallLeastTileW
	}
	need, sum := float32(0), n.sum()
	for _, k := range n.Kids {
		room := k.least(down)
		if n.Down == down {
			room = room*sum/max(k.Share, 0.0001) + float32(len(n.Kids)-1)*wallSeam
		}
		need = max(need, room)
	}
	return need
}

// pull moves a seam to a place in the window and keeps every tile on both
// sides usable.
func (s wallSeamAt) pull(x, y float32) {
	at, from, length := x, s.Room.X, s.Room.W
	if s.Node.Down {
		at, from, length = y, s.Room.Y, s.Room.H
	}
	a, b := s.Node.Kids[s.I], s.Node.Kids[s.I+1]
	leastA, leastB := a.least(s.Node.Down), b.least(s.Node.Down)
	if length <= leastA+leastB {
		return
	}
	sum := a.Share + b.Share
	a.Share = sum * max(leastA, min(length-leastB, at-from)) / length
	b.Share = sum - a.Share
}

// overviewHeaderInsets returns the room the top row of tiles keeps free of the
// window controls: beside the traffic lights, or below the band of buttons
// where the controls fill it.
func overviewHeaderInsets(bar ui.TitleBar) (left, right, top float32) {
	if bar.Left <= 0 && bar.Right <= 0 {
		return 0, 0, max(0, bar.Height)
	}
	left, right = max(0, bar.Left), max(0, bar.Right)
	if right > 0 {
		right += wallWindowGrip
	}
	return left, right, 0
}
