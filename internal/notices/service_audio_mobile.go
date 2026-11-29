//go:build ios || android

package notices

// NewAudioService returns nil on mobile targets where notification audio uses platform APIs.
func NewAudioService() Service {
	return nil
}
