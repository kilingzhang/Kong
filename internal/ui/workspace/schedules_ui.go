package workspace

// SchedulesHost draws the page of the scheduled tasks inside the frame. A phone
// has them in Settings instead.
type SchedulesHost interface {
	RenderSchedulesPane(args PageArgs)
}
