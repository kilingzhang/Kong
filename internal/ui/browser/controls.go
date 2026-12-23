package browser

import (
	"strings"

	"github.com/egoist/mygo"

	"kong/internal/kongproto"
)

// FocusAddress focuses and selects the address bar of page on the next render.
func (c *Controller) FocusAddress(page *PageSurface) {
	if c == nil || page == nil {
		return
	}
	page.address.focusRequested = true
	c.host.InvalidateAllWindows()
}

// StopLoading stops the navigation page is loading and clears its loading state.
func (c *Controller) StopLoading(page *PageSurface) {
	if c == nil || page == nil {
		return
	}
	if page.Remote != nil {
		page.Remote.command(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdStop})
	}
	if page.BrowserView != nil && !page.BrowserView.IsDestroyed() {
		page.BrowserView.Page().Stop()
	}
	if page.routePending {
		page.routeSeq++
		page.routePending = false
	}
	page.Loading = false
	c.host.InvalidateAllWindows()
}

// ReloadPage reloads page, or navigates to its address again when its view is gone.
func (c *Controller) ReloadPage(page *PageSurface) {
	c.Reload(page)
}

// GoBack moves page back in its history and reports whether history moved.
func (c *Controller) GoBack(page *PageSurface) bool { return c.goHistory(page, -1) }

// GoForward moves page forward in its history and reports whether history moved.
func (c *Controller) GoForward(page *PageSurface) bool { return c.goHistory(page, 1) }

func (c *Controller) goHistory(page *PageSurface, delta int) bool {
	if c == nil || page == nil {
		return false
	}
	back, forward := page.navState()
	if delta < 0 {
		if !back {
			return false
		}
		page.goBack()
	} else {
		if !forward {
			return false
		}
		page.goForward()
	}
	if page.Remote != nil {
		return true
	}
	page.Loading = true
	c.host.InvalidateAllWindows()
	return true
}

// HandleFindShortcut routes an open, next, or previous find command to page.
func (c *Controller) HandleFindShortcut(page *PageSurface, op string) bool {
	if c == nil || page == nil {
		return false
	}
	if page.Remote != nil {
		return false
	}
	switch op {
	case "open":
		page.FindOpen = true
		page.FindPendingFocus = true
		c.host.InvalidateAllWindows()
		return true
	case "close":
		c.CloseFind(page)
		return true
	case "next":
		if !page.FindOpen || strings.TrimSpace(page.FindQuery) == "" {
			return false
		}
		c.find(page, mygo.FindOptions{FindNext: true, MatchCase: page.FindMatchCase})
		return true
	case "prev":
		if !page.FindOpen || strings.TrimSpace(page.FindQuery) == "" {
			return false
		}
		c.find(page, mygo.FindOptions{FindNext: true, Backward: true, MatchCase: page.FindMatchCase})
		return true
	}
	return false
}

// FindOpen reports whether page shows its find bar.
func (c *Controller) FindOpen(page *PageSurface) bool {
	return c != nil && page != nil && page.FindOpen
}

// CloseFind hides the find bar of page and clears its highlights.
func (c *Controller) CloseFind(page *PageSurface) {
	if c == nil || page == nil {
		return
	}
	page.FindOpen = false
	page.FindPendingFocus = false
	page.FindQuery = ""
	page.FindMatches, page.FindActive = 0, 0
	if page.BrowserView != nil && !page.BrowserView.IsDestroyed() {
		page.BrowserView.Page().StopFindInPage()
		page.BrowserView.Focus()
	}
	c.host.InvalidateAllWindows()
}

// find searches page with opts and records how many matches it reported.
func (c *Controller) find(page *PageSurface, opts mygo.FindOptions) {
	if page == nil {
		return
	}
	if page.BrowserView == nil || page.BrowserView.IsDestroyed() || strings.TrimSpace(page.FindQuery) == "" {
		page.FindMatches, page.FindActive = 0, 0
		return
	}
	res, err := page.BrowserView.Page().FindInPage(page.FindQuery, opts)
	if err != nil {
		page.FindMatches, page.FindActive = 0, 0
		return
	}
	page.FindMatches, page.FindActive = res.Matches, res.Active
}

// toggleFindMatchCase turns case sensitivity on or off and searches again.
func (c *Controller) toggleFindMatchCase(page *PageSurface) {
	if c == nil || page == nil {
		return
	}
	page.FindMatchCase = !page.FindMatchCase
	c.find(page, mygo.FindOptions{MatchCase: page.FindMatchCase})
	c.host.InvalidateAllWindows()
}
