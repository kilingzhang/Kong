package chat

import (
	"time"

	"kong/internal/agentproto"
	"kong/internal/streamreveal"
)

// textBuildEvery is how often the text of a reply being written builds the
// window. It arrives twice as often. Its letters come in a good third of a
// second behind it, painted over text laid out ahead of them, so that they
// never wait for the text taken in this much later.
const textBuildEvery = 200 * time.Millisecond

// textPace takes the text of replies being written into the window.
type textPace struct {
	// arrived is when text came that waits for the next build, zero for none.
	arrived time.Time
}

// SessionEventRedrawsNow reports whether ev, which was applied, has the window
// built at once. The text of a reply may wait for its turn, which then comes by
// itself.
func (a *Controller) SessionEventRedrawsNow(ev agentproto.SessionEvent) bool {
	if !a.AgentSessionEventRequiresRedraw(ev) {
		return false
	}
	now := time.Now()
	left := textBuildEvery - now.Sub(streamreveal.LastBuilt())
	if ev.Type != "agent_delta" || left <= 0 || !a.Host.RuntimeReady() {
		return true
	}
	if a.text.arrived.IsZero() {
		a.text.arrived = now
		time.AfterFunc(left, func() { a.AgentRunMain(a.takeTextIn) })
	}
	return false
}

// takeTextIn builds the window for the text that waited, unless something else
// built it meanwhile.
func (a *Controller) takeTextIn() {
	arrived := a.text.arrived
	a.text.arrived = time.Time{}
	if streamreveal.LastBuilt().Before(arrived) {
		a.Host.InvalidateAllWindows()
	}
}
