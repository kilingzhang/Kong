package mobile

// Controller coordinates mobile background keep-alive and iOS Live Activity
// lifecycles without owning UI or storage state.
type Controller struct {
	host         Host
	KeepAlive    KeepAliveState
	LiveActivity LiveActivityState
}

// NewController constructs a Controller backed by the supplied Host adapter.
func NewController(host Host) *Controller {
	return &Controller{host: host}
}
