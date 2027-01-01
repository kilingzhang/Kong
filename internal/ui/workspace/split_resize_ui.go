package workspace

import (
	"math"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

const (
	splitMinPct   = float32(15)
	splitMaxPct   = float32(85)
	splitMinPane  = float32(40)
	splitGripSize = float32(8)
	// splitGripTouchSize widens only the invisible drag handle on touch
	// devices; the visible divider stays a 1 DIP line, but a finger-sized
	// target is needed to grab and double-click it on iPad.
	splitGripTouchSize = float32(24)
	splitKeyStep       = float32(24)
)

func clampSplitPct(v float32) float32 {
	return min(splitMaxPct, max(splitMinPct, v))
}

type splitMeasureState struct {
	lastTotal float32
}

func (w *Controller) renderWorkspaceSplit(
	c *ui.Context,
	spec leafPaneRenderSpec,
	node *kit.SplitNode,
	firstFn, secondFn func(float32),
	resetPct float32,
) {
	node.Percent = clampSplitPct(node.Percent)
	vertical := node.Direction == "vertical"
	cursor := ui.CursorResizeEW
	if vertical {
		cursor = ui.CursorResizeNS
	}

	var in ui.Element
	if vertical {
		in = ui.Column(c.Key(node.ID)).Fill().AlignItems(ui.Stretch).MinWidth(0).MinHeight(0)
	} else {
		in = ui.Row(c.Key(node.ID)).Fill().AlignItems(ui.Stretch).MinWidth(0).MinHeight(0)
	}

	fallbackTotal := spec.availW
	if vertical {
		fallbackTotal = max(float32(100), w.host.Viewport().WindowH-80)
	}
	inBounds := in.Bounds()
	total := inBounds.W
	if vertical {
		total = inBounds.H
	}
	if total <= 1 {
		total = fallbackTotal
	}

	mSt := ui.Local(in, "split-measure", func() splitMeasureState {
		return splitMeasureState{}
	})
	in.Draw(func(_ *ui.Painter, r ui.Rect) {
		measured := r.W
		if vertical {
			measured = r.H
		}
		if measured <= 1 {
			return
		}
		prev := mSt.lastTotal
		mSt.lastTotal = measured
		if (prev <= 1 && math.Abs(float64(measured-total)) > 0.5) ||
			(prev > 1 && math.Abs(float64(measured-prev)) > 0.5 && !kit.WorkspaceResizeMoving(c)) {
			c.Invalidate()
		}
	})

	in.Children(func() {
		// Create handle BEFORE in-flow children so PointerPosition/PressedButton
		// updates node.Percent and drag phase in the same pass before child panes
		// build; mygo still commits and paints .Absolute() children above panes.
		handle := ui.Box(c.Key("split-handle-" + node.ID)).Absolute().Cursor(cursor)
		stood := spec.glide.percent(node)
		grip := w.dragSplit(c, in, handle, node, total, resetPct)
		if grip.reset {
			c.Invalidate() // the divider glides there from the next frame on
		} else {
			stood = spec.glide.percent(node)
		}

		span := max(float32(0), total-1)
		gripSize := splitGripSize
		if kit.UsesTouchControls(c) {
			gripSize = splitGripTouchSize
		}
		firstShare := stood / 100
		glide, moves := spec.glide, spec.glide.at(node)
		if moves != nil {
			if moves.second {
				firstShare = 1 - (1-firstShare)*glide.out
			} else {
				firstShare *= glide.out
			}
			handle.IgnoreInput(true)
		}
		handleStart := span*firstShare - (gripSize-1)/2
		if vertical {
			handle.Left(0).Right(0).Top(handleStart).Height(gripSize)
		} else {
			handle.Top(0).Bottom(0).Left(handleStart).Width(gripSize)
		}

		firstW, secondW := spec.availW, spec.availW
		if !vertical {
			firstW = spec.availW * firstShare
			secondW = spec.availW * (1 - firstShare)
		}

		firstBox := ui.Box(c.Key("split-a-" + node.ID)).Basis(0).Grow(firstShare).Shrink(1).Clip()
		if vertical {
			firstBox.MinHeight(splitMinPane).MinWidth(0)
		} else {
			firstBox.MinWidth(splitMinPane).MinHeight(0)
		}
		if moves != nil && !moves.second {
			full := span * node.Percent / 100
			glide.slot(c, firstBox, vertical, false, full, func() { firstFn(full) })
		} else {
			firstBox.Children(func() { paneSlot(c).Fill().Children(func() { firstFn(firstW) }) })
		}

		div := ui.Box(c.Key("split-div-" + node.ID)).Shrink(0).Focusable().
			Role(ui.RoleSplitter).Label(w.host.Tx(c).WorkspacePaneResize())
		if vertical {
			div.Height(1)
		} else {
			div.Width(1)
		}
		lineColor := w.host.SplitDividerColor(spec.t.Dark, spec.p)
		if grip.pressed || handle.Hovered() {
			lineColor = spec.t.Accent
		}
		div.Background(lineColor)
		if grip.taken || grip.reset {
			div.Focus(ui.FocusOptions{PreventScroll: true})
		}

		backKey, forthKey := ui.KeyLeft, ui.KeyRight
		if vertical {
			backKey, forthKey = ui.KeyUp, ui.KeyDown
		}
		stepPct := float32(4)
		if total > 1 {
			stepPct = (splitKeyStep / (total - 1)) * 100
		}
		div.OnShortcut(0, backKey, func() {
			node.Percent = clampSplitPct(node.Percent - stepPct)
		})
		div.OnShortcut(0, forthKey, func() {
			node.Percent = clampSplitPct(node.Percent + stepPct)
		})

		secondBox := ui.Box(c.Key("split-b-" + node.ID)).Basis(0).Grow(1 - firstShare).Shrink(1).Clip()
		if vertical {
			secondBox.MinHeight(splitMinPane).MinWidth(0)
		} else {
			secondBox.MinWidth(splitMinPane).MinHeight(0)
		}
		if moves != nil && moves.second {
			full := span * (100 - node.Percent) / 100
			glide.slot(c, secondBox, vertical, true, full, func() { secondFn(full) })
		} else {
			secondBox.Children(func() { paneSlot(c).Fill().Children(func() { secondFn(secondW) }) })
		}
	})
}

// splitGrip is what the pointer does with a divider in this frame.
type splitGrip struct {
	pressed, taken bool // held down, and held since this frame
	reset          bool // clicked twice: the panes get their usual sizes back
}

// dragSplit has the divider follow the pointer that holds its handle.
func (w *Controller) dragSplit(c *ui.Context, in, handle ui.Element, node *kit.SplitNode, total, resetPct float32) (out splitGrip) {
	vertical := node.Direction == "vertical"
	axis := kit.ResizeAxisHorizontal
	if vertical {
		axis = kit.ResizeAxisVertical
	}
	if out.reset = handle.DoubleClicked(); out.reset {
		node.Percent = clampSplitPct(resetPct)
		if w.SplitResize.NodeID == node.ID {
			w.SplitResize = WorkspaceResizeState{}
		}
	}

	btn, ok := handle.PressedButton()
	out.pressed = ok && btn == 0
	if out.pressed {
		handle.PressedPointer()
		px, py, _ := in.PointerPosition()
		ptrPos := px
		if vertical {
			ptrPos = py
		}
		span := max(float32(1), total-1)
		now := c.Now()
		if !w.SplitResize.Active || w.SplitResize.NodeID != node.ID {
			out.taken = true
			divCenter := span*(node.Percent/100) + 0.5
			w.SplitResize = WorkspaceResizeState{
				Active:     true,
				Moving:     false,
				NodeID:     node.ID,
				Axis:       axis,
				GrabOffset: ptrPos - divCenter,
				LastPtrPos: ptrPos,
				LastMoveAt: now,
			}
		} else if math.Abs(float64(ptrPos-w.SplitResize.LastPtrPos)) >= 0.5 {
			w.SplitResize.Moving = true
			w.SplitResize.LastPtrPos = ptrPos
			w.SplitResize.LastMoveAt = now
			rawPct := ((ptrPos - w.SplitResize.GrabOffset - 0.5) / span) * 100
			node.Percent = clampSplitPct(rawPct)
		} else if w.SplitResize.Moving && now.Sub(w.SplitResize.LastMoveAt) >= kit.ResizePauseSettleDelay {
			w.SplitResize.Moving = false
		}
		kit.SetWorkspaceResizePhase(c, axis, w.SplitResize.Moving, w.SplitResize.LastMoveAt)
	} else if w.SplitResize.Active && w.SplitResize.NodeID == node.ID {
		w.SplitResize = WorkspaceResizeState{}
	}
	return out
}
