package chat

import (
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SessionProposalCardOpts configures rendering a session_start(proposal=true) timeline card.
type SessionProposalCardOpts struct {
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	ItemKey       string
	Proposal      *agentproto.SessionProposalMeta
	BusyAction    string // "" | "starting" | "dismissing"
	OnStart       func(proposalID string)
	OnDismiss     func(proposalID string)
	OnOpenSession func(sessionID string)
	// RenderMarkdown draws agent-authored proposal prose. When nil, the card
	// falls back to plain text for tests and direct callers.
	RenderMarkdown func(c *ui.Context, src string, tone ui.Color, maxLines int) ui.Element
}

// SessionProposalBusyAction returns the in-flight card action ("starting" | "dismissing") if any.
func (a *Controller) SessionProposalBusyAction(prop *agentproto.SessionProposalMeta) string {
	if a == nil || prop == nil || a.proposalBusy == nil {
		return ""
	}
	return a.proposalBusy[strings.TrimSpace(prop.ProposalID)]
}

// RenderSessionProposalCard renders a proposed-session card in pending, started, or dismissed state.
func RenderSessionProposalCard(c *ui.Context, opts SessionProposalCardOpts) {
	prop := opts.Proposal
	if prop == nil {
		return
	}
	p := opts.Palette
	tones := opts.Tones
	tx := opts.Tx
	keyBase := "session-proposal-" + kit.FirstNonEmptyString(prop.ProposalID, opts.ItemKey)

	status := strings.ToLower(strings.TrimSpace(prop.Status))
	if status == "" {
		status = agentproto.SessionProposalPending
	}
	badgeText := tx.SessionProposalBadge()
	if prop.Offer {
		badgeText = tx.SessionProposalOfferBadge()
	}
	badgeColor := p.Accent
	badgeBg := p.Accent.Alpha(0.12)
	switch status {
	case agentproto.SessionProposalStarted:
		badgeText = tx.SessionProposalStarted()
		badgeColor = p.Success
		badgeBg = p.Success.Alpha(0.12)
	case agentproto.SessionProposalDismissed:
		badgeText = tx.SessionProposalDismissed()
		badgeColor = tones.Secondary
		badgeBg = p.Hover
	}

	ui.Box(c.Key(keyBase+"-wrap")).FillWidth().MinWidth(0).Shrink(0).Padding(2, 0).Children(func() {
		ui.Column(c.Key(keyBase)).FillWidth().MinWidth(0).Shrink(0).Padding(10, 12).Gap(6).Radius(10).
			Background(p.SurfaceRaised).Border(1, tones.CardBorder).Children(func() {
			ui.Row(c.Key(keyBase + "-hdr")).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(8).Children(func() {
				title := kit.FirstNonEmptyString(strings.TrimSpace(citation.PromptDisplayText(prop.Title)), tx.SessionProposalBadge())
				if opts.RenderMarkdown != nil {
					opts.RenderMarkdown(c, title, p.Text, 1).Grow(1).MinWidth(0)
				} else {
					ui.Text(c.Key(keyBase+"-title"), agentproto.CleanSubagentResultPreview(title, 0)).
						FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).MinWidth(0)
				}
				ui.Box(c.Key(keyBase+"-badge")).Padding(2, 7).Radius(999).Background(badgeBg).Shrink(0).Children(func() {
					ui.Text(c.Key(keyBase+"-badge-txt"), badgeText).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(badgeColor).SingleLine()
				})
			})

			if tldr := strings.TrimSpace(citation.PromptDisplayText(prop.TLDR)); tldr != "" {
				if opts.RenderMarkdown != nil {
					ui.Box(c.Key(keyBase + "-tldr")).FillWidth().MinWidth(0).Children(func() {
						opts.RenderMarkdown(c, tldr, tones.Secondary, 4)
					})
				} else {
					ui.Text(c.Key(keyBase+"-tldr"), agentproto.CleanSubagentResultPreview(tldr, 0)).
						FontSize(kit.FontLabel).TextColor(tones.Secondary)
				}
			}
			if status == agentproto.SessionProposalDismissed {
				if reason := strings.TrimSpace(prop.DismissReason); reason != "" {
					if opts.RenderMarkdown != nil {
						opts.RenderMarkdown(c, reason, tones.Secondary, 2)
					} else {
						ui.Text(c.Key(keyBase+"-dismiss-reason"), agentproto.CleanSubagentResultPreview(reason, 0)).
							FontSize(kit.FontCaption).TextColor(tones.Secondary)
					}
				}
			}

			var metaChips []string
			if prop.UseWorktree {
				label := tx.SessionProposalWorktree()
				if b := strings.TrimSpace(prop.BranchName); b != "" {
					label += ": " + b
				}
				metaChips = append(metaChips, label)
			}
			if root := strings.TrimSpace(prop.ProjectRoot); root != "" {
				metaChips = append(metaChips, kit.RemotePathBase(root))
			}
			if srv := strings.TrimSpace(prop.ServerID); srv != "" {
				metaChips = append(metaChips, srv)
			} else if prop.DeviceRequirements != nil {
				label := tx.SessionProposalAutoDeviceBadge()
				if len(prop.DeviceRequirements.Labels) > 0 {
					label += ": " + strings.Join(prop.DeviceRequirements.Labels, ", ")
				}
				metaChips = append(metaChips, label)
			}
			if prop.WakeWhenDone {
				metaChips = append(metaChips, tx.SessionProposalWakeBadge())
			}
			if len(metaChips) > 0 {
				ui.Row(c.Key(keyBase + "-meta")).Gap(6).AlignItems(ui.Center).Children(func() {
					for i, chip := range metaChips {
						idx := strconv.Itoa(i)
						ui.Box(c.Key(keyBase+"-chip-"+idx)).Padding(2, 6).Radius(6).
							Background(p.Hover).Shrink(0).Children(func() {
							ui.Text(c.Key(keyBase+"-chip-txt-"+idx), chip).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine()
						})
					}
				})
			}

			switch status {
			case agentproto.SessionProposalPending:
				busy := opts.BusyAction != ""
				startLabel := tx.SessionProposalStart()
				startBg := p.Accent
				startFg := p.AccentOnSolid
				if opts.BusyAction == "starting" {
					startLabel = tx.SessionProposalStarting()
					startBg = p.Hover
					startFg = tones.Secondary
				} else if busy {
					startBg = p.Accent.Alpha(0.45)
				}
				dismissBg := p.Hover
				if busy {
					dismissBg = p.Hover.Alpha(0.5)
				}
				ui.Row(c.Key(keyBase+"-acts")).Gap(8).AlignItems(ui.Center).Margin(2, 0, 0, 0).Children(func() {
					startBtn := ui.ButtonBase(c.Key(keyBase+"-start")).Padding(5, 10).Radius(7).
						Background(startBg).Label(startLabel)
					startBtn.Children(func() {
						ui.Text(c.Key(keyBase+"-start-txt"), startLabel).
							FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(startFg).SingleLine()
					})
					if !busy && opts.OnStart != nil {
						pid := prop.ProposalID
						onStart := opts.OnStart
						startBtn.OnClick(func() {
							onStart(pid)
						})
					}

					dismissBtn := ui.ButtonBase(c.Key(keyBase+"-dismiss")).Padding(5, 10).Radius(7).
						Background(dismissBg).Label(tx.SessionProposalDismiss())
					dismissBtn.Children(func() {
						ui.Text(c.Key(keyBase+"-dismiss-txt"), tx.SessionProposalDismiss()).
							FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine()
					})
					if !busy && opts.OnDismiss != nil {
						pid := prop.ProposalID
						onDismiss := opts.OnDismiss
						dismissBtn.OnClick(func() {
							onDismiss(pid)
						})
					}
				})
			case agentproto.SessionProposalStarted:
				if createdID := strings.TrimSpace(prop.CreatedSessionID); createdID != "" {
					ui.Row(c.Key(keyBase+"-started-acts")).Gap(8).AlignItems(ui.Center).Margin(2, 0, 0, 0).Children(func() {
						openBtn := ui.ButtonBase(c.Key(keyBase+"-open")).Padding(5, 10).Radius(7).
							Background(p.Hover).Label(tx.SessionProposalOpen())
						openBtn.Children(func() {
							ui.Text(c.Key(keyBase+"-open-txt"), tx.SessionProposalOpen()).
								FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
						})
						if opts.OnOpenSession != nil {
							sid := createdID
							onOpen := opts.OnOpenSession
							openBtn.OnClick(func() {
								onOpen(sid)
							})
						}
					})
				}
			}
		})
	})
}

// AgentStartSessionProposal starts a pending session proposal on kongd and opens the created session.
func (a *Controller) AgentStartSessionProposal(callerSessionID, proposalID, blockID string) {
	pid := strings.TrimSpace(proposalID)
	if pid == "" {
		return
	}
	if a.proposalBusy == nil {
		a.proposalBusy = make(map[string]string)
	}
	if a.proposalBusy[pid] != "" {
		return
	}
	a.proposalBusy[pid] = "starting"
	a.Host.InvalidateAllWindows()
	sid, _ := kit.SplitServerEntityID(callerSessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Proposal agentproto.SessionProposalMeta `json:"proposal"`
			Session  agentproto.Session             `json:"session"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.start_proposal", map[string]any{
			"proposal_id": pid,
		}, &out)
		a.AgentRunMain(func() {
			delete(a.proposalBusy, pid)
			if a.gwMgr.ServerGenFor(sid) != gen {
				a.Host.InvalidateAllWindows()
				return
			}
			if err != nil {
				a.Host.QueueErrorToast(err)
				a.Host.InvalidateAllWindows()
				return
			}
			if createdID := strings.TrimSpace(out.Session.ID); createdID != "" {
				targetSrv := kit.FirstNonEmptyString(strings.TrimSpace(out.Session.UserSelection.ServerID), sid)
				a.BindWorkspaceSession(kit.QualifyServerEntityID(targetSrv, createdID), blockID)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

// AgentDismissSessionProposal marks a pending session proposal dismissed on kongd.
func (a *Controller) AgentDismissSessionProposal(callerSessionID, proposalID string) {
	pid := strings.TrimSpace(proposalID)
	if pid == "" {
		return
	}
	if a.proposalBusy == nil {
		a.proposalBusy = make(map[string]string)
	}
	if a.proposalBusy[pid] != "" {
		return
	}
	a.proposalBusy[pid] = "dismissing"
	a.Host.InvalidateAllWindows()
	sid, _ := kit.SplitServerEntityID(callerSessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.dismiss_proposal", map[string]any{
			"proposal_id": pid,
		}, nil)
		a.AgentRunMain(func() {
			delete(a.proposalBusy, pid)
			if a.gwMgr.ServerGenFor(sid) != gen {
				a.Host.InvalidateAllWindows()
				return
			}
			if err != nil {
				a.Host.QueueErrorToast(err)
				a.Host.InvalidateAllWindows()
				return
			}
			a.Host.InvalidateAllWindows()
		})
	})
}
