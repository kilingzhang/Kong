//go:build windows

package remoteview

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/native"
	"github.com/egoist/mygo/ui"
	"kong/internal/remoteview/mfdec"
)

const (
	minNV12SlotBytes = 4 * 1024 * 1024
	maxNV12SlotBytes = 32 * 1024 * 1024
)

var (
	hevcSupportOnce sync.Once
	hevcSupported   bool
)

func supportsHEVC() bool {
	hevcSupportOnce.Do(func() {
		dec, err := mfdec.NewDecoder()
		if err != nil {
			return
		}
		defer func() { _ = dec.Close() }()
		hevcSupported = dec.SupportsCodec("hevc")
	})
	return hevcSupported
}

// New creates a Windows Media Foundation H.264/HEVC + WASAPI AAC remote display service.
func New() (Service, error) {
	dec, err := mfdec.NewDecoder()
	if err != nil {
		return nil, err
	}
	return &winService{
		dec:       dec,
		audio:     newAACAudioPlayer(),
		telemetry: newFrameTelemetry(),
		writeIdx:  0,
		readyIdx:  1,
		displayIdx: 2,
	}, nil
}

type winService struct {
	dec   mfdec.Decoder
	audio *aacAudioPlayer

	decMu             sync.Mutex
	visible           bool
	closed            bool
	awaitingResumeIDR bool
	codec             string
	paramSets         []byte
	annexBBuf         []byte

	frameMu    sync.Mutex
	onFrame    func()
	slots      [3]*native.Buffer
	writeIdx   int
	readyIdx   int
	displayIdx int
	hasReady   bool
	readyInfo  mfdec.FrameInfo

	telemetry *frameTelemetry
}

func (s *winService) Surface() (Surface, error)            { return nil, errors.ErrUnsupported }
func (s *winService) OnInput(func(InputAction)) error      { return nil }
func (s *winService) SetInteraction(InteractionState) error { return nil }
func (s *winService) SetRemoteCursor(float64, float64, string, bool) error {
	return nil
}
func (s *winService) SetScaleMode(bool) error         { return nil }
func (s *winService) StepZoom(float64) error          { return nil }
func (s *winService) SetKeyboardVisible(bool) error   { return nil }
func (s *winService) SetPiPEnabled(bool) error        { return nil }
func (s *winService) StartPiP() error                 { return errors.ErrUnsupported }
func (s *winService) ReadClipboardImage() ([]byte, error) {
	return nil, errors.ErrUnsupported
}
func (s *winService) WriteClipboardImage([]byte) error { return errors.ErrUnsupported }
func (s *winService) Focus() error                    { return nil }
func (s *winService) SetViewport(float64, float64, float64) error {
	return nil
}
func (s *winService) LookAt(float64, float64, float64) error { return nil }

func (s *winService) AttachFrameSink(onFrame func()) {
	s.frameMu.Lock()
	s.onFrame = onFrame
	s.frameMu.Unlock()
}

func (s *winService) SupportsCodec(codec string) bool {
	if s.dec == nil {
		return false
	}
	return s.dec.SupportsCodec(codec)
}

func (s *winService) ApplyLatestFrame(bmp *ui.Bitmap) (int, int, bool) {
	if bmp == nil {
		return 0, 0, false
	}
	s.frameMu.Lock()
	if !s.hasReady || s.slots[s.readyIdx] == nil {
		s.frameMu.Unlock()
		return 0, 0, false
	}
	s.displayIdx, s.readyIdx = s.readyIdx, s.displayIdx
	s.hasReady = false
	info := s.readyInfo
	buf := s.slots[s.displayIdx]
	s.frameMu.Unlock()

	pix := buf.Bytes()
	if info.Width <= 0 || info.Height <= 0 || info.Stride <= 0 || info.UVOffset <= 0 || info.TotalSize <= info.UVOffset || len(pix) < info.TotalSize {
		return 0, 0, false
	}
	mat := ui.BT601
	switch info.Matrix {
	case 1:
		mat = ui.BT709
	case 2:
		mat = ui.BT2020
	}
	bmp.UpdateYUV(&ui.YUVImage{
		Format:    ui.NV12,
		Width:     info.Width,
		Height:    info.Height,
		Planes:    [3][]byte{pix[:info.UVOffset], pix[info.UVOffset:info.TotalSize]},
		Strides:   [3]int{info.Stride, info.Stride},
		Matrix:    mat,
		FullRange: info.FullRange,
	})
	return info.Width, info.Height, true
}

func (s *winService) SetAudioEnabled(enabled bool) error {
	if s.audio == nil {
		return nil
	}
	return s.audio.SetEnabled(enabled)
}

func (s *winService) DecodeAudio(data []byte, ptsMicros int64) error {
	if s.audio == nil {
		return nil
	}
	return s.audio.DecodeAudio(data, ptsMicros)
}

func (s *winService) DecodeAudioFormat(codec string, data []byte, ptsMicros int64) error {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "", "aac_lc":
		return s.DecodeAudio(data, ptsMicros)
	default:
		return errors.ErrUnsupported
	}
}

func (s *winService) Configure(width, height int, avcc []byte) error {
	return s.ConfigureCodec("h264", width, height, avcc)
}

func (s *winService) ConfigureCodec(codec string, width, height int, config []byte) error {
	norm := strings.ToLower(strings.TrimSpace(codec))
	var paramSets []byte
	switch norm {
	case "h264", "avc":
		norm = "h264"
		sps, pps, err := ParseAVCC(config)
		if err != nil {
			return err
		}
		paramSets = BuildAnnexBParamSets(sps, pps)
	case "hevc", "h265":
		norm = "hevc"
		vps, sps, pps, _, err := ParseHVCC(config)
		if err != nil {
			return err
		}
		paramSets = BuildAnnexBParamSets(vps, sps, pps)
	default:
		return ErrInvalidConfiguration
	}

	s.decMu.Lock()
	defer s.decMu.Unlock()
	if s.closed {
		return errors.New("remoteview: service closed")
	}
	if err := s.dec.Configure(norm, width, height); err != nil {
		if errors.Is(err, mfdec.ErrInvalidConfig) {
			return ErrInvalidConfiguration
		}
		return err
	}
	s.codec = norm
	s.paramSets = paramSets
	s.awaitingResumeIDR = true
	s.telemetry.reset()

	slotCap := max(width*height*2+65536, minNV12SlotBytes)
	if slotCap > maxNV12SlotBytes {
		slotCap = maxNV12SlotBytes
	}
	s.frameMu.Lock()
	s.hasReady = false
	for i := range s.slots {
		if s.slots[i] == nil || s.slots[i].Len() < slotCap {
			s.slots[i] = native.NewBuffer(slotCap)
		}
	}
	s.frameMu.Unlock()
	return nil
}

func (s *winService) Decode(data []byte, keyframe bool, ptsMicros int64) error {
	return s.decodeFrame(data, keyframe, ptsMicros, true)
}

func (s *winService) DecodeReference(data []byte, keyframe bool, ptsMicros int64) error {
	return s.decodeFrame(data, keyframe, ptsMicros, false)
}

func (s *winService) PresentRGBA(int, int, []byte, int64) error {
	return errors.ErrUnsupported
}

func (s *winService) DecodeStriped(StripedFrame) error {
	return errors.ErrUnsupported
}

func (s *winService) decodeFrame(data []byte, keyframe bool, ptsMicros int64, present bool) error {
	start := time.Now()
	s.decMu.Lock()
	defer s.decMu.Unlock()
	if s.closed || !s.visible || s.codec == "" {
		return ErrKeyframeRequired
	}
	annexB, isIDR, err := ConvertLengthPrefixedToAnnexB(s.annexBBuf[:0], s.codec, s.paramSets, data)
	if err != nil {
		if !s.awaitingResumeIDR {
			s.telemetry.recordDrop()
		}
		if s.dec != nil {
			_ = s.dec.Reset()
		}
		return ErrKeyframeRequired
	}
	s.annexBBuf = annexB
	kf := keyframe || isIDR

	s.frameMu.Lock()
	slot := s.writeIdx
	buf := s.slots[slot]
	if buf == nil {
		buf = native.NewBuffer(minNV12SlotBytes)
		s.slots[slot] = buf
	}
	s.frameMu.Unlock()

	info, err := s.dec.Decode(annexB, kf, ptsMicros, buf)
	if errors.Is(err, mfdec.ErrBufferTooSmall) {
		nextCap := min(max(buf.Len()*2, 16*1024*1024), maxNV12SlotBytes)
		if nextCap > buf.Len() {
			buf = native.NewBuffer(nextCap)
			s.frameMu.Lock()
			s.slots[slot] = buf
			s.frameMu.Unlock()
			info, err = s.dec.Decode(nil, kf, ptsMicros, buf)
		}
	}
	if err != nil {
		if errors.Is(err, mfdec.ErrNeedMoreInput) {
			return nil
		}
		if errors.Is(err, mfdec.ErrKeyframeRequired) {
			if !s.awaitingResumeIDR {
				s.telemetry.recordDrop()
			}
			return ErrKeyframeRequired
		}
		s.telemetry.recordDrop()
		return err
	}
	if kf {
		s.awaitingResumeIDR = false
	}
	if !present {
		return nil
	}

	s.telemetry.recordFrame(len(data), float64(time.Since(start).Microseconds())/1000.0, ptsMicros)
	s.frameMu.Lock()
	s.writeIdx, s.readyIdx = s.readyIdx, s.writeIdx
	s.readyInfo = info
	s.hasReady = true
	onFrame := s.onFrame
	s.frameMu.Unlock()
	if onFrame != nil {
		onFrame()
	}
	return nil
}

func (s *winService) SetVisible(visible bool) error {
	s.decMu.Lock()
	defer s.decMu.Unlock()
	if s.visible == visible {
		return nil
	}
	s.visible = visible
	s.telemetry.resetGap()
	if !visible {
		s.frameMu.Lock()
		s.hasReady = false
		s.frameMu.Unlock()
		if s.dec != nil {
			_ = s.dec.Reset()
		}
		s.awaitingResumeIDR = true
	} else {
		s.awaitingResumeIDR = true
	}
	return nil
}

func (s *winService) Reset() error {
	s.decMu.Lock()
	defer s.decMu.Unlock()
	s.frameMu.Lock()
	s.hasReady = false
	s.frameMu.Unlock()
	if s.dec != nil {
		_ = s.dec.Reset()
	}
	if s.audio != nil {
		s.audio.Reset()
	}
	s.telemetry.reset()
	return nil
}

func (s *winService) Stats() FrameStats {
	return s.telemetry.snapshot()
}

func (s *winService) Close() error {
	s.decMu.Lock()
	defer s.decMu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.visible = false
	s.frameMu.Lock()
	s.hasReady = false
	s.onFrame = nil
	for i := range s.slots {
		s.slots[i] = nil
	}
	s.frameMu.Unlock()
	if s.audio != nil {
		_ = s.audio.Close()
	}
	if s.dec != nil {
		return s.dec.Close()
	}
	return nil
}
