package media

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	desktop         bool
	viewport        *kit.ViewportProfile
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

func (f *fakeHost) Tx() locales.Messages {
	return locales.In("en")
}

func (f *fakeHost) MonoFontFamily() string { return "monospace" }

func (f *fakeHost) Viewport() kit.ViewportProfile {
	if f.viewport != nil {
		return *f.viewport
	}
	return kit.ViewportProfile{WindowW: 1120, WindowH: 760, UsableW: 1120, WidthClass: kit.ViewportWidthExpanded}
}

func (f *fakeHost) IsDesktopPlatform() bool    { return f.desktop }
func (f *fakeHost) IsMainWindowLive() bool     { return f.mainLive }
func (f *fakeHost) IsSettingsWindowLive() bool { return f.settingsLive }
func (f *fakeHost) IsRuntimeReady() bool       { return false }
func (f *fakeHost) InvalidateAllWindows()      { f.invalidations++ }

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

func (f *fakeHost) AttachContextMenu(_ kit.Palette, el ui.Element, _, _ string, items func() []kit.ActionSheetItem) {
	el.ContextMenu(func(menu *ui.Menu) {
		for _, item := range items() {
			menu.Item(item.Label).OnClick(item.Run)
		}
	})
}

func (f *fakeHost) AttachMenuButton(kit.Palette, ui.Element, string, string, func() []kit.ActionSheetItem) {
}
