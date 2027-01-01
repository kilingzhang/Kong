package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// sessionTranscriptPreviewPane is the pane of a small picture of a chat. It has
// its own place in the messages, as the chat itself may show at the same time.
type sessionTranscriptPreviewPane struct {
	block *kit.UIBlock
	pane  *PaneView
}

// SessionTranscriptPreviewArgs place a small picture of a chat.
type SessionTranscriptPreviewArgs struct {
	Theme         *ui.Theme
	Palette       kit.Palette
	Messages      locales.Messages
	Session       agentproto.Session
	Width, Height func() float32
}

// SessionOverviewPreviewBlock resolves the transient chat block used by one
// live transcript preview. Host lookups use it to keep remote file and media
// links on the owning server even though the block is not in the workspace
// layout.
func (a *Controller) SessionOverviewPreviewBlock(blockID string) *kit.UIBlock {
	if a == nil || blockID == "" {
		return nil
	}
	for _, panes := range []map[string]*sessionTranscriptPreviewPane{a.sessionOverviewPanes, a.workPreviewPanes} {
		for _, preview := range panes {
			if preview != nil && preview.block != nil && preview.block.ID == blockID {
				return preview.block
			}
		}
	}
	return nil
}

// SessionOverviewPreviewHasActivity reports whether a session already has
// transcript content worth rendering in an overview card. Empty sessions get a
// quiet placeholder instead of the main chat pane's empty-state call to action.
func SessionOverviewPreviewHasActivity(sess agentproto.Session, sv *SessionView) bool {
	if sv == nil {
		return false
	}
	if len(sv.Items) > 0 ||
		sv.Hydration.Hydrating ||
		sv.Hydration.RetryNotice != "" ||
		sv.Truncated ||
		sv.HasVisibleTurnError() ||
		len(sv.PendingRequests) > 0 {
		return true
	}
	return sess.IsSubagent() || sess.IsSideChat() || companionui.IsWorkflowSession(sess)
}

func (a *Controller) ensureTranscriptPreviewPane(panes *map[string]*sessionTranscriptPreviewPane, prefix string, sess agentproto.Session) *sessionTranscriptPreviewPane {
	if *panes == nil {
		*panes = make(map[string]*sessionTranscriptPreviewPane)
	}
	preview := (*panes)[sess.ID]
	if preview != nil {
		preview.block.SessionID = sess.ID
		preview.block.ProjectID = sess.ProjectID
		return preview
	}
	ownerSID, _ := kit.SplitServerEntityID(sess.ID)
	preview = &sessionTranscriptPreviewPane{
		block: &kit.UIBlock{
			ID:        prefix + ":" + sess.ID,
			Kind:      kit.BlockKindAgentChat,
			ServerID:  ownerSID,
			SessionID: sess.ID,
			ProjectID: sess.ProjectID,
		},
		pane: &PaneView{Reading: paneReading{boxPrefix: prefix + ":"}},
	}
	(*panes)[sess.ID] = preview
	return preview
}

// RenderSessionTranscriptPreview shows a chat in a card of the overview, as its
// pane does but without the message box and without anything to press. It shows
// the newest until the user scrolls away from it.
func (a *Controller) RenderSessionTranscriptPreview(args SessionTranscriptPreviewArgs) {
	a.renderTranscriptPreview(args, &a.sessionOverviewPanes, "session-overview", "session-overview-transcript-", true)
}

// RenderWorkSessionTranscriptPreview shows a session that a Bot works in beside
// the Bot's profile. The overview may show the same one.
func (a *Controller) RenderWorkSessionTranscriptPreview(args SessionTranscriptPreviewArgs) {
	a.renderTranscriptPreview(args, &a.workPreviewPanes, "bot-work-preview", "bot-work-transcript-", false)
}

func (a *Controller) renderTranscriptPreview(args SessionTranscriptPreviewArgs, panes *map[string]*sessionTranscriptPreviewPane, prefix, key string, hideAccess bool) {
	if a == nil || args.Theme == nil {
		return
	}
	sess := args.Session
	live.Show(func() bool { return args.Width() > 1 && args.Height() > 1 }, func() {
		ui.Column().Key(key+sess.ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Overflow(s.Clip)).AccessHidden(hideAccess).Children(func() {
			live.From(func() chatShown { return a.chatShown(sess, a.State.EnsureSessionView(sess.ID)) }, func(now chatShown) {
				preview := a.ensureTranscriptPreviewPane(panes, prefix, sess)
				cp := chatPane{
					look: a.lookHere(), Blk: preview.block, Pv: preview.pane, Sv: now.View, Root: now.Root, Bot: now.Bot, PaneW: args.Width,
					Sess: live.Memo(func() agentproto.Session {
						if now, ok := a.AgentFindSession(sess.ID); ok {
							return now
						}
						return sess
					}),
				}
				cp.messages(true).render()
			})
		})
	})
}

// previews completes the list of a small picture: a narrow bar to scroll it by,
// and older turns once the user is near the top.
func (m *messageList) previews() {
	tones, pv, sv, sid := m.Tones, m.Pv, m.Sv, m.sid()
	m.list.ScrollbarAxes(false, true)
	m.list.Element.ScrollbarStyle(ui.ScrollbarStyle{
		TrackWidth: 8, ThumbWidth: 3, Radius: 1.5, MinLength: 24,
		Track: tones.Tertiary.Alpha(.07), Thumb: tones.Tertiary.Alpha(.46), Hover: tones.Secondary.Alpha(.68), Active: tones.Secondary.Alpha(.86),
	})
	was := float32(-1)
	ui.AfterFrame(func() {
		live.Quiet()
		y, high := pv.Scroll.Y(), m.list.LayoutBounds().H
		up := was >= 0 && y < was-.5
		was = y
		if high <= 0 || ui.Untrack(pv.Scroll.Active) {
			return
		}
		older := &sv.OlderPull
		if came := older.PendingOlder; came != nil {
			older.PendingOlder = nil
			m.Host.PostHubUIUpdate(func() { m.ApplyAgentOlderTurns(sid, *came) })
			return
		}
		if !sv.Truncated || older.OlderBusy || older.OlderError || m.AgentOlderUnsupported(sid, sv) {
			return
		}
		if atTop := y <= .5; atTop || up && y <= max(260, high*.4) {
			m.agentLoadOlderSessionWithMode(sid, !atTop)
		}
	})
}
