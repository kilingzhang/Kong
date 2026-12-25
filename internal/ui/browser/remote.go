package browser

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// navigateRemote loads norm in the Mac the page's session runs on, when it
// runs on another Mac: that Mac opens the page with its own sign-ins and this
// device streams it. It reports false when the page belongs here.
func (c *Controller) navigateRemote(page *PageSurface, norm string) bool {
	if page.Remote != nil {
		page.Remote.Navigate(norm)
		return true
	}
	if page.LocalOnly || page.route != nil {
		return false
	}
	mgr := c.host.RemotePages()
	if mgr == nil {
		return false
	}
	label, ok := mgr.Handles(page.BrowserNodeID)
	if !ok {
		return false
	}
	if page.BrowserView != nil && !page.BrowserView.IsDestroyed() {
		page.BrowserView.Destroy()
	}
	page.BrowserView = nil
	c.releaseLoopbackBridge(page)
	page.RemoteHost = label
	page.Remote = mgr.Open(page.BrowserNodeID, norm, RemotePageHooks{
		OnChange: func() { c.syncRemotePage(page) },
		OnPopup: func(target string) {
			if page.Remote != nil {
				c.openFromSurface(page, target)
			}
		},
	})
	return true
}

// syncRemotePage copies the remote page's address bar state onto page,
// keeping an address the user is still typing.
func (c *Controller) syncRemotePage(page *PageSurface) {
	if page.Remote == nil {
		return
	}
	st := page.Remote.State()
	prevURL, prevHost := page.BrowserURL, initialBrowserTitle(page.BrowserURL)
	if u := strings.TrimSpace(st.URL); u != "" && u != prevURL {
		page.BrowserURL = u
		if page.BrowserDraft == prevURL || strings.TrimSpace(page.BrowserDraft) == "" {
			page.BrowserDraft = u
		}
	}
	page.BrowserErr = st.Error
	page.Loading = st.Loading && page.Remote.Phase() == RemoteStreaming
	switch title := strings.TrimSpace(st.Title); {
	case title != "":
		page.Title = title
	case page.Title == "" || strings.EqualFold(page.Title, prevHost):
		page.Title = initialBrowserTitle(page.BrowserURL)
	}
}

// OpenHere stops streaming page from the other Mac and opens it on this
// device instead, as the user asked.
func (c *Controller) OpenHere(page *PageSurface) {
	if page == nil || page.Remote == nil {
		return
	}
	page.Remote.Close()
	page.Remote = nil
	page.RemoteHost = ""
	page.LocalOnly = true
	page.Loading = false
	c.Navigate(page, page.BrowserURL)
	c.host.InvalidateAllWindows()
}

func (s *PageSurface) navState() (canBack, canForward bool) {
	if s.Remote != nil {
		st := s.Remote.State()
		return st.CanGoBack, st.CanGoForward
	}
	if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		pg := s.BrowserView.Page()
		return pg.CanGoBack(), pg.CanGoForward()
	}
	return false, false
}

func (s *PageSurface) goBack() {
	if s.Remote != nil {
		s.Remote.GoBack()
	} else if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		s.BrowserView.Page().GoBack()
	}
}

func (s *PageSurface) goForward() {
	if s.Remote != nil {
		s.Remote.GoForward()
	} else if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		s.BrowserView.Page().GoForward()
	}
}

// renderRemoteHostChip names the Mac a streamed page runs on, in the address
// bar, so it is clear whose sign-ins the page uses.
func renderRemoteHostChip(uc *ui.Context, key string, page *PageSurface, p kit.Palette, tone ui.Color, tx locales.Messages, touch bool) {
	if page.Remote == nil || strings.TrimSpace(page.RemoteHost) == "" {
		return
	}
	h, font := float32(22), kit.FontCaption
	if touch {
		h, font = 28, kit.FontLabel
	}
	tip := tx.RpBrowserRemoteHostTooltip(page.RemoteHost)
	ui.Row(uc.Key(key)).Height(h).Padding(0, 7).Gap(4).Radius(h/2).AlignItems(ui.Center).Shrink(1).MinWidth(0).
		MaxWidth(160).Background(p.SurfaceSubtle).Border(0.5, p.Border).Tooltip(tip).Label(tip).Children(func() {
		kit.WSRemoteDesktopIcon.View(uc, 12, tone)
		ui.Text(uc, page.RemoteHost).FontSize(font).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
	})
}

type remoteBodyOpts struct {
	key        string
	palette    kit.Palette
	tx         locales.Messages
	secondary  ui.Color
	tertiary   ui.Color
	padding    float32
	radius     float32
	background ui.Color
	// safeBottom is how much of the bottom the device covers itself.
	safeBottom float32
}

// renderRemoteBody draws a streamed page: the live picture once it streams
// (kept up while it reconnects, with the notice over it: the page is as large
// as its view), otherwise what is happening and what the user can do about it.
func (c *Controller) renderRemoteBody(uc *ui.Context, page *PageSurface, opts remoteBodyOpts) {
	rp := page.Remote
	rp.Rendered()
	host := kit.FirstNonEmptyString(strings.TrimSpace(page.RemoteHost), strings.TrimSpace(rp.Label()))
	phase, surf := rp.Phase(), rp.Surface()
	live := surf != nil && (phase == RemoteStreaming || (phase == RemoteConnecting && rp.HasStreamed()))
	ui.Column(uc.Key(opts.key)).Grow(1).FillWidth().MinHeight(0).Padding(opts.padding).Children(func() {
		box := ui.Box(uc.Key(opts.key + "-view")).Grow(1).FillWidth().MinHeight(0).Radius(opts.radius).Clip().Background(opts.background)
		if b := box.LayoutBounds(); b.W > 0 && b.H > 0 {
			rp.ViewSized(float64(b.W), float64(b.H))
		}
		box.Children(func() {
			if !live {
				c.renderRemoteStatus(uc, page, host, opts)
				return
			}
			ui.NativeView(uc, surf).Fill()
			if phase == RemoteConnecting {
				kit.RenderWaitingOver(uc, opts.key+"-reconnecting", opts.tx.RpBrowserRemoteReconnecting(host))
				return
			}
			c.renderPageProblem(uc, opts.key+"-problem", opts.tx, page, opts.safeBottom)
		})
	})
}

func (c *Controller) renderRemoteStatus(uc *ui.Context, page *PageSurface, host string, opts remoteBodyOpts) {
	rp, p, tx := page.Remote, opts.palette, opts.tx
	ui.Column(uc.Key(opts.key + "-status")).Fill().Center().Padding(24).Gap(10).Children(func() {
		if rp.Phase() != RemoteFailed {
			kit.RenderPixelOrbitSpinner(uc, 18, uc.Theme().Dark, p, kit.MotionContextDisabled(uc))
			msg := tx.RpBrowserRemoteOpening(host)
			if rp.HasStreamed() {
				msg = tx.RpBrowserRemoteReconnecting(host)
			}
			ui.Text(uc, msg).FontSize(kit.FontBody).TextColor(opts.secondary).TextAlign(ui.Center)
			return
		}
		kit.RpBrowserIcon.StandardView(uc, opts.tertiary)
		ui.Text(uc, tx.RpBrowserRemoteFailedTitle(host)).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).TextAlign(ui.Center)
		failure, detail := rp.Failure()
		ui.Text(uc, remoteFailureText(tx, failure, host)).FontSize(kit.FontLabel).TextColor(opts.secondary).TextAlign(ui.Center).MaxWidth(360)
		if strings.TrimSpace(detail) != "" {
			ui.Text(uc, detail).FontSize(kit.FontCaption).TextColor(opts.tertiary).TextAlign(ui.Center).MaxWidth(360).Selectable()
		}
		ui.Row(uc.Key(opts.key+"-actions")).Gap(8).Padding(6, 0, 0, 0).Children(func() {
			renderRemoteAction(uc, opts.key+"-retry", tx.RpBrowserRemoteTryAgain(), p, true, func() {
				rp.Retry()
				uc.Services().Invalidate()
			})
			renderRemoteAction(uc, opts.key+"-here", tx.RpBrowserRemoteOpenHere(), p, false, func() { c.OpenHere(page) })
		})
	})
}

func renderRemoteAction(uc *ui.Context, key, label string, p kit.Palette, primary bool, click func()) {
	h := float32(26)
	if kit.UsesTouchControls(uc) {
		h = 36
	}
	b := ui.ButtonBase(uc.Key(key)).Height(h).Padding(0, 12).Radius(8).Center().Label(label)
	fg := p.Text
	if primary {
		b.Background(p.AccentContainer)
		fg = p.AccentOnContainer
		if b.Pressed() {
			b.Background(p.AccentContainer.Mix(p.Text, 0.08))
		}
	} else {
		b.Background(p.Canvas).Border(0.5, p.Border)
		if b.Pressed() {
			b.Background(p.Pressed)
		} else if kit.TouchHover(uc, b) {
			b.Background(p.Hover)
		}
	}
	b.Children(func() {
		ui.Text(uc, label).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
	})
	b.OnClick(click)
}

func remoteFailureText(tx locales.Messages, f RemoteFailure, host string) string {
	switch f {
	case RemoteFailNeedsPairing:
		return tx.RpBrowserRemoteFailNeedsPairing(host)
	case RemoteFailOutdated:
		return tx.RpBrowserRemoteFailOutdated(host)
	case RemoteFailAppClosed:
		return tx.RpBrowserRemoteFailAppClosed(host)
	case RemoteFailScreenRecording:
		return tx.RpBrowserRemoteFailScreenRecording(host)
	case RemoteFailControl:
		return tx.RpBrowserRemoteFailControl(host)
	case RemoteFailEndedThere:
		return tx.RpBrowserRemoteFailEndedThere(host)
	case RemoteFailUnreachable:
		return tx.RpBrowserRemoteFailUnreachable(host)
	}
	return tx.RpBrowserRemoteFailOther(host)
}
