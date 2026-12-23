package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/labelmotion"
	companionui "kong/internal/ui/chat/companion"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"slices"
	"strings"
	"time"
)

const (
	agentLiveThoughtMaxHeight        float32 = 180
	agentLiveThoughtCompactMaxHeight float32 = 112
	agentThoughtExpandedMaxHeight    float32 = 320
)

type agentLiveThoughtSpan struct {
	key        string
	activeID   string
	items      []*AgentRenderItem
	durationMs int64
	running    bool
}

func agentThoughtHasRenderableContent(it *AgentRenderItem) bool {
	if it == nil || it.Kind != "thought" {
		return false
	}
	return strings.TrimSpace(it.ThoughtSummary) != "" ||
		strings.TrimSpace(it.ThoughtText) != "" ||
		it.DetailMeta.DetailTruncated
}

func agentItemSupersedesLiveThought(it *AgentRenderItem) bool {
	if it == nil {
		return false
	}
	switch it.Kind {
	case "commentary", "assistant":
		return strings.TrimSpace(it.Text) != "" || it.DetailMeta.DetailTruncated
	case "plan":
		return strings.TrimSpace(it.Text) != "" || it.DetailMeta.DetailTruncated
	case "scheduler_event":
		return !toolcards.IsSuppressedGoalTimelineEvent(ToToolCardItem(it))
	case agentproto.TurnItemKindSessionProposal:
		return it.SessionProposal != nil
	case agentproto.TurnItemKindAnsweredInput:
		return it.AnsweredInput != nil && len(it.AnsweredInput.Questions) > 0
	}
	return false
}

// latestLiveThoughtSpan returns the turn's latest contiguous non-empty thought
// span if no subsequent inline prose or milestone card has superseded it.
func latestLiveThoughtSpan(items []*AgentRenderItem) agentLiveThoughtSpan {
	lastStart, lastEnd := -1, -1
	curStart := -1
	for i, it := range items {
		if it == nil {
			continue
		}
		if it.Kind == "thought" {
			if agentThoughtHasRenderableContent(it) {
				if curStart < 0 {
					curStart = i
				}
				lastStart, lastEnd = curStart, i+1
			}
			continue
		}
		curStart = -1
	}
	if lastStart < 0 {
		return agentLiveThoughtSpan{}
	}
	hasLaterItem := false
	for m := lastEnd; m < len(items); m++ {
		it := items[m]
		if it == nil {
			continue
		}
		hasLaterItem = true
		if agentItemSupersedesLiveThought(it) {
			return agentLiveThoughtSpan{}
		}
	}
	var span []*AgentRenderItem
	var durationMs int64
	var fallbackMs int64
	anyRunning := false
	for _, it := range items[lastStart:lastEnd] {
		if !agentThoughtHasRenderableContent(it) {
			continue
		}
		span = append(span, it)
		if !it.Completed || it.Status == "running" {
			anyRunning = true
		}
		if it.DurationMs > 0 {
			durationMs += it.DurationMs
		} else if it.StartedAtMs > 0 && it.CompletedAtMs > it.StartedAtMs {
			fallbackMs += it.CompletedAtMs - it.StartedAtMs
		}
	}
	if len(span) == 0 {
		return agentLiveThoughtSpan{}
	}
	if durationMs <= 0 {
		durationMs = fallbackMs
	}
	return agentLiveThoughtSpan{
		key:        agentchat.ItemKey(span[0]),
		activeID:   agentchat.ItemKey(span[len(span)-1]),
		items:      span,
		durationMs: durationMs,
		running:    anyRunning && !hasLaterItem,
	}
}

func AgentToolGroupCounts(items []*AgentRenderItem) (reads, commands, edits int) {
	seenRead := make(map[string]bool)
	seenEdit := make(map[string]bool)
	for _, it := range items {
		if it == nil || it.Kind == "thought" || !agentIsToolTraceItem(it) {
			continue
		}
		switch it.Kind {
		case "command":
			readLike := false
			for _, act := range it.Actions {
				switch act.Kind {
				case "read":
					readLike = true
					if p := strings.TrimSpace(act.Path); p != "" {
						if !seenRead["r:"+p] {
							seenRead["r:"+p] = true
							reads++
						}
					} else {
						reads++
					}
				case "list_files":
					readLike = true
					if p := strings.TrimSpace(act.Path); p != "" {
						if !seenRead["d:"+p] {
							seenRead["d:"+p] = true
							reads++
						}
					} else {
						reads++
					}
				case "search":
					readLike = true
					reads++
				}
			}
			if !readLike {
				commands++
			}
		case "file_change":
			if len(it.Changes) > 0 {
				for _, ch := range it.Changes {
					p := strings.TrimSpace(ch.Path)
					if p == "" {
						p = strings.TrimSpace(ch.MovePath)
					}
					if p != "" {
						if !seenEdit[p] {
							seenEdit[p] = true
							edits++
						}
					} else {
						edits++
					}
				}
			} else {
				edits++
			}
		case "image_view":
			if q := strings.TrimSpace(it.Query); q != "" {
				if !seenRead["i:"+q] {
					seenRead["i:"+q] = true
					reads++
				}
			} else {
				reads++
			}
		case "plan":
		default:
			reads++
		}
	}
	return reads, commands, edits
}

func AgentToolGroupSummary(tx locales.Messages, projectRoot string, items []*AgentRenderItem) string {
	reads, commands, edits := AgentToolGroupCounts(items)
	var parts []string
	if reads > 0 {
		parts = append(parts, tx.AgentGroupExplored(reads))
	}
	if commands > 0 {
		parts = append(parts, tx.AgentGroupRan(commands))
	}
	if edits > 0 {
		parts = append(parts, tx.AgentGroupEdited(edits))
	}
	if len(parts) == 0 {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i] != nil && items[i].Kind != "thought" && items[i].Kind != "compaction" {
				return AgentToolStepLabel(tx, projectRoot, items[i])
			}
		}
		for i := len(items) - 1; i >= 0; i-- {
			if items[i] != nil && items[i].Kind == "compaction" {
				return formatAgentCompactionNoticeText(tx, items[i])
			}
		}
		return tx.AgentThinkingLive()
	}
	return agentUpperFirst(strings.Join(parts, ", "))
}

func agentUpperFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	return string(r)
}

func AgentTraceStatusGutter(c *ui.Context) ui.Element {
	// The row's 6pt left padding leaves 3pt between this slot and the label.
	return ui.Box(c.Key("trace-status")).Absolute().Left(-9).Top(0).Bottom(0).
		Width(12).Center().IgnoreInput(true).AccessHidden(true)
}

func (a *Controller) agentBlockSessionID(blockID string) string {
	if a == nil || blockID == "" {
		return ""
	}
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		return blk.SessionID
	}
	return ""
}

func agentTimelineLoaderSize(traceFont float32) float32 {
	if traceFont <= 14.5 {
		return 16
	}
	return max(float32(16), float32(math.Round(float64(traceFont*1.15))))
}

func RenderAgentTimelineLoader(c *ui.Context, sessionID string, traceFont float32, dark bool, p kit.Palette, disableMotion bool) ui.Element {
	return kit.RenderSessionLoadingSprite(c, sessionID, agentTimelineLoaderSize(traceFont), dark, p, disableMotion).
		Margin(0, 3, 0, 0)
}

func renderAgentTimelineGutterLoader(c *ui.Context, sessionID string, traceFont float32, dark bool, p kit.Palette, disableMotion bool) {
	ui.Box(c).Width(20).Height(18).Center().Shrink(0).Children(func() {
		kit.RenderSessionLoadingSprite(c, sessionID, agentTimelineLoaderSize(traceFont), dark, p, disableMotion)
	})
}

func syncSettledTurnTraceState(
	c *ui.Context,
	sv *SessionView,
	traceKey string,
	seg AgentTurnSegment,
	disableMotion bool,
) (workedExpanded bool, glintProg float32) {
	forceGroupsOpen := sv.Disclosures.ExpandedThoughts[traceKey]
	workedExpanded = sv.Disclosures.WorkedFor[traceKey] || forceGroupsOpen
	if sv.Disclosures.TraceWasRunning[traceKey] {
		sv.Disclosures.TraceWasRunning[traceKey] = false
		if !sv.Disclosures.TraceAutoInherited[traceKey] && !sv.Disclosures.WorkedFor[traceKey] {
			userExpandedLive := agentAnyEphemeralGroupExpanded(sv, traceKey)
			if !userExpandedLive {
				userExpandedLive = slices.ContainsFunc(seg.TraceItems, func(it *AgentRenderItem) bool {
					if it != nil && it.Kind == "thought" {
						gs := sv.TimelineGroups[traceKey+":think:"+agentchat.ItemKey(it)]
						return gs != nil && gs.Override > 0
					}
					return it != nil && sv.isToolExpanded(it)
				})
			}
			if userExpandedLive {
				if sv.Disclosures.WorkedFor == nil {
					sv.Disclosures.WorkedFor = make(map[string]bool)
				}
				if sv.Disclosures.TraceAutoInherited == nil {
					sv.Disclosures.TraceAutoInherited = make(map[string]bool)
				}
				sv.Disclosures.WorkedFor[traceKey] = true
				sv.Disclosures.TraceAutoInherited[traceKey] = true
				workedExpanded = true
			}
		}
		if !disableMotion {
			if sv.Disclosures.TraceCompletedAt == nil {
				sv.Disclosures.TraceCompletedAt = make(map[string]time.Time)
			}
			sv.Disclosures.TraceCompletedAt[traceKey] = c.Now()
		}
	}
	if !disableMotion {
		if doneAt, ok := sv.Disclosures.TraceCompletedAt[traceKey]; ok {
			elapsed := c.Now().Sub(doneAt)
			if elapsed >= 0 && elapsed < 380*time.Millisecond {
				glintProg = 1 - float32(elapsed)/float32(380*time.Millisecond)
				c.AnimationFrame()
			} else {
				delete(sv.Disclosures.TraceCompletedAt, traceKey)
			}
		}
	} else if sv.Disclosures.TraceCompletedAt != nil {
		delete(sv.Disclosures.TraceCompletedAt, traceKey)
	}
	return workedExpanded, glintProg
}

// agentAnyEphemeralGroupExpanded reports whether the user expanded the live
// focused history drawer or an earlier work phase, so settling preserves that
// inspection state on Worked for.
func agentAnyEphemeralGroupExpanded(sv *SessionView, traceKey string) bool {
	if sv == nil {
		return false
	}
	if gs := sv.TimelineGroups[traceKey+":ephemeral"]; gs != nil && gs.Override > 0 {
		return true
	}
	prefix := traceKey + ":ephemeral:"
	for key, gs := range sv.TimelineGroups {
		if strings.HasPrefix(key, prefix) && gs != nil && gs.Override > 0 {
			return true
		}
	}
	return false
}

func (a *Controller) renderRunningTurnTrace(
	c *ui.Context,
	tc AgentTimelineTraceCtx,
	sessionID string,
	seg AgentTurnSegment,
	sum AgentTurnTraceSummary,
	groups []AgentTimelineGroup,
) {
	sv, traceKey, t, p, tx, pv, blockID := tc.Sv, tc.TraceKey, tc.T, tc.P, tc.Tx, tc.Pv, tc.BlockID
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(kit.FontReading)
	if len(groups) == 0 {
		if sv.Disclosures.TraceWasRunning == nil {
			sv.Disclosures.TraceWasRunning = make(map[string]bool)
		}
		sv.Disclosures.TraceWasRunning[traceKey] = true
		liveCol := p.Text.Alpha(0.88)
		if t.Dark {
			liveCol = p.Text.Alpha(0.90)
		}
		if a.prefs.Developer.ExpandDetailedSteps {
			liveCol = kit.AgentTraceLabelColor(t.Dark, p, false)
			ui.Row(c.Key("trace-live-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
				MinHeight(kit.TraceRowSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				RenderAgentTimelineLoader(c, kit.FirstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
				labelmotion.RenderMorphLabel(c, "trace-live-label-"+traceKey, tx.AgentWorkingLive(), traceFont, liveCol,
					kit.AgentShimmerStyle(t.Dark, p, liveCol, true, disableMotion)).Shrink(1)
			})
			return
		}
		shimmerStyle := kit.AgentShimmerStyle(t.Dark, p, liveCol, true, disableMotion)
		shimmerStyle.Weight = 500
		ui.Row(c.Key("trace-live-wrap-" + traceKey)).FillWidth().MinWidth(0).Children(func() {
			ui.Row(c.Key("trace-live-"+traceKey)).MinWidth(0).Grow(1).
				MinHeight(kit.TraceRowSize(c, 26)).Padding(2, 6, 2, 4).Margin(0, -6, 0, -4).Radius(7).Gap(4).AlignItems(ui.Center).Children(func() {
				renderAgentTimelineGutterLoader(c, kit.FirstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
				ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
					labelmotion.RenderMorphLabel(c, "trace-live-label-"+traceKey, tx.AgentWorkingLive(), traceFont, liveCol, shimmerStyle).Shrink(1)
				})
			})
		})
		return
	}
	if sv.Disclosures.TraceWasRunning == nil {
		sv.Disclosures.TraceWasRunning = make(map[string]bool)
	}
	sv.Disclosures.TraceWasRunning[traceKey] = true
	if sv.Disclosures.TraceCompletedAt != nil {
		delete(sv.Disclosures.TraceCompletedAt, traceKey)
	}
	col := ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0)
	forceGroupsOpen := sv.Disclosures.ExpandedThoughts[traceKey]
	liveThought := latestLiveThoughtSpan(seg.TraceItems)
	tc.AutoOpenThoughtKey = liveThought.key
	if !a.prefs.Developer.ExpandDetailedSteps && !forceGroupsOpen {
		col.Jump("worked-open-"+traceKey, 0)
		col.Children(func() {
			a.renderAgentFocusedRunningTrace(c, agentMinimalTraceArgs{
				T: t, P: p, Tones: tc.Tones, Tx: tx, Pv: pv,
				BlockID: blockID, Sv: sv, ProjectRoot: tc.ProjectRoot,
				TraceKey: traceKey, Seg: seg, Sum: sum, Groups: groups,
				liveThought: liveThought,
			})
		})
		return
	}
	col.Jump("worked-open-"+traceKey, 1)
	col.Children(func() {
		a.renderTraceEarlierSteps(c, tc, sessionID, seg)
		a.renderAgentTimelineGroups(c, tc, groups, forceGroupsOpen, true, 0)
		if !slices.ContainsFunc(groups, func(g AgentTimelineGroup) bool { return g.Running }) {
			workCol := kit.AgentTraceLabelColor(t.Dark, p, false)
			ui.Row(c.Key("trace-post-work-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
				MinHeight(kit.TraceRowSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				RenderAgentTimelineLoader(c, kit.FirstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
				labelmotion.RenderMorphLabel(c, "trace-post-work-label-"+traceKey, tx.AgentWorkingLive(), traceFont, workCol,
					kit.AgentShimmerStyle(t.Dark, p, workCol, true, disableMotion)).Shrink(1)
			})
		}
	})
}

func (a *Controller) collectWorkedSubagents(workedGroups []AgentTimelineGroup) (total int, active []*AgentRenderItem) {
	for _, g := range workedGroups {
		if g.Kind != agentTimelineSubagents {
			continue
		}
		for _, it := range g.Items {
			if it == nil {
				continue
			}
			total++
			isActive := !it.Completed || agentproto.IsSubagentActiveStatus(it.Status)
			if a.Host != nil && a.Host.Companion() != nil {
				compIt := ToCompanionRenderItem(it)
				meta, sess := a.Host.Companion().SubagentMetaForItem(compIt)
				isActive = agentproto.IsSubagentActiveStatus(companionui.SubagentEffectiveStatus(compIt, meta, sess))
			}
			if isActive {
				active = append(active, it)
			}
		}
	}
	return total, active
}

func paintWorkedForGlint(pt *ui.Painter, r ui.Rect, glintProg float32, primary, secondary, tertiary ui.Color) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	u := 1 - glintProg
	sweepA := float32(math.Sin(float64(u) * math.Pi))
	kit.DrawHD2DGlow(pt, r.X+r.W*(0.08+0.84*u), r.Y+r.H*0.5, max(24, r.H*1.5), tertiary.Mix(primary, 0.40), sweepA*0.18)
	cx := float32(math.Round(float64(r.X + 4)))
	cy := float32(math.Round(float64(r.Y + r.H*0.5)))
	sparkA := glintProg * 0.90
	coreCol := tertiary.Mix(ui.RGB(255, 255, 255), 0.45).Alpha(sparkA)
	armCol := primary.Alpha(sparkA * 0.85)
	tipCol := secondary.Alpha(sparkA * 0.50)
	pt.Fill(ui.Rect{X: cx - 0.75, Y: cy - 0.75, W: 1.5, H: 1.5}, coreCol, 0)
	pt.Fill(ui.Rect{X: cx - 2.25, Y: cy - 0.75, W: 1.5, H: 1.5}, armCol, 0)
	pt.Fill(ui.Rect{X: cx + 0.75, Y: cy - 0.75, W: 1.5, H: 1.5}, armCol, 0)
	pt.Fill(ui.Rect{X: cx - 0.75, Y: cy - 2.25, W: 1.5, H: 1.5}, armCol, 0)
	pt.Fill(ui.Rect{X: cx - 0.75, Y: cy + 0.75, W: 1.5, H: 1.5}, armCol, 0)
	pt.Fill(ui.Rect{X: cx - 3.75, Y: cy - 0.75, W: 1.5, H: 1.5}, tipCol, 0)
	pt.Fill(ui.Rect{X: cx + 2.25, Y: cy - 0.75, W: 1.5, H: 1.5}, tipCol, 0)
	pt.Fill(ui.Rect{X: cx - 0.75, Y: cy - 3.75, W: 1.5, H: 1.5}, tipCol, 0)
	pt.Fill(ui.Rect{X: cx - 0.75, Y: cy + 2.25, W: 1.5, H: 1.5}, tipCol, 0)
}

func (a *Controller) renderWorkedForCollapsedExtras(
	c *ui.Context, tc AgentTimelineTraceCtx, seg AgentTurnSegment, activeSubagents []*AgentRenderItem,
) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey :=
		tc.T, tc.P, tc.Tones, tc.Tx, tc.Pv, tc.BlockID, tc.Sv, tc.ProjectRoot, tc.TraceKey
	if len(activeSubagents) == 1 || len(activeSubagents) == 2 {
		for _, sub := range activeSubagents {
			a.Host.Companion().RenderSubagentRow(c, companionui.SubagentRowArgs{
				Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
				BlockID: blockID, Item: ToCompanionRenderItem(sub),
				TwoColumn: true, GutterMode: 1, HoverStop: true, ShowRoleTag: true,
				MetaInline: len(activeSubagents) == 1,
			})
		}
	} else if len(activeSubagents) >= 3 {
		a.Host.Companion().RenderSubagentGroup(c, companionui.SubagentGroupArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
			BlockID: blockID, SessionView: sv, TraceKey: traceKey,
			GroupKey: "active-settled", Items: ToCompanionRenderItems(activeSubagents),
			TwoColumn: true, GutterMode: 1, HoverStop: true, ShowRoleTag: true, RunningSummaryOnly: true,
		})
	}
	bg := agentBackgroundRunningItems(seg.TraceItems)
	deliv := agentCollapsedDeliverableItems(sv, seg)
	if len(bg) > 0 || len(deliv) > 0 {
		mdOpts := a.AgentTraceMarkdownOptions(c, AgentMarkdownOptsArgs{T: t, P: p, Tones: tones, Pv: pv, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx})
		a.renderAgentBackgroundRunningSection(c, tc, mdOpts, bg, traceKey+":bg", true)
		for _, it := range deliv {
			a.RenderAgentTraceToolStep(c, AgentTraceToolStepArgs{T: t, P: p, Tones: tones, Tx: tx, traceMdOpts: mdOpts, Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, Item: it, showStepTimer: true})
		}
	}
}

func (a *Controller) renderWorkedForDisclosure(
	c *ui.Context,
	tc AgentTimelineTraceCtx,
	seg AgentTurnSegment,
	sum AgentTurnTraceSummary,
	groups []AgentTimelineGroup,
	workedExpanded bool,
	glintProg float32,
) {
	t, p, tx, pv, sv, projectRoot, traceKey := tc.T, tc.P, tc.Tx, tc.Pv, tc.Sv, tc.ProjectRoot, tc.TraceKey
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(kit.FontReading)
	forceGroupsOpen := sv.Disclosures.ExpandedThoughts[traceKey]
	workedGroups := groups
	var standaloneRichGroups []AgentTimelineGroup
	if !a.prefs.Developer.ExpandDetailedSteps {
		var nonRich []AgentTimelineGroup
		for _, g := range workedGroups {
			if g.Kind == AgentTimelineText && len(g.Items) > 0 && AgentIsRichCommentary(g.Items[0].Text) {
				standaloneRichGroups = append(standaloneRichGroups, g)
			} else {
				nonRich = append(nonRich, g)
			}
		}
		if len(standaloneRichGroups) > 0 && len(nonRich) > 0 {
			workedGroups = nonRich
		} else {
			standaloneRichGroups = nil
		}
	}

	totalSubagents, activeSettledSubagents := a.collectWorkedSubagents(workedGroups)
	duration := sum.TraceDurMs
	if duration <= 0 {
		for _, g := range groups {
			duration += g.DurationMs
		}
	}
	if liveMs := sv.Disclosures.TraceLiveElapsedMs[traceKey]; liveMs > duration {
		duration = liveMs
	}
	answerStreaming := seg.AnswerItem != nil && (!seg.AnswerItem.Completed || seg.AnswerItem.Status == "running")
	label := AgentToolGroupSummary(tx, projectRoot, seg.TraceItems)
	if !answerStreaming && duration > 0 {
		durText := FormatAgentWorkDuration(duration)
		if totalSubagents > 0 {
			label = tx.AgentWorkedForSubagents(durText, totalSubagents)
		} else {
			label = tx.AgentWorkedFor(durText)
		}
	}
	compactionSuffix := ""
	if sum.CompactionCount > 0 {
		compactionSuffix = tx.AgentTraceCompactions(sum.CompactionCount)
	}
	hookSuffix := ""
	if sum.FailedHookCount > 0 {
		hookSuffix = tx.AgentTraceFailedHooks(sum.FailedHookCount)
	}
	col := ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0)
	bodyProg := a.Host.AgentProgress(col, "worked-open-"+traceKey, workedExpanded, c)
	if pv != nil && ((workedExpanded && bodyProg < 0.999) || (!workedExpanded && bodyProg > 0.005)) {
		pv.ScrollAnchor.DisclosureAnimating = true
	}
	col.Children(func() {
		ui.Column(c.Key("worked-disclosure-" + traceKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
			accessLabel := label
			if summary := strings.TrimSpace(strings.TrimPrefix(agentTraceSummaryLabel(tx, seg.TraceItems), "·")); summary != "" && summary != label {
				accessLabel += " · " + summary
			}
			if compactionSuffix != "" {
				accessLabel += " " + compactionSuffix
			}
			if hookSuffix != "" {
				accessLabel += " " + hookSuffix
			}
			ui.Row(c.Key("worked-for-wrap-" + traceKey)).FillWidth().MinWidth(0).Children(func() {
				row := ui.ButtonBase(c.Key("worked-for-"+traceKey)).MaxWidthPercent(100).MinHeight(kit.TraceRowSize(c, 26)).
					Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
					MinWidth(0).Shrink(1).Label(accessLabel)
				TrackAgentDisclosureAnchor(pv, "worked:"+traceKey, row)
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if row.Hovered() {
					row.Background(p.Hover)
				}
				kit.ApplyHoverColorTransition(c, row)
				kit.ApplyTouchPressScale(c, row, 0.985, disableMotion)
				row.Children(func() {
					activeRow := row.Hovered() || row.Pressed()
					labelCol := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
					chevCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
					if glintProg > 0.01 && !disableMotion {
						primary, secondary, tertiary := kit.PixelAccents(t.Dark, p)
						labelCol = labelCol.Mix(primary, glintProg*0.30)
						row.Draw(func(pt *ui.Painter, r ui.Rect) {
							paintWorkedForGlint(pt, r, glintProg, primary, secondary, tertiary)
						})
					}
					ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
						labelmotion.RenderMorphLabel(c, "worked-label-"+traceKey, label, traceFont, labelCol,
							labelmotion.Style{DisableMotion: disableMotion}).Shrink(1)
						if compactionSuffix != "" {
							ui.Text(c, compactionSuffix).FontSize(traceFont).TextColor(chevCol).FontFeatures("tnum").SingleLine().Shrink(0)
						}
						if hookSuffix != "" {
							ui.Text(c, hookSuffix).FontSize(traceFont).TextColor(p.Warning).FontFeatures("tnum").SingleLine().Shrink(0)
						}
					})
					kit.RenderAgentTraceCompactChevron(c, bodyProg*90, chevCol)
				})
				row.OnClick(func() {
					next := !workedExpanded
					ArmAgentDisclosureAnchor(pv, "worked:"+traceKey, row, disableMotion)
					if pv != nil && pv.Scroll.MaxY > 2 {
						pv.Creating.PinnedBottom = false
					}
					if sv.Disclosures.WorkedFor == nil {
						sv.Disclosures.WorkedFor = make(map[string]bool)
					}
					sv.Disclosures.WorkedFor[traceKey] = next
					if next {
						sv.Disclosures.DisclosureExpandSeq++
					} else if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
						pv.ScrollAnchor.HoldScrollFrames = 2
					}
				})
			})
			if workedExpanded || bodyProg > 0.005 {
				clip := ui.Column(c.Key("worked-clip-" + traceKey)).FillWidth().MinWidth(0).Shrink(0)
				var inner ui.Element
				clip.Children(func() {
					inner = ui.Column(c.Key("worked-body-"+traceKey)).FillWidth().MinWidth(0).Shrink(0).
						Padding(3, 0, 4, 24).Gap(2)
					inner.Draw(func(pt *ui.Painter, r ui.Rect) {
						if r.H > 6 {
							pt.FillGradient(ui.Rect{X: r.X + 9.5, Y: r.Y + 3, W: 1.0, H: r.H - 6}, ui.LinearGradient{
								Angle: 180,
								Stops: []ui.GradientStop{
									{Color: tc.Tones.Rail.Alpha(0.15), At: 0},
									{Color: tc.Tones.Rail.Alpha(0.72), At: 0.08},
									{Color: tc.Tones.Rail.Alpha(0.72), At: 0.92},
									{Color: tc.Tones.Rail.Alpha(0.15), At: 1},
								},
							}, 0)
						}
					})
					inner.Translate(0, (1-bodyProg)*-4)
					inner.Opacity(max(0, min(1, bodyProg)))
					inner.Children(func() {
						tcBody := tc
						tcBody.CompactSubagents = true
						a.renderTraceEarlierSteps(c, tcBody, a.agentBlockSessionID(tcBody.BlockID), seg)
						a.renderAgentTimelineGroups(c, tcBody, workedGroups, forceGroupsOpen, true, 0)
					})
				})
				if bodyProg < 0.999 {
					clip.ClipY().Height(max(0, bodyProg) * inner.LayoutBounds().H).IgnoreInput(!workedExpanded)
				}
			}
		})
		if !workedExpanded && bodyProg <= 0.005 {
			a.renderWorkedForCollapsedExtras(c, tc, seg, activeSettledSubagents)
		}
		for _, rg := range standaloneRichGroups {
			a.RenderAgentTimelineGroup(c, tc, rg, false, false, 0)
		}
		if tc.SettledWithoutReply && len(agentCollapsedDeliverableItems(sv, seg)) == 0 {
			if !workedExpanded && bodyProg <= 0.005 {
				a.renderSettledEmptyReplyFallbackNote(c, tc, seg, standaloneRichGroups)
			}
			a.renderSettledNoReplyHint(c, tc)
		}
	})
}

func (a *Controller) renderSettledNoReplyHint(c *ui.Context, tc AgentTimelineTraceCtx) {
	hint := strings.TrimSpace(tc.Tx.AgentNoFinalReplyHint())
	if hint == "" {
		return
	}
	ui.Text(c, hint).
		FontSize(a.Host.ScaledDocFont(kit.FontBody)).
		TextColor(kit.AgentTraceMetaColor(tc.T.Dark, tc.P, false))
}

func (a *Controller) renderSettledEmptyReplyFallbackNote(
	c *ui.Context,
	tc AgentTimelineTraceCtx,
	seg AgentTurnSegment,
	standaloneRichGroups []AgentTimelineGroup,
) {
	shown := make(map[string]bool, len(standaloneRichGroups))
	for _, rg := range standaloneRichGroups {
		for _, it := range rg.Items {
			if it != nil {
				shown[agentchat.ItemKey(it)] = true
			}
		}
	}
	var trailing *AgentRenderItem
	for i := len(seg.TraceItems) - 1; i >= 0; i-- {
		it := seg.TraceItems[i]
		if it == nil || shown[agentchat.ItemKey(it)] {
			continue
		}
		switch it.Kind {
		case "thought":
			if strings.TrimSpace(it.ThoughtSummary) != "" || strings.TrimSpace(it.ThoughtText) != "" || it.DetailMeta.DetailTruncated {
				trailing = it
			}
		case "commentary", "assistant":
			if strings.TrimSpace(it.Text) != "" || it.DetailMeta.DetailTruncated {
				trailing = it
			}
		}
		if trailing != nil {
			break
		}
	}
	if trailing == nil {
		return
	}
	if trailing.DetailMeta.DetailTruncated && !trailing.DetailMeta.DetailLoading && !trailing.DetailMeta.DetailError {
		if sessID := a.agentBlockSessionID(tc.BlockID); sessID != "" {
			a.agentPullItemDetailDeferred(sessID, trailing.TurnID, trailing.ID)
		}
	}
	if trailing.Kind == "thought" {
		body := agentThoughtGroupBody([]*AgentRenderItem{trailing})
		if body == "" {
			return
		}
		mdOpts := a.AgentTraceMarkdownOptions(c, AgentMarkdownOptsArgs{
			T: tc.T, P: tc.P, Tones: tc.Tones, Pv: tc.Pv, BlockID: tc.BlockID, ProjectRoot: tc.ProjectRoot, Tx: tc.Tx,
		})
		box := ui.Column(c.Key("settled-fallback-thought-"+tc.TraceKey)).FillWidth().MinWidth(0).Padding(2, 0, 2, 12)
		box.Draw(func(pt *ui.Painter, r ui.Rect) {
			if r.H > 6 {
				pt.Fill(ui.Rect{X: r.X + 2, Y: r.Y + 3, W: 1.5, H: r.H - 6}, tc.Tones.Rail.Alpha(0.55), 1)
			}
		})
		box.Children(func() {
			a.renderAgentQuietThoughtMarkdown(c, tc, mdOpts, false, []*AgentRenderItem{trailing})
		})
		return
	}
	src := strings.TrimSpace(trailing.Text)
	if src == "" {
		return
	}
	md := a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
		T: tc.T, Pv: tc.Pv, BlockID: tc.BlockID, ProjectRoot: tc.ProjectRoot, Tx: tc.Tx,
		Source: src, Style: AgentMarkdownChatStyle,
	})
	NoteChatStreamReveal(tc.Pv, md)
	a.registerAgentCitationRoot(c, tc.P, tc.Pv, trailing.ID, md, md)
}

// RenderAgentTurnTrace shows live steps in the selected timeline mode, then
// settles the work into a disclosure when the final answer arrives.
func (a *Controller) RenderAgentTurnTrace(c *ui.Context, tc AgentTimelineTraceCtx, sessionID string, seg AgentTurnSegment, sum AgentTurnTraceSummary) {
	sv, traceKey := tc.Sv, tc.TraceKey
	groups := sv.cachedTimelineGroupsFor(traceKey, seg)
	running := sum.AnyTraceRunning
	forceGroupsOpen := sv.Disclosures.ExpandedThoughts[traceKey]
	a.RecordAgentTraceRenderDiag(AgentTraceDiagArgs{
		SessionID: sessionID, Sv: sv, TraceKey: traceKey, Seg: seg, Groups: groups,
		WorkedExpanded: sv.Disclosures.WorkedFor[traceKey] || forceGroupsOpen, Running: running, Sum: sum,
	})
	if running {
		a.renderRunningTurnTrace(c, tc, sessionID, seg, sum, groups)
		return
	}
	if len(groups) == 0 {
		return
	}
	workedExpanded, glintProg := syncSettledTurnTraceState(c, sv, traceKey, seg, a.Host.AgentMotionDisabled(c))

	if len(groups) == 1 && groups[0].Kind == AgentTimelineThinking {
		if groups[0].DurationMs <= 0 {
			groups[0].DurationMs = sum.TraceDurMs
		}
		if tc.SettledWithoutReply && len(groups[0].Items) > 0 && groups[0].Items[0] != nil {
			tc.AutoOpenThoughtKey = agentchat.ItemKey(groups[0].Items[0])
		}
		ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0).Children(func() {
			a.renderTraceEarlierSteps(c, tc, sessionID, seg)
			a.renderAgentTimelineGroups(c, tc, groups, forceGroupsOpen, false, glintProg)
			if tc.SettledWithoutReply {
				a.renderSettledNoReplyHint(c, tc)
			}
		})
		return
	}
	onlyText := true
	onlySubagents := true
	hasSchedulerEvent := false
	hasAnsweredInput := false
	for _, g := range groups {
		if g.Kind != AgentTimelineText {
			onlyText = false
		}
		if g.Kind != agentTimelineSubagents {
			onlySubagents = false
		}
		if g.Kind == AgentTimelineSchedulerEvent {
			hasSchedulerEvent = true
		}
		if g.Kind == agentTimelineAnsweredInput {
			hasAnsweredInput = true
		}
	}
	if onlyText || hasSchedulerEvent || hasAnsweredInput {
		ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0).Children(func() {
			a.renderTraceEarlierSteps(c, tc, sessionID, seg)
			a.renderAgentTimelineGroups(c, tc, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	if (len(groups) == 1 && groups[0].Kind == AgentTimelineTools && len(groups[0].Items) == 1 && !workedExpanded) || onlySubagents {
		ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0).Children(func() {
			a.renderTraceEarlierSteps(c, tc, sessionID, seg)
			a.renderAgentTimelineGroups(c, tc, groups, false, false, glintProg)
			if tc.SettledWithoutReply && len(agentCollapsedDeliverableItems(sv, seg)) == 0 {
				a.renderSettledNoReplyHint(c, tc)
			}
		})
		return
	}
	revealOpen := agentRevealPendingTargets(tc.Pv, seg.TraceItems)
	if revealOpen {
		// A pending banner reveal opens the settled trace and leaves it open.
		if sv.Disclosures.WorkedFor == nil {
			sv.Disclosures.WorkedFor = make(map[string]bool)
		}
		sv.Disclosures.WorkedFor[traceKey] = true
	}
	if tc.SettledWithoutReply {
		for i := len(seg.TraceItems) - 1; i >= 0; i-- {
			it := seg.TraceItems[i]
			if it == nil {
				continue
			}
			if it.Kind == "thought" && agentThoughtHasRenderableContent(it) {
				tc.AutoOpenThoughtKey = agentchat.ItemKey(it)
				break
			}
			if it.Kind == "commentary" || it.Kind == "assistant" {
				break
			}
		}
	}
	a.renderWorkedForDisclosure(c, tc, seg, sum, groups, workedExpanded || revealOpen, glintProg)
}

func agentIsMarkdownHeadingLine(line string) bool {
	hashes := 0
	for hashes < len(line) && line[hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 || hashes >= len(line) {
		return false
	}
	if line[hashes] != ' ' && line[hashes] != '\t' {
		return false
	}
	return strings.TrimSpace(line[hashes:]) != ""
}
