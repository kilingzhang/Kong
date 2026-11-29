package main

import (
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

type agentSidebarPreviewRequests struct {
	hover *agentSidebarHoverCardRequest
}

type agentSidebarHoverCardRequest struct {
	session agentproto.Session
}

const (
	agentSidebarHoverCardDelay      = 150 * time.Millisecond
	agentSidebarHoverCardSideGap    = float32(4)
	agentSidebarHoverCardEdgeMargin = float32(8)
	agentSidebarHoverCardMinWidth   = float32(220)
	agentSidebarHoverCardMaxWidth   = float32(400)
)

const agentSidebarPreviewControlHeight = 26

// renderAgentSidebarHoverCard shows the T3-style thread card beside the
// hovered session row: aligned to its top edge, offset by the popover side
// gap, and never taking pointer input away from the row underneath.
func (a *app) renderAgentSidebarHoverCard(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, req *agentSidebarHoverCardRequest) {
	if req == nil {
		return
	}
	sess := req.session
	if a.agent.sidebarShelves.sidebarHoverCardID != sess.ID {
		return
	}
	anchor := c.Resolve(a.agent.sidebarShelves.sidebarHoverCardAnchor)
	if anchor.Bounds().H <= 0 {
		return
	}
	if elapsed := c.Now().Sub(a.agent.sidebarShelves.sidebarHoverCardSince); elapsed < agentSidebarHoverCardDelay {
		c.After(agentSidebarHoverCardDelay - elapsed)
		return
	}
	anchorBox := anchor.Bounds()
	winW, _ := c.Size()
	rightRoom := winW - (anchorBox.X + anchorBox.W + agentSidebarHoverCardSideGap) - agentSidebarHoverCardEdgeMargin
	leftRoom := anchorBox.X - agentSidebarHoverCardSideGap - agentSidebarHoverCardEdgeMargin
	cardMaxWidth := max(agentSidebarHoverCardMinWidth, min(agentSidebarHoverCardMaxWidth, max(rightRoom, leftRoom)))

	title := agentSessionTitleText(sess.Title)
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	proj, hasProj := a.agentFindProject(sess.ProjectID)
	projectName := tx.AgentProjectFolder()
	projectBadge := ""
	if hasProj {
		projectName = a.projectDisplayName(tx, proj)
		projectBadge = strings.TrimSpace(proj.Name)
	}
	hostLabel := ""
	if sid := agentSessionServerID(sess); sid != localServerID {
		hostLabel = a.serverLabel(sid)
	} else if a.hasRemoteHosts() {
		if !a.isDesktopPlatform() {
			hostLabel = a.serverLabel(localServerID)
		} else {
			hostLabel = tx.HostLocalLabel()
		}
	}
	branch := strings.TrimSpace(sess.Branch)
	if branch == "" && hasProj && strings.TrimSpace(proj.RootPath) != "" {
		branch, _ = a.agentCachedGitBranchForProject(proj)
	}
	modelLabel := strings.TrimSpace(sess.UserSelection.Model)
	if modelLabel == "" {
		modelLabel = tx.AgentModelDefault()
	}
	if effort := strings.TrimSpace(sess.UserSelection.Effort); effort != "" {
		modelLabel += " · " + kit.AgentEffortLabel(tx, effort)
	}
	effEngine := sess.EffectiveEngine()

	sideTones := a.agentSidebarTextTones(t, p)
	surf := a.agentSurfaces(t, p)
	bg := surf.PopoverBg
	bg.A = 255
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("session-hover-card")).
			Role(ui.RolePopup).
			Label(title).
			MinWidth(agentSidebarHoverCardMinWidth).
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
		if !a.agentMotionDisabled(c) {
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
						renderProjectMonogram(c, projectMonogramOpts{dark: t.Dark, p: p, name: projectBadge, size: 14, radius: 4, fontSize: 7.5})
						ui.Text(c, projectName).FontSize(12).TextColor(sideTones.TitleRecede).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
				}
				if hostLabel != "" {
					ui.Row(c).MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
						sidebarMachineIcon.StandardView(c, sideTones.Section).Shrink(0)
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

func keepAgentPreviewControlInView(el ui.Element, sidebarPreview bool) {
	if sidebarPreview && !el.InView() {
		el.IgnoreInput(true).AccessHidden(true)
	}
}

// Titles can outlive the prompt excerpt that created them, including older
// placeholders cut off in the middle of a serialized reference.
func agentSessionTitleText(title string) string {
	refs := collectAgentPromptReferences(title)
	if len(refs) > 0 {
		var text strings.Builder
		cursor := 0
		for _, ref := range refs {
			text.WriteString(title[cursor:ref.start])
			if ref.session != nil {
				text.WriteString(ref.session.Title)
			} else {
				text.WriteString(assistantCitationFlatText(ref.citation.Text))
			}
			cursor = ref.end
		}
		text.WriteString(title[cursor:])
		title = text.String()
	}
	if i := strings.Index(title, sessionReferenceOpen+"{"); i >= 0 {
		title = title[:i]
	}
	return strings.TrimSpace(title)
}
