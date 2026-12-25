package remotertp

import (
	"sync"
	"time"
)

// RoadLook finds out what a link's road carries while the pictures for it are
// still being prepared. An encoder takes longer to start than a few round
// trips, and on a long road the first picture would wait for the link to try
// larger and larger amounts otherwise.
type RoadLook struct {
	hub    DatagramHub
	filler roadFiller
	rate   *pictureRate
	once   sync.Once
	stop   chan struct{}
	done   chan struct{}
}

// LookAtRoad starts to look at the road of hub. It returns nil for a link that
// cannot keep its road full; a nil look does nothing. The look ends with Stop
// or when a sender takes it over (RemoteHostRTPSenderConfig.Look).
func LookAtRoad(hub DatagramHub) *RoadLook {
	if c, ok := hub.(roadChooser); ok {
		c.CarryScreen(fullSizeRate, 0)
	}
	filler, ok := hub.(roadFiller)
	link, known := readLink(hub)
	if !ok || !known {
		return nil
	}
	l := &RoadLook{
		hub:    hub,
		filler: filler,
		rate:   newPictureRate(link, true, time.Now()),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	go l.run()
	return l
}

func (l *RoadLook) run() {
	defer close(l.done)
	tick := time.NewTicker(fillLook)
	defer tick.Stop()
	filling := false
	for {
		if link, ok := readLink(l.hub); ok {
			now := time.Now()
			l.rate.observe(now, link, 0, 0)
			if on := l.rate.filling.on(); on || filling {
				filling = on
				l.filler.FillRoad(5*fillLook, l.rate.pace(now, link))
				if l.rate.filling.full {
					l.filler.RoadWasFull()
				}
			}
		}
		select {
		case <-l.stop:
			return
		case <-tick.C:
		}
	}
}

// Stop ends the look and lets the road be.
func (l *RoadLook) Stop() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		close(l.stop)
		<-l.done
		l.filler.FillRoad(0, 0)
	})
}

// take ends the look and returns what it knows. The road is still kept full
// for a moment if that was going on.
func (l *RoadLook) take() (rate *pictureRate) {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		close(l.stop)
		<-l.done
		rate = l.rate
	})
	return rate
}
