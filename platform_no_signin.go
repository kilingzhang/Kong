//go:build !ios

package main

// openAppSignIn opens the page in the user's browser, which does not say when
// it is closed.
func (a *app) openAppSignIn(url string, _ func()) { a.openSignInBrowser(url) }

// closeAppSignIn brings Kong back in front of the browser.
func (a *app) closeAppSignIn() {
	if a.win != nil && a.wsCtrl().IsDesktopPlatform() {
		a.win.Show()
		a.win.Focus()
	}
}
