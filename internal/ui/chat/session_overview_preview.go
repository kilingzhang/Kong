package chat

import (
	"math"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"kong/locales"
)

type sessionTranscriptPreviewPane struct {
	block *kit.UIBlock
	pane  *PaneView
	// timelineGroups and toolScrolls hold this card's own render state.
	// During the overview transition the workspace chat pane renders the same
	// session in the same frame, and a scroll handle can bind to only one
	// control per build.
	timelineGroups map[string]*AgentTimelineGroupState
	toolScrolls    map[string]*ui.ScrollState
	followBottom   bool
	lastScrollY    float32
	lastMaxY       float32
}

// SessionTranscriptPreviewArgs supplies one sidebar transcript render's inputs.
type SessionTranscriptPreviewArgs struct {
	Theme    *ui.Theme
	Palette  kit.Palette
	Messages locales.Messages
	Session  agentproto.Session
	Width    float32
	Height   float32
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
		pane: &PaneView{
			Creating:     paneCreatingSessionState{PinnedBottom: true},
			ScrollAnchor: paneScrollAnchorState{boxPrefix: "session-overview:"},
		},
		followBottom: true,
	}
	(*panes)[sess.ID] = preview
	return preview
}

// RenderSessionTranscriptPreview renders the live chat timeline for one
// session without the composer or transcript-side interactions. It uses the
// same turn renderer as the main chat pane, follows the newest event while the
// card is at the bottom, and pauses that follow while the user browses history.
func (a *Controller) RenderSessionTranscriptPreview(c *ui.Context, args SessionTranscriptPreviewArgs) {
	a.renderTranscriptPreview(c, args, &a.sessionOverviewPanes, "session-overview", "session-overview-transcript-", true)
}

// RenderWorkSessionTranscriptPreview renders the live chat timeline for a Bot
// work session shown inside the Bot's profile sidebar. It keeps its own preview
// state so the overview cards and the sidebar detail can show the same session.
func (a *Controller) RenderWorkSessionTranscriptPreview(c *ui.Context, args SessionTranscriptPreviewArgs) {
	a.renderTranscriptPreview(c, args, &a.workPreviewPanes, "bot-work-preview", "bot-work-transcript-", false)
}

func (a *Controller) renderTranscriptPreview(c *ui.Context, args SessionTranscriptPreviewArgs, panes *map[string]*sessionTranscriptPreviewPane, idPrefix, keyPrefix string, hideAccess bool) {
	t, p, tx, sess := args.Theme, args.Palette, args.Messages, args.Session
	paneW, paneH := args.Width, args.Height
	if a == nil || c == nil || t == nil || paneW <= 1 || paneH <= 1 {
		return
	}
	preview := a.ensureTranscriptPreviewPane(panes, idPrefix, sess)
	pv := preview.pane
	sv := a.State.Sessions[sess.ID]
	if sv == nil {
		sv = a.State.EnsureSessionView(sess.ID)
	}
	if preview.timelineGroups == nil {
		preview.timelineGroups = make(map[string]*AgentTimelineGroupState)
	}
	if preview.toolScrolls == nil {
		preview.toolScrolls = make(map[string]*ui.ScrollState)
	}
	// The workspace chat pane can render the same session in the same frame
	// during the overview transition. Scroll handles may bind to only one
	// control per build, so the card renders with its own timeline group and
	// tool scroll state while sharing the session's transcript data.
	workspaceGroups, workspaceToolScrolls := sv.TimelineGroups, sv.ToolScrolls
	sv.TimelineGroups, sv.ToolScrolls = preview.timelineGroups, preview.toolScrolls
	defer func() {
		preview.timelineGroups, preview.toolScrolls = sv.TimelineGroups, sv.ToolScrolls
		sv.TimelineGroups, sv.ToolScrolls = workspaceGroups, workspaceToolScrolls
	}()
	proj, _ := a.AgentFindProject(sess.ProjectID)

	tones := a.Host.AgentChatTones(t, p)
	sidePad := float32(12)
	colMaxW := a.Host.AgentChatColumnMaxWidth(paneW)
	if colMaxW <= 0 {
		colMaxW = paneW
	}
	colMaxW = min(colMaxW, max(float32(80), paneW-2*sidePad))

	pv.Creating.PinnedBottom = preview.followBottom
	if pv.MdLayout.ChatViewportBounds.W <= 0 || pv.MdLayout.ChatViewportBounds.H <= 0 {
		pv.MdLayout.ChatViewportBounds = ui.Rect{W: paneW, H: paneH}
	}

	rc := &chatPaneRenderCtx{
		T: t, P: p, Tx: tx, Tones: tones,
		Blk: preview.block, Pv: pv, Sv: sv, Sess: sess, Proj: proj,
		PaneW: paneW, livePaneW: paneW, ColMaxW: colMaxW, sidePad: sidePad,
		bottomPad: 16,
	}
	if a.Host != nil && a.Host.Outbox() != nil {
		rc.flags.hasMobileOutbox = len(a.Host.Outbox().EntriesForSession(sess.ID)) > 0
	}

	key := keyPrefix + sess.ID
	root := ui.Column(c.Key(key)).Fill().MinWidth(0).MinHeight(0).Clip()
	if hideAccess {
		root.AccessHidden(true)
	}
	root.Children(func() {
		scroll := ui.Scroll(c.Key(key+"-scroll")).Fill().
			TrackScroll(&pv.Scroll).
			Scrollbars(true).
			ScrollbarAxes(false, true).
			ScrollbarStyle(ui.ScrollbarStyle{
				TrackWidth: 8,
				ThumbWidth: 3,
				Radius:     1.5,
				MinLength:  24,
				Track:      tones.Tertiary.Alpha(0.07),
				Thumb:      tones.Tertiary.Alpha(0.46),
				Hover:      tones.Secondary.Alpha(0.68),
				Active:     tones.Secondary.Alpha(0.86),
			})
		scroll.Children(func() {
			ui.Row(c).FillWidth().Justify(ui.Center).
				Padding(10, sidePad+7, 18, sidePad).Children(func() {
				ui.Column(c.Key(key + "-column")).Grow(1).MaxWidth(colMaxW).MinWidth(0).Gap(14).
					Children(func() {
						ui.Box(c.Key(key + "-content")).FillWidth().MinWidth(0).
							IgnoreInput(true).Children(func() {
							a.renderChatPaneTranscriptBody(c, rc)
						})
					})
			})
		})
		scroll.Draw(func(_ *ui.Painter, r ui.Rect) {
			if r.W > 0 && r.H > 0 {
				pv.MdLayout.ChatViewportBounds = r
				pv.ScrollAnchor.LastViewportH = r.H
			}
			if !pv.Scroll.Active() && pv.ScrollAnchor.prependAnchor {
				delta := pv.Scroll.MaxY - pv.ScrollAnchor.prependAnchorMaxY
				pv.ScrollAnchor.prependAnchor = false
				if delta > 0 {
					pv.Scroll.Y = max(0, min(pv.Scroll.Y+delta, pv.Scroll.MaxY))
					c.Invalidate()
				}
			} else if !pv.Scroll.Active() && sv.OlderPull.PendingOlder != nil {
				pending := sv.OlderPull.PendingOlder
				sv.OlderPull.PendingOlder = nil
				sessionID := sess.ID
				a.Host.PostHubUIUpdate(func() {
					a.ApplyAgentOlderTurns(sessionID, *pending)
				})
				c.Invalidate()
			} else if r.H > 0 && sv.Truncated &&
				!pv.Scroll.Active() &&
				!sv.OlderPull.OlderBusy &&
				sv.OlderPull.PendingOlder == nil &&
				!sv.OlderPull.OlderError &&
				!a.AgentOlderUnsupported(sess.ID, sv) {
				olderPrefetchMargin := max(float32(260), r.H*0.4)
				atTop := pv.Scroll.Y <= 0.5
				scrollingUpNearTop := pv.Scroll.Y < preview.lastScrollY-0.5 &&
					pv.Scroll.Y <= olderPrefetchMargin
				if atTop || scrollingUpNearTop {
					a.agentLoadOlderSessionWithMode(sess.ID, !atTop)
				}
			}
			if preview.followBottom {
				if preview.lastMaxY > 0 && pv.Scroll.Y < preview.lastScrollY-0.5 {
					preview.followBottom = false
				} else if pv.Scroll.MaxY > 0 && !pv.Scroll.Active() &&
					math.Abs(float64(pv.Scroll.Y-pv.Scroll.MaxY)) > 0.5 {
					pv.Scroll.Y = pv.Scroll.MaxY
					c.Invalidate()
				}
			}
			if pv.Scroll.MaxY <= 0 || pv.Scroll.Y >= pv.Scroll.MaxY-0.5 {
				preview.followBottom = true
			}
			pv.Creating.PinnedBottom = preview.followBottom
			preview.lastScrollY = pv.Scroll.Y
			preview.lastMaxY = pv.Scroll.MaxY
			pv.ScrollAnchor.LastMaxY = pv.Scroll.MaxY
			pv.ScrollAnchor.LastRenderedScrollY = pv.Scroll.Y
			pv.ScrollAnchor.LastSessionID = sess.ID
			pv.ScrollAnchor.LastContentSeq = sv.ContentSeq
		})
	})
}
