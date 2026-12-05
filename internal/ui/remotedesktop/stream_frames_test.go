package remotedesktop

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type decodedStep struct {
	seq     int64
	present bool
}

type recordingRefDecoder struct {
	*fakeRemoteViewService
	mu           sync.Mutex
	steps        []decodedStep
	brokenChains int
	hasLastSeq   bool
	lastSeq      int64
	stallOnFirst bool
	firstStarted chan struct{}
	releaseFirst chan struct{}
	firstOnce    sync.Once
}

func (d *recordingRefDecoder) record(data []byte, keyframe bool, present bool) {
	seq := int64(binary.BigEndian.Uint64(data))
	d.mu.Lock()
	if !d.hasLastSeq {
		if !keyframe {
			d.brokenChains++
		}
		d.hasLastSeq = true
	} else if seq != d.lastSeq+1 {
		d.brokenChains++
	}
	d.lastSeq = seq
	d.steps = append(d.steps, decodedStep{seq: seq, present: present})
	d.mu.Unlock()
}

func (d *recordingRefDecoder) Decode(data []byte, keyframe bool, _ int64) error {
	if d.stallOnFirst {
		d.firstOnce.Do(func() {
			if d.firstStarted != nil {
				close(d.firstStarted)
			}
			if d.releaseFirst != nil {
				<-d.releaseFirst
			} else {
				time.Sleep(15 * time.Millisecond)
			}
		})
	}
	d.record(data, keyframe, true)
	return nil
}

func (d *recordingRefDecoder) DecodeReference(data []byte, keyframe bool, _ int64) error {
	d.record(data, keyframe, false)
	return nil
}

func seqFrameBytes(seq int64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, uint64(seq))
	return b
}

func TestStreamFrames144Hz15msStallZeroBrokenChainAndZeroIDRRequests(t *testing.T) {
	var keyframeMisses atomic.Int32
	decodeQ, decodeDone := startRDDecodeWorker(nil, &keyframeMisses)
	if cap(decodeQ) != rdDecodeQueueCapacity {
		t.Fatalf("cap(decodeQ) = %d, want %d", cap(decodeQ), rdDecodeQueueCapacity)
	}

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	dec := &recordingRefDecoder{
		fakeRemoteViewService: &fakeRemoteViewService{surf: fakeRemoteSurface{h: 1}},
		stallOnFirst:          true,
		firstStarted:          firstStarted,
		releaseFirst:          releaseFirst,
	}

	dropWaitIDR := false
	// Send frame 0 (IDR) and wait for worker to block in the 15ms simulated decode stall.
	enqueueRDFastPathDecode(dec, decodeQ, nil, remoteDesktopFrame{
		data: seqFrameBytes(0), keyframe: true, pts: 0,
	}, &dropWaitIDR)
	<-firstStarted

	// Simulate 144Hz arrivals (~6.94ms cadence) during a 15ms stall:
	// frames 1..3 arrive while decoder is stalled (fits in decodeQ[8] with 0 drops).
	frameInterval := time.Second / 144
	for seq := int64(1); seq <= 3; seq++ {
		time.Sleep(frameInterval)
		enqueueRDFastPathDecode(dec, decodeQ, nil, remoteDesktopFrame{
			data: seqFrameBytes(seq), keyframe: false, pts: seq * 6944,
		}, &dropWaitIDR)
		if dropWaitIDR {
			t.Fatalf("unexpected dropWaitIDR at seq=%d during 15ms 144Hz stall", seq)
		}
	}
	close(releaseFirst)

	// Continue steady 144Hz stream through seq 15.
	for seq := int64(4); seq <= 15; seq++ {
		time.Sleep(frameInterval)
		enqueueRDFastPathDecode(dec, decodeQ, nil, remoteDesktopFrame{
			data: seqFrameBytes(seq), keyframe: false, pts: seq * 6944,
		}, &dropWaitIDR)
		if dropWaitIDR {
			t.Fatalf("unexpected dropWaitIDR at steady seq=%d", seq)
		}
	}

	barrier := make(chan struct{})
	decodeQ <- rdDecodeJob{barrier: barrier}
	<-barrier
	close(decodeQ)
	<-decodeDone

	dec.mu.Lock()
	steps := append([]decodedStep(nil), dec.steps...)
	broken := dec.brokenChains
	dec.mu.Unlock()

	if broken != 0 {
		t.Fatalf("expected 0 broken reference chains, got %d (steps=%+v)", broken, steps)
	}
	if len(steps) != 16 {
		t.Fatalf("decoded count = %d, want 16", len(steps))
	}
	if keyframeMisses.Load() != 0 {
		t.Fatalf("unexpected IDR keyframe misses: %d", keyframeMisses.Load())
	}
	skipPresentCount := 0
	presentCount := 0
	for _, st := range steps {
		if st.present {
			presentCount++
		} else {
			skipPresentCount++
		}
	}
	if skipPresentCount == 0 {
		t.Fatalf("expected stalled 144Hz backlog frames to skip intermediate presents, got steps=%+v", steps)
	}
	if presentCount >= len(steps) {
		t.Fatalf("expected fewer presents than total decoded frames, present=%d total=%d", presentCount, len(steps))
	}
	if !steps[len(steps)-1].present || steps[len(steps)-1].seq != 15 {
		t.Fatalf("final frame must present seq 15, got %+v", steps[len(steps)-1])
	}
}

func TestStreamFramesBatchCapsAt8AndPresentsLatest(t *testing.T) {
	var keyframeMisses atomic.Int32
	decodeQ, decodeDone := startRDDecodeWorker(nil, &keyframeMisses)

	blocker := make(chan struct{})
	dec := &recordingRefDecoder{
		fakeRemoteViewService: &fakeRemoteViewService{surf: fakeRemoteSurface{h: 2}},
	}
	// Block worker on initial barrier while filling decodeQ to full 8-frame capacity.
	barrier0 := make(chan struct{})
	decodeQ <- rdDecodeJob{svc: dec, barrier: barrier0}
	<-barrier0

	gate := make(chan struct{})
	started := make(chan struct{})
	dec.stallOnFirst = true
	dec.firstStarted = started
	dec.releaseFirst = gate

	dropWaitIDR := false
	// Frame 0 holds the worker inside Decode; frames 1..8 saturate decodeQ[8].
	enqueueRDFastPathDecode(dec, decodeQ, nil, remoteDesktopFrame{
		data: seqFrameBytes(0), keyframe: true, pts: 0,
	}, &dropWaitIDR)
	<-started

	for seq := int64(1); seq <= 8; seq++ {
		enqueueRDFastPathDecode(dec, decodeQ, nil, remoteDesktopFrame{
			data: seqFrameBytes(seq), keyframe: false, pts: seq * 6944,
		}, &dropWaitIDR)
		if dropWaitIDR {
			t.Fatalf("queue capacity 8 should absorb 8 queued frames without drop at seq=%d", seq)
		}
	}
	close(gate)
	close(blocker)

	barrier1 := make(chan struct{})
	decodeQ <- rdDecodeJob{barrier: barrier1}
	<-barrier1
	close(decodeQ)
	<-decodeDone

	dec.mu.Lock()
	steps := append([]decodedStep(nil), dec.steps...)
	broken := dec.brokenChains
	dec.mu.Unlock()

	if broken != 0 || len(steps) != 9 {
		t.Fatalf("broken=%d len=%d steps=%+v", broken, len(steps), steps)
	}
	// Frames 1..7 skip present; frame 8 (8th drained frame in batch) presents.
	for i := 1; i <= 7; i++ {
		if steps[i].present {
			t.Fatalf("frame %d inside 8-frame batch should skip present, got %+v", i, steps[i])
		}
	}
	if !steps[8].present {
		t.Fatalf("8th frame of batch should present, got %+v", steps[8])
	}
}

func TestStreamFramesFallbackWithoutReferenceDecoder(t *testing.T) {
	var keyframeMisses atomic.Int32
	decodeQ, decodeDone := startRDDecodeWorker(nil, &keyframeMisses)

	svc := &fakeRemoteViewService{surf: fakeRemoteSurface{h: 3}}
	dropWaitIDR := false
	for seq := int64(0); seq < 5; seq++ {
		enqueueRDFastPathDecode(svc, decodeQ, nil, remoteDesktopFrame{
			data: seqFrameBytes(seq), keyframe: seq == 0, pts: seq * 6944,
		}, &dropWaitIDR)
	}
	barrier := make(chan struct{})
	decodeQ <- rdDecodeJob{barrier: barrier}
	<-barrier
	close(decodeQ)
	<-decodeDone

	if svc.decoded != 5 || dropWaitIDR {
		t.Fatalf("decoded=%d dropWaitIDR=%v, want decoded=5 false", svc.decoded, dropWaitIDR)
	}
}

func TestStreamFramesAbsorbs20FrameWANNACKBurstWithoutDrop(t *testing.T) {
	var keyframeMisses atomic.Int32
	decodeQ, decodeDone := startRDDecodeWorker(nil, &keyframeMisses)

	dec := &recordingRefDecoder{
		fakeRemoteViewService: &fakeRemoteViewService{surf: fakeRemoteSurface{h: 4}},
	}
	barrier0 := make(chan struct{})
	decodeQ <- rdDecodeJob{svc: dec, barrier: barrier0}
	<-barrier0

	gate := make(chan struct{})
	started := make(chan struct{})
	dec.stallOnFirst = true
	dec.firstStarted = started
	dec.releaseFirst = gate

	dropWaitIDR := false
	enqueueRDFastPathDecode(dec, decodeQ, nil, remoteDesktopFrame{
		data: seqFrameBytes(0), keyframe: true, pts: 0,
	}, &dropWaitIDR)
	<-started

	// Simulate a 20-frame burst released simultaneously after WAN NACK recovery.
	for seq := int64(1); seq <= 20; seq++ {
		enqueueRDFastPathDecode(dec, decodeQ, nil, remoteDesktopFrame{
			data: seqFrameBytes(seq), keyframe: false, pts: seq * 6944,
		}, &dropWaitIDR)
		if dropWaitIDR {
			t.Fatalf("expected rdDecodeQueueCapacity=%d to absorb WAN burst frame seq=%d without drop", rdDecodeQueueCapacity, seq)
		}
	}
	close(gate)

	barrier1 := make(chan struct{})
	decodeQ <- rdDecodeJob{barrier: barrier1}
	<-barrier1
	close(decodeQ)
	<-decodeDone

	dec.mu.Lock()
	steps := append([]decodedStep(nil), dec.steps...)
	broken := dec.brokenChains
	dec.mu.Unlock()

	if broken != 0 || len(steps) != 21 || keyframeMisses.Load() != 0 {
		t.Fatalf("broken=%d len=%d misses=%d, want 0/21/0", broken, len(steps), keyframeMisses.Load())
	}
}
