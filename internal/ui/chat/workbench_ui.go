package chat

import (
	"cmp"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"slices"
	"strings"
)

// WorkbenchPlace is what the chat docked beside a workbench is about.
type WorkbenchPlace struct{ ServerID, RootPath, ProjID, SessID string }

// WorkbenchSessionSwitcherArgs is for the list of chats of a docked chat.
type WorkbenchSessionSwitcherArgs struct {
	BlockID string
	Open    *ui.Signal[bool]
	Now     func() WorkbenchPlace
}

// maxWorkbenchChats is how many chats the list has.
const maxWorkbenchChats = 12

// workbenchChats are the newest chats in the project of a workbench, or on its
// computer where its folder is no project.
func (a *Controller) workbenchChats(at WorkbenchPlace) []agentproto.Session {
	server, project := kit.NormalizeServerID(at.ServerID), strings.TrimSpace(at.ProjID)
	if project == "" && strings.TrimSpace(at.RootPath) != "" && at.RootPath != "~" {
		if matched, ok := a.AgentMatchProjectByRoot(server, at.RootPath); ok {
			project = matched.ID
		}
	}
	var chats []agentproto.Session
	for sess := range a.AgentRowSessions() {
		on, _ := kit.SplitServerEntityID(sess.ProjectID)
		if project != "" && sess.ProjectID == project || project == "" && kit.NormalizeServerID(on) == server {
			chats = append(chats, *sess)
		}
	}
	slices.SortStableFunc(chats, func(x, y agentproto.Session) int {
		return cmp.Or(cmp.Compare(y.UpdatedAt, x.UpdatedAt), cmp.Compare(y.CreatedAt, x.CreatedAt))
	})
	return chats[:min(len(chats), maxWorkbenchChats)]
}

// RenderWorkbenchSessionSwitcher lists the chats that the one docked beside a
// workbench can be changed for, in a popover of anchor.
func (a *Controller) RenderWorkbenchSessionSwitcher(anchor ui.Element, args WorkbenchSessionSwitcherArgs) {
	l, title := a.lookHere(), a.Host.Tx().WorkbenchRecentSessionsHeading()
	surf := l.surf()
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: "wb-dock-sess-pop-" + args.BlockID, Open: args.Open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
		DragHeaderHeight: 48, Place: ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 4},
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Style(s.Direction(s.Vertical), s.Width(264), s.Padding(5), s.Gap(2), s.Radius(11), s.Background(surf.PopoverBg), s.BorderWidth(1), s.BorderColor(surf.PopoverBorder),
				s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(0, 0, 0, .24)}))
		}
		goes := func(chat string) {
			args.Open.Set(false)
			if blk := a.Host.EnsureLayout().Blocks[args.BlockID]; blk != nil {
				a.SwitchBlockSession(blk, chat)
				a.State.EnsurePaneView(blk.ID).FocusComposer()
			}
		}
		row := func(chat string, name func() string, weight s.Weight, sign func()) {
			here := live.Of(func() bool { return args.Now().SessID == chat })
			ui.ButtonBase().Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, 8), s.Radius(7), s.Gap(6), s.Justify(s.Start),
				kit.Hovered(s.Background(surf.RowHover)), s.Pressed(s.Background(l.P.Pressed)), kit.Holds(here, s.Background(surf.RowSelected))).
				Label(name).OnClick(func() { goes(chat) }).Children(func() {
				sign()
				ui.Text(name).Style(s.FontSize(kit.FontBody), s.FontWeight(weight), s.TextColor(l.P.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
		}
		panel.Children(func() {
			row("", live.Just(l.Tx.WorkbenchNewDraftChat()), kit.WeightStrong, func() { kit.NewTabIcon.StandardView(l.P.Accent).Style(s.NoShrink(true)) })
			ui.Text(title).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(l.Tones.Tertiary), s.Padding(4, 8, 2, 8), s.SingleLine(true), s.NoShrink(true))
			chats := ui.NewMemoFunc(live.Of(func() []agentproto.Session { return a.workbenchChats(args.Now()) }), nil)
			live.Show(func() bool { return len(chats.Get()) == 0 }, func() {
				ui.Text(l.Tx.WorkbenchNoMatchingSessions()).Style(s.FontSize(kit.FontLabel), s.TextColor(l.Tones.Secondary), s.Padding(6, 8), s.SingleLine(true))
			}, func() {
				ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(260), s.Gap(1)).Children(func() {
					live.Each(chats.Get, func(sess agentproto.Session) string { return sess.ID }, func(id string, sess func() agentproto.Session) {
						row(id, live.Of(func() string {
							return kit.FirstNonEmptyString(strings.TrimSpace(citation.PromptDisplayText(sess().Title)), l.Tx.AgentUntitledSession())
						}), kit.WeightMedium, func() {
							live.Show(func() bool { now := sess(); return now.HasActiveWork() }, func() { kit.RenderStatusDot(6, l.P.Accent) })
						})
					})
				})
			})
		})
	})
}
