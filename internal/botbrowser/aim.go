//go:build !ios && !android

package botbrowser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type point struct{ x, y float64 }

// spot scrolls an element into view and returns its middle on the screen.
func (t *tab) spot(ctx context.Context, node nodeRef) (point, error) {
	if err := t.on(ctx, node, "DOM.scrollIntoViewIfNeeded", nil, nil); err != nil {
		if strings.Contains(err.Error(), "does not have a layout") {
			return point{}, errHidden
		}
		return point{}, errStale
	}
	// A page may scroll smoothly: wait until the element holds still.
	var at point
	for i := range 12 {
		q, err := t.middle(ctx, node)
		if err != nil {
			return point{}, err
		}
		if i > 0 && q == at {
			break
		}
		at = q
		time.Sleep(60 * time.Millisecond)
	}
	// A frame of another website reports places within itself.
	for session := node.session; session != t.session; {
		frame, parent := "", ""
		t.mu.Lock()
		for id, f := range t.frames {
			if f.session == session {
				frame, parent = id, f.parent
			}
		}
		t.mu.Unlock()
		if frame == "" {
			return point{}, errStale
		}
		var owner struct {
			Backend int64 `json:"backendNodeId"`
		}
		var box struct {
			Model struct {
				Content []float64 `json:"content"`
			} `json:"model"`
		}
		if t.p.call(ctx, parent, "DOM.getFrameOwner", map[string]any{"frameId": frame}, &owner) != nil ||
			t.p.call(ctx, parent, "DOM.getBoxModel", map[string]any{"backendNodeId": owner.Backend}, &box) != nil || len(box.Model.Content) < 2 {
			return point{}, errStale
		}
		at.x, at.y = at.x+box.Model.Content[0], at.y+box.Model.Content[1]
		session = parent
	}
	return at, nil
}

var errHidden = errors.New("this is hidden on the page, so it cannot be used now")

// middle returns the middle of an element's first visible box.
func (t *tab) middle(ctx context.Context, node nodeRef) (point, error) {
	var got struct {
		Quads [][]float64 `json:"quads"`
	}
	if err := t.on(ctx, node, "DOM.getContentQuads", nil, &got); err != nil {
		if strings.Contains(err.Error(), "layout") || strings.Contains(err.Error(), "quads") {
			return point{}, errHidden
		}
		return point{}, errStale
	}
	for _, q := range got.Quads {
		if len(q) != 8 {
			continue
		}
		x0, x1 := min(q[0], q[2], q[4], q[6]), max(q[0], q[2], q[4], q[6])
		y0, y1 := min(q[1], q[3], q[5], q[7]), max(q[1], q[3], q[5], q[7])
		if x1-x0 < 1 || y1-y0 < 1 {
			continue
		}
		if node.session == t.session {
			// Of something larger than the screen, the part on it.
			x0, x1, y0, y1 = max(x0, 0), min(x1, ScreenWidth), max(y0, 0), min(y1, ScreenHeight)
		}
		return point{(x0 + x1) / 2, (y0 + y1) / 2}, nil
	}
	return point{}, errHidden
}

// coveredBy names what lies over an element, such as a cookie notice.
const coveredBy = `function() {
  const box = [...this.getClientRects()].find(r => r.width >= 1 && r.height >= 1);
  if (!box) return '';
  const w = innerWidth, h = innerHeight;
  const x = (Math.max(box.left, 0) + Math.min(box.right, w)) / 2, y = (Math.max(box.top, 0) + Math.min(box.bottom, h)) / 2;
  let top = document.elementFromPoint(x, y);
  while (top && top.shadowRoot) {
    const inner = top.shadowRoot.elementFromPoint(x, y);
    if (!inner || inner === top) break;
    top = inner;
  }
  if (!top) return '';
  const up = e => e.assignedSlot || e.parentElement || (e.getRootNode().host || null);
  for (let e = top; e; e = up(e)) if (e === this) return '';
  for (let e = this; e; e = up(e)) if (e === top) return '';
  const label = top.closest('label');
  if (label && (label.control === this || label.contains(this))) return '';
  if (this.labels && [...this.labels].some(l => l.contains(top))) return '';
  // A drawn checkbox often lies over the real one.
  if (this.matches('input[type=checkbox], input[type=radio], input[type=file]') && top.parentElement && top.parentElement.contains(this)) return '';
  const named = top.closest('[role=dialog], [aria-modal], dialog, [aria-label], [id]') || top;
  return (named.getAttribute('aria-label') || top.innerText || named.innerText || named.id || named.tagName.toLowerCase()).trim().slice(0, 120);
}`

// aim returns the spot of a step: the middle of its element, or its x and y.
func (s *Screen) aim(ctx context.Context, t *tab, st Step) (point, error) {
	if st.Ref == "" {
		if st.X == nil || st.Y == nil {
			return point{}, errors.New("say what: a ref, or x and y in the picture")
		}
		return point{min(max(*st.X, 0), ScreenWidth-1), min(max(*st.Y, 0), ScreenHeight-1)}, nil
	}
	node, err := s.node(st.Ref)
	if err != nil {
		return point{}, err
	}
	at, err := t.spot(ctx, node)
	if err != nil {
		return point{}, err
	}
	var cover string
	if err := t.run(ctx, node, coveredBy, &cover); errors.Is(err, errStale) {
		return point{}, err
	}
	if cover != "" {
		return point{}, fmt.Errorf("something lies over it: %s. Deal with that first", quote(cover))
	}
	return at, nil
}
