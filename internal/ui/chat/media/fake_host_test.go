package media

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	desktop         bool
	mainLive        bool
	settingsLive    bool
	invalidations   int
	stoppedAudio    int
	pausedInline    int
	pausedExplorer  int
	syncedMuted     bool
	syncedLoop      bool
	splitOpens      []string
	feedbackName    string
	feedbackData    []byte
	feedbackIsImage bool
	feedbackInSet   bool
	replacedFeed    bool
	savedPath       string
	replacedComp    bool
	saved           []kit.FileToSave
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		desktop:   true,
		mainLive:  true,
		savedPath: "/tmp/edited-1.png",
	}
}

func (f *fakeHost) Tx(_ *ui.Context) locales.Messages {
	return locales.In("en")
}

func (f *fakeHost) MonoFontFamily() string { return "monospace" }

func (f *fakeHost) Viewport(c *ui.Context) kit.ViewportProfile {
	return kit.ViewportProfile{WindowW: 1120, WindowH: 760, UsableW: 1120}
}

func (f *fakeHost) IsDesktopPlatform() bool                              { return f.desktop }
func (f *fakeHost) IsMainWindowLive() bool                               { return f.mainLive }
func (f *fakeHost) IsSettingsWindowLive() bool                           { return f.settingsLive }
func (f *fakeHost) TouchControlSize(_ *ui.Context, base float32) float32 { return base }
func (f *fakeHost) UseTouchUI(_ *ui.Context) bool                        { return false }
func (f *fakeHost) MotionDisabled(_ *ui.Context) bool                    { return true }
func (f *fakeHost) MotionMode() kit.MotionMode                           { return kit.MotionOff }
func (f *fakeHost) GestureSheetAnim(_ *ui.Context) ui.Animation {
	return ui.Animation{Duration: time.Millisecond}
}
func (f *fakeHost) TouchHapticSelection(_ *ui.Context) {}
func (f *fakeHost) TouchHapticLight(_ *ui.Context)     {}
func (f *fakeHost) IsRuntimeReady() bool               { return false }
func (f *fakeHost) InvalidateAllWindows()              { f.invalidations++ }

func (f *fakeHost) ReadEditorSourceBytes(_ string, _ agentproto.MediaInput) ([]byte, string, error) {
	return nil, "", nil
}

func (f *fakeHost) BlockWorkspaceServerID(_ string) string { return "" }
func (f *fakeHost) VoiceOwnerKey(_ string) string          { return "owner" }
func (f *fakeHost) SavePastedBytes(_, _, _ string, _ []byte) (string, error) {
	return f.savedPath, nil
}
func (f *fakeHost) ReplaceComposerImage(_ EditTarget, _ string, _ []byte, _ *ui.Bitmap, _, _ int) {
	f.replacedComp = true
}
func (f *fakeHost) LookupFeedbackAttachment(_ string) (string, []byte, bool, bool, bool) {
	return f.feedbackName, f.feedbackData, f.feedbackIsImage, f.feedbackInSet, len(f.feedbackData) > 0
}
func (f *fakeHost) ReplaceFeedbackAttachment(_ string, _ []byte, _ *ui.Bitmap) bool {
	f.replacedFeed = true
	return true
}
func (f *fakeHost) StopAudioPlayback()          { f.stoppedAudio++ }
func (f *fakeHost) PauseInlineMarkdownVideo()   { f.pausedInline++ }
func (f *fakeHost) PauseExplorerVideoPreviews() { f.pausedExplorer++ }
func (f *fakeHost) SyncInlineVideoState(muted, loop bool) {
	f.syncedMuted, f.syncedLoop = muted, loop
}
func (f *fakeHost) OpenFilePreviewInSplit(_, _, path string) {
	f.splitOpens = append(f.splitOpens, path)
}

func (f *fakeHost) FileSaveItems(file kit.FileToSave) []kit.ActionSheetItem {
	if !file.Known() {
		return nil
	}
	return []kit.ActionSheetItem{{Label: "Download", Run: func() { f.saved = append(f.saved, file) }}}
}

func (f *fakeHost) AttachContextMenu(_ *ui.Context, _ kit.Palette, el ui.Element, _, _ string, items func() []kit.ActionSheetItem) {
	el.ContextMenu(func(menu *ui.Menu) {
		for _, item := range items() {
			if menu.Item(item.Label).Chosen() {
				item.Run()
			}
		}
	})
}

func (f *fakeHost) AttachMenuButton(*ui.Context, kit.Palette, ui.Element, string, string, func() []kit.ActionSheetItem) {
}
