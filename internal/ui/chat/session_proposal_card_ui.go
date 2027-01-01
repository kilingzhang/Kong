package chat

import (
	"context"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// SessionProposalBusyAction returns the in-flight card action ("starting" | "dismissing") if any.
func (a *Controller) SessionProposalBusyAction(prop *agentproto.SessionProposalMeta) string {
	if a == nil || prop == nil || a.proposalBusy == nil {
		return ""
	}
	return a.proposalBusy[strings.TrimSpace(prop.ProposalID)]
}

// proposalStatus is how far a proposed session is.
func proposalStatus(prop agentproto.SessionProposalMeta) string {
	return kit.FirstNonEmptyString(strings.ToLower(strings.TrimSpace(prop.Status)), agentproto.SessionProposalPending)
}

// sessionProposal is the card of a session that the agent proposes to start.
func (cp chatPane) sessionProposal(item *AgentRenderItem) {
	live.From(func() agentproto.SessionProposalMeta {
		if item.SessionProposal == nil {
			return agentproto.SessionProposalMeta{}
		}
		return *item.SessionProposal
	}, func(prop agentproto.SessionProposalMeta) {
		if prop.ProposalID == "" && prop.Title == "" {
			return
		}
		ui.Box().Style(s.MinWidth(0), s.NoShrink(true), s.PaddingY(2)).Children(func() {
			ui.Column().Style(s.MinWidth(0), s.Padding(10, 12), s.Gap(6), s.Radius(10), s.Background(cp.P.SurfaceRaised),
				s.BorderWidth(1), s.BorderColor(cp.Tones.CardBorder)).Children(func() { cp.proposalCard(item, prop) })
		})
	})
}

func (cp chatPane) proposalCard(item *AgentRenderItem, prop agentproto.SessionProposalMeta) {
	p, tones, tx, status := cp.P, cp.Tones, cp.Tx, proposalStatus(prop)
	words := func(source string, tone s.Color, lines int, look s.Attr) {
		cp.RenderAgentMarkdown(AgentMarkdownRenderOpts{
			BlockID: cp.Blk.ID, ProjectRoot: cp.Root, Source: live.Just(source), Style: AgentMarkdownPreviewStyle, Tone: tone, ToneOverride: true,
			MaxLines: lines, Title: lines == 1, FontSize: kit.FontBody, FontWeight: kit.WeightStrong, Look: look,
		})
	}
	ui.Row().Style(s.MinWidth(0), s.Gap(8)).Children(func() {
		title := kit.FirstNonEmptyString(strings.TrimSpace(citation.PromptDisplayText(prop.Title)), tx.SessionProposalBadge())
		words(title, p.Text, 1, s.Of(s.Grow(1), s.MinWidth(0)))
		said, tone, back := tx.SessionProposalBadge(), p.Accent, p.Accent.Alpha(0.12)
		switch {
		case status == agentproto.SessionProposalStarted:
			said, tone, back = tx.SessionProposalStarted(), p.Success, p.Success.Alpha(0.12)
		case status == agentproto.SessionProposalDismissed:
			said, tone, back = tx.SessionProposalDismissed(), tones.Secondary, p.Hover
		case prop.Offer:
			said = tx.SessionProposalOfferBadge()
		}
		ui.Box().Style(s.Padding(2, 7), s.Radius(999), s.Background(back), s.NoShrink(true)).Children(func() {
			ui.Text(said).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
		})
	})
	if short := strings.TrimSpace(citation.PromptDisplayText(prop.TLDR)); short != "" {
		words(short, tones.Secondary, 4, s.Of())
	}
	if reason := strings.TrimSpace(prop.DismissReason); reason != "" && status == agentproto.SessionProposalDismissed {
		words(reason, tones.Secondary, 2, s.Of())
	}
	cp.proposalWho(&prop)
	if about := proposalFacts(cp.look, prop); len(about) > 0 {
		ui.Row().Style(s.Gap(6)).Children(func() {
			for _, fact := range about {
				ui.Box().Style(s.Padding(2, 6), s.Radius(6), s.Background(p.Hover), s.NoShrink(true)).Children(func() {
					ui.Text(fact).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary), s.SingleLine(true))
				})
			}
		})
	}
	switch created := strings.TrimSpace(prop.CreatedSessionID); {
	case status == agentproto.SessionProposalPending:
		cp.proposalAnswers(prop)
	case status == agentproto.SessionProposalStarted && created != "":
		ui.Row().Style(s.Gap(8), s.MarginTop(2)).Children(func() {
			owner, _ := kit.SplitServerEntityID(cp.sid())
			proposalButton(live.Just(tx.SessionProposalOpen()), kit.WeightMedium).Style(s.Background(p.Hover), s.TextColor(p.Accent)).
				OnClick(func() { cp.OpenLinkedSession(owner, created, cp.Blk.ID) })
		})
	}
}

// proposalFacts are the few words about where and how a proposed session works.
func proposalFacts(l look, prop agentproto.SessionProposalMeta) []string {
	var facts []string
	if prop.UseWorktree {
		fact := l.Tx.SessionProposalWorktree()
		if branch := strings.TrimSpace(prop.BranchName); branch != "" {
			fact += ": " + branch
		}
		facts = append(facts, fact)
	}
	if root := strings.TrimSpace(prop.ProjectRoot); root != "" {
		facts = append(facts, kit.RemotePathBase(root))
	}
	if prop.WakeWhenDone {
		facts = append(facts, l.Tx.SessionProposalWakeBadge())
	}
	return facts
}

// proposalAnswers start a proposed session, or turn it down.
func (cp chatPane) proposalAnswers(prop agentproto.SessionProposalMeta) {
	p, tones, tx, id := cp.P, cp.Tones, cp.Tx, prop.ProposalID
	doing := live.Of(func() string { return cp.SessionProposalBusyAction(&prop) })
	busy := live.Of(func() bool { return doing() != "" })
	ui.Row().Style(s.Gap(8), s.MarginTop(2)).Children(func() {
		starts := live.Of(func() bool { return doing() == "starting" })
		proposalButton(live.Of(func() string {
			if starts() {
				return tx.SessionProposalStarting()
			}
			return tx.SessionProposalStart()
		}), kit.WeightMedium).
			Style(s.Background(p.Accent), s.TextColor(p.AccentOnSolid), s.When(busy, s.Background(p.Accent.Alpha(0.45))),
				s.When(starts, s.Background(p.Hover), s.TextColor(tones.Secondary))).
			OnClick(func() {
				if !busy() {
					cp.AgentStartSessionProposal(cp.sid(), id, cp.Blk.ID)
				}
			})
		proposalButton(live.Just(tx.SessionProposalDismiss()), kit.WeightRegular).
			Style(s.Background(p.Hover), s.TextColor(tones.Secondary), s.When(busy, s.Background(p.Hover.Alpha(0.5)))).
			OnClick(func() {
				if !busy() {
					cp.AgentDismissSessionProposal(cp.sid(), id)
				}
			})
	})
}

func proposalButton(label func() string, weight s.Weight) ui.Element {
	button := ui.ButtonBase().Style(s.Padding(5, 10), s.Radius(7)).Label(label)
	button.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(weight), s.SingleLine(true))
	})
	return button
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
	choice := a.proposalPicks[pid].choice()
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
			"proposal_id": pid, "choice": choice,
		}, &out)
		a.AgentRunMain(func() {
			delete(a.proposalBusy, pid)
			if err == nil {
				delete(a.proposalPicks, pid)
			}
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
