//go:build !ios && !android

package notices

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/egoist/mygo/audio"
)

type audioService struct {
	mu     sync.Mutex
	sounds map[string]*audio.Sound
	active *audio.Player
}

// NewAudioService returns a pure-Go desktop Service backed by mygo/audio (WASAPI on Windows, Pulse/ALSA on Linux).
func NewAudioService() Service {
	return &audioService{sounds: make(map[string]*audio.Sound, len(chipCues))}
}

func (s *audioService) Authorization(context.Context) (string, error) {
	return "authorized", nil
}

func (s *audioService) RequestAuthorization(context.Context) (string, error) {
	return "authorized", nil
}

func (s *audioService) OpenSettings(context.Context) error {
	return errors.ErrUnsupported
}

func (s *audioService) OpenSystemSettingsPane(context.Context, string) error {
	return errors.ErrUnsupported
}

func (s *audioService) Play(name string, volume float64) error {
	key := strings.ToLower(strings.TrimSpace(name))
	s.mu.Lock()
	defer s.mu.Unlock()

	snd, ok := s.sounds[key]
	if !ok {
		samples, valid := RenderChipSound(key)
		if !valid {
			return fmt.Errorf("unknown notification sound: %s", name)
		}
		snd = audio.NewSound(chipSampleRate, 1, samples)
		s.sounds[key] = snd
	}
	if s.active != nil {
		s.active.Stop()
	}
	p := snd.NewPlayer()
	p.SetVolume(min(1.0, max(0.0, volume)))
	p.Play()
	s.active = p
	return nil
}
