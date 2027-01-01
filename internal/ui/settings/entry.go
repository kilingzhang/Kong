package settings

// OpenInWindow shows Settings over the main window. Where only one column
// fits it starts at the list of settings, whatever page was open last;
// OpenOnPage goes to a page.
func (s *Controller) OpenInWindow() {
	if s.Window.InWindowOpen {
		return
	}
	s.LeaveDevicePath()
	viewport := s.host.Viewport()
	s.Nav.ShowCategories = viewport.PhoneLayout || viewport.UsableW < 680
	s.Nav.ListScroll.ScrollTo(s.Nav.ListScroll.X(), 0)
	s.Window.InWindowOpen = true
}

// OpenOnPage opens Settings on the page last navigated to, for a link that
// names a page. Opening alone would show the list on a phone.
func (s *Controller) OpenOnPage() {
	s.host.OpenSettings()
	s.Nav.ShowCategories = false
}
