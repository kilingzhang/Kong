package chat

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/labelmotion"
	companionui "kong/internal/ui/chat/companion"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

func agentIsMarkdownTableSeparatorLine(line string) bool {
	if !strings.Contains(line, "|") {
		return false
	}
	inner := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(line), "|"), "|")
	cells := strings.Split(inner, "|")
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		s := strings.TrimSpace(cell)
		if s == "" {
			return false
		}
		dashes := 0
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '-':
				dashes++
			case ':':
			default:
				return false
			}
		}
		if dashes == 0 {
			return false
		}
	}
	return true
}

func agentIsMarkdownListLine(line string) bool {
	if len(line) >= 2 && (line[0] == '-' || line[0] == '*' || line[0] == '+') && (line[1] == ' ' || line[1] == '\t') {
		return strings.TrimSpace(line[2:]) != ""
	}
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	if digits >= 1 && digits <= 9 && digits+1 < len(line) && (line[digits] == '.' || line[digits] == ')') && (line[digits+1] == ' ' || line[digits+1] == '\t') {
		return strings.TrimSpace(line[digits+2:]) != ""
	}
	return false
}

// codexIsRichCommentary classifies whether an intermediate commentary update is
// a standalone structured report (Markdown table, headed section, multi-item or
// multi-paragraph report, or long prose) that should remain visible inline even
// after newer short progress notes arrive in Minimal Streaming Mode.
func AgentIsRichCommentary(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	charLen := utf8.RuneCountInString(trimmed)
	weightedLen := 0
	for _, r := range trimmed {
		if r >= 0x2E80 {
			weightedLen += 2
		} else {
			weightedLen++
		}
	}
	if charLen >= 900 || weightedLen >= 900 {
		return true
	}
	lines := strings.Split(trimmed, "\n")
	inFence := false
	hasFence := false
	hasHeading := false
	hasPipeRow := false
	hasTableSep := false
	listItems := 0
	paragraphs := 0
	inParagraph := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			hasFence = true
			if !inParagraph {
				paragraphs++
				inParagraph = true
			}
			continue
		}
		if inFence {
			continue
		}
		if line == "" {
			inParagraph = false
			continue
		}
		if !inParagraph {
			paragraphs++
			inParagraph = true
		}
		if agentIsMarkdownHeadingLine(line) {
			hasHeading = true
		}
		if strings.Count(line, "|") >= 2 {
			if agentIsMarkdownTableSeparatorLine(line) {
				hasTableSep = true
			} else {
				hasPipeRow = true
			}
		}
		if agentIsMarkdownListLine(line) {
			listItems++
		}
	}
	if hasPipeRow && hasTableSep {
		return true
	}
	if hasHeading && (charLen >= 300 || weightedLen >= 300) {
		return true
	}
	if charLen >= 450 || weightedLen >= 450 {
		if hasFence || listItems >= 3 || paragraphs >= 2 {
			return true
		}
	}
	return false
}

func agentMinimalTurnElapsedMs(c *ui.Context, args agentMinimalTraceArgs) int64 {
	gs, sv, sessTurnStartMs, traceKey, seg, sum, tick :=
		args.gs, args.Sv, args.sessTurnStart, args.TraceKey, args.Seg, args.Sum, args.tick
	if gs.activeItemID != traceKey || gs.started.IsZero() {
		start := c.Now()
		foundStart := false
		if seg.UserItem != nil && seg.UserItem.SentAtMs > 0 {
			start = time.UnixMilli(seg.UserItem.SentAtMs)
			foundStart = true
		}
		// Work after a steer or an answer counts from that point, as it will
		// once it settles (agentSettledTraceMs).
		if restart := agentTurnRestartBeforeMs(sv, seg.TurnID, c.Now().UnixMilli()); !foundStart && restart > 0 {
			start = time.UnixMilli(restart)
			foundStart = true
		}
		if !foundStart && sv != nil && seg.TurnID != "" && sv.Disclosures.TurnStartedAtMs != nil {
			if ts := sv.Disclosures.TurnStartedAtMs[seg.TurnID]; ts > 0 {
				start = time.UnixMilli(ts)
				foundStart = true
			}
		}
		if !foundStart {
			for _, it := range seg.TraceItems {
				if it == nil {
					continue
				}
				ts := it.StartedAtMs
				if ts <= 0 {
					ts = it.SentAtMs
				}
				if ts > 0 {
					start = time.UnixMilli(ts)
					foundStart = true
					break
				}
			}
		}
		if !foundStart && sessTurnStartMs > 0 {
			start = time.UnixMilli(sessTurnStartMs)
		}
		gs.activeItemID = traceKey
		gs.started = start
	}
	elapsedMs := c.Now().Sub(gs.started).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	if sum.TraceDurMs > elapsedMs {
		elapsedMs = sum.TraceDurMs
	}
	if tick && !c.WindowHidden() {
		now := c.Now()
		if gs.nextTick.IsZero() || !now.Before(gs.nextTick) {
			gs.nextTick = now.Add(time.Second)
			c.After(time.Second)
		}
	}
	return elapsedMs
}

func (a *Controller) renderAgentQuietThoughtMarkdown(
	c *ui.Context, tc AgentTimelineTraceCtx, mdOpts *markdown.Options, streaming bool, citationItems []*AgentRenderItem,
) ui.Element {
	opts := toolcards.CloneMarkdownOptions(mdOpts)
	if opts == nil {
		return ui.Element{}
	}
	if opts.Theme != nil {
		quiet := *opts.Theme
		quiet.FontSize = a.Host.ScaledDocFont(kit.FontLabel)
		quiet.LineHeight = 1.52
		quiet.CodeSize = 0.88
		if tc.T.Dark {
			quiet.Text = tc.P.Text.Alpha(0.58)
			quiet.Strong = tc.P.Text.Alpha(0.76)
			quiet.Code = tc.P.Text.Alpha(0.68)
		} else {
			quiet.Text = tc.P.Text.Alpha(0.54)
			quiet.Strong = tc.P.Text.Alpha(0.72)
			quiet.Code = tc.P.Text.Alpha(0.64)
		}
		quiet.CodeBackground = ui.Color{R: 1}
		quiet.BlockSpacing = 0.42
		quiet.ItemSpacing = 0.2
		quiet.ListIndent = 0.95
		opts.Theme = &quiet
	}
	if streaming {
		opts.Reveal = a.streamReveal(c, tc.Pv)
	}
	type thoughtPart struct {
		item *AgentRenderItem
		body string
	}
	parts := make([]thoughtPart, 0, len(citationItems))
	for _, it := range citationItems {
		if it == nil || it.ID == "" {
			continue
		}
		if body := agentThoughtItemBody(it); body != "" {
			parts = append(parts, thoughtPart{item: it, body: body})
		}
	}
	if len(parts) == 0 {
		return ui.Element{}
	}
	render := func(part thoughtPart) ui.Element {
		md := a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
			T: tc.T, Pv: tc.Pv, BlockID: tc.BlockID, ProjectRoot: tc.ProjectRoot, Tx: tc.Tx,
			Source: part.body, Style: AgentMarkdownChatStyle, MarkdownOpts: opts, Streaming: streaming,
		})
		if streaming {
			if tc.Pv != nil && !NoteChatStreamReveal(tc.Pv, md) {
				tc.Pv.Creating.streamingActive = true
			}
		} else {
			NoteChatStreamReveal(tc.Pv, md)
		}
		a.registerAgentCitationRoot(c, tc.P, tc.Pv, part.item.ID, md, md)
		return md
	}
	if len(parts) == 1 {
		return render(parts[0])
	}
	// Each thought item owns its own Markdown root. A shared root cannot tell
	// selection which item authored the text, and a citation link in one item
	// would otherwise resolve to its own visible label first.
	column := ui.Column(c.Key("quiet-thought-" + agentchat.ItemKey(parts[0].item))).FillWidth().MinWidth(0)
	if opts.Theme != nil {
		column.Gap(max(float32(2), opts.Theme.BlockSpacing*opts.Theme.FontSize))
	}
	column.Children(func() {
		for _, part := range parts {
			render(part)
		}
	})
	return column
}

func (a *Controller) renderAgentFocusedLiveThought(
	c *ui.Context, tc AgentTimelineTraceCtx, mdOpts *markdown.Options, lt agentLiveThoughtSpan,
) bool {
	stateKey := tc.TraceKey + ":think:" + lt.key
	gs := tc.Sv.TimelineGroupState(stateKey)
	gs.trackThoughtItems(lt.items)
	agentExpandThoughtForCitation(tc.Sv, tc.Pv, gs, lt.items)
	if gs.Override < 0 {
		return false
	}
	body := agentThoughtGroupBody(lt.items)
	truncItem := agentAnyItemDetailTruncated(lt.items)
	if body == "" && truncItem == nil {
		return false
	}
	sessID := ""
	if blk := a.Host.EnsureLayout().Blocks[tc.BlockID]; blk != nil {
		sessID = blk.SessionID
	}
	if truncItem != nil && sessID != "" {
		for _, it := range lt.items {
			if it != nil && it.DetailMeta.DetailTruncated && !it.DetailMeta.DetailLoading && !it.DetailMeta.DetailError {
				a.agentPullItemDetailDeferred(sessID, it.TurnID, it.ID)
			}
		}
	}
	expandedFull := gs.Override > 0
	maxH := agentLiveThoughtCompactMaxHeight
	if expandedFull {
		maxH = agentThoughtExpandedMaxHeight
	}
	view := tc.Sv.TimelineGroupState(tc.Pv.boxScrollKey(stateKey))
	if view.Scroll == nil {
		view.Scroll = &ui.ScrollState{}
	}
	follow := lt.running
	settleSnap := !follow && (view.followPhase == 0 || view.followPhase == 1)
	if follow {
		if view.followPhase != 1 {
			view.followPhase = 1
			view.PinnedBottom = view.Scroll.MaxY <= 1 || view.Scroll.MaxY-view.Scroll.Y <= 1
		}
		if !view.Scroll.Scrolling() && view.Scroll.MaxY > 0 {
			distFromBottom := view.Scroll.MaxY - view.Scroll.Y
			if view.PinnedBottom && distFromBottom > 1 {
				view.PinnedBottom = false
			} else if !view.PinnedBottom && distFromBottom <= 1 {
				view.PinnedBottom = true
			}
		}
		if view.PinnedBottom && !view.Scroll.Scrolling() {
			view.Scroll.Y = view.Scroll.MaxY
		}
	} else {
		if view.followPhase == 0 {
			view.PinnedBottom = true
		}
		view.followPhase = 2
		if settleSnap && view.PinnedBottom && !view.Scroll.Scrolling() {
			view.Scroll.Y = view.Scroll.MaxY
		}
	}

	disableMotion := a.Host.AgentMotionDisabled(c)
	box := ui.Column(c.Key("live-thought-"+stateKey)).FillWidth().MinWidth(0).Padding(0, 0, 0, 24)
	hovered := box.Hovered()
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		if r.H <= 10 {
			return
		}
		_, secondary, tertiary := kit.PixelAccents(tc.T.Dark, tc.P)
		topA, midA, botA := float32(0.42), float32(0.24), float32(0.06)
		if tc.T.Dark {
			topA, midA, botA = 0.52, 0.30, 0.08
		}
		if hovered {
			if tc.T.Dark {
				topA, midA, botA = 0.74, 0.46, 0.18
			} else {
				topA, midA, botA = 0.64, 0.40, 0.16
			}
		}
		railY := r.Y + 4
		railH := r.H - 8
		pt.FillGradient(ui.Rect{X: r.X + 9.5, Y: railY, W: 1.0, H: railH}, ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{Color: secondary.Alpha(topA), At: 0},
				{Color: tertiary.Alpha(midA), At: 0.55},
				{Color: tertiary.Alpha(botA), At: 1},
			},
		}, 0)
		if lt.running && !disableMotion && !c.Instant() && !c.WindowHidden() && railH >= 10 {
			rem := pt.Now().UnixMilli() % 2200
			if rem < 0 {
				rem += 2200
			}
			phase := float32(rem) / 2200.0
			env := float32(math.Sin(float64(phase) * math.Pi))
			pulseY := railY + phase*max(0, railH-6)
			pt.Fill(ui.Rect{X: r.X + 9.5, Y: pulseY, W: 1.0, H: 6}, tertiary.Alpha(0.75*env), 0)
			kit.DrawHD2DGlow(pt, r.X+10, pulseY+3, 4.5, tertiary, 0.22*env)
			pt.After(33 * time.Millisecond)
		}
	})
	box.Children(func() {
		showBar := hovered || view.Scroll.Scrolling()
		ui.Box(c).FillWidth().MinWidth(0).Children(func() {
			sc := ui.Scroll(c.Key("timeline-scroll-"+stateKey)).FillWidth().MinWidth(0).
				MaxHeight(maxH).TrackScroll(view.Scroll).
				Bind(&view.ScrollRef).
				ScrollbarAxes(false, showBar).ScrollbarStyle(kit.AgentReqScrollbarStyle(tc.Tones))
			sc.Draw(func(_ *ui.Painter, _ ui.Rect) {
				if (follow || settleSnap) && view.PinnedBottom && !view.Scroll.Scrolling() && view.Scroll.MaxY > view.Scroll.Y+0.5 {
					view.Scroll.Y = view.Scroll.MaxY
					c.Invalidate()
				}
			})
			sc.Children(func() {
				ui.Column(c).FillWidth().MinWidth(0).Padding(1, 0, 1, 0).Gap(2).Children(func() {
					a.renderAgentQuietThoughtMarkdown(c, tc, mdOpts, lt.running, lt.items)
					if truncItem != nil {
						a.RenderAgentItemPullStatus(c, AgentItemPullStatusArgs{
							T: tc.T, P: tc.P, Tones: tc.Tones, Tx: tc.Tx,
							SessionID: sessID, Sv: tc.Sv, Item: truncItem, Key: "thought-pull-" + stateKey,
						})
					}
				})
			})
			showEdgeFade := a.Host == nil || !(a.Host.Material() == 0 && a.Host.IsDesktopPlatform())
			if showEdgeFade {
				fadeA := float32(0.70)
				if tc.P.Canvas.A == 255 {
					fadeA = 0.92
				}
				if view.Scroll.Y > 1 {
					ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(10).
						IgnoreInput(true).AccessHidden(true).
						Draw(func(pt *ui.Painter, r ui.Rect) {
							pt.FillGradient(r, ui.LinearGradient{
								Angle: 180,
								Stops: []ui.GradientStop{
									{Color: tc.P.Canvas.Alpha(fadeA), At: 0},
									{Color: tc.P.Canvas.Alpha(0), At: 1},
								},
							}, 0)
						})
				}
				if view.Scroll.MaxY-view.Scroll.Y > 1 {
					ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(10).
						IgnoreInput(true).AccessHidden(true).
						Draw(func(pt *ui.Painter, r ui.Rect) {
							pt.FillGradient(r, ui.LinearGradient{
								Angle: 180,
								Stops: []ui.GradientStop{
									{Color: tc.P.Canvas.Alpha(0), At: 0},
									{Color: tc.P.Canvas.Alpha(fadeA), At: 1},
								},
							}, 0)
						})
				}
			}
		})
	})
	return true
}

type focusedTraceData struct {
	leadingScheduler  []AgentTimelineGroup
	foldedText        []AgentTimelineGroup
	inlineText        []AgentTimelineGroup
	trailingScheduler []AgentTimelineGroup
	chronological     []*AgentRenderItem
	activeSubagents   []*AgentRenderItem
	bgRunning         []*AgentRenderItem
	deliverables      []*AgentRenderItem
	activeTool        *AgentRenderItem
	workStats         agentWorkGroupStats
	activeSubKeys     map[string]bool
	totalSubagents    int
	settledSubagents  int
}

func (a *Controller) collectFocusedTraceData(groups []AgentTimelineGroup) focusedTraceData {
	var d focusedTraceData
	d.activeSubKeys = make(map[string]bool)
	lastTextIdx := -1
	for i, g := range groups {
		if g.Kind == AgentTimelineText && len(g.Items) > 0 && strings.TrimSpace(g.Items[0].Text) != "" {
			lastTextIdx = i
		}
	}
	var timelineGroups []AgentTimelineGroup
	seenNonScheduler := false
	for i, g := range groups {
		switch g.Kind {
		case AgentTimelineSchedulerEvent, agentTimelineAnsweredInput:
			if !seenNonScheduler {
				d.leadingScheduler = append(d.leadingScheduler, g)
			} else {
				d.trailingScheduler = append(d.trailingScheduler, g)
			}
		case agentTimelineSubagents:
			seenNonScheduler = true
			timelineGroups = append(timelineGroups, g)
		case AgentTimelineText:
			if len(g.Items) == 0 || strings.TrimSpace(g.Items[0].Text) == "" {
				continue
			}
			seenNonScheduler = true
			if i == lastTextIdx || AgentIsRichCommentary(g.Items[0].Text) {
				d.inlineText = append(d.inlineText, g)
			} else {
				d.foldedText = append(d.foldedText, g)
			}
		default:
			if g.Kind == AgentTimelineTools && len(g.Items) == 1 && g.Items[0] != nil && g.Items[0].Kind == "plan" {
				seenNonScheduler = true
				d.inlineText = append(d.inlineText, g)
				continue
			}
			seenNonScheduler = true
			timelineGroups = append(timelineGroups, g)
		}
	}
	var nonSub []*AgentRenderItem
	for _, g := range timelineGroups {
		for _, it := range g.Items {
			if it == nil {
				continue
			}
			d.chronological = append(d.chronological, it)
			if it.Kind == "subagent" {
				d.totalSubagents++
				isActive := !it.Completed || agentproto.IsSubagentActiveStatus(it.Status)
				if a.Host != nil && a.Host.Companion() != nil {
					compIt := ToCompanionRenderItem(it)
					meta, sess := a.Host.Companion().SubagentMetaForItem(compIt)
					isActive = agentproto.IsSubagentActiveStatus(companionui.SubagentEffectiveStatus(compIt, meta, sess))
				}
				if isActive {
					d.activeSubagents = append(d.activeSubagents, it)
					if k := agentchat.ItemKey(it); k != "" {
						d.activeSubKeys[k] = true
					}
				} else {
					d.settledSubagents++
				}
				continue
			}
			nonSub = append(nonSub, it)
		}
	}
	d.activeTool = agentLatestActiveWorkItem(nonSub)
	d.workStats = inspectAgentWorkGroup(nonSub)
	d.bgRunning = agentBackgroundRunningItems(nonSub)
	d.deliverables = agentGroupCollapsedDeliverableItems(nonSub)
	return d
}

func (a *Controller) recordFocusedTraceElapsedMs(c *ui.Context, args agentMinimalTraceArgs, d focusedTraceData) int64 {
	sv, blockID, traceKey, seg := args.Sv, args.BlockID, args.TraceKey, args.Seg
	var sessTurnStartMs int64
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.HasActiveWork() && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			sessTurnStartMs = *sess.TurnStartedAt
		}
	}
	elapsedArgs := args
	elapsedArgs.gs = sv.TimelineGroupState(traceKey + ":turn-clock")
	elapsedArgs.sessTurnStart = sessTurnStartMs
	elapsedArgs.tick = len(d.foldedText) > 0 || d.activeTool != nil || d.workStats.activeCompaction != nil || args.liveThought.running || len(d.activeSubagents) > 0
	elapsedMs := agentMinimalTurnElapsedMs(c, elapsedArgs)
	if elapsedMs > 0 {
		if sv.Disclosures.TraceLiveElapsedMs == nil {
			sv.Disclosures.TraceLiveElapsedMs = make(map[string]int64)
		}
		if elapsedMs > sv.Disclosures.TraceLiveElapsedMs[traceKey] {
			sv.Disclosures.TraceLiveElapsedMs[traceKey] = elapsedMs
		}
		// Only work timed from the turn's start says how long the turn has run.
		if seg.TurnID != "" && agentTurnRestartBeforeMs(sv, seg.TurnID, c.Now().UnixMilli()) == 0 {
			turnKey := "turn:" + seg.TurnID
			if elapsedMs > sv.Disclosures.TraceLiveElapsedMs[turnKey] {
				sv.Disclosures.TraceLiveElapsedMs[turnKey] = elapsedMs
			}
		}
	}
	return elapsedMs
}

func (a *Controller) renderFocusedTraceHistoryDrawer(
	c *ui.Context, args agentMinimalTraceArgs, mdOpts *markdown.Options,
	ephemeralKey string, ephExpanded bool, ephProg float32, historyItems []*AgentRenderItem,
) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey :=
		args.T, args.P, args.Tones, args.Tx, args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.TraceKey
	primary, _, _ := kit.PixelAccents(t.Dark, p)
	clip := ui.Column(c.Key("timeline-clip-" + ephemeralKey)).FillWidth().MinWidth(0).Shrink(0)
	var inner ui.Element
	clip.Children(func() {
		inner = ui.Column(c.Key("timeline-body-"+ephemeralKey)).FillWidth().MinWidth(0).Shrink(0).
			Padding(2, 0, 6, 24).Gap(2)
		inner.Draw(func(pt *ui.Painter, r ui.Rect) {
			if r.H > 6 {
				pt.FillGradient(ui.Rect{X: r.X + 9.5, Y: r.Y + 3, W: 1.0, H: r.H - 3}, ui.LinearGradient{
					Angle: 180,
					Stops: []ui.GradientStop{
						{Color: primary.Alpha(0.34), At: 0},
						{Color: tones.Rail.Alpha(0.70), At: 0.92},
						{Color: tones.Rail.Alpha(0.15), At: 1},
					},
				}, 0)
			}
		})
		inner.Translate(0, (1-ephProg)*-4)
		inner.Opacity(max(0, min(1, ephProg)))
		inner.Children(func() {
			tcHist := AgentTimelineTraceCtx{
				T: t, P: p, Tones: tones, Tx: tx, Pv: pv,
				BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, TraceKey: traceKey,
				previewedThoughtKey: args.previewedThoughtKey,
				CompactSubagents:    true,
			}
			a.renderTraceEarlierSteps(c, tcHist, a.agentBlockSessionID(blockID), args.Seg)
			a.renderAgentWorkItemsChronological(c, tcHist, mdOpts, historyItems, false, 0)
		})
	})
	if ephProg < 0.999 {
		clip.ClipY().Height(max(0, ephProg) * inner.LayoutBounds().H).IgnoreInput(!ephExpanded)
	}
}

type focusedTraceMainRowOpts struct {
	args         agentMinimalTraceArgs
	d            focusedTraceData
	ephemeralKey string
	ephGs        *AgentTimelineGroupState
	ephExpanded  bool
	ephProg      float32
	canExpand    bool
	elapsedMs    int64
}

func (a *Controller) renderFocusedTraceMainRow(c *ui.Context, o focusedTraceMainRowOpts) {
	args, d, ephemeralKey, ephGs, ephExpanded, ephProg, canExpand, elapsedMs :=
		o.args, o.d, o.ephemeralKey, o.ephGs, o.ephExpanded, o.ephProg, o.canExpand, o.elapsedMs
	t, p, tx, pv, blockID, sv, projectRoot :=
		args.T, args.P, args.Tx, args.Pv, args.BlockID, args.Sv, args.ProjectRoot
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(kit.FontReading)
	totalStepCount := d.workStats.toolCount + d.totalSubagents

	focusLabel := tx.AgentWorkingLive()
	displayElapsedMs := elapsedMs
	switch {
	case d.activeTool != nil:
		if current := AgentToolStepLabel(tx, projectRoot, d.activeTool); strings.TrimSpace(current) != "" {
			focusLabel = current
		}
	case d.workStats.activeCompaction != nil:
		focusLabel = formatAgentCompactionNoticeText(tx, d.workStats.activeCompaction)
	case args.liveThought.running:
		focusLabel = tx.AgentThinkingNow()
		if totalStepCount == 0 {
			displayElapsedMs = AgentLiveThinkingRawElapsedMs(c, ephGs, args.liveThought.activeID, args.liveThought.items)
		}
	}

	stepChipText := ""
	switch {
	case totalStepCount >= 2 || (totalStepCount >= 1 && (d.settledSubagents > 0 || d.workStats.compactionCount > 0)):
		stepChipText = tx.AgentTraceExecutedSteps(totalStepCount)
	case d.workStats.compactionCount > 0:
		stepChipText = tx.AgentTraceCompactions(d.workStats.compactionCount)
	}
	accessLabel := focusLabel
	if stepChipText != "" {
		accessLabel += " · " + stepChipText
	}

	primary, _, _ := kit.PixelAccents(t.Dark, p)
	sessionID := a.agentBlockSessionID(blockID)
	ui.Row(c.Key("timeline-row-wrap-" + ephemeralKey)).FillWidth().MinWidth(0).Children(func() {
		ephRow := ui.ButtonBase(c.Key("timeline-row-"+ephemeralKey)).Grow(1).MinWidth(0).
			MinHeight(kit.TraceRowSize(c, 26)).
			Padding(2, 6, 2, 4).Margin(0, -6, 0, -4).Radius(7).Gap(4).
			AlignItems(ui.Center).Justify(ui.Start).Label(accessLabel)
		TrackAgentDisclosureAnchor(pv, "timeline-row:"+ephemeralKey, ephRow)
		if canExpand {
			if ephRow.Pressed() {
				ephRow.Background(p.Pressed)
			} else if kit.TouchHover(c, ephRow) {
				ephRow.Background(p.Hover)
			}
			kit.ApplyHoverColorTransition(c, ephRow)
			kit.ApplyTouchPressScale(c, ephRow, 0.99, disableMotion)
		}
		ephRow.Children(func() {
			activeRow := canExpand && (kit.TouchHover(c, ephRow) || ephRow.Pressed())
			focusCol := p.Text.Alpha(0.88)
			if t.Dark {
				focusCol = p.Text.Alpha(0.90)
			}
			if activeRow {
				focusCol = p.Text
			}
			metaCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
			renderAgentTimelineGutterLoader(c, sessionID, traceFont, t.Dark, p, disableMotion)
			shimmerStyle := kit.AgentShimmerStyle(t.Dark, p, focusCol, true, disableMotion)
			shimmerStyle.Weight = 500
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
				labelmotion.RenderMorphLabel(c, "work-label-"+ephemeralKey, focusLabel, traceFont, focusCol, shimmerStyle).Shrink(1)
			})
			ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
				if displayElapsedMs >= 1000 {
					ui.Text(c, FormatAgentWorkDuration(displayElapsedMs)).FontSize(a.Host.ScaledDocFont(kit.FontLabel)).
						TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if canExpand {
					if stepChipText != "" {
						chipBg := p.Text.Alpha(0.045)
						chipBorder := p.Text.Alpha(0.08)
						chipFg := p.Text.Alpha(0.56)
						if t.Dark {
							chipBg = p.Text.Alpha(0.065)
							chipBorder = p.Text.Alpha(0.10)
							chipFg = p.Text.Alpha(0.58)
						}
						if activeRow || ephExpanded {
							if t.Dark {
								chipBg = primary.Alpha(0.15)
								chipBorder = primary.Alpha(0.38)
							} else {
								chipBg = primary.Alpha(0.10)
								chipBorder = primary.Alpha(0.30)
							}
							chipFg = p.Text.Alpha(0.88)
						}
						chipEl := ui.Row(c).Padding(2, 6, 2, 8).Radius(99).Gap(2).AlignItems(ui.Center).
							Background(chipBg).Border(0.5, chipBorder).Shrink(0)
						if activeRow || ephExpanded {
							kit.ApplyHD2DCrystalRim(chipEl, t.Dark, false, p, 0, 0.35)
						}
						chipEl.Children(func() {
							ui.Text(c, stepChipText).FontSize(a.Host.ScaledDocFont(kit.FontLabel)).FontWeight(kit.WeightMedium).
								TextColor(chipFg).FontFeatures("tnum").SingleLine()
							kit.RenderAgentTraceCompactChevron(c, ephProg*90, chipFg)
						})
					} else {
						kit.RenderAgentTraceCompactChevron(c, ephProg*90, metaCol)
					}
				}
			})
		})
		if canExpand {
			ephRow.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				next := !ephExpanded
				if pv != nil && pv.Scroll.MaxY > 2 {
					pv.Creating.PinnedBottom = false
				}
				if next {
					ephGs.Override = 1
					sv.Disclosures.DisclosureExpandSeq++
					// History opens below this row, so bring the row toward the top
					// while the drawer grows instead of leaving it at the pane bottom.
					// A row already above the reveal inset keeps its position.
					vp := ui.Rect{}
					if pv != nil {
						vp = pv.MdLayout.ChatViewportBounds
					}
					b := ephRow.Bounds()
					if b.H <= 0 {
						b = ephRow.LayoutBounds()
					}
					if b.H > 0 {
						targetY := b.Y
						if vp.H > 0 {
							inset := max(float32(24), min(float32(120), vp.H*0.3))
							targetY = min(b.Y, vp.Y+inset)
						}
						armAgentDisclosureLiftAtY(pv, "timeline-row:"+ephemeralKey, targetY, disableMotion)
					}
				} else {
					ephGs.Override = -1
					ArmAgentDisclosureAnchor(pv, "timeline-row:"+ephemeralKey, ephRow, disableMotion)
					if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
						pv.ScrollAnchor.HoldScrollFrames = 2
					}
				}
			})
		}
	})
}

func (a *Controller) renderFocusedTraceActiveCompanions(
	c *ui.Context, tcLive AgentTimelineTraceCtx, mdOpts *markdown.Options,
	ephemeralKey string, showBgAndDeliv bool, d focusedTraceData,
) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey :=
		tcLive.T, tcLive.P, tcLive.Tones, tcLive.Tx, tcLive.Pv, tcLive.BlockID, tcLive.Sv, tcLive.ProjectRoot, tcLive.TraceKey
	if len(d.activeSubagents) == 1 || len(d.activeSubagents) == 2 {
		for _, sub := range d.activeSubagents {
			a.Host.Companion().RenderSubagentRow(c, companionui.SubagentRowArgs{
				Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
				BlockID: blockID, Item: ToCompanionRenderItem(sub),
				TwoColumn: true, GutterMode: 1, HoverStop: true, ShowRoleTag: true,
				MetaInline: len(d.activeSubagents) == 1,
			})
		}
	} else if len(d.activeSubagents) >= 3 {
		a.Host.Companion().RenderSubagentGroup(c, companionui.SubagentGroupArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
			BlockID: blockID, SessionView: sv, TraceKey: traceKey,
			GroupKey: "active", Items: ToCompanionRenderItems(d.activeSubagents),
			TwoColumn: true, GutterMode: 1, HoverStop: true, ShowRoleTag: true, RunningSummaryOnly: true,
		})
	}
	if showBgAndDeliv && (len(d.bgRunning) > 0 || len(d.deliverables) > 0) {
		a.renderAgentBackgroundRunningSection(c, tcLive, mdOpts, d.bgRunning, ephemeralKey+":bg", true)
		for _, it := range d.deliverables {
			a.RenderAgentTraceToolStep(c, AgentTraceToolStepArgs{
				T: t, P: p, Tones: tones, Tx: tx, traceMdOpts: mdOpts,
				Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: projectRoot,
				Item: it, showStepTimer: true,
			})
		}
	}
}

func (a *Controller) renderAgentFocusedRunningTrace(c *ui.Context, args agentMinimalTraceArgs) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey :=
		args.T, args.P, args.Tones, args.Tx, args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.TraceKey
	mdOpts := a.AgentTraceMarkdownOptions(c, AgentMarkdownOptsArgs{T: t, P: p, Tones: tones, Pv: pv, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx})

	d := a.collectFocusedTraceData(args.Groups)
	tcLive := AgentTimelineTraceCtx{
		T: t, P: p, Tones: tones, Tx: tx, Pv: pv,
		BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, TraceKey: traceKey,
		AutoOpenThoughtKey: args.liveThought.key,
	}
	for _, sg := range d.leadingScheduler {
		a.RenderAgentTimelineGroup(c, tcLive, sg, false, false, 0)
	}
	elapsedMs := a.recordFocusedTraceElapsedMs(c, args, d)
	if len(d.foldedText) > 0 {
		a.renderAgentFocusedUpdatesGroup(c, args, d.foldedText)
	}
	for _, ig := range d.inlineText {
		a.RenderAgentTimelineGroup(c, tcLive, ig, false, false, 0)
	}
	for _, sg := range d.trailingScheduler {
		a.RenderAgentTimelineGroup(c, tcLive, sg, false, false, 0)
	}

	// The live thought is rendered only while its group is not user-collapsed.
	// Open it before that visibility check so a citation jump can still reveal
	// its quote in a thought the user had collapsed.
	if len(args.liveThought.items) > 0 {
		thGs := sv.TimelineGroupState(traceKey + ":think:" + args.liveThought.key)
		agentExpandThoughtForCitation(sv, pv, thGs, args.liveThought.items)
	}
	showLiveThought := len(args.liveThought.items) > 0 &&
		(agentThoughtGroupBody(args.liveThought.items) != "" || agentAnyItemDetailTruncated(args.liveThought.items) != nil)
	previewedThoughtItemKeys := make(map[string]bool)
	if showLiveThought {
		thGs := sv.TimelineGroupState(traceKey + ":think:" + args.liveThought.key)
		if thGs.Override >= 0 {
			args.previewedThoughtKey = args.liveThought.key
			for _, thIt := range args.liveThought.items {
				if thIt != nil {
					previewedThoughtItemKeys[agentchat.ItemKey(thIt)] = true
				}
			}
		} else {
			showLiveThought = false
		}
	}

	var historyItems []*AgentRenderItem
	for _, it := range d.chronological {
		k := agentchat.ItemKey(it)
		if (it.Kind == "thought" && previewedThoughtItemKeys[k]) || (it.Kind == "subagent" && d.activeSubKeys[k]) {
			continue
		}
		historyItems = append(historyItems, it)
	}

	ephemeralKey := traceKey + ":ephemeral"
	ephGs := sv.TimelineGroupState(ephemeralKey)
	canExpand := len(historyItems) > 0
	if agentRevealPendingTargets(pv, historyItems) {
		ephGs.Override = 1
	}
	ephExpanded := canExpand && AgentResolveGroupExpanded(ephGs, false)

	// Leave room between the status row and the live thought so the preview
	// reads as its own block instead of touching the header line.
	grpCol := ui.Column(c.Key("timeline-group-" + ephemeralKey)).FillWidth().MinWidth(0).Gap(5)
	ephProg := a.Host.AgentProgress(grpCol, "timeline-expand-"+ephemeralKey, ephExpanded, c)
	if pv != nil && ((ephExpanded && ephProg < 0.999) || (!ephExpanded && ephProg > 0.005)) {
		pv.ScrollAnchor.DisclosureAnimating = true
	}
	grpCol.Children(func() {
		a.renderFocusedTraceMainRow(c, focusedTraceMainRowOpts{
			args: args, d: d, ephemeralKey: ephemeralKey, ephGs: ephGs,
			ephExpanded: ephExpanded, ephProg: ephProg, canExpand: canExpand, elapsedMs: elapsedMs,
		})
		if showLiveThought {
			a.renderAgentFocusedLiveThought(c, tcLive, mdOpts, args.liveThought)
		}
	})
	a.renderFocusedTraceActiveCompanions(c, tcLive, mdOpts, ephemeralKey, !canExpand || (!ephExpanded && ephProg <= 0.005), d)
	if canExpand && (ephExpanded || ephProg > 0.005) {
		a.renderFocusedTraceHistoryDrawer(c, args, mdOpts, ephemeralKey, ephExpanded, ephProg, historyItems)
	}
}

// renderAgentFocusedUpdatesGroup folds earlier commentary behind a count. It
// carries no clock: the live row below is the only running timer.
func (a *Controller) renderAgentFocusedUpdatesGroup(
	c *ui.Context, args agentMinimalTraceArgs, foldedTextGroups []AgentTimelineGroup,
) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey :=
		args.T, args.P, args.Tones, args.Tx, args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.TraceKey
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(kit.FontReading)
	updatesKey := traceKey + ":updates"
	updatesGs := sv.TimelineGroupState(updatesKey)
	for _, fg := range foldedTextGroups {
		if agentRevealPendingTargets(pv, fg.Items) {
			updatesGs.Override = 1
			break
		}
	}
	updatesExpanded := AgentResolveGroupExpanded(updatesGs, false)
	updatesLabel := tx.AgentUpdatesCount(len(foldedTextGroups))
	ui.Column(c.Key("timeline-group-" + updatesKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var updatesProg float32
		ui.Row(c.Key("timeline-row-wrap-" + updatesKey)).FillWidth().MinWidth(0).Children(func() {
			row := ui.ButtonBase(c.Key("timeline-row-"+updatesKey)).MaxWidthPercent(100).MinHeight(kit.TraceRowSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(updatesLabel)
			TrackAgentDisclosureAnchor(pv, "timeline-row:"+updatesKey, row)
			updatesProg = a.Host.AgentProgress(row, "timeline-expand-"+updatesKey, updatesExpanded, c)
			if pv != nil && ((updatesExpanded && updatesProg < 0.999) || (!updatesExpanded && updatesProg > 0.005)) {
				pv.ScrollAnchor.DisclosureAnimating = true
			}
			if row.Pressed() {
				row.Background(p.Pressed)
			} else if kit.TouchHover(c, row) {
				row.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, row, 0.985, disableMotion)
			row.Children(func() {
				activeRow := kit.TouchHover(c, row) || row.Pressed()
				color := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				chevCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
				labelmotion.RenderMorphLabel(c, "work-label-"+updatesKey, updatesLabel, traceFont, color,
					labelmotion.Style{DisableMotion: disableMotion}).Shrink(1)
				kit.RenderAgentTraceChevron(c, updatesProg*90, chevCol)
			})
			row.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				ArmAgentDisclosureAnchor(pv, "timeline-row:"+updatesKey, row, disableMotion)
				next := !updatesExpanded
				if pv != nil && pv.Scroll.MaxY > 2 {
					pv.Creating.PinnedBottom = false
				}
				if next {
					updatesGs.Override = 1
					sv.Disclosures.DisclosureExpandSeq++
				} else {
					updatesGs.Override = -1
					if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
						pv.ScrollAnchor.HoldScrollFrames = 2
					}
				}
			})
		})
		if updatesExpanded || updatesProg > 0.005 {
			tcUpd := AgentTimelineTraceCtx{T: t, P: p, Tones: tones, Tx: tx, Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, TraceKey: traceKey}
			a.renderAgentTimelineBody(c, tcUpd, agentTimelineBodySpec{stateKey: updatesKey, prog: updatesProg, Expanded: updatesExpanded}, func() {
				for _, fg := range foldedTextGroups {
					a.RenderAgentTimelineGroup(c, tcUpd, fg, false, false, 0)
				}
			})
		}
	})
}

func (a *Controller) renderAgentTimelineGroups(c *ui.Context, tc AgentTimelineTraceCtx, groups []AgentTimelineGroup, forceOpen, flattenTools bool, glintProg float32) {
	for i, g := range groups {
		gp := float32(0)
		if i == 0 {
			gp = glintProg
		}
		a.RenderAgentTimelineGroup(c, tc, g, forceOpen, flattenTools, gp)
	}
}
