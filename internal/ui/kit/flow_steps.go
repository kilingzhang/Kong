package kit

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// FlowSteps shows how far a run of a Workflow has come, a stroke for each of
// its steps (agentproto.FlowSummary.Steps).
func FlowSteps(p Palette, st SidebarSessionColors, steps string) {
	if steps == "" {
		return
	}
	// A run of many steps has shorter ones.
	w := max(2, min(6, (76-2*float32(len(steps)))/float32(len(steps)+1)))
	ui.Row().Key("steps").Style(style.Gap(2), style.Align(style.Center), style.NoShrink(true)).AccessHidden(true).Children(func() {
		for i, s := range []byte(steps) {
			col, long := p.Text.Alpha(.13), w
			switch s {
			case agentproto.FlowStepDone:
				col = p.Success.Alpha(.75)
			case agentproto.FlowStepNow:
				col, long = st.Running, 2*w
			case agentproto.FlowStepAsks:
				col, long = st.Pending, 2*w
			}
			ui.Box().Key(i).Style(style.Width(long), style.Height(3), style.Radius(1.5), style.Background(col))
		}
	})
}
