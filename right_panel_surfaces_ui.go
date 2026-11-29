package main

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/nodebridge"
	"kong/internal/ui/explorer"
	"kong/locales"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
	"kong/internal/ui/remotedesktop"
)

func normalizeRightPanelBrowserURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		if strings.HasPrefix(s, "localhost") || strings.HasPrefix(s, "127.0.0.1") || strings.HasPrefix(s, "[::1]") || strings.HasPrefix(s, "0.0.0.0") {
			s = "http://" + s
		} else {
			s = "https://" + s
		}
	}
	return s
}

func rightPanelBrowserMatchesLoadError(s *extensionsui.PageSurface, err *mygo.LoadError) bool {
	if s == nil || err == nil || err.Code == -999 || err.Code == 102 {
		return false
	}
	errURL := strings.TrimSpace(err.URL)
	if errURL == "" {
		return true
	}
	if strings.TrimRight(errURL, "/") == strings.TrimRight(strings.TrimSpace(s.BrowserURL), "/") {
		return true
	}
	if s.ExtensionPreview != nil {
		if wantOrigin := nodebridge.ViewOrigin(s.BrowserURL); wantOrigin != "" && nodebridge.ViewOrigin(errURL) == wantOrigin {
			return true
		}
	}
	return false
}

func (a *app) handleRightPanelBrowserRenderProcessGone(s *extensionsui.PageSurface, wv *mygo.WebView, reason string) {
	if s == nil || s.BrowserView != wv {
		return
	}
	if wv != nil && !wv.IsDestroyed() {
		wv.Destroy()
	}
	s.BrowserView = nil
	if s.ExtensionPreview != nil {
		if s.BrowserCrashRecoveries < 1 {
			s.BrowserCrashRecoveries++
			if s.InlineArtideck != nil && !a.subsystems.extUI.InlineArtideckCanFinish(s.InlineArtideck, s.ExtensionPreview) {
				s.BrowserURL = ""
				a.subsystems.extUI.InvalidateSurface(s)
				return
			}
			a.subsystems.extUI.LoadArtifactPreview(s.ExtensionPreview, s)
			return
		}
		s.BrowserErr = firstNonEmptyString(strings.TrimSpace(reason), "Web view process terminated.")
		a.subsystems.extUI.InvalidateSurface(s)
		return
	}
	if s.BrowserCrashRecoveries < 1 && s.BrowserURL != "" {
		s.BrowserCrashRecoveries++
		a.navigateRightPanelBrowser(s, s.BrowserURL)
		a.subsystems.extUI.InvalidateSurface(s)
		return
	}
	s.BrowserErr = firstNonEmptyString(strings.TrimSpace(reason), "Web view process terminated.")
	a.subsystems.extUI.InvalidateSurface(s)
}

func (a *app) navigateRightPanelBrowser(s *extensionsui.PageSurface, rawURL string) {
	if s == nil {
		return
	}
	norm := normalizeRightPanelBrowserURL(rawURL)
	originURL := s.BrowserURL
	sameURL := originURL != "" && originURL == norm
	s.BrowserURL = norm
	s.BrowserDraft = norm
	s.BrowserErr = ""
	s.ExtensionTicketErr = false
	if s.ExtensionPreview != nil && nodebridge.ViewOrigin(originURL) != nodebridge.ViewOrigin(norm) {
		a.subsystems.extUI.ReleaseViewOrigin(originURL)
	}
	if norm == "" {
		return
	}
	u, err := url.Parse(norm)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		s.BrowserErr = "Only http:// and https:// URLs are supported."
		return
	}
	var extLocaleTag string
	if s.ExtensionPreview != nil {
		extLocaleTag, _, _ = nodebridge.BrowserLocale(a.currentLocale())
		if s.BrowserView != nil && !s.BrowserView.IsDestroyed() && s.ExtensionLocale != extLocaleTag {
			s.BrowserView.Destroy()
			s.BrowserView = nil
		}
		s.ExtensionLocale = extLocaleTag
	} else if s.ExtensionLocale != "" {
		if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
			s.BrowserView.Destroy()
			s.BrowserView = nil
		}
		s.ExtensionLocale = ""
	}
	host := s.BrowserWindow
	if host == nil {
		host = a.win
	}
	if a.winLifecycle.runtimeReady && host != nil && !host.IsDestroyed() {
		created := false
		if s.BrowserView == nil || s.BrowserView.IsDestroyed() {
			pageOpts := mygo.PageOptions{Untrusted: true}
			if s.ExtensionPreview != nil {
				pageOpts.PreloadScript = nodebridge.LocalePreloadScript(extLocaleTag)
				pageOpts.PreloadAllFrames = true
			}
			wv, wErr := host.NewWebView(mygo.WebViewOptions{BackgroundColor: "#ffffff", Page: pageOpts})
			if wErr != nil {
				s.BrowserErr = wErr.Error()
				return
			}
			s.BrowserView = wv
			created = true
			wv.Page().OnDidFinishLoad(func() {
				if s.BrowserView == wv {
					s.BrowserCrashRecoveries = 0
				}
			})
			wv.Page().OnDidFailLoad(func(err *mygo.LoadError) {
				if s.BrowserView == wv && rightPanelBrowserMatchesLoadError(s, err) {
					s.BrowserErr = firstNonEmptyString(strings.TrimSpace(err.Description), "Failed to load page.")
					a.subsystems.extUI.InvalidateSurface(s)
				}
			})
			wv.Page().OnRenderProcessGone(func(reason string) {
				a.handleRightPanelBrowserRenderProcessGone(s, wv, reason)
			})
			wv.Page().OnPageTitleUpdated(func(ev *mygo.TitleEvent) {
				if s.BrowserView != wv || s.ExtensionPreview == nil || ev == nil {
					return
				}
				title := strings.TrimSpace(ev.Title)
				if title == "" || title == "Artideck" || title == "Artifacts · Artideck" || title == "Ryugi" || title == "Artifacts · Ryugi" || title == s.Title {
					return
				}
				s.Title = title
				a.subsystems.extUI.RememberInlineArtideckTitle(s.ExtensionPreview, title)
				a.subsystems.extUI.InvalidateSurface(s)
			})
		}
		loadTargetURL := norm
		if s.ExtensionPreview == nil {
			if port, subpath, ok := nodebridge.ParseLocalhostURL(norm); ok && a.activeKongdClient() != nil {
				targetNode := a.gwMgr().TargetNodeID(s.BrowserNodeID)
				if s.BrowserBridgePort > 0 && (s.BrowserBridgePort != port || s.BrowserBridgeNodeID != targetNode) {
					a.nodeBridge.CloseLoopbackPort(s.BrowserBridgeNodeID, s.BrowserBridgePort)
					s.BrowserBridgePort = 0
					s.BrowserBridgeNodeID = ""
				}
				bridgedURL, bErr := a.nodeBridge.EnsureLoopbackPortURL(a.activeKongdClient, targetNode, port, subpath)
				if bErr != nil {
					s.BrowserErr = bErr.Error()
					return
				}
				s.BrowserBridgeNodeID = targetNode
				s.BrowserBridgePort = port
				loadTargetURL = bridgedURL
			} else if s.BrowserBridgePort > 0 {
				a.nodeBridge.CloseLoopbackPort(s.BrowserBridgeNodeID, s.BrowserBridgePort)
				s.BrowserBridgePort = 0
				s.BrowserBridgeNodeID = ""
			}
		}
		if !created && sameURL && s.ExtensionPreview != nil {
			s.BrowserView.Page().ReloadIgnoringCache()
		} else if lErr := s.BrowserView.Page().LoadURL(loadTargetURL); lErr != nil {
			s.BrowserErr = lErr.Error()
			return
		}
	}
	if s.ExtensionPreview != nil && strings.TrimSpace(s.ExtensionPreview.Card.Title) != "" {
		s.Title = s.ExtensionPreview.Card.Title
	} else if u.Host != "" {
		s.Title = u.Host
	}
}

func (a *app) reloadRightPanelBrowser(s *extensionsui.PageSurface) {
	if s == nil {
		return
	}
	s.BrowserCrashRecoveries = 0
	if s.ExtensionPreview != nil {
		a.subsystems.extUI.LoadArtifactPreview(s.ExtensionPreview, s)
		return
	}
	if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		s.BrowserErr = ""
		s.BrowserView.Page().ReloadIgnoringCache()
		return
	}
	a.navigateRightPanelBrowser(s, s.BrowserURL)
}

func (a *app) renderRightPanelBrowserSurface(c *ui.Context, rc *rightPanelRenderCtx, s *rightPanelSurface) {
	t, p, tones, surf, tx, ownerChat := rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.ownerChat
	page := s.Page
	if page == nil {
		page = &extensionsui.PageSurface{}
		s.Page = page
	}
	if page.InlineArtideck != nil {
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			a.subsystems.extUI.RenderPage(c, t, p, tx, page, true)
		})
		return
	}
	submitAddress := func() {
		if page.BrowserURL != "" && normalizeRightPanelBrowserURL(page.BrowserDraft) == page.BrowserURL {
			a.reloadRightPanelBrowser(page)
		} else {
			originURL := page.BrowserURL
			if page.ExtensionPreviewCancel != nil {
				page.ExtensionPreviewCancel()
				page.ExtensionPreviewCancel = nil
			}
			page.ExtensionPreview = nil
			page.BrowserRefreshing = false
			page.RelPath = ""
			s.RelPath = ""
			a.navigateRightPanelBrowser(page, page.BrowserDraft)
			syncRightPanelSurfacePageTitle(s, page)
			a.subsystems.extUI.ReleaseViewOrigin(originURL)
		}
		c.Services().Invalidate()
	}
	ui.Row(c.Key("rp-browser-bar-"+s.ID)).FillWidth().Height(36).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		inp := ui.TextInputBase(c.Key("rp-browser-url-"+s.ID), &page.BrowserDraft).
			Placeholder(tx.RpBrowserURLPlaceholder()).PlaceholderColor(tones.Tertiary).
			Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(6).
			FontSize(12).TextColor(p.Text).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
		inp.OnSubmit(submitAddress)

		goBtn := ui.ButtonBase(c.Key("rp-browser-go-"+s.ID)).Height(26).Padding(0, 10).Radius(6).Center().Shrink(0).
			Label(tx.RpBrowserGo()).Background(p.AccentContainer)
		goBtn.Children(func() {
			ui.Text(c, tx.RpBrowserGo()).FontSize(11.5).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
		})
		goBtn.OnClick(submitAddress)

		if page.BrowserURL != "" {
			reloadBtn := ui.ButtonBase(c.Key("rp-browser-reload-"+s.ID)).Size(26, 26).Radius(6).Center().Shrink(0).
				Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload()).Disabled(page.BrowserRefreshing)
			if reloadBtn.Hovered() {
				reloadBtn.Background(p.Hover)
			}
			reloadBtn.Children(func() { kit.RefreshIcon.ActionView(c, tones.Secondary) })
			reloadBtn.OnClick(func() {
				a.reloadRightPanelBrowser(page)
				c.Services().Invalidate()
			})

			extBtn := ui.ButtonBase(c.Key("rp-browser-ext-"+s.ID)).Size(26, 26).Radius(6).Center().Shrink(0).
				Label(tx.RpBrowserOpenExternal()).Tooltip(tx.RpBrowserOpenExternal())
			if extBtn.Hovered() {
				extBtn.Background(p.Hover)
			}
			extBtn.Children(func() {
				kit.ExternalOpenIcon.ActionView(c, tones.Secondary)
			})
			extBtn.OnClick(func() {
				if a.winLifecycle.runtimeReady {
					dest := page.BrowserURL
					go func() { _ = mygo.Shell.OpenExternal(dest) }()
				}
			})
		}
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}

	if page.BrowserView != nil && !page.BrowserView.IsDestroyed() && page.BrowserURL != "" {
		ui.Column(c.Key("rp-browser-wv-" + s.ID)).Grow(1).FillWidth().MinHeight(0).Padding(8).Gap(6).Children(func() {
			if page.BrowserErr != "" {
				ui.Text(c, page.BrowserErr).FontSize(11.5).TextColor(p.Danger).SingleLine().Ellipsis("…").Selectable()
			}
			ui.WebView(c, page.BrowserView).Grow(1).MinHeight(0).Radius(8).Clip()
		})
		return
	}

	ui.Column(c.Key("rp-browser-empty-" + s.ID)).Grow(1).FillWidth().MinHeight(0).Center().Padding(24).Gap(10).Children(func() {
		kit.RpBrowserIcon.StandardView(c, tones.Tertiary)
		if page.BrowserURL != "" {
			ui.Text(c, page.BrowserURL).Font(a.monoFontFamily()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
		} else {
			ui.Text(c, tx.RpBrowserEmptyTitle()).FontSize(12.5).TextColor(tones.Secondary).TextAlign(ui.Center)
		}
		if page.BrowserErr != "" {
			ui.Text(c, page.BrowserErr).FontSize(11.5).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
		}
		var servers []struct{ Port int }
		if ownerChat != nil {
			rawServers := a.threadDetails().CachedLocalDevServers(ownerChat.ID)
			for _, srv := range rawServers {
				servers = append(servers, struct{ Port int }{Port: srv.Port})
			}
		}
		if len(servers) > 0 {
			ui.Row(c).Gap(6).Wrap().Justify(ui.Center).Children(func() {
				for _, srv := range servers {
					u := fmt.Sprintf("http://localhost:%d", srv.Port)
					pill := ui.ButtonBase(c.Key(fmt.Sprintf("rp-srv-pill-%s-%d", s.ID, srv.Port))).
						Height(24).Padding(0, 9).Radius(12).Center().Label(u).Background(surf.SegmentTrackBg)
					pill.Children(func() {
						ui.Text(c, u).Font(a.monoFontFamily()).FontSize(11).TextColor(p.Accent).SingleLine()
					})
					pill.OnClick(func() {
						a.navigateRightPanelBrowser(page, u)
						syncRightPanelSurfacePageTitle(s, page)
						c.Services().Invalidate()
					})
				}
			})
		}
	})
}

func (a *app) renderRightPanelFilesSurface(c *ui.Context, rc *rightPanelRenderCtx, subBlk *UIBlock) {
	t, p, tones, surf, tx, fadeContent := rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.flags.fadeContent
	root := a.explorer().ExplorerRoot(subBlk.ID)
	rootLabel := pathfmt.ShortenHome(root)
	if a.useTouchUI(c) {
		if proj, ok := a.agentPaneProject(subBlk); ok && strings.TrimSpace(proj.Name) != "" {
			rootLabel = proj.Name
		} else if base := filepath.Base(root); base != "" && base != "." && base != "/" {
			rootLabel = base
		}
	}
	barH := a.touchControlSize(c, 32)
	btnSz := a.touchControlSize(c, 22)
	ui.Row(c.Key("rp-files-bar-"+subBlk.ID)).FillWidth().Height(barH).Shrink(0).Padding(0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		kit.ExplorerIcon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, rootLabel).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(pathfmt.ShortenHome(root))

		hidIcon := kit.EyeIcon
		hidTip := tx.ExplorerShowHidden()
		if subBlk.ExplorerShowHidden {
			hidIcon = kit.EyeSlashIcon
			hidTip = tx.ExplorerHideHidden()
		}
		hidBtn := ui.ButtonBase(c.Key("rp-files-hid-"+subBlk.ID)).Size(btnSz, btnSz).Radius(6).Center().Shrink(0).
			Label(hidTip).Tooltip(hidTip)
		if hidBtn.Pressed() {
			hidBtn.Background(p.Pressed)
		} else if hidBtn.Hovered() {
			hidBtn.Background(p.Hover)
		}
		hidBtn.Children(func() { hidIcon.ActionView(c, tones.Secondary) })
		hidBtn.OnClick(func() {
			subBlk.ExplorerShowHidden = !subBlk.ExplorerShowHidden
			c.Services().Invalidate()
		})

		refBtn := ui.ButtonBase(c.Key("rp-files-ref-"+subBlk.ID)).Size(btnSz, btnSz).Radius(6).Center().Shrink(0).
			Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
		if refBtn.Pressed() {
			refBtn.Background(p.Pressed)
		} else if refBtn.Hovered() {
			refBtn.Background(p.Hover)
		}
		refBtn.Children(func() { kit.RefreshIcon.ActionView(c, tones.Secondary) })
		refBtn.OnClick(func() { a.explorer().RefreshExplorerPane(subBlk.ID) })
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}
	ui.Column(c.Key("rp-files-tree-" + subBlk.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		a.explorer().RenderExplorerBlock(c, explorer.RenderExplorerOpts{Theme: t, Palette: p, Metrics: kit.Metrics(a.density == 1), BlockID: subBlk.ID, FadeContent: fadeContent})
	})
}

func prStateBadgeColors(p kit.Palette, tx locales.Messages, pr kongrpc.FSGitPullRequestItem) (label string, bg, fg ui.Color) {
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

func (a *app) renderRightPanelSinglePRSurface(c *ui.Context, rc *rightPanelRenderCtx, s *rightPanelSurface) {
	t, p, tones, surf, tx, rpID, rp, sid, root := rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.blk.ID, rc.rp, rc.sid, rc.root
	a.ensureRightPanelPRs(rpID, rp, sid, root, false)
	if rp.prLoading && !rp.prLoaded {
		ui.Column(c).Fill().Center().Gap(8).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 16, t.Dark, p, a.agentMotionDisabled(c))
		})
		return
	}
	var target *kongrpc.FSGitPullRequestItem
	for i := range rp.prOut.PullRequests {
		if s.PRNumber > 0 && rp.prOut.PullRequests[i].Number == s.PRNumber {
			target = &rp.prOut.PullRequests[i]
			break
		}
	}
	if target == nil && rp.prOut.CurrentPR != nil {
		target = rp.prOut.CurrentPR
	}
	if target == nil {
		kit.RenderFilePreviewEmptyCard(c, p, kit.WSPullRequestIcon, tx.RpDisabledNoBranchPR(), "", nil)
		return
	}
	pr := *target
	s.Title = fmt.Sprintf("PR #%d", pr.Number)
	ui.Scroll(c.Key("rp-pr-scroll-"+s.ID)).Fill().TrackScroll(&rp.prScroll).ScrollbarAxes(false, true).Children(func() {
		prCol := ui.Column(c.Key("rp-pr-col-" + s.ID)).FillWidth().Padding(16).Gap(10).Selectable()
		a.attachPanelSelectable(c, rpID, kit.TextSelectionSource{Kind: "pr"}, prCol)
		prCol.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				stLabel, stBg, stFg := prStateBadgeColors(p, tx, pr)
				kit.AgentReqPillBadge(c, stBg, ui.Color{}, stFg, stLabel, false)
				ui.Text(c, fmt.Sprintf("#%d", pr.Number)).Font(a.monoFontFamily()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				ui.Box(c).Grow(1)
				if pr.URL != "" {
					openBtn := ui.ButtonBase(c.Key("rp-pr-gh-"+s.ID)).Height(24).Padding(0, 9).Radius(6).Gap(5).
						AlignItems(ui.Center).Label(tx.RpPROpenInGitHub()).Background(surf.SegmentTrackBg)
					openBtn.Children(func() {
						kit.ExternalOpenIcon.StandardView(c, tones.Secondary)
						ui.Text(c, tx.RpPROpenInGitHub()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					openBtn.OnClick(func() {
						if a.winLifecycle.runtimeReady {
							u := pr.URL
							go func() { _ = mygo.Shell.OpenExternal(u) }()
						}
					})
				}
			})
			ui.Text(c, pr.Title).FontSize(15).FontWeight(600).TextColor(p.Text)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, pr.HeadRefName+" → "+pr.BaseRefName).Font(a.monoFontFamily()).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
				if pr.Additions > 0 || pr.Deletions > 0 {
					ui.Text(c, "+"+kit.FormatGitStatCount(pr.Additions)).FontSize(11.5).FontWeight(500).TextColor(p.Success).FontFeatures("tnum").SingleLine()
					ui.Text(c, "-"+kit.FormatGitStatCount(pr.Deletions)).FontSize(11.5).FontWeight(500).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
				}
			})
			if strings.TrimSpace(pr.Body) != "" {
				ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)
				ui.Text(c, strings.TrimSpace(pr.Body)).FontSize(12.5).TextColor(p.Text)
			}
		})
	})
}

func (a *app) renderRightPanelLinkedPRsSurface(c *ui.Context, rc *rightPanelRenderCtx) {
	t, p, tones, surf, tx, rpID, rp, ownerChat, sid, root :=
		rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.blk.ID, rc.rp, rc.ownerChat, rc.sid, rc.root
	a.ensureRightPanelPRs(rpID, rp, sid, root, false)
	if rp.prLoading && !rp.prLoaded {
		ui.Column(c).Fill().Center().Gap(8).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 16, t.Dark, p, a.agentMotionDisabled(c))
		})
		return
	}
	if len(rp.prOut.PullRequests) == 0 {
		kit.RenderFilePreviewEmptyCard(c, p, kit.RpLinkedPRIcon, tx.RpDisabledNoLinkedPRs(), "", nil)
		return
	}
	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}
	ui.Scroll(c.Key("rp-prs-list-"+rpID)).Fill().TrackScroll(&rp.prScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(10).Gap(4).Children(func() {
			for _, item := range rp.prOut.PullRequests {
				pr := item
				row := ui.ButtonBase(c.Key(fmt.Sprintf("rp-pr-row-%s-%d", rpID, pr.Number))).
					FillWidth().Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).
					Label(fmt.Sprintf("#%d %s", pr.Number, pr.Title))
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				stLabel, stBg, stFg := prStateBadgeColors(p, tx, pr)
				row.Children(func() {
					kit.WSPullRequestIcon.StandardView(c, stFg).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, pr.Title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Text(c, fmt.Sprintf("#%d · %s → %s", pr.Number, pr.HeadRefName, pr.BaseRefName)).
							Font(a.monoFontFamily()).FontSize(11).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
					})
					kit.AgentReqPillBadge(c, stBg, ui.Color{}, stFg, stLabel, false)
				})
				row.OnClick(func() {
					a.openRightPanelSurface(anchorID, rpKindPR, strconv.Itoa(pr.Number))
				})
			}
		})
	})
}

func (a *app) renderRightPanelRemoteDesktopSurface(c *ui.Context, rc *rightPanelRenderCtx, s *rightPanelSurface) {
	p, tx, rpID, rp, ownerChat, contentPaneW := rc.p, rc.tx, rc.blk.ID, rc.rp, rc.ownerChat, rc.contentPaneW
	rd := a.remoteDesktop()
	if rd.RenderEmbeddedSurface(c, remotedesktop.EmbeddedSurfaceOpts{
		Palette:      p,
		Tx:           tx,
		RightPanelID: rpID,
		SurfaceID:    s.ID,
		ContentPaneW: contentPaneW,
		SetTitle:     func(title string) { s.Title = title },
		OnClose:      func() { a.closeRightPanelSurface(rpID, rp, s.ID) },
		OnPopOut:     func() { rd.PopOutToWindow() },
	}) {
		return
	}

	// Fallback if the embedded session was disconnected or moved elsewhere.
	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}
	kit.RenderFilePreviewEmptyCard(c, p, kit.WSRemoteDesktopIcon, tx.RpSurfaceRemoteDesktop(), tx.RemoteDesktopSessionTooltip(), func() {
		kit.SettingsPrimaryButton(c, "rp-rd-reopen-"+rpID, p, tx.RemoteRetry()).OnClick(func() {
			a.openRightPanelSurface(anchorID, rpKindRemoteDesktop, "")
		})
	})
}
