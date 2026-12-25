//go:build !ios && !android

package kongd

import (
	"context"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// deviceListSends exchanges the devices list with the other devices, one
// exchange per device at a time. The list changes many times in a row when
// computers start or come back, and every change went out by itself: they waited
// for each other for half a minute on a slow road, and whatever else is sent in
// order to that device, such as drafts, waited behind them. An exchange always
// carries the list as it is when it starts, so one after the current one covers
// every change made meanwhile.
type deviceListSends struct {
	mu sync.Mutex
	// waiting holds, for each device with an exchange under way, the channels
	// of those who asked for another one since it started.
	waiting map[*kongrpc.Client][]chan struct{}
}

// request has the list exchanged with a device and returns a channel that
// closes once an exchange that started after the call has ended.
func (d *deviceListSends) request(cli *kongrpc.Client, exchange func()) <-chan struct{} {
	done := make(chan struct{})
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.waiting == nil {
		d.waiting = make(map[*kongrpc.Client][]chan struct{})
	}
	_, running := d.waiting[cli]
	d.waiting[cli] = append(d.waiting[cli], done)
	if !running {
		go d.run(cli, exchange)
	}
	return done
}

func (d *deviceListSends) run(cli *kongrpc.Client, exchange func()) {
	for {
		d.mu.Lock()
		asked := d.waiting[cli]
		if len(asked) == 0 {
			delete(d.waiting, cli)
			d.mu.Unlock()
			return
		}
		d.waiting[cli] = nil
		d.mu.Unlock()
		exchange()
		for _, done := range asked {
			close(done)
		}
	}
}

// syncDevicesWith exchanges lists with one device: it gets this device's list
// and cards, and what it knew and this one did not comes back in the reply.
func (h *peerHub) syncDevicesWith(ctx context.Context, cli *kongrpc.Client) <-chan struct{} {
	return h.deviceSends.request(cli, func() {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		list := h.server.devicesList()
		in := kongproto.DevicesSyncInput{Devices: list.snapshot().Devices, Cards: h.server.deviceCards()}
		var out kongproto.DevicesSyncOutput
		if err := cli.Call(ctx, kongproto.DevicesSyncMethod, in, &out); err != nil {
			return
		}
		list.merge(out.Devices)
		h.server.keepListedCards(out.Cards)
	})
}

// broadcastDevices sends the list, with this device's cards, to every device
// with a session up. A device that merges something new sends it on in turn;
// merges converge, so that ends. The returned channel closes when every send
// has finished.
func (h *peerHub) broadcastDevices() <-chan struct{} {
	done := make(chan struct{})
	if h == nil || h.server == nil {
		close(done)
		return done
	}
	var sends []<-chan struct{}
	for _, tgt := range h.meshProfileSyncTargets("") {
		sends = append(sends, h.syncDevicesWith(context.Background(), tgt.cli))
	}
	go func() {
		for _, sent := range sends {
			<-sent
		}
		close(done)
	}()
	return done
}
