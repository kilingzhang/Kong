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
	agentSidebarHoverCardSideGap    = float32(4)
	agentSidebarHoverCardEdgeMargin = float32(8)
	HoverCardMinWidth               = float32(220)
	HoverCardMaxWidth               = float32(400)
)


// renderAgentSidebarHoverCard shows the T3-style thread card beside the
// hovered session row: aligned to its top edge, offset by the popover side
// gap, and never taking pointer input away from the row underneath.
func (s *Controller) renderAgentSidebarHoverCard(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, req *sidebarHoverCardRequest) {
	if req == nil {
		return
	}
	sess := req.session
	if s.shelves.SidebarHoverCardID != sess.ID {
		return
	}
	anchor := c.Resolve(s.shelves.SidebarHoverCardAnchor)
	if anchor.Bounds().H <= 0 {
		return
	}
	if elapsed := c.Now().Sub(s.shelves.SidebarHoverCardSince); elapsed < HoverCardDelay {
		c.After(HoverCardDelay - elapsed)
		return
	}
	anchorBox := anchor.Bounds()
	winW, _ := c.Size()
	rightRoom := winW - (anchorBox.X + anchorBox.W + agentSidebarHoverCardSideGap) - agentSidebarHoverCardEdgeMargin
	leftRoom := anchorBox.X - agentSidebarHoverCardSideGap - agentSidebarHoverCardEdgeMargin
	cardMaxWidth := max(HoverCardMinWidth, min(HoverCardMaxWidth, max(rightRoom, leftRoom)))

	title := s.h.SessionTitleText(sess.Title)
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	proj, hasProj := s.h.FindProject(sess.ProjectID)
	projectName := tx.AgentProjectFolder()
	projectBadge := ""
	if hasProj {
		projectName = kit.ProjectDisplayName(tx, proj)
		projectBadge = strings.TrimSpace(proj.Name)
	}
	hostLabel := ""
	if sid := kit.AgentSessionServerID(sess); sid != kit.LocalServerID {
		hostLabel = s.h.ServerLabel(sid)
	} else if s.h.HasRemoteHosts() {
		if !s.h.IsDesktopPlatform() {
			hostLabel = s.h.ServerLabel(kit.LocalServerID)
		} else {
			hostLabel = tx.HostLocalLabel()
		}
	}
	branch := strings.TrimSpace(sess.Branch)
	if branch == "" && hasProj && strings.TrimSpace(proj.RootPath) != "" {
		branch, _ = s.h.CachedGitBranchForProject(proj)
	}
	modelLabel := strings.TrimSpace(sess.UserSelection.Model)
	if modelLabel == "" {
		modelLabel = tx.AgentModelDefault()
	}
	if effort := strings.TrimSpace(sess.UserSelection.Effort); effort != "" {
		modelLabel += " · " + kit.AgentEffortLabel(tx, effort)
	}
	effEngine := sess.EffectiveEngine()

	sideTones := kit.AgentSidebarTextTones(t, p)
	surf := s.h.AgentSurfaces(t, p)
	bg := surf.PopoverBg
	bg.A = 255
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("session-hover-card")).
			Role(ui.RolePopup).
			Label(title).
			MinWidth(HoverCardMinWidth).
			MaxWidth(cardMaxWidth).
			Padding(12).
			Gap(8).
			Radius(8).
			Background(bg).
			Border(0.5, surf.PopoverBorder).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.22)).
			AttachTo(anchor, ui.AnchorTopRight, ui.AnchorTopLeft).
			Margin(0, 0, 0, agentSidebarHoverCardSideGap).
			AttachEdgeMargin(agentSidebarHoverCardEdgeMargin).
			TransformOrigin(0, 0.2).
			IgnoreInput(true)
		if !kit.MotionDisabled(s.h.Motion(), c) {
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
			ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(sideTones.TitleActive).
				SingleLine().Ellipsis("…").MinWidth(0)
			ui.Column(c).Gap(6).MinWidth(0).Children(func() {
				if hasProj {
					ui.Row(c).MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
						kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: projectBadge, Size: 14, Radius: 4, FontSize: 7.5})
						ui.Text(c, projectName).FontSize(12).TextColor(sideTones.TitleRecede).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
				}
				if hostLabel != "" {
					ui.Row(c).MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
						kit.SidebarMachineIcon.StandardView(c, sideTones.Section).Shrink(0)
						ui.Text(c, hostLabel).FontSize(12).TextColor(sideTones.TitleRecede).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
				}
				if branch != "" {
					ui.Row(c).MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
						kit.AgentBranchIcon.StandardView(c, sideTones.Section).Shrink(0)
						ui.Text(c, branch).FontSize(12).TextColor(sideTones.TitleRecede).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
				}
				ui.Row(c).MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
					kit.EngineBrandIcon(effEngine).StandardView(c, sideTones.Section).Shrink(0)
					ui.Text(c, modelLabel).FontSize(12).TextColor(sideTones.TitleRecede).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
			})
		})
	})
}
