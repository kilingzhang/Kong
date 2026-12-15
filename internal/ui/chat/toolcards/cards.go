package toolcards

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func firstSingleLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

func cardItemKey(item *Item) string {
	if item == nil {
		return ""
	}
	if item.ItemKey != "" {
		return item.ItemKey
	}
	return item.ID
}

// ToolCopyAction builds a copy action for non-empty payloads.
func ToolCopyAction(key, tooltip, payload string) (CardAction, bool) {
	if strings.TrimSpace(payload) == "" {
		return CardAction{}, false
	}
	return CardAction{
		Kind:    "copy",
		Key:     key,
		Tooltip: tooltip,
		Payload: payload,
	}, true
}

type floatActionsOpts struct {
	p            kit.Palette
	tones        kit.AgentTones
	ct           kit.CardPalette
	sv           SessionView
	itemID       string
	hasScrollbar bool
	cardHovered  bool
	actions      []CardAction
}

func renderToolCardFloatingActions(c *ui.Context, o floatActionsOpts) {
	p, tones, ct, sv, itemID, hasScrollbar, cardHovered, actions :=
		o.p, o.tones, o.ct, o.sv, o.itemID, o.hasScrollbar, o.cardHovered, o.actions
	if len(actions) == 0 {
		return
	}
	rightInset := float32(4)
	if hasScrollbar {
		rightInset = 10
	}
	anyCopied := false
	for _, act := range actions {
		if act.Kind == "copy" && toolCopyActive(c, sv, act.Key) {
			anyCopied = true
		}
	}
	actsRow := ui.Row(c.Key("tool-float-acts-" + itemID)).Padding(1).Gap(1).Radius(6).
		AlignItems(ui.Center).Absolute().Top(3).Right(rightInset).ZIndex(5)
	touch := kit.UsesTouchControls(c)
	btnSize := float32(22)
	if touch {
		btnSize = 36
	}
	showActs := touch || cardHovered || actsRow.Hovered() || anyCopied
	shadowA := float32(0.05)
	if c.Theme().Dark {
		shadowA = 0.10
	}
	actsRow.Background(ct.FloatBg).Border(0.5, ct.Sep)
	if !kit.UsesTouchControls(c) {
		actsRow.Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, shadowA))
	}
	if kit.MotionContextDisabled(c) {
		if showActs {
			actsRow.Opacity(1)
		} else {
			actsRow.Opacity(0)
		}
	} else {
		pose := ui.Pose{Fade: 1, Y: 2}
		if showActs {
			pose = ui.Pose{Fade: 0, Y: 0}
		}
		actsRow.AnimatePose(pose, kit.MotionMicroAnim(kit.MotionContextMode(c)))
	}
	actsRow.Children(func() {
		for _, act := range actions {
			switch act.Kind {
			case "open":
				btn := ui.ButtonBase(c.Key("tool-open-"+act.Key)).Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
					Label(act.Label).Tooltip(act.Tooltip)
				openCol := tones.Secondary
				if btn.Pressed() {
					btn.Background(p.Pressed)
					openCol = p.Text
				} else if kit.TouchHover(c, btn) {
					btn.Background(p.Hover)
					openCol = p.Text
				}
				kit.ApplyHoverColorTransition(c, btn)
				kit.ApplyTouchPressScale(c, btn, 0.90, kit.MotionContextDisabled(c))
				btn.Children(func() {
					kit.ExternalOpenIcon.StandardView(c, openCol)
				})
				if act.OnOpen != nil {
					onOpen := act.OnOpen
					btn.OnClick(func() {
						kit.PlayTouchHapticSelection(c)
						onOpen()
					})
				}
			case "copy":
				renderToolCardCopyButton(c, p, tones, sv, act.Key, act.Tooltip, act.Payload)
			}
		}
	})
}

// RenderToolCard renders a specialized tool card with compact-first disclosure
// and an optional "Show more" / "Show less" footer.
func (ctrl *Controller) RenderToolCard(c *ui.Context, args CardArgs) {
	t, p, tones, tx, blockID, sv, projectRoot, item, image :=
		args.T, args.P, args.Tones, args.Tx, args.BlockID, args.Session, args.ProjectRoot, args.Item, args.Image
	ct := ctrl.host.CardColors(t, p, tones)
	failed := item.Status != "interrupted" && (item.Status == "failed" || (item.ExitCode != nil && *item.ExitCode != 0))
	itemKey := cardItemKey(item)
	full := sv.IsToolFullExpanded(itemKey, item.ID)

	isShellCard := item.Kind == "command"
	if isShellCard {
		if cmdKind, _ := ClassifyCommandCard(item); cmdKind != "command" {
			isShellCard = false
		}
	}
	cardBg, cardBorder, cardBorderW := tones.CardBg, tones.CardBorder, float32(0.5)
	if isShellCard {
		if t.Dark {
			cardBg = p.Text.Alpha(0.028)
			cardBorder = p.Text.Alpha(0.11)
		} else {
			cardBg = p.Text.Alpha(0.016)
			cardBorder = p.Text.Alpha(0.08)
		}
		cardBorderW = 0.5
	}
	card := ui.Column(c.Key("tool-card-"+itemKey)).Radius(12).MinHeight(30).FillWidth().
		Background(cardBg).Border(cardBorderW, cardBorder).MinWidth(0).Shrink(0).Clip()
	if !t.Dark {
		card.Shadow(0, 1, 3, 0, ui.RGBA(15, 18, 30, 0.032))
	}
	ctrl.host.TrackDisclosureAnchor(blockID, "tool-more:"+itemKey, card)
	cardHovered := card.Hovered()

	moreProg := ctrl.host.AgentProgress(card, "tool-more", full, c)
	if (full && moreProg < 0.999) || (!full && moreProg > 0.005) {
		ctrl.host.SetDisclosureAnimating(blockID)
	}
	showFullBody := full || moreProg > 0.005

	card.Children(func() {
		if strings.TrimSpace(item.ApprovalOutcome) != "" {
			renderToolOutcomeRow(c, p, tones, ct, tx, item)
		}

		prepArgs := cardPrepArgs{
			t: t, p: p, tones: tones, ct: ct, tx: tx,
			blockID: blockID, sv: sv, projectRoot: projectRoot, item: item,
			image: image, failed: failed, cardHovered: cardHovered, showFullBody: showFullBody,
		}
		var prep CardPrep
		isSecretAnswered := item.ApprovalOutcome == "answered" &&
			(item.Kind == "user_input" || item.Kind == "userInput" ||
				strings.Contains(strings.ToLower(item.Query), `"issecret":true`))
		if !isSecretAnswered {
			prep = ctrl.prepareToolCardStep(c, prepArgs, args.TraceMdOpts)
		}

		if prep.RenderHeader != nil {
			prep.RenderHeader()
		}

		sessID := ctrl.host.BlockSessionID(blockID)
		floatInBodyHost := !prep.StickyTop && len(prep.Actions) > 0 && prep.RenderBody != nil
		if prep.RenderBody != nil {
			ui.Column(c.Key("tool-body-host-" + itemKey)).FillWidth().MinWidth(0).Shrink(0).Children(func() {
				ctrl.renderToolBodyArea(c, prepArgs, prep, isShellCard, moreProg)
				if floatInBodyHost {
					hasScrollbar := (showFullBody || prep.ScrollAlways) && sv.ToolScrollState(itemKey).MaxY > 2
					renderToolCardFloatingActions(c, floatActionsOpts{
						p: p, tones: tones, ct: ct, sv: sv, itemID: itemKey,
						hasScrollbar: hasScrollbar, cardHovered: cardHovered, actions: prep.Actions,
					})
				}
			})
		} else if item.DetailTruncated {
			ui.Box(c.Key("tool-pull-empty-"+itemKey)).Padding(6, 10).FillWidth().MinWidth(0).Children(func() {
				sv.RenderItemPullStatus(c, PullStatusArgs{T: t, P: p, Tones: tones, Tx: tx, SessionID: sessID, Session: sv, Item: item, Key: "tool-empty-" + itemKey})
			})
		}

		if item.Completed && !failed && len(item.Media) == 0 && (item.Kind == "command" || item.Kind == "mcp_tool") {
			ctrl.renderToolOutputMedia(c, card, toolMediaArgs{
				p: p, tones: tones, tx: tx, blockID: blockID, projectRoot: projectRoot, item: item,
			})
		}

		if item.DetailTruncated && prep.RenderBody != nil {
			ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
			ui.Box(c.Key("tool-pull-foot-"+itemKey)).Padding(3, 10).FillWidth().Background(ct.FooterBg).MinWidth(0).Children(func() {
				sv.RenderItemPullStatus(c, PullStatusArgs{T: t, P: p, Tones: tones, Tx: tx, SessionID: sessID, Session: sv, Item: item, Key: "tool-foot-" + itemKey})
			})
		}

		if prep.HasMore {
			ctrl.renderToolMoreFooter(c, card, toolMoreFooterOpts{
				p: p, tones: tones, ct: ct, tx: tx,
				sv: sv, blockID: blockID, sessID: sessID, itemKey: itemKey,
				item: item, full: full, hiddenLines: prep.HiddenLines,
			})
		}

		if !floatInBodyHost && !prep.StickyTop && len(prep.Actions) > 0 {
			hasScrollbar := showFullBody && sv.ToolScrollState(itemKey).MaxY > 2
			renderToolCardFloatingActions(c, floatActionsOpts{
				p: p, tones: tones, ct: ct, sv: sv, itemID: itemKey,
				hasScrollbar: hasScrollbar, cardHovered: cardHovered, actions: prep.Actions,
			})
		}
	})
}

type toolMoreFooterOpts struct {
	p           kit.Palette
	tones       kit.AgentTones
	ct          kit.CardPalette
	tx          locales.Messages
	sv          SessionView
	blockID     string
	sessID      string
	itemKey     string
	item        *Item
	full        bool
	hiddenLines int
}

func (ctrl *Controller) renderToolMoreFooter(c *ui.Context, card ui.Element, o toolMoreFooterOpts) {
	p, tones, ct, tx := o.p, o.tones, o.ct, o.tx
	sv, blockID, sessID, itemKey, item, full, hiddenLines := o.sv, o.blockID, o.sessID, o.itemKey, o.item, o.full, o.hiddenLines
	services := c.Services()
	ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
	var moreLabel string
	switch {
	case full:
		moreLabel = tx.AgentToolShowLess()
	case hiddenLines > 0:
		moreLabel = tx.AgentToolShowMoreLines(hiddenLines)
	default:
		moreLabel = tx.AgentToolShowMore()
	}
	moreBtn := ui.ButtonBase(c.Key("tool-more-btn-"+itemKey)).Height(kit.WorkspaceControlSize(c, 26)).FillWidth().Padding(0, 10).
		Gap(5).AlignItems(ui.Center).Justify(ui.Center).MinWidth(0).Label(moreLabel)
	if moreBtn.Pressed() {
		moreBtn.Background(p.Pressed)
	} else if moreBtn.Hovered() {
		moreBtn.Background(p.Hover)
	} else {
		moreBtn.Background(ct.FooterBg)
	}
	kit.ApplyHoverColorTransition(c, moreBtn)
	moreBtn.Children(func() {
		chev := kit.AgentMoreChevDn
		if full {
			chev = kit.AgentMoreChevUp
		}
		kit.ApplyIconSwapTransition(c, chev.StandardView(c, tones.Secondary)).Shrink(0)
		kit.ApplyContentMorphTransition(c, ui.Text(c, moreLabel).FontSize(11).FontWeight(500).TextColor(tones.Secondary).
			FontFeatures("tnum").SingleLine().Ellipsis("…").MinWidth(0).Shrink(1))
	})
	moreBtn.OnClick(func() {
		next := !full
		ctrl.host.ArmDisclosureAnchor(blockID, "tool-more:"+itemKey, card, ctrl.host.MotionDisabled(c))
		sv.SetToolFullExpanded(itemKey, item.ID, next)
		if next {
			sv.BumpDisclosureExpandSeq()
			if item.DetailTruncated && sessID != "" {
				sv.PullItemDetail(sessID, item.TurnID, item.ID)
			}
		} else {
			sv.CloseToolNavsForItem(itemKey)
			if item.ID != "" && item.ID != itemKey {
				sv.CloseToolNavsForItem(item.ID)
			}
			ctrl.host.HoldScrollFrames(blockID, 2)
		}
		services.Invalidate()
	})
}

func (ctrl *Controller) prepareToolCardStep(
	c *ui.Context, prepArgs cardPrepArgs, traceMdOpts *markdown.Options,
) CardPrep {
	t, p, tones, ct, tx := prepArgs.t, prepArgs.p, prepArgs.tones, prepArgs.ct, prepArgs.tx
	blockID, projectRoot, item := prepArgs.blockID, prepArgs.projectRoot, prepArgs.item
	var cardMdOpts *markdown.Options
	switch item.Kind {
	case "mcp_tool", "web_search", "plan", "collab":
		cardMdOpts = ctrl.host.CardMarkdownOptions(c, MarkdownOptsArgs{T: t, P: p, Tones: tones, CardPalette: ct, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx})
	case "command", "file_change", "image_view":
	default:
		cardMdOpts = ctrl.host.CardMarkdownOptions(c, MarkdownOptsArgs{T: t, P: p, Tones: tones, CardPalette: ct, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx})
	}
	_ = traceMdOpts
	prepArgs.cardMdOpts = cardMdOpts
	switch item.Kind {
	case "command":
		cmdKind, primaryAct := ClassifyCommandCard(item)
		prepArgs.primaryAct = primaryAct
		switch cmdKind {
		case "search":
			return ctrl.prepareSearchCard(c, prepArgs)
		case "read":
			return ctrl.prepareReadCard(c, prepArgs)
		case "list_files":
			return ctrl.prepareListFilesCard(c, prepArgs)
		default:
			return ctrl.prepareShellCard(c, prepArgs)
		}
	case "file_change":
		return ctrl.prepareFileChangeCard(c, prepArgs)
	case "mcp_tool":
		return ctrl.prepareMcpCard(c, prepArgs)
	case "web_search":
		return ctrl.prepareWebSearchCard(c, p, tones, ct, tx, cardMdOpts, item)
	case "image_view":
		return ctrl.prepareImageViewCard(c, prepArgs)
	case "plan":
		return ctrl.preparePlanCard(c, p, tones, tx, cardMdOpts, item)
	case "collab":
		return ctrl.prepareCollabCard(c, p, tones, ct, tx, cardMdOpts, item)
	default:
		rc := TraceStepCardArgs{Palette: p, Tones: tones, CardPalette: ct, Tx: tx, CardMdOpts: cardMdOpts, BlockID: blockID, ProjectRoot: projectRoot, Item: item}
		if bPrep, ok := ctrl.host.PrepareTraceStepCard(c, rc); ok {
			return bPrep
		}
		return ctrl.PrepareGenericCard(c, tones, cardMdOpts, item)
	}
}

func (ctrl *Controller) renderToolBodyArea(
	c *ui.Context, prepArgs cardPrepArgs, prep CardPrep, isShellCard bool, moreProg float32,
) {
	tones, sv, item, showFullBody := prepArgs.tones, prepArgs.sv, prepArgs.item, prepArgs.showFullBody
	itemKey := cardItemKey(item)
	bodyClip := ui.Column(c.Key("tool-body-clip-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
	if !prep.HasMore && prep.RenderHeader == nil && strings.TrimSpace(item.ApprovalOutcome) == "" {
		bodyClip.MinHeight(30).Justify(ui.Center)
	}
	var bodyInner ui.Element
	useScrollViewport := showFullBody || prep.ScrollAlways
	if !useScrollViewport {
		if st := sv.PeekToolScrollState(itemKey); st != nil {
			st.X, st.Y = 0, 0
		}
		sv.CloseToolNavsForItem(itemKey)
		bodyClip.Children(func() {
			bodyInner = ui.Column(c.Key("tool-body-inner-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
			bodyInner.Children(func() {
				prep.RenderBody(false)
			})
		})
		sv.SetToolCompactHeight(itemKey, bodyInner.LayoutBounds().H)
		return
	}
	st := sv.ToolScrollState(itemKey)
	var sc ui.Element
	bodyClip.Children(func() {
		maxH := ScrollMaxHeight
		if isShellCard {
			maxH = 208
		}
		sc = ui.Scroll(c.Key("tool-body-scroll-"+itemKey)).FillWidth().Shrink(0).
			MaxHeight(maxH).TrackScroll(st).
			ScrollbarAxes(false, true).KeepScrollbars(true).
			ScrollbarInsets(4, 1, 4, 0).
			ScrollbarStyle(ui.ScrollbarStyle{
				TrackWidth: 9,
				ThumbWidth: 4,
				Radius:     2,
				MinLength:  24,
				Thumb:      tones.Tertiary.Alpha(0.46),
				Hover:      tones.Secondary.Alpha(0.72),
				Active:     tones.Secondary.Alpha(0.92),
			})
		// Avoid sc.MaskLinearGradient on scrollable tool cards: gradient clip
		// masks disable GPU analytic clipping and trigger CPU ClipMask
		// rasterization for every inner rounded element on every frame.
		sc.Children(func() {
			bodyInner = ui.Column(c.Key("tool-body-inner-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
			bodyInner.Children(func() {
				prep.RenderBody(true)
			})
		})
	})
	if !prep.ScrollAlways && moreProg < 0.999 {
		startH := sv.ToolCompactHeight(itemKey)
		targetH := sc.LayoutBounds().H
		if startH > 0 {
			if targetH > startH {
				bodyClip.ClipY().Height(startH + (targetH-startH)*moreProg)
			} else if targetH <= 0 {
				bodyClip.ClipY().Height(startH)
			}
		}
	}
}

// ComputeLineWindow computes head/tail slice bounds and hidden line count.
func ComputeLineWindow(total, headCap, tailCap, minOverflow int) LineWindow {
	capTotal := headCap + tailCap
	if capTotal <= 0 || total <= capTotal+minOverflow {
		return LineWindow{HeadEnd: total, TailStart: total}
	}
	if tailCap <= 0 {
		return LineWindow{
			HeadEnd:     headCap,
			TailStart:   total,
			HiddenCount: total - headCap,
		}
	}
	return LineWindow{
		HeadEnd:     headCap,
		TailStart:   total - tailCap,
		HiddenCount: total - headCap - tailCap,
	}
}

// CommandClamped reports whether cmd exceeds a single compact summary line.
func CommandClamped(cmd string) bool {
	return strings.Contains(cmd, "\n") || utf8.RuneCountInString(cmd) > 90
}

// CountSearchMatches counts matched lines inside search command output.
func CountSearchMatches(output string) int {
	return countSearchMatchesFast(output)
}

// CollectListEntries trims non-empty lines from list_files command output.
func CollectListEntries(output string) []string {
	rawLines := kit.SplitLines(output)
	entries := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		if s := strings.TrimSpace(l); s != "" {
			entries = append(entries, s)
		}
	}
	return entries
}

func toolCopyActive(c *ui.Context, sv SessionView, copyKey string) bool {
	if sv == nil || copyKey == "" {
		return false
	}
	lastKey, lastAt := sv.CopiedToolState()
	if lastKey != copyKey {
		return false
	}
	rem := 1500*time.Millisecond - c.Now().Sub(lastAt)
	if rem > 0 {
		c.After(rem)
		return true
	}
	return false
}

func renderToolCardCopyButton(c *ui.Context, p kit.Palette, tones kit.AgentTones, sv SessionView, copyKey, tooltip, payload string) {
	if strings.TrimSpace(payload) == "" {
		return
	}
	services := c.Services()
	copied := toolCopyActive(c, sv, copyKey)
	btnSize := float32(22)
	if kit.UsesTouchControls(c) {
		btnSize = 36
	}
	btn := ui.ButtonBase(c.Key("tool-copy-"+copyKey)).Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
		Label(tooltip).Tooltip(tooltip)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, btn)
	kit.ApplyTouchPressScale(c, btn, 0.90, kit.MotionContextDisabled(c))
	ic := kit.CopyIcon
	col := tones.Secondary
	if copied {
		ic = kit.CopiedIcon
		col = p.Success
	} else if kit.TouchHover(c, btn) || btn.Pressed() {
		col = p.Text
	}
	btn.Children(func() { kit.ApplyIconSwapTransition(c, ic.StandardView(c, col)) })
	now := c.Now()
	btn.OnClick(func() {
		kit.PlayTouchHapticSuccess(c)
		services.WriteClipboard(payload)
		sv.SetCopiedToolState(copyKey, now)
		services.Invalidate()
	})
}

// ToolItemHasDetailsBelow reports whether an item renders body details below the approval outcome banner.
func ToolItemHasDetailsBelow(item *Item) bool {
	if item == nil {
		return false
	}
	if item.ApprovalOutcome == "answered" &&
		(item.Kind == "user_input" || item.Kind == "userInput" ||
			strings.Contains(strings.ToLower(item.Query), `"issecret":true`)) {
		return false
	}
	switch item.Kind {
	case "file_change":
		return len(item.Changes) > 0
	case "mcp_tool", "web_search", "plan", "collab":
		return true
	case "image_view":
		return strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != ""
	default:
		return strings.TrimSpace(item.Command) != "" || strings.TrimSpace(item.Output) != "" || strings.TrimSpace(item.Text) != ""
	}
}

// RanByItself reports an action Auto Review let run. Most actions of a bot
// are, so it reads like one nobody had to approve.
func RanByItself(outcome, attribution string) bool {
	return attribution == agentproto.HandledByAutoReview && strings.HasPrefix(outcome, "accepted")
}

func renderToolOutcomeRow(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, ct kit.CardPalette, tx locales.Messages, item *Item,
) {
	if item == nil {
		return
	}
	outcome := strings.TrimSpace(item.ApprovalOutcome)
	if outcome == "" || RanByItself(outcome, item.HandlerAttribution) {
		return
	}
	var (
		label   string
		bg      ui.Color
		border  ui.Color
		fg      ui.Color
		ic      kit.IconRef
		icColor ui.Color
	)
	switch outcome {
	case "accepted":
		label, bg, border, fg = tx.AgentReqOutcomeAccepted(), p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer
		ic, icColor = kit.StatusDoneIcon, p.Success
	case "acceptedForSession":
		label, bg, border, fg = tx.AgentReqOutcomeAcceptedSession(), p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer
		ic, icColor = kit.StatusDoneIcon, p.Success
	case "acceptedWithRule":
		label, bg, border, fg = tx.AgentReqOutcomeAcceptedRule(), p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer
		ic, icColor = kit.StatusDoneIcon, p.Success
	case "declined":
		label, bg, border, fg = tx.AgentReqOutcomeDeclined(), p.WarningContainer, p.Warning.Alpha(0.30), p.WarningOnContainer
		ic, icColor = kit.StatusBlockedIcon, p.Warning
	case "cancelled":
		label, bg, border, fg = tx.AgentReqOutcomeCancelled(), ct.BadgeBg, ct.BadgeBorder, tones.Secondary
		ic, icColor = kit.CloseIcon, tones.Secondary
	case "answered":
		label, bg, border, fg = tx.AgentReqOutcomeAnswered(), p.AccentContainer, p.Accent.Alpha(0.28), p.AccentOnContainer
		ic, icColor = kit.StatusDoneIcon, p.Accent
	default:
		label, bg, border, fg = outcome, ct.BadgeBg, ct.BadgeBorder, tones.Secondary
		ic, icColor = kit.InfoIcon, tones.Secondary
	}

	ui.Row(c.Key("tool-outcome-row-"+item.ID)).FillWidth().Padding(4, 8).Gap(6).
		AlignItems(ui.Center).Background(ct.SubHeaderBg).MinWidth(0).Children(func() {
		ic.StandardView(c, icColor).Shrink(0)
		kit.RenderToolCardBadge(c, bg, border, fg, label, false)
		switch item.HandlerAttribution {
		case agentproto.HandledByAutoReview:
			kit.RenderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Secondary, tx.BotsReview(), false)
		case "dispatcher":
			kit.RenderToolCardBadge(c, p.InfoContainer, p.Info.Alpha(0.26), p.InfoOnContainer, tx.AgentReqAttrByDispatcher(), false)
		case "user":
			kit.RenderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Secondary, tx.AgentReqAttrByUser(), false)
		}
	})
	if ToolItemHasDetailsBelow(item) {
		ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
	}
}

func (ctrl *Controller) renderToolCardEllipsisRow(c *ui.Context, tones kit.AgentTones) {
	ui.Row(c).Padding(2, 10).MinWidth(0).Children(func() {
		ui.Text(c, "…").Font(ctrl.host.MonoFontFamily()).FontSize(ctrl.host.ScaledCardMonoFont(11)).TextColor(tones.Tertiary).SingleLine()
	})
}

func renderToolCardSectionTitle(c *ui.Context, tones kit.AgentTones, title string) {
	ui.Text(c, title).FontSize(10).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
}

func (ctrl *Controller) resolveClickableFile(blockID, projectRoot, rawPath string, line int) (kit.FilePreviewTarget, bool) {
	tgt, ok := kit.ParseFilePreviewTarget(rawPath, projectRoot)
	if !ok {
		return kit.FilePreviewTarget{}, false
	}
	exists, _ := ctrl.host.CachedFileExistsForServer(ctrl.host.BlockWorkspaceServerID(blockID), tgt.Path)
	if !exists {
		return kit.FilePreviewTarget{}, false
	}
	if tgt.Line == 0 && line > 0 {
		tgt.Line = line
	}
	return tgt, true
}

// ClassifyCommandCard infers a specialized card subtype ("search", "read", "list_files", or "command")
// from item.Actions.
func ClassifyCommandCard(item *Item) (string, *agentproto.CommandActionMeta) {
	if item == nil || len(item.Actions) == 0 {
		return "command", nil
	}
	first := &item.Actions[0]
	if first.Kind == "search" {
		return "search", first
	}
	if first.Kind == "read" || first.Kind == "list_files" {
		consistent := true
		for i := 1; i < len(item.Actions); i++ {
			k := item.Actions[i].Kind
			if k != "" && k != "unknown" && k != first.Kind {
				consistent = false
				break
			}
		}
		if consistent {
			return first.Kind, first
		}
	}
	return "command", nil
}

type sectionNavEntry struct {
	rel     string
	rawPath string
	matches int
	adds    int
	dels    int
	kindTag string // "", "add", "delete", "move"
	target  kit.FilePreviewTarget
	canOpen bool
}
