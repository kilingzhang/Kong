package sidebar

import (
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

type sidebarPreviewRequests struct {
	hover          *sidebarHoverCardRequest
	anchorBound    bool
	frameReady     bool
	surf           kit.AgentSurfaceSpec
	sideTones      kit.AgentSidebarTones
	statusColors   kit.SidebarSessionColors
	glass          bool
	phoneRoot      bool
	motionDisabled bool
	swipeGate      int8 // 0=unset, 1=false, 2=true
	nextTimer      time.Duration
}

// bindHoverAnchor binds the shared hover-card anchor at most once per build.
// Several sidebar rows can report a hover in the same pass, and MyGo panics
// when a shared Handle is bound to more than one element in one build.
func (pr *sidebarPreviewRequests) bindHoverAnchor(s *Controller, sessID string, row ui.Element) {
	if s == nil || s.shelves.HoverCard.SessionID != sessID {
		return
	}
	if pr == nil {
		row.Bind(&s.shelves.HoverCard.Anchor)
		return
	}
	if pr.anchorBound {
		return
	}
	pr.anchorBound = true
	row.Bind(&s.shelves.HoverCard.Anchor)
}

func (pr *sidebarPreviewRequests) ensureFrame(s *Controller, c *ui.Context, t *ui.Theme, p kit.Palette) {
	if pr == nil || pr.frameReady {
		return
	}
	pr.surf = s.h.AgentSurfaces(t, p)
	pr.sideTones = kit.AgentSidebarTextTones(t, p)
	pr.statusColors = kit.SidebarSessionStatusColors(t.Dark)
	pr.glass = s.h.Material() == 0
	pr.phoneRoot = s.h.UsesPhoneSessionRoot()
	pr.motionDisabled = kit.MotionDisabled(s.h.Motion(), c)
	pr.frameReady = true
}

func (pr *sidebarPreviewRequests) initSwipeGate(gated bool) {
	if pr == nil {
		return
	}
	if gated {
		pr.swipeGate = 2
	} else {
		pr.swipeGate = 1
	}
}

func (pr *sidebarPreviewRequests) observeTimer(d time.Duration) {
	if d <= 0 {
		return
	}
	if pr.nextTimer == 0 || d < pr.nextTimer {
		pr.nextTimer = d
	}
}

func (pr *sidebarPreviewRequests) flushTimer(c *ui.Context) {
	if pr == nil || pr.nextTimer <= 0 || c == nil {
		return
	}
	if pr.swipeGate == 2 || kit.MobileBackdropFrozen(c) || c.WindowHidden() {
		return
	}
	c.After(pr.nextTimer)
}

type sidebarHoverCardRequest struct {
	session agentproto.Session
}

const (
	HoverCardDelay                  = 150 * time.Millisecond
	hoverCardCloseGrace             = 180 * time.Millisecond
	agentSidebarHoverCardSideGap    = float32(4)
	agentSidebarHoverCardEdgeMargin = float32(8)
	HoverCardMinWidth               = float32(236)
	HoverCardMaxWidth               = float32(400)
)

// renderAgentSidebarHoverCard shows an interactive thread preview card beside
// the hovered session row, bridging the side gap for direct inline actions.
func (s *Controller) renderAgentSidebarHoverCard(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, req *sidebarHoverCardRequest) {
	if s.palette.DecisionDeck.Open {
		s.shelves.HoverCard = SidebarHoverCardState{}
		return
	}
	if s.shelves.HoverCard.Pressed {
		return
	}
	now := c.Now()
	var sess agentproto.Session
	if req != nil {
		sess = req.session
	} else if s.shelves.HoverCard.SessionID != "" &&
		(s.shelves.HoverCard.CardHovered || (!s.shelves.HoverCard.CloseAt.IsZero() && now.Before(s.shelves.HoverCard.CloseAt))) {
		found, ok := s.h.FindSession(s.shelves.HoverCard.SessionID)
		if !ok {
			s.shelves.HoverCard = SidebarHoverCardState{}
			return
		}
		sess = found
	} else {
		s.shelves.HoverCard = SidebarHoverCardState{}
		return
	}
	if s.shelves.HoverCard.SessionID != sess.ID {
		return
	}
	anchor := c.Resolve(s.shelves.HoverCard.Anchor)
	if anchor.Bounds().H <= 0 {
		return
	}
	if elapsed := now.Sub(s.shelves.HoverCard.Since); elapsed < HoverCardDelay {
		c.After(HoverCardDelay - elapsed)
		return
	}

	anchorBox := anchor.Bounds()
	winW, _ := c.Size()
	rightRoom := winW - (anchorBox.X + anchorBox.W + agentSidebarHoverCardSideGap) - agentSidebarHoverCardEdgeMargin
	leftRoom := anchorBox.X - agentSidebarHoverCardSideGap - agentSidebarHoverCardEdgeMargin
	cardMaxWidth := max(HoverCardMinWidth, min(HoverCardMaxWidth, max(rightRoom, leftRoom)))

	meta := s.hoverCardSessionMeta(tx, sess)
	title, proj, hasProj, checkout, effEngine, engineLabel, modelLabel := meta.title, meta.proj, meta.hasProj, meta.checkout, meta.effEngine, meta.engineLabel, meta.modelLabel
	projectName := tx.AgentProjectFolder()
	projectBadge := ""
	if hasProj {
		projectName = kit.ProjectDisplayName(tx, proj)
		projectBadge = strings.TrimSpace(proj.Name)
	}
	// A row shows the question of its helper, which is answered here too.
	asked := sess
	if helper, ok := s.h.FindSession(s.AsksInRow(sess)); ok {
		asked = helper
	}
	prev := s.h.SessionPreviewInfo(asked.ID)
	if help := s.RowHelp(tx, sess); help != "" && prev.StatusKind == "idle" {
		// The chat rests, but what it said last is no result yet.
		prev.StatusKind, prev.StatusTitle = "running", help
	}
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	disableMotion := kit.MotionDisabled(s.h.Motion(), c)

	sideTones := kit.AgentSidebarTextTones(t, p)
	surf := s.h.AgentSurfaces(t, p)
	bg := surf.PopoverBg
	bg.A = 255
	hasPreviewSection := prev.StatusTitle != "" || prev.Snippet != "" || prev.ChangedFiles > 0 ||
		prev.AddedLines+prev.DeletedLines > 0 || prev.TestStatus != "" ||
		prev.CanQuickApprove || prev.CanRetry || prev.CanSettle

	var panel ui.Element
	actionHovered := false
	ui.Overlay(c, func() {
		panel = ui.Column(c.Key("session-hover-card")).
			Role(ui.RolePopup).
			Label(cleanAgentLabel(title)).
			MinWidth(HoverCardMinWidth).
			MaxWidth(cardMaxWidth).
			Padding(12).
			Gap(7).
			Radius(9).
			Background(bg).
			Border(0.5, surf.PopoverBorder).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.22)).
			AttachTo(anchor, ui.AnchorTopRight, ui.AnchorTopLeft).
			Margin(0, 0, 0, agentSidebarHoverCardSideGap).
			AttachEdgeMargin(agentSidebarHoverCardEdgeMargin).
			TransformOrigin(0, 0.2)
		if !disableMotion {
			glideAnim := ui.Animation{Spring: ui.SpringOptions{Duration: 190 * time.Millisecond, Bounce: 0.06, Precision: 0.25}}
			panel.Transition(ui.ElementTransition{
				Position:     true,
				Size:         true,
				Animation:    &glideAnim,
				ExitDuration: 95 * time.Millisecond,
				ExitEase:     kit.MotionEaseOut,
				Enter:        &ui.Motion{X: -6, Scale: 0.96, Opacity: 0, Flip: true},
				Exit:         &ui.Motion{X: -4, Scale: 0.97, Opacity: 0, Flip: true},
			})
		}

		panel.Children(func() {
			s.h.RenderSessionTitleMarkdown(c, SessionTitleMarkdownOpts{
				Theme: t, Session: sess, Source: title,
				FontSize: kit.FontBody, FontWeight: kit.WeightMedium, MaxLines: 2, TextColor: sideTones.TitleActive,
			}).
				Shrink(1).MinWidth(0)
			ui.Column(c).Gap(4).MinWidth(0).Children(func() {
				if hasProj || checkout.Label != "" || checkout.IsWorktree {
					ui.Row(c).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
						if hasProj {
							kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: projectBadge, Size: 13, Radius: 3.5})
							ui.Text(c, projectName).FontSize(kit.FontLabel).TextColor(sideTones.TitleRecede).
								SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
						}
						if checkout.Label != "" || checkout.IsWorktree {
							kit.RenderSessionCheckoutTag(c, kit.SessionCheckoutTagOpts{
								Dark:       t.Dark,
								Palette:    p,
								Display:    checkout,
								FontSize:   kit.FontLabel,
								IconSize:   10.5,
								PillHeight: 15,
								LabelColor: sideTones.Meta,
								Shrink:     2,
								Tooltip:    kit.SessionCheckoutTooltip(tx, checkout),
							})
						}
					})
				}
				ui.Row(c).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Row(c).MinWidth(0).Gap(5).AlignItems(ui.Center).Grow(1).Children(func() {
						kit.EngineBrandIcon(effEngine).StandardView(c, sideTones.Section).Shrink(0).Label(engineLabel)
						ui.Text(c, modelLabel).FontSize(kit.FontLabel).TextColor(sideTones.Meta).
							SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					})
					if meta.devices.Files != "" {
						kit.RenderSessionDevices(c, tx, kit.SessionDevicesOpts{
							Devices: meta.devices, Dark: t.Dark, FontSize: kit.FontLabel, Color: sideTones.Meta, NameMaxWidth: 120,
						}).Shrink(0)
					}
				})
			})
			if hasPreviewSection {
				ui.Box(c).FillWidth().Height(0.5).Margin(1, 0).Background(p.Border.Alpha(0.65))
				actionHovered = s.renderHoverCardPreviewSection(c, hoverCardPreviewSpec{
					t:             t,
					p:             p,
					surf:          surf,
					tx:            tx,
					sess:          asked,
					byHelper:      asked.ID != sess.ID,
					sideTones:     sideTones,
					statusColors:  statusColors,
					prev:          prev,
					disableMotion: disableMotion,
				})
			}
		})
	})

	cardHovered := kit.TouchHover(c, panel) || actionHovered
	s.shelves.HoverCard.CardHovered = cardHovered
	if cardHovered {
		s.shelves.HoverCard.CloseAt = time.Time{}
	} else if req == nil {
		if s.shelves.HoverCard.CloseAt.IsZero() {
			s.shelves.HoverCard.CloseAt = now.Add(hoverCardCloseGrace)
		}
		if rem := s.shelves.HoverCard.CloseAt.Sub(now); rem > 0 {
			c.After(rem)
		}
	}
}

type hoverCardMeta struct {
	title       string
	proj        agentproto.Project
	hasProj     bool
	checkout    kit.SessionCheckoutDisplay
	effEngine   string
	engineLabel string
	modelLabel  string
	devices     kit.SessionDevices
}

func (s *Controller) effectiveSessionEngine(sess agentproto.Session) string {
	if eng := strings.TrimSpace(s.h.EffectiveSessionEngine(sess)); eng != "" {
		return eng
	}
	return sess.EffectiveEngine()
}

func (s *Controller) hoverCardSessionMeta(tx locales.Messages, sess agentproto.Session) hoverCardMeta {
	title := s.h.SessionTitleText(sess.Title)
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	proj, hasProj := s.h.FindProject(sess.ProjectID)
	devices := s.h.SessionDevices(tx, sess)
	if devices.Files == "" && s.h.HasRemoteHosts() {
		devices.Files = kit.DisplayHostLabel(s.h.ServerLabel(kit.LocalServerID))
	}
	projBranch := ""
	if strings.TrimSpace(sess.WorktreePath) == "" && strings.TrimSpace(sess.Branch) == "" && hasProj && strings.TrimSpace(proj.RootPath) != "" {
		projBranch, _ = s.h.CachedGitBranchForProject(proj)
	}
	checkout := kit.ResolveSessionCheckoutDisplay(sess, projBranch)
	sel := s.h.SessionSelectionDisplay(tx, sess)
	effEngine := strings.TrimSpace(sel.Engine)
	if effEngine == "" {
		effEngine = s.effectiveSessionEngine(sess)
	}
	engineLabel := s.h.EngineDisplayLabel(tx, effEngine)
	if devices.Engine == "" {
		devices.Engine, devices.EngineLabel = effEngine, engineLabel
	}
	modelLabel := strings.TrimSpace(sel.ModelLabel)
	if modelLabel == "" {
		modelLabel = tx.AgentModelDefault()
	}
	if effort := strings.TrimSpace(sel.Effort); effort != "" {
		if effortLbl := kit.AgentEffortLabel(tx, effort); effortLbl != "" {
			modelLabel += " · " + effortLbl
		}
	}
	return hoverCardMeta{
		title:       title,
		proj:        proj,
		hasProj:     hasProj,
		checkout:    checkout,
		effEngine:   effEngine,
		engineLabel: engineLabel,
		modelLabel:  modelLabel,
		devices:     devices,
	}
}

type hoverCardPreviewSpec struct {
	t             *ui.Theme
	p             kit.Palette
	surf          kit.AgentSurfaceSpec
	tx            locales.Messages
	sess          agentproto.Session
	byHelper      bool // sess works for the chat of the card
	sideTones     kit.AgentSidebarTones
	statusColors  kit.SidebarSessionColors
	prev          SessionPreview
	disableMotion bool
}

func (s *Controller) renderHoverCardPreviewSection(c *ui.Context, spec hoverCardPreviewSpec) bool {
	t, p, tx := spec.t, spec.p, spec.tx
	sideTones, statusColors, prev := spec.sideTones, spec.statusColors, spec.prev
	disableMotion := spec.disableMotion
	statusColor := sideTones.Section
	switch prev.StatusKind {
	case "pending":
		statusColor = statusColors.Pending
		if prev.CanQuickApprove && prev.RiskLevel == agentproto.ApprovalRiskHigh {
			statusColor = statusColors.Failed
		}
	case "stalled":
		statusColor = statusColors.Pending
	case "running":
		statusColor = statusColors.Running
	case "error":
		statusColor = statusColors.Failed
	case "plan_ready":
		statusColor = statusColors.PlanReady
	case "idle":
		if spec.sess.HasUnread {
			statusColor = statusColors.Completed
		}
	}

	actionHovered := false
	ui.Column(c.Key("session-hover-card-preview")).Gap(5).MinWidth(0).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
			switch prev.StatusKind {
			case "pending":
				kit.RenderPixelPendingBeacon(c, 8, statusColor)
			case "running":
				kit.RenderPixelOrbitSpinner(c, 10, t.Dark, kit.SidebarStatusSpritePalette(statusColor), disableMotion)
			case "stalled", "error", "plan_ready":
				kit.RenderStatusDot(c, 6, statusColor)
			case "idle":
				if spec.sess.HasUnread {
					kit.RenderStatusDot(c, 6, statusColor)
				}
			}
			if prev.StatusTitle != "" {
				ui.Text(c, prev.StatusTitle).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
					TextColor(statusColor).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			} else {
				ui.Spacer(c)
			}
			if prev.StatusKind == "pending" && prev.RiskLevel != "" {
				renderApprovalRiskPill(c, t, p, tx, prev.RiskLevel, prev.RiskReason)
			}
		})
		if spec.byHelper {
			title := s.h.SessionTitleText(spec.sess.Title)
			ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(sideTones.TitleActive).SingleLine().Ellipsis("…").MinWidth(0)
		}
		if prev.ChangedFiles > 0 || prev.AddedLines > 0 || prev.DeletedLines > 0 || prev.TestStatus != "" {
			renderTriageDiffTestChips(c, p, sideTones, statusColors, tx, prev)
		}
		if prev.Snippet != "" {
			snippetTone := sideTones.TitleRecede
			if prev.StatusKind == "error" {
				snippetTone = statusColor
			}
			s.renderSessionPreviewSnippet(c, t, spec.sess, prev, previewSnippetOpts{maxLines: 3, fontSize: kit.FontLabel, lineHeight: 1.42}, snippetTone)
		}
		actionHovered = s.renderHoverCardActions(c, spec)
	})
	return actionHovered
}

// previewSnippetOpts sizes a preview snippet on its surface.
type previewSnippetOpts struct {
	maxLines   int
	fontSize   float32
	lineHeight float32
}

// renderSessionPreviewSnippet shows a preview snippet as the transcript
// renders replies when its Markdown source is known, and as text otherwise.
func (s *Controller) renderSessionPreviewSnippet(c *ui.Context, t *ui.Theme, sess agentproto.Session, prev SessionPreview, o previewSnippetOpts, textColor ui.Color) {
	if prev.SnippetMarkdown != "" {
		s.h.RenderSessionPreviewMarkdown(c, t, sess, prev.SnippetMarkdown, o.maxLines, textColor)
		return
	}
	ui.Text(c, cleanAgentLabel(prev.Snippet)).FontSize(o.fontSize).LineHeight(o.lineHeight).
		TextColor(textColor).MaxLines(o.maxLines).Ellipsis("…").MinWidth(0)
}

func renderTriageDiffTestChips(
	c *ui.Context,
	p kit.Palette,
	sideTones kit.AgentSidebarTones,
	statusColors kit.SidebarSessionColors,
	tx locales.Messages,
	prev SessionPreview,
) {
	ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).MinWidth(0).Children(func() {
		if prev.AddedLines > 0 || prev.DeletedLines > 0 {
			ui.Row(c).Padding(1, 5).Radius(4).Shrink(0).
				Background(p.Text.Alpha(0.06)).Children(func() {
				ui.Text(c, tx.DecisionDeckDiffStats(prev.AddedLines, prev.DeletedLines)).
					FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").
					TextColor(sideTones.TitleRecede).SingleLine()
			})
		}
		if prev.ChangedFiles > 0 {
			ui.Row(c).Padding(1, 5).Radius(4).Shrink(0).
				Background(p.Text.Alpha(0.06)).Children(func() {
				ui.Text(c, tx.SidebarPreviewChangedFiles(prev.ChangedFiles)).
					FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").
					TextColor(sideTones.TitleRecede).SingleLine()
			})
		}
		if prev.TestStatus == "passed" || prev.TestStatus == "failed" {
			lbl := tx.DecisionDeckTestsPassed()
			fg := statusColors.Completed
			if prev.TestStatus == "failed" {
				lbl = tx.DecisionDeckTestsFailed()
				fg = statusColors.Failed
			}
			ui.Row(c).Padding(1, 5).Radius(4).Shrink(0).
				Background(fg.Alpha(0.14)).Children(func() {
				ui.Text(c, lbl).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
			})
		}
	})
}

func (s *Controller) renderHoverCardActions(c *ui.Context, spec hoverCardPreviewSpec) bool {
	p, tx, sess, prev := spec.p, spec.tx, spec.sess, spec.prev
	surf, statusColors := spec.surf, spec.statusColors
	anyHovered := false
	addBtn := func(key, label string, fg, bg, border ui.Color, run func()) {
		btn := ui.ButtonBase(c.Key(key)).
			Height(22).Padding(0, 8).Radius(5).Center().Shrink(0).
			Background(bg).Label(label)
		if border.A > 0 {
			btn.Border(0.5, border)
		}
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			anyHovered = true
			if bg == p.Accent {
				btn.Opacity(0.9)
			} else {
				btn.Background(p.Hover)
			}
		}
		btn.Children(func() {
			ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
		})
		btn.OnClick(func() {
			s.h.TouchHapticSelection(c)
			s.shelves.HoverCard = SidebarHoverCardState{}
			run()
		})
	}
	openSession := func() {
		s.h.SetCompactSidebarOpen(false)
		s.h.EnterPhoneThreadView()
		s.h.BindActivePaneToSession(sess.ID)
	}

	switch {
	case prev.StatusKind == "pending" && prev.CanQuickApprove:
		ui.Row(c.Key("hover-card-actions")).FillWidth().Margin(2, 0, 0, 0).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
			addBtn("hover-allow-"+sess.ID, tx.SidebarHoverAllow(), ui.RGBA(255, 255, 255, 1), p.Accent, ui.Color{}, func() {
				s.h.RespondPendingQuick(QuickRespondRequest{
					SessionID: sess.ID,
					RequestID: prev.PendingRequestID,
					Action:    "accept",
				})
			})
			if prev.CanRememberRule && prev.PendingRulePattern != "" {
				addBtn("hover-allow-rule-"+sess.ID, tx.SidebarHoverAllowRemember(), p.Text, surf.SegmentTrackBg, surf.PopoverBorder, func() {
					s.h.RespondPendingQuick(QuickRespondRequest{
						SessionID:          sess.ID,
						RequestID:          prev.PendingRequestID,
						Action:             "accept",
						RememberForProject: true,
						RulePattern:        prev.PendingRulePattern,
					})
				})
			}
			addBtn("hover-deny-"+sess.ID, tx.SidebarHoverDeny(), statusColors.Failed, surf.SegmentTrackBg, statusColors.Failed.Alpha(0.32), func() {
				s.h.RespondPendingQuick(QuickRespondRequest{
					SessionID: sess.ID,
					RequestID: prev.PendingRequestID,
					Action:    "decline",
				})
			})
		})
	case prev.StatusKind == "pending" && !prev.CanQuickApprove:
		ui.Row(c.Key("hover-card-actions")).FillWidth().Margin(2, 0, 0, 0).Gap(5).AlignItems(ui.Center).Children(func() {
			addBtn("hover-open-reply-"+sess.ID, tx.SidebarHoverOpenReply(), ui.RGBA(255, 255, 255, 1), p.Accent, ui.Color{}, openSession)
		})
	case prev.StatusKind == "error":
		ui.Row(c.Key("hover-card-actions")).FillWidth().Margin(2, 0, 0, 0).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
			if prev.CanRetry {
				addBtn("hover-retry-"+sess.ID, tx.SidebarHoverRetry(), ui.RGBA(255, 255, 255, 1), p.Accent, ui.Color{}, func() {
					s.h.RetrySessionQuick(sess.ID, "", "", "")
				})
			}
			if prev.CanSettle {
				addBtn("hover-settle-"+sess.ID, tx.SidebarHoverSettle(), p.Text, surf.SegmentTrackBg, surf.PopoverBorder, func() {
					s.h.SetSessionSettled(sess.ID, true)
				})
			}
			addBtn("hover-open-"+sess.ID, tx.SidebarHoverOpen(), p.Text, surf.SegmentTrackBg, surf.PopoverBorder, openSession)
		})
	case prev.CanSettle:
		ui.Row(c.Key("hover-card-actions")).FillWidth().Margin(2, 0, 0, 0).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
			addBtn("hover-settle-"+sess.ID, tx.SidebarHoverSettle(), ui.RGBA(255, 255, 255, 1), p.Accent, ui.Color{}, func() {
				s.h.SetSessionSettled(sess.ID, true)
			})
			addBtn("hover-open-"+sess.ID, tx.SidebarHoverOpen(), p.Text, surf.SegmentTrackBg, surf.PopoverBorder, openSession)
		})
	}
	return anyHovered
}
