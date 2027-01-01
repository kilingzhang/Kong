package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	approvalsui "kong/internal/ui/chat/approvals"
	companionui "kong/internal/ui/chat/companion"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// row draws a row of the messages.
func (m *messageList) row(key string, row func() chatRow, r ui.ListRow) {
	now := ui.Untrack(row)
	m.drawn[key] = r.Element()
	ui.OnCleanup(func() {
		if m.drawn[key] == r.Element() {
			delete(m.drawn, key)
		}
	})
	r.Element().Style(s.PaddingTop(live.Of(func() float32 { return row().Top })), s.PaddingBottom(live.Of(func() float32 { return row().Foot })),
		s.PaddingLeft(func() float32 { return m.column().Left }), s.PaddingRight(func() float32 { return m.column().Right }))
	if now.Turn >= 0 && !m.Preview {
		r.Element().OnHover(func(in bool) {
			live.Quiet()
			if turn := ui.Untrack(row).Turn; in {
				m.over.Set(turn)
			} else if m.over.Peek() == turn {
				m.over.Set(-1)
			}
		})
	}
	if m.Preview {
		r.Element().IgnoreInput(true)
	}
	switch now.Kind {
	case chatRowTop:
		m.begins(r.Element())
	case chatRowSegment:
		m.segment(row)
	case chatRowBotLine:
		m.writtenBefore(now.Key).botLine(now.Line.Key, func() botLine { return row().Line })
	case chatRowStopped:
		m.dividerNote(m.Tx.AgentTurnInterrupted())
	case chatRowAnswered:
		ui.Column().Style(s.MinWidth(0), s.Gap(m.aroundGap())).Children(func() {
			m.Host.Approvals().RenderAnsweredUserInputs(approvalsui.AnsweredUserInputsRenderOpts{
				Palette: m.P, Tones: m.Tones, Tx: m.Tx, BlockID: m.Blk.ID, SessionID: m.sid(),
				Answered: func() map[string]approvalsui.AnsweredUserInput { return m.Sv.Disclosures.AnsweredUserInputs }, Seen: m.answered,
			})
		})
	case chatRowUnsent:
		m.Host.Outbox().RenderItem(m.T, m.unsentMessages(), now.Unsent)
	case chatRowEnd:
		m.ends()
	}
}

// segment draws a part of a turn.
func (m *messageList) segment(row func() chatRow) {
	item := func(of func(AgentTurnSegment) *AgentRenderItem) *AgentRenderItem {
		return live.Which(func() *AgentRenderItem { return of(row().Seg) })
	}
	switch seg := ui.Untrack(row).Seg; {
	case seg.UserItem != nil:
		m.userMessageRow(item(func(seg AgentTurnSegment) *AgentRenderItem { return seg.UserItem }), m.pointed(row))
	case seg.CompactionItem != nil:
		m.compactionNotice(item(func(seg AgentTurnSegment) *AgentRenderItem { return seg.CompactionItem }))
	case seg.NotificationItem != nil:
		m.notification(item(func(seg AgentTurnSegment) *AgentRenderItem { return seg.NotificationItem }))
	default:
		m.reply(row)
	}
}

// userMessageRow is a message of the user. When it was sent, how long its turn
// took, Copy and Rewind have a line of their own under it.
func (m *messageList) userMessageRow(item *AgentRenderItem, hovered func() bool) {
	if item == nil {
		return
	}
	if item.Source == "workflow_script" {
		m.workflowBegins("wf-script:"+agentchat.ItemKey(item), func() string { return item.Text })
		return
	}
	col := ui.Column().Style(s.MinWidth(0), s.Gap(chatPartGap))
	col.Children(func() {
		live.Show(func() bool { return item.DetailMeta.FreshContext }, m.freshSessionDivider)
		ui.Column().Style(s.MinWidth(0), s.Align(s.End), s.Gap(2)).Children(func() {
			live.Show(func() bool { return strings.TrimSpace(item.DetailMeta.ScheduledTaskID) != "" }, func() {
				m.scheduledPrompt(item)
			}, func() {
				m.userBubble(item)
			})
			live.Show(func() bool { return item.DetailMeta.DetailTruncated }, func() { m.itemPullStatus(item) })
			m.userMeta(item, hovered)
		})
	})
}

func (m *messageList) workflowBegins(key string, script func() string) {
	m.Host.Companion().RenderWorkflowOpeningBlock(companionui.WorkflowOpeningBlockArgs{
		Theme: m.T, Palette: m.P, Tones: m.Tones, Tx: m.Tx, BlockID: m.Blk.ID, Session: m.Sess, ScriptKey: key, ScriptText: script, PaneW: m.PaneW,
	})
}

func (m *messageList) notification(item *AgentRenderItem) {
	if item == nil || m.roomWakes(item) {
		return
	}
	owner, _ := kit.SplitServerEntityID(m.sid())
	m.Host.Companion().RenderNotificationRow(companionui.NotificationRowArgs{
		Theme: m.T, Palette: m.P, Tones: m.Tones, Tx: m.Tx, BlockID: m.Blk.ID,
		Item:          func() *companionui.RenderItem { return ToCompanionRenderItem(item) },
		OnOpenSession: func(target string) { m.OpenLinkedSession(owner, target, m.Blk.ID) },
	})
}

// reply is what an agent did, and what it answered then.
func (m *messageList) reply(row func() chatRow) {
	now := ui.Untrack(row)
	key := now.Trace
	gap := live.Of(func() float32 {
		r, open := row(), &m.Sv.Disclosures
		if r.Works && r.Sum.HasExpandableSteps && (open.ExpandedThoughts[key] || open.WorkedFor[key]) {
			return 10
		}
		return 7
	})
	ui.Column().Style(s.MinWidth(0), s.Gap(gap)).Children(func() {
		live.Show(func() bool { return row().Works }, func() {
			trace{
				chatPane: m.writtenBefore(now.Key), Key: key, Seg: func() AgentTurnSegment { return row().Seg }, Sum: func() AgentTurnTraceSummary { return row().Sum },
				NoReply: func() bool { return row().NoReply },
			}.render()
		})
		live.Show(func() bool { return row().Answers }, func() {
			live.View(func() {
				item := live.Which(func() *AgentRenderItem { return row().Seg.AnswerItem })
				if item == nil {
					return
				}
				answerItem{
					chatPane: m.writtenBefore(now.Key + "/answer"), Item: item, Hovered: live.Of(m.pointed(row)), Latest: func() bool { return row().Latest },
					Footer: func() bool { return row().Footer }, Ended: func() bool { return row().Ended },
				}.render()
			})
		})
	})
}

// begins is what stands before the first turn: where the chat comes from, and
// what a chat says in which nothing was said yet. Each part has room below it.
func (m *messageList) begins(row ui.Element) {
	m.top = row
	top := chatTop
	if m.Preview {
		top = 12
	}
	live.From(m.kind, func(kind chatKind) {
		ui.Column().Style(s.MinWidth(0), s.PaddingTop(top), s.Gap(m.aroundGap())).Children(func() { m.beginsAs(kind) })
	})
}

// chatKind is what a chat is among the others.
type chatKind struct{ helper, side, flow bool }

func (m *messageList) kind() chatKind {
	sess := m.Sess()
	return chatKind{sess.IsSubagent(), sess.IsSideChat(), companionui.IsWorkflowSession(sess)}
}

func (m *messageList) beginsAs(kind chatKind) {
	sv, companion, flow := m.Sv, m.Host.Companion(), kind.flow
	said := func() bool { return len(sv.Items) > 0 }
	switch {
	case kind.helper:
		live.Show(func() bool { return said() || flow }, func() {
			companion.RenderSubagentContextBanner(m.P, m.Tones, m.Tx, m.Blk.ID, m.Sess)
		})
	case kind.side:
		live.Show(func() bool { return said() && !companion.SideChatHeaderShowsParentContext(m.Blk.ID) }, func() {
			companion.RenderSideChatContextBanner(m.P, m.Tones, m.Tx, m.Blk.ID, m.Sess)
		})
	}
	if flow {
		live.Show(func() bool { return !hasWorkflowScript(sv.Items) }, func() { m.workflowBegins("", live.Just("")) })
	}
	live.Show(func() bool { return sv.Truncated }, m.earlierMessages, func() {
		if m.Bot {
			m.botFirstWords()
		}
	})
	snap := func() *agentproto.WorktreeSetupSnapshot { return m.Host.WorktreeUI().SetupSnapshot(m.sid()) }
	live.Show(func() bool { return snap() != nil }, func() {
		m.Host.WorktreeUI().RenderSetupCard(worktreeui.SetupCardArgs{
			Theme: m.T, Palette: m.P, Tones: m.Tones, Surface: m.surf(), Tx: m.Tx, BlockID: m.Blk.ID,
			Picker: func() *worktreeui.PickerState { return &m.Pv.WtPicker }, Session: m.Sess, Snap: snap,
		})
	})
	m.nothingSaid(kind, func() bool { return snap() != nil })
	ui.Box().Style(s.Height(0)) // has the last part's room below it too
}

// beginsBare reports whether only room stands before the first turn. Far from
// there nothing says how high it is, but what the chat is.
func (m *messageList) beginsBare() bool {
	if m.top.Valid() {
		return m.top.LayoutBounds().H <= chatTop+.5
	}
	sess := m.Sess()
	return !m.Bot && !m.Sv.Truncated && !sess.IsSubagent() && !sess.IsSideChat() && m.Host.WorktreeUI().SetupSnapshot(m.sid()) == nil
}

func hasWorkflowScript(items []*AgentRenderItem) bool {
	for _, it := range items {
		if it != nil && it.Source == "workflow_script" {
			return true
		}
	}
	return false
}

// emptyChat is what stands in a chat without messages.
type emptyChat uint8

const (
	emptyNot emptyChat = iota
	emptyLoads
	emptyReady
	// emptyNote is a word under what else is there.
	emptyNote
)

// nothingSaid is for a chat without messages.
func (m *messageList) nothingSaid(kind chatKind, setUp func() bool) {
	sv := m.Sv
	live.From(func() emptyChat {
		h := &sv.Hydration
		if len(sv.Items) > 0 || sv.HasVisibleTurnError() || h.RetryNotice != "" || len(m.Host.Outbox().EntriesForSession(m.sid())) > 0 {
			return emptyNot
		}
		switch {
		case setUp() || kind.flow || sv.Truncated:
			return emptyNote
		case h.Hydrating && !h.Hydrated:
			return emptyLoads
		}
		return emptyReady
	}, func(now emptyChat) {
		switch {
		case now == emptyLoads:
			m.chatLoads()
		case now == emptyNot, m.Bot:
		case now == emptyNote:
			ui.Text(m.Tx.AgentEmptySessionReady()).Style(s.FontSize(kit.FontBody), s.TextColor(m.Tones.Secondary))
		case kind.side:
			m.sideChatBegins()
		default:
			m.chatIsReady(kind.helper)
		}
	})
}

func (m *messageList) chatIsReady(helper bool) {
	ui.Column().Style(s.MinWidth(0), s.Padding(48, 16, 24, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
		label := m.Tx.AgentEmptySessionReady()
		if helper {
			label = m.Tx.AgentSubagentRunsOnItsOwn()
			live.From(func() string { now := m.Sess(); return kit.HelperSeed(&now) }, func(seed string) {
				kit.RenderHelperFace(seed, func() string { now := m.Sess(); return agentproto.HelperStatus(&now) }, 36)
			})
		} else {
			ui.Box().Style(s.Width(36), s.Height(36), s.Radius(10), s.Align(s.Center), s.Justify(s.Center),
				s.Background(m.Tones.CardBg), s.BorderWidth(.5), s.BorderColor(m.Tones.CardBorder)).Children(func() {
				kit.RenderPixelPlanetBadge(20, m.T.Dark, m.P)
			})
		}
		ui.Text(label).Style(s.FontSize(kit.FontReading), s.TextColor(m.Tones.Secondary), s.TextAlign(s.Center))
	})
}

// ends is what stands under the last message: what there is to know of the chat,
// and room for what floats over it. Each part has room above it.
func (m *messageList) ends() {
	bottom := live.Just(float32(18))
	if !m.Preview {
		bottom = live.Of(m.clearance)
	}
	ui.Column().Style(s.MinWidth(0), s.Gap(m.aroundGap()), s.PaddingBottom(bottom)).Children(func() {
		// With nothing between, the room below what begins the chat is enough.
		live.Show(func() bool { return len(m.rows.List) > 2 }, func() {
			ui.Box().Style(s.Height(0)) // has the first part's room above it too
		})
		m.sessionNotices()
		m.Host.Companion().RenderSideChatWaitingBanner(m.P, m.Tx, m.Blk.ID, m.Sess)
		if m.Bot {
			m.botEnd()
		} else {
			live.Show(func() bool { return m.Sv.Interrupted && len(m.rows.Turns) == 0 }, func() { m.dividerNote(m.Tx.AgentTurnInterrupted()) })
		}
		m.turnError()
		m.claudeCoolsDown()
	})
}
