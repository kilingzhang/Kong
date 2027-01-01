package companion

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// FormatSubagentDisplayTitle formats a human-friendly title for a subagent item or session.
func FormatSubagentDisplayTitle(meta agentproto.SubagentStateMeta, sess *agentproto.Session) string {
	agentPath := meta.AgentPath
	role := meta.Role
	title := citation.PromptDisplayText(meta.Title)
	threadID := meta.ThreadID
	if sess != nil {
		if agentPath == "" && sess.ProviderSubagent != nil {
			agentPath = sess.ProviderSubagent.AgentPath
		}
		if role == "" && sess.ProviderSubagent != nil {
			role = sess.ProviderSubagent.Role
		}
		if title == "" {
			title = citation.PromptDisplayText(sess.Title)
		}
		if threadID == "" {
			threadID = sess.ActiveNativeThreadID()
		}
	}
	return agentproto.FormatSubagentDisplayTitle(agentPath, role, title, threadID)
}

func isGenericSubagentRoleTitle(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "explore", "root", "subagent", "general-purpose", "general purpose", "general", "agent", "worker":
		return true
	}
	return false
}

// FormatSubagentTimelineTitle extracts a specific task label for timeline rows
// (falling back to prompt preview when Title is a generic role like "Explore"),
// along with an optional secondary role badge when distinct.
func FormatSubagentTimelineTitle(meta agentproto.SubagentStateMeta, sess *agentproto.Session, it *RenderItem) (title, roleTag string) {
	rawTitle := strings.TrimSpace(citation.PromptDisplayText(meta.Title))
	rawRole := strings.TrimSpace(meta.Role)
	promptSource := strings.TrimSpace(meta.Message)
	if sess != nil {
		if rawTitle == "" {
			rawTitle = citation.PromptDisplayText(sess.Title)
		}
		if sess.ProviderSubagent != nil {
			if rawRole == "" {
				rawRole = strings.TrimSpace(sess.ProviderSubagent.Role)
			}
			if promptSource == "" {
				promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
			}
		}
	}
	if promptSource == "" && it != nil {
		promptSource = strings.TrimSpace(it.Text)
	}
	promptSource = citation.PromptDisplayText(promptSource)

	switch {
	case rawTitle != "" && !isGenericSubagentRoleTitle(rawTitle) && !agentproto.IsRootAgentPath(rawTitle):
		title = rawTitle
	case sess != nil && strings.TrimSpace(sess.Title) != "" && !isGenericSubagentRoleTitle(sess.Title) && !agentproto.IsRootAgentPath(sess.Title):
		title = citation.PromptDisplayText(sess.Title)
	default:
		if clean := agentproto.CleanSubagentResultPreview(promptSource, 96); clean != "" {
			title = SubagentMiddleTruncate(clean, 56)
		} else {
			title = FormatSubagentDisplayTitle(meta, sess)
		}
	}

	if rawRole != "" && !agentproto.IsRootAgentPath(rawRole) {
		formattedRole := agentproto.FormatSubagentDisplayTitle("", rawRole, "", "")
		if formattedRole != "" && !strings.EqualFold(formattedRole, "root") && !strings.EqualFold(formattedRole, "subagent") {
			roleTag = formattedRole
		}
	} else if isGenericSubagentRoleTitle(rawTitle) && rawTitle != "" && !strings.EqualFold(rawTitle, "root") && !strings.EqualFold(rawTitle, "subagent") {
		roleTag = rawTitle
	}
	if roleTag != "" && strings.EqualFold(roleTag, title) {
		roleTag = ""
	}
	return title, roleTag
}

// FormatSubagentSessionTitle formats a display title directly from a subagent Session.
func FormatSubagentSessionTitle(sess agentproto.Session) string {
	var agentPath, role string
	if sess.ProviderSubagent != nil {
		agentPath = sess.ProviderSubagent.AgentPath
		role = sess.ProviderSubagent.Role
	}
	return agentproto.FormatSubagentDisplayTitle(agentPath, role, citation.PromptDisplayText(sess.Title), sess.ActiveNativeThreadID())
}

// SubagentMiddleTruncate trims raw to maxRunes while keeping both ends readable.
func SubagentMiddleTruncate(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if s == "" || maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 5 {
		return string(runes[:maxRunes])
	}
	head := (maxRunes - 3) / 2
	tail := maxRunes - 3 - head
	return strings.TrimSpace(string(runes[:head])) + "..." + strings.TrimSpace(string(runes[len(runes)-tail:]))
}

// SubagentEffectiveStatus resolves the current status across item metadata and linked child session.
func SubagentEffectiveStatus(it *RenderItem, meta agentproto.SubagentStateMeta, sess *agentproto.Session) string {
	if sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.Status != "" {
		st := sess.ProviderSubagent.Status
		if agentproto.IsSubagentSettledStatus(st) || meta.Status == "" || agentproto.IsSubagentActiveStatus(st) {
			return st
		}
	}
	if meta.Status != "" {
		return meta.Status
	}
	if it != nil && it.Status != "" {
		return it.Status
	}
	return agentproto.SubagentStatusCompleted
}

// SubagentStatusLabel returns localized copy for a subagent status code.
func SubagentStatusLabel(tx locales.Messages, status string) string {
	switch status {
	case agentproto.SubagentStatusSpawning:
		return tx.AgentSubagentStatusSpawning()
	case agentproto.SubagentStatusRunning:
		return tx.AgentSubagentStatusRunning()
	case agentproto.SubagentStatusWaiting:
		return tx.AgentSubagentStatusWaiting()
	case agentproto.SubagentStatusFailed:
		return tx.AgentSubagentStatusFailed()
	case agentproto.SubagentStatusInterrupted:
		return tx.AgentSubagentStatusInterrupted()
	default:
		return tx.AgentSubagentStatusCompleted()
	}
}

// SubagentStatusTone picks the palette accent color for a subagent status code.
func SubagentStatusTone(p kit.Palette, tones kit.AgentTones, status string) ui.Color {
	switch status {
	case agentproto.SubagentStatusSpawning, agentproto.SubagentStatusRunning:
		return p.Accent
	case agentproto.SubagentStatusWaiting:
		return p.Warning
	case agentproto.SubagentStatusCompleted:
		return p.Success
	case agentproto.SubagentStatusFailed:
		return p.Danger
	case agentproto.SubagentStatusInterrupted:
		return tones.Tertiary
	default:
		return tones.Secondary
	}
}

// SubagentCardDetail extracts a compact single-line summary for a subagent timeline card.
func SubagentCardDetail(tx locales.Messages, it *RenderItem, meta agentproto.SubagentStateMeta, sess *agentproto.Session, status string) string {
	promptSource := strings.TrimSpace(meta.Message)
	if promptSource == "" && sess != nil && sess.ProviderSubagent != nil {
		promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
	}
	promptSource = citation.PromptDisplayText(promptSource)
	if agentproto.IsSubagentActiveStatus(status) {
		if progress := strings.TrimSpace(meta.Progress); progress != "" {
			return SubagentMiddleTruncate(progress, 68)
		}
		if status == agentproto.SubagentStatusWaiting {
			return tx.AgentSubagentWaitingApproval()
		}
		if clean := agentproto.CleanSubagentResultPreview(promptSource, 120); clean != "" {
			return SubagentMiddleTruncate(clean, 68)
		}
	}
	rawResult := meta.Result
	if rawResult == "" && sess != nil && sess.ProviderSubagent != nil {
		rawResult = sess.ProviderSubagent.Result
	}
	if rawResult == "" && it != nil {
		rawResult = it.Text
	}
	if rawResult == "" {
		rawResult = promptSource
	}
	if clean := agentproto.CleanSubagentResultPreview(rawResult, 120); clean != "" {
		return SubagentMiddleTruncate(clean, 72)
	}
	return SubagentStatusLabel(tx, status)
}

// SubagentTiming computes start/end timestamps, elapsed milliseconds, and active flag.
func SubagentTiming(nowMs int64, it *RenderItem, meta agentproto.SubagentStateMeta, sess *agentproto.Session, status string) (startMs, endMs, elapsedMs int64, active bool) {
	startMs = meta.StartedAtMs
	if startMs <= 0 && it != nil {
		startMs = it.StartedAtMs
	}
	if startMs <= 0 && sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.StartedAt != nil {
		startMs = *sess.ProviderSubagent.StartedAt
	}
	if startMs <= 0 && sess != nil {
		startMs = sess.CreatedAt
	}

	endMs = meta.CompletedAtMs
	if endMs <= 0 && it != nil {
		endMs = it.CompletedAtMs
	}
	if endMs <= 0 && sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.CompletedAt != nil {
		endMs = *sess.ProviderSubagent.CompletedAt
	}

	active = agentproto.IsSubagentActiveStatus(status)
	if active {
		if startMs > 0 && nowMs > startMs {
			elapsedMs = nowMs - startMs
		}
		return startMs, 0, elapsedMs, true
	}
	if it != nil && it.DurationMs > 0 {
		return startMs, endMs, it.DurationMs, false
	}
	if startMs > 0 && endMs > startMs {
		return startMs, endMs, endMs - startMs, false
	}
	return startMs, endMs, 0, false
}

// SubagentProviderIcon selects the brand icon matching a subagent's engine or model.
func SubagentProviderIcon(model, engine string) kit.IconRef {
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	lowerEngine := strings.ToLower(strings.TrimSpace(engine))
	switch {
	case strings.Contains(lowerEngine, "antigravity"):
		return kit.AntigravityBrandIcon
	case strings.Contains(lowerModel, "claude"):
		return kit.ClaudeCodeBrandIcon
	case strings.Contains(lowerModel, "opencode"):
		return kit.OpenCodeBrandIcon
	default:
		return kit.CodexBrandIcon
	}
}

// renderHelperMark says who a helper is and how it stands: its character, or a
// dot for a workflow of an engine, which has no seed.
func renderHelperMark(c *ui.Context, p kit.Palette, tones kit.AgentTones, seed, status string, size float32) {
	if seed == "" {
		kit.RenderStatusDot(c, 6, SubagentStatusTone(p, tones, status))
		return
	}
	kit.RenderHelperFace(c, seed, status, size)
}

// helperSeedOf is the seed of a session that works for a chat, empty for a
// workflow of an engine.
func helperSeedOf(sess *agentproto.Session) string {
	if IsWorkflowSession(*sess) {
		return ""
	}
	return kit.HelperSeed(sess)
}

// SubagentMetaForItem resolves the subagent metadata and matching active child Session for it.
func (ctrl *Controller) SubagentMetaForItem(it *RenderItem) (agentproto.SubagentStateMeta, *agentproto.Session) {
	var meta agentproto.SubagentStateMeta
	if it != nil && len(it.Subagents) > 0 {
		meta = it.Subagents[0]
	}
	if ctrl != nil {
		if sess, ok := ctrl.ResolveSubagentSession(meta.SessionID, meta.ThreadID); ok {
			return meta, &sess
		}
	}
	return meta, nil
}

type subagentTooltipArgs struct {
	t            *ui.Theme
	p            kit.Palette
	tones        kit.AgentTones
	tx           locales.Messages
	rowKey       string
	title        string
	model        string
	effort       string
	statusLabel  string
	elapsedLabel string
	branch       string
	worktree     string
	envLabel     string
	blockID      string
	promptSource string
	resultSource string
	status       string
	// seed is empty for a workflow of an engine.
	seed string
}

const (
	subagentCardDelay       = 600 * time.Millisecond
	subagentCardCloseGrace  = 180 * time.Millisecond
	subagentCardCompactW    = float32(320)
	subagentCardExpandedW   = float32(480)
	subagentCardCompactH    = float32(360)
	subagentCardPromptLines = 5
	subagentCardResultLines = 4
)

// subagentCardState keeps one subagent hover card open across frames: the
// pointer crosses the gap between the row and the card, and an expanded
// card stays put while it is read.
type subagentCardState struct {
	hoverSince time.Time
	closeAt    time.Time
	shown      bool
	dismissed  bool
	expanded   bool
	pinned     bool
	scroll     ui.ScrollState
}

// subagentCardVisible advances the hover and close timers for one card and
// reports whether it should render this frame.
func (ctrl *Controller) subagentCardVisible(c *ui.Context, key string, st *subagentCardState, row ui.Element, rowHovered bool, now time.Time) bool {
	if rowHovered {
		if st.hoverSince.IsZero() {
			st.hoverSince = now
		}
		st.dismissed = false
		st.closeAt = time.Time{}
	} else if st.shown && !st.pinned && st.closeAt.IsZero() && !st.dismissed {
		// The pointer left the row: keep the card for a moment so it can
		// cross the gap onto the card itself.
		st.closeAt = now.Add(subagentCardCloseGrace)
	}
	if row.Pressed() {
		st.dismissed = true
	}

	visible := st.pinned
	if !visible && !st.dismissed {
		if rowHovered {
			if elapsed := now.Sub(st.hoverSince); st.shown || elapsed >= subagentCardDelay {
				visible = true
			} else {
				c.After(subagentCardDelay - elapsed)
			}
		} else if st.shown && !st.closeAt.IsZero() && now.Before(st.closeAt) {
			visible = true
		}
	}
	if !visible {
		if !st.pinned && !rowHovered && (st.closeAt.IsZero() || !now.Before(st.closeAt)) {
			if rem := st.closeAt.Sub(now); rem > 0 {
				c.After(rem)
			}
			delete(ctrl.subagentCards, key)
		}
		return false
	}
	st.shown = true
	return true
}

// subagentCardContentOpts carries what the card's inner column renders.
type subagentCardContentOpts struct {
	st           *subagentCardState
	args         subagentTooltipArgs
	cardKey      string
	expanded     bool
	canExpand    bool
	bodyMax      float32
	bg           ui.Color
	promptSource string
	resultSource string
}

// renderSubagentCardContent draws the card's header, metadata, preview text,
// and expand toggle.
func (ctrl *Controller) renderSubagentCardContent(c *ui.Context, o subagentCardContentOpts) {
	st, args, cardKey := o.st, o.args, o.cardKey
	p, tones, tx := args.p, args.tones, args.tx
	expanded, canExpand, bodyMax, bg := o.expanded, o.canExpand, o.bodyMax, o.bg
	promptSource, resultSource := o.promptSource, o.resultSource
	divider := p.Border.Alpha(0.7)

	metaParts := []string{args.statusLabel}
	if modelLine := strings.TrimSpace(args.model); modelLine != "" {
		if args.effort != "" {
			modelLine += " · " + args.effort
		}
		metaParts = append(metaParts, modelLine)
	}
	if args.envLabel != "" {
		metaParts = append(metaParts, args.envLabel)
	}
	var loc []string
	if args.branch != "" {
		loc = append(loc, tx.AgentSubagentBranchLabel()+": "+args.branch)
	}
	if args.worktree != "" {
		loc = append(loc, tx.AgentSubagentWorktreeLabel()+": "+SubagentMiddleTruncate(args.worktree, 40))
	}

	renderBody := func() {
		if promptSource != "" && promptSource != resultSource {
			ctrl.renderSubagentCardPreview(c, subagentCardPreviewOpts{
				blockID: args.blockID, source: promptSource, tone: tones.Tertiary,
				maxLines: subagentCardPromptLines, accent: p.Accent.Alpha(0.35), fadeBg: bg,
				expanded: expanded,
			})
		}
		if resultSource != "" {
			if promptSource != "" && promptSource != resultSource {
				ui.Box(c).FillWidth().Height(1).Background(divider)
			}
			ctrl.renderSubagentCardPreview(c, subagentCardPreviewOpts{
				blockID: args.blockID, source: resultSource, tone: tones.Secondary,
				maxLines: subagentCardResultLines, fadeBg: bg, expanded: expanded,
			})
		}
	}

	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		renderHelperMark(c, p, tones, args.seed, args.status, 18)
		if md, ok := ctrl.renderAgentLine(c, args.blockID, args.title, p.Text); ok {
			md.Grow(1).Shrink(1).MinWidth(0)
		} else {
			ui.Text(c, cleanAgentLabel(args.title)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).
				Grow(1).Shrink(1).MinWidth(0)
		}
		if args.elapsedLabel != "" {
			ui.Text(c, args.elapsedLabel).FontSize(kit.FontCaption).TextColor(tones.Tertiary).
				FontFeatures("tnum").SingleLine().Shrink(0)
		}
	})
	ui.Text(c, strings.Join(metaParts, " · ")).FontSize(kit.FontCaption).TextColor(tones.Secondary).
		SingleLine().Ellipsis("…").MinWidth(0)
	if len(loc) > 0 {
		ui.Text(c, strings.Join(loc, " · ")).FontSize(kit.FontCaption).TextColor(tones.Tertiary).
			SingleLine().Ellipsis("…").MinWidth(0)
	}
	if expanded {
		ui.Scroll(c.Key("subagent-card-scroll-"+cardKey)).FillWidth().
			MaxHeight(bodyMax).TrackScroll(&st.scroll).ScrollbarAxes(false, true).
			Children(func() {
				ui.Column(c).FillWidth().MinWidth(0).Gap(8).Children(renderBody)
			})
	} else {
		ui.Column(c).FillWidth().MinWidth(0).Gap(8).Children(renderBody)
	}
	if canExpand {
		toggleLabel := tx.AgentSubagentCardExpand()
		if expanded {
			toggleLabel = tx.AgentSubagentCardCollapse()
		}
		ui.Row(c).FillWidth().Children(func() {
			toggle := ui.ButtonBase(c.Key("subagent-card-toggle-"+cardKey)).
				Padding(2, 7).Radius(6).Background(p.Accent.Alpha(0.08)).
				Label(toggleLabel).Shrink(0)
			toggle.Children(func() {
				ui.Text(c, toggleLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
			})
			toggle.OnClick(func() {
				s, found := ctrl.subagentCards[cardKey]
				if !found {
					s = &subagentCardState{}
					if ctrl.subagentCards == nil {
						ctrl.subagentCards = make(map[string]*subagentCardState)
					}
					ctrl.subagentCards[cardKey] = s
				}
				s.expanded = !s.expanded
				s.pinned = s.expanded
				if !s.expanded {
					s.scroll = ui.ScrollState{}
				}
				c.Services().Invalidate()
			})
		})
	}
}

// renderSubagentCard shows a compact preview card beside a subagent row.
// The preview stays small; "show full text" expands the same card in place
// into a scrollable reader instead of navigating away.
func (ctrl *Controller) renderSubagentCard(c *ui.Context, row ui.Element, args subagentTooltipArgs) {
	if ctrl == nil || c == nil || !row.Valid() {
		return
	}
	key := args.blockID + "\x00" + args.rowKey
	rowHovered := row.Hovered()
	st, ok := ctrl.subagentCards[key]
	if !ok {
		if !rowHovered {
			return
		}
		st = &subagentCardState{}
		if ctrl.subagentCards == nil {
			ctrl.subagentCards = make(map[string]*subagentCardState)
		}
		ctrl.subagentCards[key] = st
	}

	now := c.Now()
	if !ctrl.subagentCardVisible(c, key, st, row, rowHovered, now) {
		return
	}

	t, p := args.t, args.p
	cardKey := key
	promptSource := strings.TrimSpace(args.promptSource)
	resultSource := strings.TrimSpace(args.resultSource)
	promptTruncated := promptSource != "" && promptSource != resultSource &&
		ctrl.subagentCardPreviewTruncated(c, promptSource, subagentCardPromptLines)
	resultTruncated := resultSource != "" && ctrl.subagentCardPreviewTruncated(c, resultSource, subagentCardResultLines)
	canExpand := promptTruncated || resultTruncated
	expanded := st.expanded && canExpand
	st.expanded, st.pinned = expanded, expanded

	_, winH := c.Size()
	maxW, maxH := subagentCardCompactW, subagentCardCompactH
	bodyMax := float32(0)
	if expanded {
		maxW = subagentCardExpandedW
		maxH = max(float32(260), min(float32(620), winH-24))
		bodyMax = max(float32(120), min(float32(440), maxH-180))
	}

	surf := ctrl.host.AgentSurfaces(t, p)
	bg := surf.PopoverBg
	bg.A = 255
	disableMotion := ctrl.host.MotionDisabled(c)
	var panel ui.Element
	ui.Overlay(c, func() {
		panel = ui.Column(c.Key("subagent-card-"+cardKey)).
			Role(ui.RolePopup).Label(cleanAgentLabel(args.title)).
			MinWidth(260).MaxWidth(maxW).MaxHeight(maxH).
			Padding(10, 12).Gap(6).Radius(10).
			Background(bg).Border(1, surf.PopoverBorder).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
			AttachTo(row, ui.AnchorTopEnd, ui.AnchorTopStart).
			Margin(0, 0, 0, 8).AttachEdgeMargin(8).
			TransformOrigin(0, 0.2)
		// An overlay panel takes the pointer only once it is clickable; the
		// card must keep the hover while the pointer is on it, and the toggle
		// inside it must take its own clicks.
		panel.OnClick(func() {})
		if !disableMotion {
			glide := ui.Animation{Spring: ui.SpringOptions{Duration: 170 * time.Millisecond, Bounce: 0.04, Precision: 0.25}}
			panel.Transition(ui.ElementTransition{
				Position:     true,
				Size:         true,
				Animation:    &glide,
				ExitDuration: 90 * time.Millisecond,
				ExitEase:     kit.MotionEaseOut,
				Enter:        &ui.Motion{X: -5, Scale: 0.97, Opacity: 0},
				Exit:         &ui.Motion{X: -3, Scale: 0.98, Opacity: 0},
			})
		}
		panel.Children(func() {
			ctrl.renderSubagentCardContent(c, subagentCardContentOpts{
				st: st, args: args, cardKey: cardKey, expanded: expanded,
				canExpand: canExpand, bodyMax: bodyMax, bg: bg,
				promptSource: promptSource, resultSource: resultSource,
			})
		})
	})

	panelHovered := kit.TouchHover(c, panel)
	if st.pinned {
		if panel.OverlayShortcut(0, ui.KeyEscape) || panel.PressedOutside() {
			delete(ctrl.subagentCards, key)
			return
		}
	}
	if panelHovered {
		st.closeAt = time.Time{}
	} else if !rowHovered && !st.pinned {
		if st.closeAt.IsZero() {
			st.closeAt = now.Add(subagentCardCloseGrace)
		}
		if rem := st.closeAt.Sub(now); rem > 0 {
			c.After(rem)
		}
	}
}

type subagentCardPreviewOpts struct {
	blockID  string
	source   string
	tone     ui.Color
	maxLines int
	accent   ui.Color
	fadeBg   ui.Color
	expanded bool
}

// renderSubagentCardPreview draws a bounded Markdown excerpt, or the whole
// text when expanded. A long excerpt fades out at its last line instead of
// stopping mid-line with no sign that more follows.
func (ctrl *Controller) renderSubagentCardPreview(c *ui.Context, opts subagentCardPreviewOpts) {
	source := citation.PromptDisplayText(strings.TrimSpace(opts.source))
	if source == "" {
		return
	}
	maxLines := opts.maxLines
	if opts.expanded {
		maxLines = 0
	}
	ui.Box(c).FillWidth().MinWidth(0).Children(func() {
		preview := ui.Box(c).FillWidth().MinWidth(0)
		if opts.accent.A != 0 {
			preview.Padding(0, 0, 0, 8).
				BorderWidth(0, 0, 0, 2).BorderColor(opts.accent)
		}
		preview.Children(func() {
			if _, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
				BlockID: opts.blockID, Source: source, Tone: opts.tone, ToneOverride: true,
				Preview: true, MaxLines: maxLines,
			}); !ok {
				txt := ui.Text(c, agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0)).
					FontSize(kit.FontCaption).TextColor(opts.tone)
				if maxLines > 0 {
					txt = txt.MaxLines(maxLines).Ellipsis("…")
				}
				txt.FillWidth().MinWidth(0)
			}
		})
		if maxLines <= 0 || !ctrl.subagentCardPreviewTruncated(c, source, maxLines) {
			return
		}
		lineH := ctrl.host.ScaledDocFont(kit.FontCaption) * 1.5
		fadeLeft := float32(0)
		if opts.accent.A != 0 {
			fadeLeft = 10
		}
		ui.Box(c).Absolute().Left(fadeLeft).Right(0).Bottom(0).Height(lineH).
			IgnoreInput(true).AccessHidden(true).
			LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
				{Color: opts.fadeBg.Alpha(0), At: 0},
				{Color: opts.fadeBg, At: 0.85},
			}})
	})
}

func (ctrl *Controller) subagentCardPreviewTruncated(c *ui.Context, source string, maxLines int) bool {
	clean := agentproto.CleanSubagentResultPreview(source, 0)
	if clean == "" {
		return false
	}
	if strings.Count(source, "\n\n") >= maxLines {
		return true
	}
	fontSize := ctrl.host.ScaledDocFont(kit.FontCaption)
	lineH := fontSize * 1.5
	width := subagentCardCompactW - 24 - 10
	_, h := c.MeasureText(width, ui.Span{Text: clean, Size: fontSize})
	return h > float32(maxLines)*lineH-lineH*0.5
}

// SubagentEffectiveEngine infers the provider engine for a subagent item or linked Session.
func SubagentEffectiveEngine(meta agentproto.SubagentStateMeta, sess *agentproto.Session) string {
	if sess != nil {
		if eng := strings.TrimSpace(sess.EffectiveEngine()); eng != "" {
			return eng
		}
	}
	lowerID := strings.ToLower(strings.TrimSpace(meta.SubagentID))
	if strings.HasPrefix(lowerID, "antigravity:") || strings.HasPrefix(lowerID, "agy:") {
		return agentproto.EngineAntigravity
	}
	if strings.HasPrefix(lowerID, "claude:") || strings.HasPrefix(lowerID, "claudecode:") {
		return agentproto.EngineClaude
	}
	return agentproto.EngineCodex
}

type subagentRowView struct {
	meta           agentproto.SubagentStateMeta
	sess           *agentproto.Session
	status         string
	title          string
	roleTag        string
	model          string
	effort         string
	branch         string
	worktree       string
	envLabel       string
	elapsedLabel   string
	statusLabel    string
	promptSource   string
	previewSource  string
	targetID       string
	blkSessionID   string
	wfSummary      string
	stopTaskID     string
	stopHint       string
	confirmKey     string
	rowKey         string
	seed           string // empty for a workflow of an engine
	active         bool
	canOpen        bool
	isWorkflow     bool
	showStopAction bool
}

func (ctrl *Controller) resolveSubagentRowView(c *ui.Context, args SubagentRowArgs) subagentRowView {
	tx, blockID, it := args.Tx, args.BlockID, args.Item
	meta, sess := ctrl.SubagentMetaForItem(it)
	status := SubagentEffectiveStatus(it, meta, sess)
	title, roleTag := FormatSubagentTimelineTitle(meta, sess, it)
	if !args.TwoColumn && args.GutterMode == 0 {
		title = FormatSubagentDisplayTitle(meta, sess)
	}
	model, effort, branch, worktree, envLabel := meta.Model, meta.ReasoningEffort, meta.Branch, meta.WorktreePath, meta.RemoteEnvironmentLabel
	if sess != nil {
		selection := sess.EffectiveUserSelection()
		model = firstNonEmptyString(model, selection.Model)
		effort = firstNonEmptyString(effort, selection.Effort)
		if sess.ProviderSubagent != nil {
			branch = firstNonEmptyString(branch, sess.ProviderSubagent.Branch)
			worktree = firstNonEmptyString(worktree, sess.ProviderSubagent.WorktreePath)
			envLabel = firstNonEmptyString(envLabel, sess.ProviderSubagent.RemoteEnvironmentLabel)
		}
	}
	_, _, elapsedMs, active := SubagentTiming(c.Now().UnixMilli(), it, meta, sess, status)
	if active && !c.WindowHidden() {
		c.After(time.Second)
	}
	promptSource := strings.TrimSpace(meta.Message)
	if promptSource == "" && sess != nil && sess.ProviderSubagent != nil {
		promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
	}
	previewSource := meta.Result
	if previewSource == "" && sess != nil && sess.ProviderSubagent != nil {
		previewSource = sess.ProviderSubagent.Result
	}
	if previewSource == "" {
		previewSource = firstNonEmptyString(it.Text, promptSource)
	}
	targetID := ""
	if sess != nil && sess.ID != "" {
		targetID = sess.ID
	}
	isWorkflow := IsWorkflowSubagent(meta, sess)
	rowEngine := SubagentEffectiveEngine(meta, sess)
	var blkSessionID string
	if blk, ok := ctrl.host.BlockByID(blockID); ok {
		blkSessionID = blk.SessionID
		if sess == nil && blkSessionID != "" {
			if parentSess, found := ctrl.host.FindSession(blkSessionID); found && strings.TrimSpace(parentSess.EffectiveEngine()) != "" {
				lowerID := strings.ToLower(strings.TrimSpace(meta.SubagentID))
				if !strings.HasPrefix(lowerID, "antigravity:") && !strings.HasPrefix(lowerID, "agy:") &&
					!strings.HasPrefix(lowerID, "claude:") && !strings.HasPrefix(lowerID, "claudecode:") {
					rowEngine = parentSess.EffectiveEngine()
				}
			}
		}
	}
	stopTaskID := strings.TrimSpace(meta.SubagentID)
	if strings.HasPrefix(strings.ToLower(stopTaskID), "claude:") {
		stopTaskID = strings.TrimSpace(stopTaskID[len("claude:"):])
	} else if strings.HasPrefix(strings.ToLower(stopTaskID), "claudecode:") {
		stopTaskID = strings.TrimSpace(stopTaskID[len("claudecode:"):])
	}
	if stopTaskID == "" {
		stopTaskID = strings.TrimSpace(it.ID)
	}
	stopSID := ctrl.host.BlockWorkspaceServerID(blockID)
	if stopSID == ctrl.host.LocalServerID() && sess != nil && sess.ProjectID != "" && sess.ProjectHost == "" {
		stopSID, _ = ctrl.host.SplitServerEntityID(sess.ProjectID)
	}
	stopHint, seed := tx.AgentSubagentStopHint(), firstNonEmptyString(kit.SubagentSeed(meta), it.ID)
	if sess != nil {
		seed = kit.HelperSeed(sess)
	}
	if isWorkflow {
		stopHint, seed = tx.AgentWorkflowStopHint(), ""
	}
	return subagentRowView{
		meta: meta, sess: sess, status: status, title: title, roleTag: roleTag,
		model: model, effort: effort, branch: branch, worktree: worktree, envLabel: envLabel,
		elapsedLabel: ctrl.host.FormatWorkDuration(elapsedMs), statusLabel: SubagentStatusLabel(tx, status),
		promptSource: promptSource, previewSource: previewSource, targetID: targetID, blkSessionID: blkSessionID,
		wfSummary:  WorkflowProgressSummary(tx, EffectiveSubagentWorkflow(meta, sess)),
		stopTaskID: stopTaskID, stopHint: stopHint, confirmKey: blockID + ":subagent:" + stopTaskID,
		rowKey: firstNonEmptyString(it.ID, targetID, "item"), seed: seed, active: active, canOpen: targetID != "",
		isWorkflow: isWorkflow, showStopAction: active && stopTaskID != "" && ctrl.host.SupportsStopTask(stopSID, rowEngine),
	}
}

// renderSubagentRowGutter draws what a row starts with: the helper's character,
// or how a workflow of an engine stands.
func (ctrl *Controller) renderSubagentRowGutter(
	c *ui.Context, args SubagentRowArgs, v subagentRowView, rowFont float32, dark, disableMotion bool,
) {
	if v.seed != "" {
		ui.Box(c).Margin(0, 4, 0, 0).Shrink(0).Children(func() { kit.RenderHelperFace(c, v.seed, v.status, 16) })
		return
	}
	p, tones := args.Palette, args.Tones
	_, secondary, tertiary := kit.PixelAccents(dark, p)
	switch {
	case args.GutterMode == 1:
		ui.Box(c).Width(20).Height(18).Center().Shrink(0).Children(func() {
			switch {
			case v.status == agentproto.SubagentStatusSpawning || v.status == agentproto.SubagentStatusRunning:
				base := secondary.Mix(tertiary, 0.45)
				hi := tertiary.Mix(ui.RGB(255, 255, 255), 0.30)
				kit.RenderPixelStateDot(c, 6, base, hi, true, disableMotion)
			case v.status == agentproto.SubagentStatusWaiting:
				kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.RGB(255, 255, 255), 0.30), true, disableMotion)
			case v.status == agentproto.SubagentStatusFailed:
				kit.RenderPixelStateDot(c, 6, p.Danger, p.Danger.Mix(p.Warning, 0.25), false, disableMotion)
			default:
				ui.Box(c).Size(3, 3).Background(tones.Tertiary.Alpha(0.45))
			}
		})
	case args.GutterMode == 2:
		nodeGutter := ui.Box(c.Key("trace-status")).Absolute().Left(-14).Top(0).Bottom(0).
			Width(12).Center().IgnoreInput(true).AccessHidden(true)
		nodeGutter.Children(func() {
			switch {
			case v.status == agentproto.SubagentStatusFailed:
				ui.Box(c).Size(10, 10).Radius(5).Center().Background(p.Canvas).Children(func() {
					kit.RenderPixelStateDot(c, 6, p.Danger, p.Danger.Mix(p.Warning, 0.25), false, disableMotion)
				})
			case v.status == agentproto.SubagentStatusWaiting:
				ui.Box(c).Size(10, 10).Radius(5).Center().Background(p.Canvas).Children(func() {
					kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.RGB(255, 255, 255), 0.30), true, disableMotion)
				})
			case v.status == agentproto.SubagentStatusSpawning || v.status == agentproto.SubagentStatusRunning:
				base := secondary.Mix(tertiary, 0.45)
				hi := tertiary.Mix(ui.RGB(255, 255, 255), 0.30)
				ui.Box(c).Size(10, 10).Radius(5).Center().Background(p.Canvas).Children(func() {
					kit.RenderPixelStateDot(c, 6, base, hi, true, disableMotion)
				})
			default:
				ui.Box(c).Size(10, 10).Radius(5).Center().Background(p.Canvas).Children(func() {
					ui.Box(c).Size(4, 4).Background(tones.Tertiary.Alpha(0.55))
				})
			}
		})
	case v.active:
		ctrl.host.RenderTimelineLoader(c, v.blkSessionID, rowFont, dark, p, disableMotion)
	case args.GutterMode == 3:
		ui.Box(c).Size(16, 16).Margin(0, 3, 0, 0).Center().Shrink(0).Children(func() {
			dotCol := tones.Tertiary.Alpha(0.45)
			if v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting {
				dotCol = SubagentStatusTone(p, tones, v.status)
			}
			ui.Box(c).Size(4, 4).Background(dotCol)
		})
	case v.status == agentproto.SubagentStatusFailed || v.status == agentproto.SubagentStatusWaiting:
		dotCol := SubagentStatusTone(p, tones, v.status)
		var gutter ui.Element
		if args.TwoColumn && args.GutterMode == 0 {
			gutter = ui.Box(c.Key("trace-status")).Absolute().Left(-16).Top(0).Bottom(0).
				Width(10).Center().IgnoreInput(true).AccessHidden(true)
		} else {
			gutter = ctrl.host.TraceStatusGutter(c)
		}
		gutter.Children(func() {
			kit.RenderPixelStateDot(c, 6, dotCol, dotCol.Mix(ui.RGB(255, 255, 255), 0.25), v.status == agentproto.SubagentStatusWaiting, disableMotion)
		})
	}
}

// RenderSubagentRow draws a single subagent timeline row with click-to-open companion navigation.
func (ctrl *Controller) RenderSubagentRow(c *ui.Context, args SubagentRowArgs) {
	if ctrl == nil || args.Item == nil {
		return
	}
	t, p, tones, tx, blockID := args.Theme, args.Palette, args.Tones, args.Tx, args.BlockID
	v := ctrl.resolveSubagentRowView(c, args)
	minHeight := kit.WorkspaceControlSize(c, 26)
	rowFont := ctrl.host.ScaledDocFont(kit.FontReading)
	if args.TwoColumn {
		rowFont = ctrl.host.ScaledDocFont(kit.FontBody)
		if args.GutterMode != 1 {
			minHeight = kit.WorkspaceControlSize(c, 23)
		}
	}
	dark := t.Dark
	disableMotion := ctrl.host.MotionDisabled(c)
	rowWrap := ui.Column(c.Key("subagent-row-wrap-" + v.rowKey)).FillWidth().MinWidth(0).Gap(0)
	rowWrap.Children(func() {
		rowBar := ui.Row(c.Key("subagent-row-bar-" + v.rowKey)).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center)
		rowBarHovered := rowBar.Hovered()
		showStop := v.showStopAction && (!args.HoverStop || rowBarHovered || kit.UsesTouchControls(c) || ctrl.host.IsStopTaskConfirming(c, v.confirmKey))
		rowBar.Children(func() {
			row, hovered, pressed := ctrl.buildSubagentRowElement(c, subagentRowElemArgs{
				p: p, tx: tx, rowKey: "subagent-row-" + v.rowKey, title: cleanAgentLabel(v.title), statusText: v.statusLabel,
				blockID: blockID, targetID: v.targetID, canOpen: v.canOpen, isWorkflow: v.isWorkflow,
				minHeight: minHeight, twoColumn: args.TwoColumn, gutterMode: args.GutterMode,
				flushRight: !showStop,
			})
			activeRow := hovered || pressed
			labelCol := ctrl.host.TraceLabelColor(dark, p, activeRow)
			if args.TwoColumn && args.GutterMode == 1 {
				labelCol = p.Text.Alpha(0.60)
				if activeRow {
					labelCol = p.Text.Alpha(0.84)
				}
			}
			metaCol := ctrl.host.TraceMetaColor(dark, p, activeRow)
			row.Children(func() {
				ctrl.renderSubagentRowGutter(c, args, v, rowFont, dark, disableMotion)
				ctrl.renderSubagentRowFields(c, args, v, rowFont, labelCol, metaCol)
			})
			ctrl.renderSubagentCard(c, row, subagentTooltipArgs{
				t: t, p: p, tones: tones, tx: tx, title: v.title, model: v.model, effort: v.effort,
				rowKey:      v.rowKey,
				statusLabel: v.statusLabel, elapsedLabel: v.elapsedLabel, branch: v.branch, worktree: v.worktree,
				envLabel: v.envLabel, blockID: blockID, promptSource: v.promptSource, resultSource: v.previewSource, status: v.status, seed: v.seed,
			})
			if showStop {
				ctrl.host.RenderStopTaskButton(c, StopTaskButtonOpts{
					Palette: p, Tones: tones, Tx: tx,
					KeyPrefix: "subagent-row-stop-" + v.rowKey, ConfirmKey: v.confirmKey,
					Hint: v.stopHint, PadX: 8, DisableMotion: disableMotion,
					OnConfirm: func() { ctrl.host.StopClaudeTaskForSession(blockID, v.stopTaskID) },
				})
			}
		})
	})
}
