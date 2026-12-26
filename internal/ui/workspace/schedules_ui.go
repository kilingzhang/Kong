package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// SchedulesHost draws the page of the scheduled tasks inside the frame. A phone
// has them in Settings instead.
type SchedulesHost interface {
	RenderSchedulesPane(c *ui.Context, p kit.Palette, args SchedulesPaneArgs)
}

// SchedulesPaneArgs describe the strip at the top of the page, as TasksPaneArgs
// do for the tasks. HeaderH is 0 without a strip.
type SchedulesPaneArgs struct {
	Width                float32
	HeaderH, Left, Right float32
	Lead, Tail           func()
}

func (w *Controller) renderSchedulesLeaf(c *ui.Context, spec leafPaneRenderSpec, blk *kit.UIBlock, leafW float32) {
	args := SchedulesPaneArgs{HeaderH: max(spec.h, spec.m.PaneHeaderHeight), Tail: w.pagePanelButton(c, spec, blk)}
	args.Left, args.Right, args.Lead = w.paneHeaderRoom(c, spec, blk)
	if w.UsesPhoneSessionRoot() {
		args = SchedulesPaneArgs{} // the bar above has the title
	}
	args.Width = leafW
	if spec.availW > 0 {
		args.Width = spec.availW
	}
	w.host.RenderSchedulesPane(c, spec.p, args)
}
