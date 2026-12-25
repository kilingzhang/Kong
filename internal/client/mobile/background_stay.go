package mobile

import (
	"time"

	"kong/internal/transport/meshconn"
)

// backgroundStay is how long the app stays awake after it left the screen, or
// after its last task ended: long enough that a glance at another app costs no
// reconnect. An app that is awake keeps the processor and the radio of the
// phone awake with it, so with nothing to do it does not stay for good. It
// never sleeps over a task.
const backgroundStay = 3 * time.Minute

// leaveScreen keeps the app awake for a while and for every task, or lets it
// sleep at once when the person turned that off or no computer is there.
func (c *Controller) leaveScreen(stay bool) {
	c.KeepAlive.mu.Lock()
	c.KeepAlive.inBackground = true
	c.KeepAlive.staying = stay
	c.KeepAlive.leftAt = time.Now()
	c.KeepAlive.mu.Unlock()
	c.SyncKeepAlive()
	if stay {
		c.reviewStayLater()
	} else {
		c.fallAsleep()
	}
}

// reviewStayLater asks again after a while whether there is still a task.
func (c *Controller) reviewStayLater() {
	c.KeepAlive.mu.Lock()
	defer c.KeepAlive.mu.Unlock()
	if !c.KeepAlive.staying {
		return
	}
	if c.KeepAlive.stay != nil {
		c.KeepAlive.stay.Stop()
	}
	c.KeepAlive.stay = time.AfterFunc(backgroundStay, func() {
		c.host.RunUI(func() { c.reviewStay(time.Now()) })
	})
}

// reviewStay lets the app sleep once there is no task any more.
func (c *Controller) reviewStay(now time.Time) {
	c.KeepAlive.mu.Lock()
	staying, leftAt := c.KeepAlive.staying, c.KeepAlive.leftAt
	c.KeepAlive.mu.Unlock()
	if !staying || c.host.AllowQuit() {
		return
	}
	if c.host.HasTasks() {
		c.reviewStayLater()
		return
	}
	c.host.RecordDiag("mobile", "background_asleep", map[string]any{
		"after_s": int(now.Sub(leftAt).Seconds()),
	})
	c.fallAsleep()
}

// fallAsleep tells every computer that this phone goes, so they stop waiting
// on links it cannot answer, and then lets iOS suspend the app.
func (c *Controller) fallAsleep() {
	c.KeepAlive.mu.Lock()
	c.KeepAlive.staying, c.KeepAlive.asleep = false, true
	c.KeepAlive.mu.Unlock()
	go func() {
		meshconn.SuspendClientLinks(clientLinkSuspendDrain)
		c.KeepAlive.mu.Lock()
		asleep := c.KeepAlive.asleep
		c.KeepAlive.mu.Unlock()
		if !asleep { // back while the links were closing
			meshconn.ResumeClientLinks()
			return
		}
		c.host.RunUI(c.SyncKeepAlive)
	}()
}

// returnToScreen ends the stay and links every computer again.
func (c *Controller) returnToScreen() {
	c.KeepAlive.mu.Lock()
	c.KeepAlive.inBackground, c.KeepAlive.staying, c.KeepAlive.asleep = false, false, false
	if c.KeepAlive.stay != nil {
		c.KeepAlive.stay.Stop()
		c.KeepAlive.stay = nil
	}
	c.KeepAlive.mu.Unlock()
	meshconn.ResumeClientLinks()
}
