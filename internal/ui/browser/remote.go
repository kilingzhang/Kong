package browser

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/remoteview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func renderRemoteHostChip(key string, page *PageSurface, p kit.Palette, tone style.Color, tx locales.Messages, touch bool) {
	live.Show(func() bool { return page.Remote != nil && strings.TrimSpace(page.RemoteHost) != "" }, func() {
		h, font := float32(22), kit.FontCaption
		if touch {
			h, font = 28, kit.FontLabel
		}
		tip := live.Of(func() string { return tx.RpBrowserRemoteHostTooltip(page.RemoteHost) })
		ui.Row().Key(key).Style(style.Height(h), style.Padding(0, 7), style.Gap(4), style.Radius(h/2), style.Align(style.Center), style.Shrink(1), style.MinWidth(0), style.MaxWidth(160), style.Background(p.SurfaceSubtle), style.BorderWidth(0.5), style.BorderColor(p.Border)).Tooltip(tip).Label(tip).Children(func() {
			kit.WSRemoteDesktopIcon.View(12, tone)
			ui.Text(live.Of(func() string { return page.RemoteHost })).Style(style.FontSize(font), style.FontWeight(kit.WeightMedium), style.TextColor(tone), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
		})
	})
}

type remoteBodyOpts struct {
	key        string
	palette    kit.Palette
	tx         locales.Messages
	secondary  style.Color
	tertiary   style.Color
	padding    float32
	radius     float32
	background style.Color
	// safeBottom is how much of the bottom the device covers itself.
	safeBottom func() float32
}

// renderRemoteBody draws a streamed page: the live picture once it streams
// (kept up while it reconnects, with the notice over it: the page is as large
// as its view), otherwise what is happening and what the user can do about it.
func (c *Controller) renderRemoteBody(page *PageSurface, opts remoteBodyOpts) {
	rp := live.Of(func() *RemotePage { return page.Remote })
	live.Sync(func() {
		rp().Rendered()
	})
	host := live.Of(func() string {
		return kit.FirstNonEmptyString(strings.TrimSpace(page.RemoteHost), strings.TrimSpace(rp().Label()))
	})
	phase := live.Of(func() RemotePhase { return rp().Phase() })
	surf := live.Of(func() remoteview.Surface { return rp().Surface() })
	streams := live.Of(func() bool {
		return surf() != nil && (phase() == RemoteStreaming || (phase() == RemoteConnecting && rp().HasStreamed()))
	})
	ui.Column().Key(opts.key).Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0), style.Padding(opts.padding)).Children(func() {
		box := ui.Box().Key(opts.key+"-view").Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0), style.Radius(opts.radius), style.Overflow(style.Clip), style.Background(opts.background))
		size := box.Size()
		tell := func() {
			if room := size.Peek(); rp() != nil && room.Width > 0 && room.Height > 0 {
				rp().ViewSized(float64(room.Width), float64(room.Height))
			}
		}
		ui.Watch(size.Get, func(_, _ ui.Size) { tell() })
		live.Sync(tell)
		box.Children(func() {
			live.Show(streams, func() {
				live.View(func() {
					ui.NativeView(live.Read(surf)).Style(style.Width(style.Fill), style.Height(style.Fill))
				})
				live.Show(func() bool { return phase() == RemoteConnecting }, func() {
					live.View(func() {
						kit.RenderWaitingOver(opts.key+"-reconnecting", live.Of(func() string { return opts.tx.RpBrowserRemoteReconnecting(host()) }))
					})
				}, func() {
					c.renderPageProblem(opts.key+"-problem", opts.tx, page, opts.safeBottom)
				})
			}, func() {
				live.View(func() { c.renderRemoteStatus(page, live.Read(host), opts) })
			})
		})
	})
}

func (c *Controller) renderRemoteStatus(page *PageSurface, host string, opts remoteBodyOpts) {
	rp := live.Of(func() *RemotePage { return page.Remote })
	p := opts.palette
	tx := opts.tx
	ui.Column().Key(opts.key+"-status").Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(10)).Children(func() {
		live.Show(func() bool { return rp().Phase() != RemoteFailed }, func() {
			kit.RenderPixelOrbitSpinner(18, kit.IsDark(), p, kit.MotionContextDisabled())
			msg := live.Of(func() string {
				if rp().HasStreamed() {
					return tx.RpBrowserRemoteReconnecting(host)
				}
				return tx.RpBrowserRemoteOpening(host)
			})
			ui.Text(msg).Style(style.FontSize(kit.FontBody), style.TextColor(opts.secondary), style.TextAlign(style.Center))
		}, func() {
			kit.RpBrowserIcon.StandardView(opts.tertiary)
			ui.Text(tx.RpBrowserRemoteFailedTitle(host)).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.TextAlign(style.Center))
			failure, detail := live.Two(func() (RemoteFailure, string) { return rp().Failure() })
			ui.Text(live.Read(func() string { return remoteFailureText(tx, failure(), host) })).Style(style.FontSize(kit.FontLabel), style.TextColor(opts.secondary), style.TextAlign(style.Center), style.MaxWidth(360))
			if live.Read(func() bool { return strings.TrimSpace(detail()) != "" }) {
				ui.Text(detail).Style(style.FontSize(kit.FontCaption), style.TextColor(opts.tertiary), style.TextAlign(style.Center), style.MaxWidth(360)).Selectable()
			}
			ui.Row().Key(opts.key+"-actions").Style(style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
				renderRemoteAction(opts.key+"-retry", tx.RpBrowserRemoteTryAgain(), p, true, func() {
					rp().Retry()
				})
				renderRemoteAction(opts.key+"-here", tx.RpBrowserRemoteOpenHere(), p, false, func() { c.OpenHere(page) })
			})
		})
	})
}

func renderRemoteAction(key, label string, p kit.Palette, primary bool, click func()) {
	h := float32(26)
	if kit.UsesTouchControls() {
		h = 36
	}
	b := ui.ButtonBase().Key(key).Style(style.Height(h), style.Padding(0, 12), style.Radius(8), style.Align(style.Center), style.Justify(style.Center)).Label(label)
	fg := p.Text
	if primary {
		b.Style(style.Background(p.AccentContainer))
		fg = p.AccentOnContainer
		b.Style(style.Pressed(style.Background(p.AccentContainer.Mix(p.Text, 0.08))))
	} else {
		b.Style(style.Background(p.Canvas), style.BorderWidth(0.5), style.BorderColor(p.Border))
		b.Style(kit.Hovered(style.Background(p.Hover)))
		b.Style(style.Pressed(style.Background(p.Pressed)))
	}
	b.Children(func() {
		ui.Text(label).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightStrong), style.TextColor(fg), style.SingleLine(true))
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
