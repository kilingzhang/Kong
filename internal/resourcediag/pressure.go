package resourcediag

import "time"

type PressureFlags uint8

const (
	PressureFlagNormal PressureFlags = 1 << iota
	PressureFlagWarning
	PressureFlagCritical
)

type PressureEvent struct {
	At    time.Time
	Flags PressureFlags
}

type pressureBatch struct {
	First time.Time     `json:"first_notification_at,omitempty"`
	Last  time.Time     `json:"last_notification_at,omitempty"`
	Flags PressureFlags `json:"notification_flags"`
	Count int           `json:"notification_count"`
}

func (b *pressureBatch) add(event PressureEvent) {
	if b.Count == 0 {
		b.First = event.At
	}
	b.Last = event.At
	b.Count++
	b.Flags |= event.Flags
}

func (b pressureBatch) highest() string {
	switch {
	case b.Flags&PressureFlagCritical != 0:
		return PressureCritical
	case b.Flags&PressureFlagWarning != 0:
		return PressureWarning
	case b.Flags&PressureFlagNormal != 0:
		return PressureNormal
	default:
		return PressureUnknown
	}
}

type pressureRecord struct {
	At               time.Time `json:"ts"`
	Kind             string    `json:"kind"`
	HostID           string    `json:"host_id,omitempty"`
	Pressure         string    `json:"pressure"`
	Highest          string    `json:"highest_notified_pressure"`
	Recovery         bool      `json:"normal_notified,omitempty"`
	SwapInPerSecond  *float64  `json:"swap_in_bytes_per_second,omitempty"`
	SwapOutPerSecond *float64  `json:"swap_out_bytes_per_second,omitempty"`
	pressureBatch
}

type hostSwapHistory struct {
	at      time.Time
	in, out uint64
}

func (h *hostSwapHistory) update(now time.Time, data SampleData) (swapIn, swapOut *float64) {
	if !data.SwapAvailable {
		*h = hostSwapHistory{}
		return nil, nil
	}
	if saneInterval(now, h.at, 2*activeInterval) && data.SwapInBytes >= h.in && data.SwapOutBytes >= h.out {
		seconds := now.Sub(h.at).Seconds()
		in, out := float64(data.SwapInBytes-h.in)/seconds, float64(data.SwapOutBytes-h.out)/seconds
		swapIn, swapOut = &in, &out
	}
	*h = hostSwapHistory{now, data.SwapInBytes, data.SwapOutBytes}
	return swapIn, swapOut
}
