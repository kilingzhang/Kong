package voice

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	stateDir string
	drafts   map[string]DraftSnapshot
}

func (f *fakeHost) RuntimeReady() bool                                    { return false }
func (f *fakeHost) RunOnMain(fn func())                                   { fn() }
func (f *fakeHost) InvalidateAllWindows()                                 {}
func (f *fakeHost) StateDir() string                                      { return f.stateDir }
func (f *fakeHost) Window() *mygo.Window                                  { return nil }
func (f *fakeHost) IsDesktopPlatform() bool                               { return false }
func (f *fakeHost) GlassMaterial() bool                                   { return true }
func (f *fakeHost) BottomInset() float32                                  { return 0 }
func (f *fakeHost) PreferBuiltInMic() bool                                { return false }
func (f *fakeHost) UseTouchUI(*ui.Context) bool                           { return false }
func (f *fakeHost) MotionDisabled(*ui.Context) bool                       { return true }
func (f *fakeHost) Tx(*ui.Context) locales.Messages                       { return locales.In("en") }
func (f *fakeHost) Msg() locales.Messages                                 { return locales.In("en") }
func (f *fakeHost) AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones  { return kit.AgentChatTones(0, t, p) }
func (f *fakeHost) TouchHapticSelection(*ui.Context)                      {}
func (f *fakeHost) TouchHapticLight(*ui.Context)                          {}
func (f *fakeHost) TouchHapticMedium(*ui.Context)                         {}
func (f *fakeHost) PauseAllVideoPreviews()                                {}
func (f *fakeHost) UsesGatewayFS(string) bool                             { return false }
func (f *fakeHost) CanOpenInLocalHostShell(string) bool                   { return false }
func (f *fakeHost) HasControlBackendFor(string) bool                      { return false }
func (f *fakeHost) CallServerNode(context.Context, string, string, any, any) (uint64, error) {
	return 0, nil
}
func (f *fakeHost) FetchNodeMediaToCache(context.Context, string, string, int64, time.Time, int64, string) (string, error) {
	return "", nil
}
func (f *fakeHost) VoiceOwnerKey(blockID string) string      { return kit.SanitizeOwnerKey(blockID) }
func (f *fakeHost) VoiceDraftOwnerKey(blockID string) string { return blockID + ":s1" }
func (f *fakeHost) VoiceDraftSnapshot(blockID string) DraftSnapshot {
	if snap, ok := f.drafts[blockID]; ok {
		return snap
	}
	return DraftSnapshot{BlockID: blockID, OwnerKey: blockID + ":s1"}
}
func (f *fakeHost) CollectContextualTerms(string) []string               { return nil }
func (f *fakeHost) ApplyTranscribedDraft(DraftCommit)                    {}
func (f *fakeHost) AttachRecordedAudio(string, string, int64)            {}
func (f *fakeHost) ClearMicDenied(string)                                {}
func (f *fakeHost) SetMicDenied(string, bool, string)                    {}
func (f *fakeHost) VoiceThreadTitle(tx locales.Messages, _ string) string { return tx.MobileVoiceReturnToThread() }
func (f *fakeHost) IsComposerBlockVisibleOnScreen(string) bool           { return false }
func (f *fakeHost) NavigateToVoiceBlock(string)                          {}

var _ Host = (*fakeHost)(nil)
