package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// freshSessionDivider stands above a run of a scheduled task that starts
// without what was said before.
func (l look) freshSessionDivider() {
	line := func() { ui.Box().Style(s.Grow(1), s.Height(0.75), s.Background(l.Tones.CardBorder)) }
	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 0, 4, 0), s.Gap(10)).Children(func() {
		line()
		ui.Text(l.Tx.SchedTaskThreadFreshDivider()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium),
			s.TextColor(l.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
		line()
	})
}

// userBubbleMax is how wide something the user said gets.
func (cp chatPane) userBubbleMax() func() float32 {
	return live.Of(func() float32 { return min(cp.Pv.Column.Get()*0.8, cp.Host.AgentUserBubbleMaxWidth(cp.PaneW())) })
}

// scheduledPrompt is the card of a message that a scheduled task or a webhook
// sent. It folds to the task's name.
func (cp chatPane) scheduledPrompt(item *AgentRenderItem) {
	p, tones, key := cp.P, cp.Tones, agentchat.ItemKey(item)
	open := live.Of(func() bool { return cp.Sv != nil && cp.Sv.Disclosures.SchedPromptExpanded[key] })
	first := FirstSingleLine(citpkg.PromptDisplayText(item.Text))
	title := live.Of(func() string {
		title := cp.Host.ScheduledTasks().TaskTitleByID(cp.sid(), item.DetailMeta.ScheduledTaskID)
		if title == "" {
			title = strings.TrimSpace(item.DetailMeta.ScheduledTaskTitle)
		}
		if title = citpkg.PromptDisplayText(title); title != "" {
			return title
		}
		if first != "" {
			return first
		}
		return cp.Tx.SchedTaskPromptBadge()
	})

	back, edge := tones.UserBubbleBg, p.Text.Alpha(0.08)
	if cp.T.Dark {
		edge = p.Text.Alpha(0.11)
	} else if cp.Host.Material() == 0 {
		back = s.RGBA(255, 255, 255, 0.78)
	} else if p.SurfaceRaised.A > 0 {
		back = p.SurfaceRaised
	}
	ui.Column().Style(
		s.MaxWidth(cp.userBubbleMax()), s.MinWidth(0),
		s.Radius(14), s.Background(back), s.BorderWidth(0.75), s.BorderColor(edge),
	).Children(func() {
		head := ui.ButtonBase().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Justify(s.Start), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
			Label(func() string { return agentproto.CleanSubagentResultPreview(title(), 0) }).Expanded(open)
		kit.ApplyHoverColorTransition(head)
		head.Children(func() {
			kit.TdAutomateIcon.StandardView(p.Accent).Style(s.NoShrink(true))
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() { cp.label(cp.place(), title, p.Text) })
			ui.Box().Style(s.Padding(1, 6), s.Radius(99), s.Background(p.Accent.Alpha(0.12)), s.NoShrink(true)).Children(func() {
				ui.Text(cp.Tx.SchedTaskPromptBadge()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
			})
			kit.RenderFoldChevron(12, 0.8, open, tones.Tertiary)
		})
		head.OnClick(func() {
			if cp.Sv == nil {
				return
			}
			if cp.Sv.Disclosures.SchedPromptExpanded == nil {
				cp.Sv.Disclosures.SchedPromptExpanded = make(map[string]bool)
			}
			cp.Sv.Disclosures.SchedPromptExpanded[key] = !cp.Sv.Disclosures.SchedPromptExpanded[key]
		})
		live.Show(func() bool { return !open() && first != "" && first != title() }, func() {
			ui.Text(first).Style(s.MarginX(12), s.MarginBottom(8), s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true))
		})
		kit.Reveal("sched-prompt-"+key, kit.MotionContextDisabled(), open, func() {
			ui.Box().Style(s.Height(0.5), s.Background(tones.CardBorder))
			ui.Box().Style(s.Padding(8, 14, 10, 14)).Children(func() {
				userMessage{look: cp.look, Pv: cp.Pv, Sv: cp.Sv, At: cp.AgentMessageLocation(cp.Blk.ID, cp.Root), Item: item}.render()
			})
		})
	})
}
