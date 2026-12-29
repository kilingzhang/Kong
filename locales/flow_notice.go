package locales

// FlowNotice is the text of a notice that a run needs the user, on a computer
// and on a phone: what it is about, where that is known.
func (msgs Messages) FlowNotice(paused bool, says string) string {
	switch {
	case paused:
		return msgs.FlowNoticePaused()
	case says != "":
		return msgs.FlowNoticeAsksAbout(says)
	}
	return msgs.FlowNoticeAsks()
}
