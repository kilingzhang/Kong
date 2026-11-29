//go:build !ios && !android

package remoteview

import (
	"errors"
	"io"
	"sync"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/audio/aac"
	"github.com/egoist/mygo/audio/mp4"
)

const (
	aacSampleRate       = 48000
	aacChannels         = 2
	maxQueuedPCMPackets = 8
)

type aacStreamDecoder struct {
	mu     sync.Mutex
	cond   sync.Cond
	queue  [][]float32
	cur    []float32
	closed bool
}

func newAACStreamDecoder() *aacStreamDecoder {
	d := &aacStreamDecoder{}
	d.cond.L = &d.mu
	return d
}

func (d *aacStreamDecoder) SampleRate() int          { return aacSampleRate }
func (d *aacStreamDecoder) Channels() int            { return aacChannels }
func (d *aacStreamDecoder) SetPosition(int64) error  { return nil }
func (d *aacStreamDecoder) Len() int64               { return -1 }

func (d *aacStreamDecoder) push(samples []float32) {
	if len(samples) == 0 {
		return
	}
	pkt := make([]float32, len(samples))
	copy(pkt, samples)

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if len(d.queue) >= maxQueuedPCMPackets {
		// Drop oldest buffered audio packet to bound interactive latency (~170ms max).
		copy(d.queue, d.queue[1:])
		d.queue[len(d.queue)-1] = pkt
	} else {
		d.queue = append(d.queue, pkt)
	}
	d.cond.Signal()
}

func (d *aacStreamDecoder) Read(buf []float32) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for len(d.cur) == 0 && len(d.queue) == 0 && !d.closed {
		d.cond.Wait()
	}
	if d.closed {
		return 0, io.EOF
	}
	if len(d.cur) == 0 {
		d.cur = d.queue[0]
		d.queue[0] = nil
		d.queue = d.queue[1:]
	}
	maxWrite := len(buf) - (len(buf) % aacChannels)
	if maxWrite <= 0 {
		return 0, nil
	}
	n := copy(buf[:maxWrite], d.cur)
	n -= n % aacChannels
	d.cur = d.cur[n:]
	return n, nil
}

func (d *aacStreamDecoder) Close() error {
	d.mu.Lock()
	d.closed = true
	d.cur = nil
	d.queue = nil
	d.cond.Broadcast()
	d.mu.Unlock()
	return nil
}

// aacAudioPlayer decodes 48kHz stereo raw AAC-LC packets and streams them to
// the system audio mixer via mygo/audio. It holds zero audio resources while muted.
type aacAudioPlayer struct {
	stateMu   sync.Mutex
	enabled   bool
	closed    bool
	decodeMu  sync.Mutex
	codec     mp4.Codec
	pcmBuf    []float32
	streamDec *aacStreamDecoder
	player    *audio.Player
	newPlayer func(audio.Decoder) *audio.Player
}

func newAACAudioPlayer() *aacAudioPlayer {
	return &aacAudioPlayer{newPlayer: audio.NewPlayer}
}

func (p *aacAudioPlayer) SetEnabled(enabled bool) error {
	p.stateMu.Lock()
	if p.closed {
		p.stateMu.Unlock()
		return nil
	}
	if p.enabled == enabled {
		p.stateMu.Unlock()
		return nil
	}
	p.enabled = enabled
	if enabled {
		err := p.ensureOutputLocked()
		p.stateMu.Unlock()
		return err
	}
	dec, pl := p.detachOutputLocked()
	p.stateMu.Unlock()
	closePlayerAndDecoder(dec, pl)
	return nil
}

func (p *aacAudioPlayer) DecodeAudio(data []byte, _ int64) error {
	if len(data) == 0 {
		return nil
	}
	p.stateMu.Lock()
	if !p.enabled || p.closed {
		p.stateMu.Unlock()
		return nil
	}
	if p.streamDec == nil {
		if err := p.ensureOutputLocked(); err != nil {
			p.stateMu.Unlock()
			return err
		}
	}
	dec := p.streamDec
	p.stateMu.Unlock()

	p.decodeMu.Lock()
	if p.codec == nil {
		// MPEG-4 AudioSpecificConfig for AAC-LC, 48000 Hz (index 3), stereo (2 ch).
		c, err := aac.NewCodec([]byte{0x11, 0x90})
		if err != nil {
			p.decodeMu.Unlock()
			return err
		}
		p.codec = c
	}
	samples, err := p.codec.Decode(p.pcmBuf[:0], data)
	if err != nil {
		p.decodeMu.Unlock()
		return nil // Drop single corrupted AAC access unit cleanly.
	}
	p.pcmBuf = samples
	dec.push(samples)
	p.decodeMu.Unlock()
	return nil
}

func (p *aacAudioPlayer) Reset() {
	p.stateMu.Lock()
	dec, pl := p.detachOutputLocked()
	p.stateMu.Unlock()
	closePlayerAndDecoder(dec, pl)

	p.decodeMu.Lock()
	if p.codec != nil {
		p.codec.Reset()
	}
	p.decodeMu.Unlock()
}

func (p *aacAudioPlayer) Close() error {
	p.stateMu.Lock()
	p.enabled = false
	p.closed = true
	dec, pl := p.detachOutputLocked()
	p.stateMu.Unlock()
	closePlayerAndDecoder(dec, pl)
	return nil
}

func (p *aacAudioPlayer) ensureOutputLocked() error {
	if p.streamDec != nil {
		return nil
	}
	if p.newPlayer == nil {
		return errors.New("audio player builder not configured")
	}
	dec := newAACStreamDecoder()
	pl := p.newPlayer(dec)
	if pl != nil {
		pl.Play()
	}
	p.streamDec = dec
	p.player = pl
	return nil
}

func (p *aacAudioPlayer) detachOutputLocked() (*aacStreamDecoder, *audio.Player) {
	dec, pl := p.streamDec, p.player
	p.streamDec, p.player = nil, nil
	return dec, pl
}

func closePlayerAndDecoder(dec *aacStreamDecoder, pl *audio.Player) {
	if dec != nil {
		_ = dec.Close()
	}
	if pl != nil {
		pl.Close()
	}
}
