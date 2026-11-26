//go:build darwin && !ios

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	voiceAudioSampleRate       = 16000
	voiceAudioChannels         = 1
	voiceAudioBitsPerSample    = 16
	voiceAudioBytesPerFrame    = 2
	voiceAudioBytesPerSecond   = voiceAudioSampleRate * voiceAudioBytesPerFrame
	voiceAudioFormatLinearPCM  = 0x6c70636d // 'lpcm'
	voiceAudioFormatFlagsPCM16 = 12         // kAudioFormatFlagIsSignedInteger | kAudioFormatFlagIsPacked
	voiceAudioBufferBytes      = 3200       // ~100ms at 16kHz PCM16 mono
	voiceAudioBufferCount      = 3
	voiceWAVHeaderSize         = 44
)

type voiceAudioStreamBasicDescription struct {
	sampleRate       float64
	formatID         uint32
	formatFlags      uint32
	bytesPerPacket   uint32
	framesPerPacket  uint32
	bytesPerFrame    uint32
	channelsPerFrame uint32
	bitsPerChannel   uint32
	reserved         uint32
}

type voiceAudioQueueBuffer struct {
	audioDataBytesCapacity uint32
	audioData              unsafe.Pointer
	audioDataByteSize      uint32
	userData               uintptr
	packetDescCapacity     uint32
	packetDescs            uintptr
	packetDescCount        uint32
}

var (
	voiceAQOnce sync.Once
	voiceAQErr  error

	audioQueueNewInput       func(format *voiceAudioStreamBasicDescription, callback uintptr, user uintptr, runLoop, runLoopMode uintptr, flags uint32, out *uintptr) int32
	audioQueueAllocateBuffer func(q uintptr, size uint32, out **voiceAudioQueueBuffer) int32
	audioQueueEnqueueBuffer  func(q uintptr, b *voiceAudioQueueBuffer, n uint32, descs uintptr) int32
	audioQueueStart          func(q uintptr, at uintptr) int32
	audioQueueStop           func(q uintptr, immediate bool) int32
	audioQueueDispose        func(q uintptr, immediate bool) int32

	voiceAQCallback uintptr

	voiceRegistryMu sync.Mutex
	voiceNextHandle uintptr = 1
	//archlint:allow ARCH-GLOBAL-MAP purego C AudioQueue callback handle table evicted on recorder stop
	voiceRecorders = make(map[uintptr]*darwinVoiceRecorder)
)

func loadVoiceAudioToolbox() error {
	voiceAQOnce.Do(func() {
		lib, err := purego.Dlopen("/System/Library/Frameworks/AudioToolbox.framework/AudioToolbox", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			voiceAQErr = err
			return
		}
		purego.RegisterLibFunc(&audioQueueNewInput, lib, "AudioQueueNewInput")
		purego.RegisterLibFunc(&audioQueueAllocateBuffer, lib, "AudioQueueAllocateBuffer")
		purego.RegisterLibFunc(&audioQueueEnqueueBuffer, lib, "AudioQueueEnqueueBuffer")
		purego.RegisterLibFunc(&audioQueueStart, lib, "AudioQueueStart")
		purego.RegisterLibFunc(&audioQueueStop, lib, "AudioQueueStop")
		purego.RegisterLibFunc(&audioQueueDispose, lib, "AudioQueueDispose")
		voiceAQCallback = purego.NewCallback(func(user, q uintptr, b *voiceAudioQueueBuffer, startTime uintptr, numPacketDesc uint32, packetDescs uintptr) {
			rec := lookupVoiceRecorder(user)
			if rec != nil {
				rec.handleInputBuffer(q, b)
			}
		})
	})
	return voiceAQErr
}

func registerVoiceRecorder(r *darwinVoiceRecorder) uintptr {
	voiceRegistryMu.Lock()
	defer voiceRegistryMu.Unlock()
	handle := voiceNextHandle
	voiceNextHandle++
	if voiceNextHandle == 0 {
		voiceNextHandle = 1
	}
	voiceRecorders[handle] = r
	return handle
}

func unregisterVoiceRecorder(handle uintptr) {
	if handle == 0 {
		return
	}
	voiceRegistryMu.Lock()
	delete(voiceRecorders, handle)
	voiceRegistryMu.Unlock()
}

func lookupVoiceRecorder(handle uintptr) *darwinVoiceRecorder {
	if handle == 0 {
		return nil
	}
	voiceRegistryMu.Lock()
	rec := voiceRecorders[handle]
	voiceRegistryMu.Unlock()
	return rec
}

type darwinVoiceRecorder struct {
	opMu   sync.Mutex
	mu     sync.Mutex
	active atomic.Bool

	handle     uintptr
	q          uintptr
	file       *os.File
	outPath    string
	pcmBytes   int64
	durationMs int64
	level      float32
	startedAt  time.Time
	stopping   bool
	stopped    bool
	writeErr   error
}

func agentVoiceSupported() bool { return true }

func newPlatformVoiceRecorder() agentVoiceRecorder {
	return &darwinVoiceRecorder{}
}

func buildVoiceWAVHeader(dataBytes uint32) [voiceWAVHeaderSize]byte {
	var hdr [voiceWAVHeaderSize]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataBytes)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)
	binary.LittleEndian.PutUint16(hdr[22:24], voiceAudioChannels)
	binary.LittleEndian.PutUint32(hdr[24:28], voiceAudioSampleRate)
	binary.LittleEndian.PutUint32(hdr[28:32], voiceAudioBytesPerSecond)
	binary.LittleEndian.PutUint16(hdr[32:34], voiceAudioBytesPerFrame)
	binary.LittleEndian.PutUint16(hdr[34:36], voiceAudioBitsPerSample)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataBytes)
	return hdr
}

func (r *darwinVoiceRecorder) Start(outWAVPath string) error {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	if r.active.Load() {
		return errors.New("voice recorder already active")
	}
	if err := loadVoiceAudioToolbox(); err != nil {
		return fmt.Errorf("load AudioToolbox: %w", err)
	}
	if dir := filepath.Dir(outWAVPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	f, err := os.Create(outWAVPath)
	if err != nil {
		return err
	}
	hdr := buildVoiceWAVHeader(0)
	if _, err := f.Write(hdr[:]); err != nil {
		_ = f.Close()
		_ = os.Remove(outWAVPath)
		return err
	}

	handle := registerVoiceRecorder(r)
	desc := voiceAudioStreamBasicDescription{
		sampleRate:       voiceAudioSampleRate,
		formatID:         voiceAudioFormatLinearPCM,
		formatFlags:      voiceAudioFormatFlagsPCM16,
		bytesPerPacket:   voiceAudioBytesPerFrame,
		framesPerPacket:  1,
		bytesPerFrame:    voiceAudioBytesPerFrame,
		channelsPerFrame: voiceAudioChannels,
		bitsPerChannel:   voiceAudioBitsPerSample,
	}

	var q uintptr
	if status := audioQueueNewInput(&desc, voiceAQCallback, handle, 0, 0, 0, &q); status != 0 || q == 0 {
		unregisterVoiceRecorder(handle)
		_ = f.Close()
		_ = os.Remove(outWAVPath)
		return fmt.Errorf("AudioQueueNewInput failed: %d", status)
	}

	for i := 0; i < voiceAudioBufferCount; i++ {
		var buf *voiceAudioQueueBuffer
		if status := audioQueueAllocateBuffer(q, voiceAudioBufferBytes, &buf); status != 0 || buf == nil {
			_ = audioQueueDispose(q, true)
			unregisterVoiceRecorder(handle)
			_ = f.Close()
			_ = os.Remove(outWAVPath)
			return fmt.Errorf("AudioQueueAllocateBuffer failed: %d", status)
		}
		if status := audioQueueEnqueueBuffer(q, buf, 0, 0); status != 0 {
			_ = audioQueueDispose(q, true)
			unregisterVoiceRecorder(handle)
			_ = f.Close()
			_ = os.Remove(outWAVPath)
			return fmt.Errorf("AudioQueueEnqueueBuffer failed: %d", status)
		}
	}

	r.mu.Lock()
	r.handle = handle
	r.q = q
	r.file = f
	r.outPath = outWAVPath
	r.pcmBytes = 0
	r.durationMs = 0
	r.level = 0
	r.startedAt = time.Now()
	r.stopping = false
	r.stopped = false
	r.writeErr = nil
	r.mu.Unlock()

	r.active.Store(true)
	if status := audioQueueStart(q, 0); status != 0 {
		r.active.Store(false)
		_ = audioQueueStop(q, true)
		_ = audioQueueDispose(q, true)
		unregisterVoiceRecorder(handle)
		r.mu.Lock()
		r.handle = 0
		r.q = 0
		r.file = nil
		r.outPath = ""
		r.mu.Unlock()
		_ = f.Close()
		_ = os.Remove(outWAVPath)
		return fmt.Errorf("AudioQueueStart failed: %d", status)
	}
	return nil
}

func (r *darwinVoiceRecorder) handleInputBuffer(q uintptr, b *voiceAudioQueueBuffer) {
	if b == nil || !r.active.Load() {
		return
	}

	r.mu.Lock()
	if !r.active.Load() || r.stopping || r.q != q || r.file == nil {
		r.mu.Unlock()
		return
	}
	n := int(b.audioDataByteSize)
	if n > int(b.audioDataBytesCapacity) && b.audioDataBytesCapacity > 0 {
		n = int(b.audioDataBytesCapacity)
	}
	if n > 0 && b.audioData != nil {
		pcm := unsafe.Slice((*byte)(b.audioData), n)
		written, err := r.file.Write(pcm)
		if written > 0 {
			r.pcmBytes += int64(written)
		}
		if err != nil && r.writeErr == nil {
			r.writeErr = err
		}
		if rms, ok := computePCM16RMS(pcm); ok {
			// Smooth fast attack / gentle decay while strictly staying in [0..1].
			smoothed := r.level*0.35 + rms*0.65
			if smoothed < 0 {
				smoothed = 0
			} else if smoothed > 1 {
				smoothed = 1
			}
			r.level = smoothed
		}
	}
	r.mu.Unlock()

	// Do not re-enqueue while holding r.mu or once stopping begins.
	if r.active.Load() {
		_ = audioQueueEnqueueBuffer(q, b, 0, 0)
	}
}

func computePCM16RMS(pcm []byte) (float32, bool) {
	samples := len(pcm) / 2
	if samples <= 0 {
		return 0, false
	}
	var sumSq float64
	for i := 0; i+1 < len(pcm); i += 2 {
		s := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8)
		norm := float64(s) / 32768.0
		sumSq += norm * norm
	}
	rms := float32(math.Sqrt(sumSq / float64(samples)))
	if rms < 0 {
		rms = 0
	} else if rms > 1 {
		rms = 1
	}
	return rms, true
}

func (r *darwinVoiceRecorder) Stop() (int64, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	r.mu.Lock()
	if r.stopped || (r.q == 0 && r.file == nil) {
		durMs := r.durationMs
		r.mu.Unlock()
		return durMs, nil
	}
	r.active.Store(false)
	r.stopping = true
	q := r.q
	handle := r.handle
	r.q = 0
	r.handle = 0
	r.mu.Unlock()

	// Stop synchronously drains active callbacks before returning, so r.mu must be unlocked.
	if q != 0 {
		_ = audioQueueStop(q, true)
		_ = audioQueueDispose(q, true)
	}
	unregisterVoiceRecorder(handle)

	r.mu.Lock()
	defer r.mu.Unlock()

	pcmBytes := r.pcmBytes
	if pcmBytes < 0 {
		pcmBytes = 0
	}
	const maxDataBytes int64 = math.MaxUint32 - 36
	clampedData := pcmBytes
	if clampedData > maxDataBytes {
		clampedData = maxDataBytes
	}
	var retErr error
	if r.writeErr != nil {
		retErr = r.writeErr
	}
	if r.file != nil {
		var le [4]byte
		binary.LittleEndian.PutUint32(le[:], uint32(36+clampedData))
		if _, err := r.file.WriteAt(le[:], 4); err != nil && retErr == nil {
			retErr = err
		}
		binary.LittleEndian.PutUint32(le[:], uint32(clampedData))
		if _, err := r.file.WriteAt(le[:], 40); err != nil && retErr == nil {
			retErr = err
		}
		if err := r.file.Close(); err != nil && retErr == nil {
			retErr = err
		}
		r.file = nil
	}
	r.level = 0
	r.stopped = true
	r.durationMs = pcmBytes * 1000 / voiceAudioBytesPerSecond
	return r.durationMs, retErr
}

func (r *darwinVoiceRecorder) Cancel() error {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	r.mu.Lock()
	if r.q == 0 && r.file == nil && r.outPath == "" {
		r.mu.Unlock()
		return nil
	}
	r.active.Store(false)
	r.stopping = true
	q := r.q
	handle := r.handle
	outPath := r.outPath
	r.q = 0
	r.handle = 0
	r.outPath = ""
	r.mu.Unlock()

	if q != 0 {
		_ = audioQueueStop(q, true)
		_ = audioQueueDispose(q, true)
	}
	unregisterVoiceRecorder(handle)

	r.mu.Lock()
	f := r.file
	r.file = nil
	r.pcmBytes = 0
	r.durationMs = 0
	r.level = 0
	r.stopped = true
	r.writeErr = nil
	r.mu.Unlock()

	if f != nil {
		_ = f.Close()
	}
	if outPath != "" {
		if err := os.Remove(outPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (r *darwinVoiceRecorder) Level() float32 {
	if !r.active.Load() {
		return 0
	}
	r.mu.Lock()
	lvl := r.level
	r.mu.Unlock()
	return lvl
}

func (r *darwinVoiceRecorder) Elapsed() time.Duration {
	if !r.active.Load() {
		return 0
	}
	r.mu.Lock()
	started := r.startedAt
	r.mu.Unlock()
	if started.IsZero() {
		return 0
	}
	return time.Since(started)
}

func (r *darwinVoiceRecorder) Recording() bool {
	return r.active.Load()
}
