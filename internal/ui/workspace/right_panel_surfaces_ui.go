package workspace

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func prStateBadgeColors(p kit.Palette, tx locales.Messages, pr kongrpc.FSGitPullRequestItem) (label string, bg, fg s.Color) {
	if pr.IsDraft && pr.State == "OPEN" {
		return tx.RpPRStateDraft(), p.SurfaceSubtle, p.Muted
	}
	switch strings.ToUpper(pr.State) {
	case "MERGED":
		return tx.RpPRStateMerged(), p.InfoContainer, p.InfoOnContainer
	case "CLOSED":
		return tx.RpPRStateClosed(), p.DangerContainer, p.DangerOnContainer
	default:
		return tx.RpPRStateOpen(), p.SuccessContainer, p.SuccessOnContainer
	}
}

// requestNumber is a request's number as its code host writes it.
func requestNumber(site string, number int) string {
	if site == "gitlab" {
		return "!" + strconv.Itoa(number)
	}
	return "#" + strconv.Itoa(number)
}

// request is the one a tab shows: the one it names, else the branch's own.
func (rp *RightPanelPane) request(it *RightPanelSurface) (kongrpc.FSGitPullRequestItem, bool) {
	for _, pr := range rp.PROut.PullRequests {
		if it.PRNumber > 0 && pr.Number == it.PRNumber {
			return pr, true
		}
	}
	if pr := rp.PROut.CurrentPR; pr != nil {
		return *pr, true
	}
	return kongrpc.FSGitPullRequestItem{}, false
}

// requested looks the requests of the folder up, and draws them once they are
// known.
func (g *panel) requested(draw func()) {
	rp := g.rp
	live.Sync(func() {
		sid, root, _ := g.folder()
		g.ensureRightPanelPRs(g.blk.ID, rp, sid, root, false)
	})
	live.Show(func() bool { return rp.PRLoading && !rp.PRLoaded }, func() {
		kit.ShowLoadingLate(ui.Column().Style(filled, s.Align(s.Center), s.Justify(s.Center))).Children(func() { kit.RenderPixelOrbitSpinner(16, g.t.Dark, g.p, g.still) })
	}, draw)
}

// renderRequest draws one request.
func (g *panel) renderRequest(it *RightPanelSurface) {
	type what struct {
		pr    kongrpc.FSGitPullRequestItem
		found bool
		site  string
	}
	live.Sync(func() {
		if pr, ok := g.rp.request(it); ok {
			it.Title = g.tx.RequestName(g.rp.PROut.CodeHost, strconv.Itoa(pr.Number))
		}
	})
	g.requested(func() {
		live.From(func() what { pr, ok := g.rp.request(it); return what{pr, ok, g.rp.PROut.CodeHost} }, func(w what) {
			if !w.found {
				kit.RenderFilePreviewEmptyCard(g.p, kit.WSPullRequestIcon, g.tx.RpDisabledNoBranchPR(w.site), "", nil)
				return
			}
			ui.ScrollView().Key("rp-pr-scroll-"+it.ID).Style(filled).TrackScroll(&g.rp.PRScroll).ScrollbarAxes(false, true).Children(func() {
				col := ui.Column().Key("rp-pr-col-"+it.ID).Style(s.Padding(16), s.Gap(10)).Selectable()
				g.host.AttachPanelSelectable(g.blk.ID, kit.TextSelectionSource{Kind: "pr"}, col)
				col.Children(func() { g.requestLines(it.ID, w.pr, w.site) })
			})
		})
	})
}

func (g *panel) requestLines(key string, pr kongrpc.FSGitPullRequestItem, site string) {
	p, tx, mono := g.p, g.tx, g.host.MonoFontFamily()
	small := func(text string, look ...s.Attr) {
		ui.Text(text).Style(s.FontSize(kit.FontLabel), s.SingleLine(true)).Style(look...)
	}
	ui.Row().Style(s.Gap(8)).Children(func() {
		label, bg, fg := prStateBadgeColors(p, tx, pr)
		kit.AgentReqPillBadge(bg, s.Color{}, fg, label, false)
		small(requestNumber(site, pr.Number), s.Font(mono), s.TextColor(g.tones.Secondary))
		ui.Spacer()
		if pr.URL == "" {
			return
		}
		open := tx.RpPROpenOnHost(site)
		ui.ButtonBase().Key("rp-pr-gh-"+key).Style(s.Height(kit.WorkspaceControlSize(26)), s.Padding(0, 10), s.Radius(8), s.Gap(5), s.NoShrink(true), s.Background(g.surf.SegmentTrackBg),
			kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).Label(open).Children(func() {
			kit.ExternalOpenIcon.StandardView(g.tones.Secondary)
			small(open, s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
		}).OnClick(func() {
			sid, _, _ := g.folder()
			g.host.OpenInternalBrowserURL(g.anchor(), sid, pr.URL)
		})
	})
	ui.Text(pr.Title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
	ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
		small(pr.HeadRefName+" → "+pr.BaseRefName, s.Font(mono), s.TextColor(g.tones.Secondary))
		if pr.Additions > 0 || pr.Deletions > 0 {
			small("+"+kit.FormatGitStatCount(pr.Additions), s.FontWeight(kit.WeightMedium), s.TextColor(p.Success), s.FontFeatures("tnum"))
			small("-"+kit.FormatGitStatCount(pr.Deletions), s.FontWeight(kit.WeightMedium), s.TextColor(p.Danger), s.FontFeatures("tnum"))
		}
	})
	if body := strings.TrimSpace(pr.Body); body != "" {
		ui.Box().Style(s.Height(0.5), s.Background(g.surf.HeaderHairline))
		if md, ok := g.renderAgentMarkdown(AgentMarkdownOpts{BlockID: g.blk.ID, Source: live.Just(body)}); ok {
			md.Style(s.MinWidth(0))
		} else {
			ui.Text(body).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text))
		}
	}
}

// renderRequests draws the requests that have to do with the branch.
func (g *panel) renderRequests() {
	site := live.Of(func() string { return g.rp.PROut.CodeHost })
	g.requested(func() {
		live.Show(func() bool { return len(g.rp.PROut.PullRequests) > 0 }, func() {
			ui.ScrollView().Key("rp-prs-list-"+g.blk.ID).Style(filled).TrackScroll(&g.rp.PRScroll).ScrollbarAxes(false, true).Children(func() {
				ui.Column().Style(s.Padding(10), s.Gap(4)).Children(func() {
					live.Each(func() []kongrpc.FSGitPullRequestItem { return g.rp.PROut.PullRequests }, func(pr kongrpc.FSGitPullRequestItem) int { return pr.Number },
						func(_ int, now func() kongrpc.FSGitPullRequestItem) {
							live.From(now, func(pr kongrpc.FSGitPullRequestItem) { g.requestRow(pr, site()) })
						})
				})
			})
		}, func() {
			live.From(site, func(site string) {
				kit.RenderFilePreviewEmptyCard(g.p, kit.RpLinkedPRIcon, g.tx.RpDisabledNoLinkedPRs(site), "", nil)
			})
		})
	})
}

func (g *panel) requestRow(pr kongrpc.FSGitPullRequestItem, site string) {
	p, number := g.p, requestNumber(site, pr.Number)
	label, bg, fg := prStateBadgeColors(p, g.tx, pr)
	ui.ButtonBase().Key(fmt.Sprintf("rp-pr-row-%s-%d", g.blk.ID, pr.Number)).
		Style(s.MinHeight(kit.WorkspaceControlSize(40)), s.Padding(8, 10), s.Radius(8), s.Gap(8), kit.Hovered(s.Background(g.surf.RowHover)), s.Pressed(s.Background(p.Pressed))).
		Label(number + " " + pr.Title).Children(func() {
		kit.WSPullRequestIcon.StandardView(fg).Style(s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(pr.Title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
			ui.Text(fmt.Sprintf("%s · %s → %s", number, pr.HeadRefName, pr.BaseRefName)).Style(s.Font(g.host.MonoFontFamily()), s.FontSize(kit.FontCaption), s.TextColor(g.tones.Tertiary), s.SingleLine(true))
		})
		kit.AgentReqPillBadge(bg, s.Color{}, fg, label, false)
	}).OnClick(func() { g.OpenRightPanelSurface(g.anchor(), RPKindPR, strconv.Itoa(pr.Number)) })
}
