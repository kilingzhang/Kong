package settings

func (s *Controller) OpenInWindow() {
	if s.Window.InWindowOpen {
		return
	}
	s.LeaveDevicePath()
	s.Nav.WasStacked = false
	viewport := s.host.Viewport()
	s.Nav.ShowCategories = (viewport.PhoneLayout || viewport.UsableW < 680) && s.Nav.Subpage == ""
	s.Window.InWindowOpen = true
}
