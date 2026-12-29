package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"kong/locales"
)

type systemEventsStripUIState struct {
	expanded       map[string]bool
	mobileExpanded bool
	prevKBOpen     bool
}

type systemEventsStripStateKey string

// PendingSystemEventsStripOpts configures rendering pending system notifications above the composer.
type PendingSystemEventsStripOpts struct {
	Theme             *ui.Theme
	Palette           kit.Palette
	Tones             kit.AgentTones
	Surf              kit.AgentSurfaceSpec
	Tx                locales.Messages
	KeyBase           string
	Events            []agentproto.PendingSystemEvent
	Running           bool
	DisableMotion     bool
	CompactMobile     bool
	CanCollapseMobile bool
	KeyboardOpen      bool
	AvailableHeight   float32
	OnOpenSession     func(sessionID string)
	// OnSteer has a notice join the running turn now, or starts its turn when
	// none runs. OnRemove deletes a notice unread. Busy names the notices with
	// either on its way.
	OnSteer           func(eventID string)
	OnRemove          func(eventID string)
	Busy              map[string]bool
	OnHapticSelection func()
	RenderMarkdown    func(c *ui.Context, src string, tone ui.Color) ui.Element
	// RenderLabelMarkdown renders a notification label as bounded one-line
	// Markdown. The label can combine localized prefixes with agent-authored
	// subjects, so it must use the transcript renderer rather than raw text.
	RenderLabelMarkdown func(c *ui.Context, src string, tone ui.Color) ui.Element
	// Title, when set, replaces the strip's title and its hint.
	Title string
	// RenderRoomWake draws a room wake as who woke the member and why.
	RenderRoomWake func(c *ui.Context, key string, ev agentproto.PendingSystemEvent)
}

func (a *Controller) renderAgentPendingSystemEventsDeck(c *ui.Context, args AgentComposerDeckArgs) {
	blk, sv := args.Blk, args.Sv
	if blk == nil || sv == nil || len(sv.Sched.PendingSystemEvents) == 0 {
		return
	}
	compactMobile := a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort()
	canCollapseMobile := compactMobile && (a.Host.Viewport().KeyboardOpen || a.Host.Viewport().IsShort())
	_, windowH := c.Size()
	availH := windowH - a.Host.Viewport().SafeTop - a.Host.Viewport().SafeBottom
	ownerSID, _ := kit.SplitServerEntityID(blk.SessionID)
	targetBlockID := blk.ID
	RenderPendingSystemEventsStrip(c, PendingSystemEventsStripOpts{
		Theme:             args.T,
		Palette:           args.P,
		Tones:             args.Tones,
		Surf:              args.Surf,
		Tx:                args.Tx,
		KeyBase:           blk.ID,
		Events:            sv.Sched.PendingSystemEvents,
		Title:             a.roomWaitingTitle(args.Tx, blk.SessionID, sv.Sched.PendingSystemEvents),
		Running:           args.Running,
		DisableMotion:     args.DisableMotion,
		CompactMobile:     compactMobile,
		CanCollapseMobile: canCollapseMobile,
		KeyboardOpen:      a.Host.Viewport().KeyboardOpen,
		AvailableHeight:   availH,
		OnOpenSession: func(targetSessionID string) {
			a.OpenLinkedSession(ownerSID, targetSessionID, targetBlockID)
		},
		OnSteer: func(eventID string) {
			a.Host.TouchHapticMedium(c)
			a.agentSteerSystemEvent(targetBlockID, blk.SessionID, eventID)
		},
		OnRemove: func(eventID string) {
			a.Host.TouchHapticWarning(c)
			a.agentRemoveSystemEvent(blk.SessionID, eventID)
		},
		Busy: sv.Sched.QueueOpInFlight,
		OnHapticSelection: func() {
			a.Host.TouchHapticSelection(c)
		},
		RenderMarkdown: func(rc *ui.Context, src string, tone ui.Color) ui.Element {
			return a.RenderAgentMarkdown(rc, AgentMarkdownRenderOpts{
				BlockID: blk.ID, ProjectRoot: args.ProjectRoot, Tx: args.Tx,
				Source: src, Style: AgentMarkdownChatStyle, Tone: tone,
			})
		},
		RenderRoomWake: func(rc *ui.Context, key string, ev agentproto.PendingSystemEvent) {
			a.Host.RenderRoomWakeRow(rc, RoomWakeRowOpts{
				Palette: args.P, Tones: args.Tones, Tx: args.Tx, Dark: args.T.Dark, SessionID: blk.SessionID,
				Key: key, Detail: ev.Detail, AtMs: ev.CreatedAtMs, Plain: true,
			})
		},
		RenderLabelMarkdown: func(rc *ui.Context, src string, tone ui.Color) ui.Element {
			return a.RenderAgentMarkdown(rc, AgentMarkdownRenderOpts{
				BlockID: blk.ID, ProjectRoot: args.ProjectRoot, Tx: args.Tx,
				Source: src, Style: AgentMarkdownPreviewStyle, Tone: tone,
				ToneOverride: true, MaxLines: 1,
			})
		},
	})
}

// roomWaitingTitle names what waits for a room member whose wakes are all
// that wait; anything else keeps the strip's own title.
func (a *Controller) roomWaitingTitle(tx locales.Messages, sessionID string, events []agentproto.PendingSystemEvent) string {
	for _, ev := range events {
		if ev.Kind != agentproto.TurnItemSourceRoomWake {
			return ""
		}
	}
	name := a.Host.RoomMemberName(sessionID)
	if name == "" {
		return ""
	}
	return tx.RoomWakesWaitingFmt(name, len(events))
}

// title is the strip's title and the hint beside it.
func (o PendingSystemEventsStripOpts) title() (title, hint string) {
	if o.Title != "" {
		return o.Title, ""
	}
	return o.Tx.SysNotifPendingDeckTitle(len(o.Events)), o.Tx.SysNotifPendingDeckHint()
}

// RenderPendingSystemEventsStrip renders pending system notifications separate from the
// user's editable message queue. They cannot be edited, but may join the running turn or be deleted.
func RenderPendingSystemEventsStrip(c *ui.Context, opts PendingSystemEventsStripOpts) {
	events := opts.Events
	if c == nil || opts.Theme == nil || len(events) == 0 {
		return
	}
	t, p, tones, surf := opts.Theme, opts.Palette, opts.Tones, opts.Surf
	title, hint := opts.title()
	keyBase := kit.FirstNonEmptyString(strings.TrimSpace(opts.KeyBase), "sys-events")
	st := *ui.Local(c.Root(), systemEventsStripStateKey(keyBase), func() *systemEventsStripUIState {
		return &systemEventsStripUIState{expanded: make(map[string]bool)}
	})
	if opts.KeyboardOpen && !st.prevKBOpen {
		st.mobileExpanded = false
	}
	st.prevKBOpen = opts.KeyboardOpen

	primary, _, _ := kit.PixelAccents(t.Dark, p)
	sectionBg := surf.SegmentTrackBg.Alpha(kit.MapBoolFloat(t.Dark, 0.45, 0.55))
	dotCol := tones.Tertiary
	if opts.Running {
		dotCol = primary
	}

	if opts.CanCollapseMobile && !st.mobileExpanded {
		renderCollapsedMobileSystemEventsBar(c, opts, st, sectionBg, dotCol, keyBase)
		return
	}

	listMaxH := float32(140)
	if opts.AvailableHeight > 0 {
		listMaxH = max(56, min(140, opts.AvailableHeight*0.22))
	}
	if opts.CompactMobile {
		if opts.KeyboardOpen {
			listMaxH = max(48, min(88, max(0, opts.AvailableHeight-90)*0.22))
		} else {
			listMaxH = max(64, min(116, opts.AvailableHeight*0.20))
		}
	}

	padY, padX := float32(7), float32(12)
	if opts.CompactMobile {
		padY, padX = 5, 10
	}

	ui.Column(c.Key("composer-sys-events-" + keyBase)).FillWidth().MinWidth(0).
		Background(sectionBg).Children(func() {
		ui.Column(c.Key("composer-sys-events-pad-"+keyBase)).FillWidth().MinWidth(0).
			Padding(padY, padX, padY, padX).Gap(4).Children(func() {
			ui.Row(c.Key("composer-sys-events-hdr-" + keyBase)).FillWidth().MinWidth(0).
				Gap(6).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelStateDot(c, 7, dotCol, dotCol.Mix(ui.Hex("#ffffff"), 0.28), false, opts.DisableMotion)
				ui.Text(c, title).
					FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Secondary).SingleLine().Shrink(0)
				ui.Box(c).Grow(1).MinWidth(4)
				ui.Text(c, hint).
					FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if opts.CanCollapseMobile {
					colBtn := ui.ButtonBase(c.Key("composer-sys-events-collapse-"+keyBase)).
						Size(34, 30).Radius(8).Center().Shrink(0).
						Background(surf.PopoverBg).Border(0.5, tones.CardBorder).
						Label(title)
					colBtn.KeepFocus()
					kit.ApplyTouchPressScale(c, colBtn, 0.93, opts.DisableMotion)
					colBtn.Children(func() {
						kit.RenderDisclosureChevron(c, 11, 0.85, -90, tones.Secondary)
					})
					colBtn.OnClick(func() {
						if opts.OnHapticSelection != nil {
							opts.OnHapticSelection()
						}
						st.mobileExpanded = false
					})
				}
			})

			ui.Scroll(c.Key("composer-sys-events-scroll-" + keyBase)).
				FillWidth().MinWidth(0).MaxHeight(listMaxH).Gap(4).Children(func() {
				for _, ev := range events {
					renderPendingSystemEventRow(c, opts, st, keyBase, ev)
				}
			})
		})
		ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
	})
}

func renderCollapsedMobileSystemEventsBar(
	c *ui.Context,
	opts PendingSystemEventsStripOpts,
	st *systemEventsStripUIState,
	sectionBg, dotCol ui.Color,
	keyBase string,
) {
	tx, p, tones := opts.Tx, opts.Palette, opts.Tones
	title, _ := opts.title()
	barH := float32(40)
	if opts.KeyboardOpen {
		barH = 36
	}
	first := opts.Events[0]
	preview, _, _ := companionui.SystemEventNotificationLabel(tx, &companionui.RenderItem{
		Source: first.Kind,
		Status: kit.FirstNonEmptyString(first.Status, agentproto.SubagentStatusCompleted),
		Text:   first.Title,
		Query:  first.SourceSessionID,
		Cwd:    first.Detail,
		Output: first.Body,
	})
	ui.Column(c.Key("composer-sys-events-" + keyBase)).FillWidth().MinWidth(0).
		Background(sectionBg).Children(func() {
		btn := ui.ButtonBase(c.Key("composer-sys-events-expand-"+keyBase)).
			FillWidth().MinWidth(0).Height(barH).Padding(0, 10).Gap(6).AlignItems(ui.Center).
			Label(title)
		btn.KeepFocus()
		kit.ApplyTouchPressScale(c, btn, 0.98, opts.DisableMotion)
		btn.Children(func() {
			kit.RenderPixelStateDot(c, 7, dotCol, dotCol.Mix(ui.Hex("#ffffff"), 0.28), false, opts.DisableMotion)
			ui.Text(c, title).
				FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0)
			if preview != "" {
				ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				if opts.RenderLabelMarkdown != nil {
					opts.RenderLabelMarkdown(c, preview, tones.Secondary).Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, cleanAgentLabel(preview)).
						FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				}
			} else {
				ui.Box(c).Grow(1)
			}
			kit.RenderDisclosureChevron(c, 11, 0.85, 90, tones.Secondary)
		})
		btn.OnClick(func() {
			if opts.OnHapticSelection != nil {
				opts.OnHapticSelection()
			}
			st.mobileExpanded = true
		})
		ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
	})
}

func renderPendingSystemEventRow(
	c *ui.Context,
	opts PendingSystemEventsStripOpts,
	st *systemEventsStripUIState,
	keyBase string,
	ev agentproto.PendingSystemEvent,
) {
	if ev.Kind == agentproto.TurnItemSourceRoomWake && opts.RenderRoomWake != nil {
		opts.RenderRoomWake(c, "pending-"+keyBase+"-"+ev.ID, ev)
		return
	}
	p, tones, tx := opts.Palette, opts.Tones, opts.Tx
	status := kit.FirstNonEmptyString(ev.Status, agentproto.SubagentStatusCompleted)
	label, badge, tooltip := companionui.SystemEventNotificationLabel(tx, &companionui.RenderItem{
		Source: ev.Kind,
		Status: status,
		Text:   ev.Title,
		Query:  ev.SourceSessionID,
		Cwd:    ev.Detail,
		Output: ev.Body,
	})
	bodyText := strings.TrimSpace(citation.PromptDisplayText(ev.Body))
	linkedSessionID := strings.TrimSpace(ev.SourceSessionID)
	canOpen := linkedSessionID != "" && opts.OnOpenSession != nil
	rowKey := keyBase + "-" + ev.ID
	expanded := bodyText != "" && st.expanded[ev.ID]

	card := ui.Column(c.Key("sys-ev-row-"+rowKey)).FillWidth().MinWidth(0).
		Radius(8).Padding(5, 8).Gap(5).
		Background(tones.CardBg.Alpha(0.62)).Border(0.5, tones.CardBorder)
	if tooltip != "" {
		card.Tooltip(agentproto.CleanSubagentResultPreview(tooltip, 0))
	}
	card.Children(func() {
		ui.Row(c.Key("sys-ev-hdr-" + rowKey)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(companionui.SubagentStatusTone(p, tones, status)).Shrink(0)
			if opts.RenderLabelMarkdown != nil {
				opts.RenderLabelMarkdown(c, label, tones.Secondary).Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, cleanAgentLabel(label)).FontSize(kit.FontLabel).TextColor(tones.Secondary).
					SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			}
			if badge != "" {
				ui.Box(c).Padding(1, 6).Radius(99).Background(p.Hover).Shrink(0).Children(func() {
					ui.Text(c, badge).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
				})
			}
			if ev.CanRemove && opts.OnRemove != nil {
				renderSystemEventRemoveButton(c, opts, rowKey, ev.ID)
			}
			if ev.CanSteer && opts.OnSteer != nil {
				renderSystemEventSteerButton(c, opts, rowKey, ev.ID)
			}
			if canOpen {
				openBtn := ui.ButtonBase(c.Key("sys-ev-open-"+rowKey)).Padding(2, 7).Radius(6).
					Background(p.Accent.Alpha(0.12)).Label(tx.SysNotifOpenSession()).Shrink(0)
				openBtn.KeepFocus()
				openBtn.Children(func() {
					ui.Text(c, tx.SysNotifOpenSession()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
				})
				target := linkedSessionID
				onOpen := opts.OnOpenSession
				openBtn.OnClick(func() {
					onOpen(target)
					c.Services().Invalidate()
				})
			}
			if bodyText != "" {
				toggleLabel := tx.SysNotifShowDetails()
				if expanded {
					toggleLabel = tx.SysNotifHideDetails()
				}
				detBtn := ui.ButtonBase(c.Key("sys-ev-det-"+rowKey)).Padding(2, 6).Radius(6).
					Background(p.Hover).Label(toggleLabel).Shrink(0)
				detBtn.KeepFocus()
				detBtn.Children(func() {
					ui.Text(c, toggleLabel).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine()
				})
				id := ev.ID
				detBtn.OnClick(func() {
					if st.expanded == nil {
						st.expanded = make(map[string]bool)
					}
					st.expanded[id] = !st.expanded[id]
					c.Services().Invalidate()
				})
			}
		})
		if expanded {
			ui.Scroll(c.Key("sys-ev-body-scroll-" + rowKey)).FillWidth().MinWidth(0).MaxHeight(120).Children(func() {
				ui.Box(c.Key("sys-ev-body-"+rowKey)).FillWidth().MinWidth(0).Padding(6, 8).Radius(6).
					Background(p.Canvas.Alpha(0.65)).Border(0.5, tones.CardBorder).Children(func() {
					if opts.RenderMarkdown != nil {
						opts.RenderMarkdown(c, bodyText, tones.Secondary)
					} else {
						ui.Text(c, bodyText).FontSize(kit.FontCaption).TextColor(tones.Secondary).FillWidth().MinWidth(0)
					}
				})
			})
		}
	})
}

// renderSystemEventRemoveButton is the action that deletes a notice unread.
func renderSystemEventRemoveButton(c *ui.Context, opts PendingSystemEventsStripOpts, rowKey, eventID string) {
	p, tones, tx := opts.Palette, opts.Tones, opts.Tx
	busy := opts.Busy[eventID]
	btn := ui.ButtonBase(c.Key("sys-ev-remove-"+rowKey)).Padding(2, 7).Radius(6).Shrink(0).
		Label(tx.SysNotifDelete()).Tooltip(tx.SysNotifDeleteTooltip()).Disabled(busy)
	btn.KeepFocus()
	bg, fg := p.Hover, tones.Secondary
	switch {
	case busy:
		fg = tones.Tertiary
	case btn.Pressed() || kit.TouchHover(c, btn):
		bg, fg = p.DangerContainer, p.DangerOnContainer
	}
	btn.Background(bg)
	kit.ApplyHoverColorTransition(c, btn)
	btn.Children(func() {
		ui.Text(c, tx.SysNotifDelete()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
	btn.OnClick(func() {
		if !busy {
			opts.OnRemove(eventID)
		}
	})
}

// renderSystemEventSteerButton is the action that has a notice read now, named
// as for a message of the user's own queue.
func renderSystemEventSteerButton(c *ui.Context, opts PendingSystemEventsStripOpts, rowKey, eventID string) {
	p, tones, tx := opts.Palette, opts.Tones, opts.Tx
	label, tooltip := tx.AgentSteerButton(), tx.AgentSteerTooltip()
	if !opts.Running {
		label, tooltip = tx.AgentQueueSendNowButton(), tx.AgentQueueSendNowTooltip()
	}
	busy := opts.Busy[eventID]
	btn := ui.ButtonBase(c.Key("sys-ev-steer-"+rowKey)).Padding(2, 7).Radius(6).Shrink(0).
		Label(label).Tooltip(tooltip).Disabled(busy)
	btn.KeepFocus()
	fg := tones.Secondary
	switch {
	case busy:
		btn.Background(p.Hover)
		fg = tones.Tertiary
	case btn.Pressed() || kit.TouchHover(c, btn):
		btn.Background(p.Accent)
		fg = p.AccentOnSolid
	default:
		btn.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, btn)
	btn.Children(func() {
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
	btn.OnClick(func() {
		if !busy {
			opts.OnSteer(eventID)
		}
	})
}
