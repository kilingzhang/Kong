package browser

import (
	"net/url"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// filePage is an HTML file of a session on another Mac, shown in a file tab:
// that Mac opens the file, which can load the files beside it, and this
// device streams it.
type filePage struct {
	path string
	page *PageSurface
}

// UsesRemoteFilePage reports whether the file tab key shows an HTML file of
// serverID's session from that Mac rather than drawing it here.
func (c *Controller) UsesRemoteFilePage(key, serverID string) bool {
	if fp := c.filePages[key]; fp != nil && fp.page.LocalOnly {
		return false
	}
	mgr := c.host.RemotePages()
	if mgr == nil {
		return false
	}
	_, ok := mgr.Handles(kit.NormalizeServerID(serverID))
	return ok
}

// RenderRemoteFilePage draws the file tab key's HTML file at path as a page
// streamed from serverID's Mac. It reports false when the tab should draw the
// file here instead.
func (c *Controller) RenderRemoteFilePage(uc *ui.Context, p kit.Palette, tx locales.Messages, anchorBlockID, key, serverID, path string) bool {
	if !c.UsesRemoteFilePage(key, serverID) {
		return false
	}
	fp := c.filePages[key]
	if fp != nil && fp.path != path {
		c.CloseRemoteFilePage(key)
		fp = nil
	}
	if fp == nil {
		fp = c.openFilePage(anchorBlockID, kit.NormalizeServerID(serverID), path)
		if c.filePages == nil {
			c.filePages = make(map[string]*filePage)
		}
		c.filePages[key] = fp
	}
	c.renderRemoteBody(uc, fp.page, remoteBodyOpts{
		key: key, palette: p, tx: tx, secondary: p.Muted, tertiary: p.Muted,
		padding: 10, radius: 8, background: p.Canvas,
	})
	return true
}

func (c *Controller) openFilePage(anchorBlockID, serverID, path string) *filePage {
	mgr := c.host.RemotePages()
	label, _ := mgr.Handles(serverID)
	fileURL := (&url.URL{Scheme: "file", Path: path}).String()
	page := &PageSurface{
		Title: filepath.Base(path), BrowserURL: fileURL, BrowserDraft: fileURL,
		BrowserNodeID: serverID, BrowserAnchorBlockID: anchorBlockID,
		RemoteHost: label, filePage: true,
	}
	page.Remote = mgr.Open(serverID, fileURL, RemotePageHooks{
		OnChange: func() { c.syncRemotePage(page) },
		OnPopup: func(target string) {
			if page.Remote != nil {
				c.openFromSurface(page, target)
			}
		},
	})
	return &filePage{path: path, page: page}
}

// CloseRemoteFilePage closes the file tab key's streamed page, here and on
// the other Mac.
func (c *Controller) CloseRemoteFilePage(key string) {
	fp := c.filePages[key]
	if fp == nil {
		return
	}
	if fp.page.Remote != nil {
		fp.page.Remote.Close()
		fp.page.Remote = nil
	}
	delete(c.filePages, key)
}
