package explorer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	blocks            map[string]BlockRef
	projects          map[string]agentproto.Project
	sessions          map[string]agentproto.Session
	selectedProjectID string
	invalidations     int
	navRecords        int
	openedInRight     []kit.FilePreviewTarget
	openedInternalURL [][3]string
	usesGateway       bool
	hasBackend        bool
	previewCaller     previewfs.CallFunc
	motionEnabled     bool
	uiFont            string
	monoFont          string
	contentSize       float32
	contentDelta      float32
	proseLH           float32
	callServerFn      func(ctx context.Context, serverID, method string, in, out any) (uint64, error)
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		blocks:   make(map[string]BlockRef),
		projects: make(map[string]agentproto.Project),
		sessions: make(map[string]agentproto.Session),
	}
}

func newTestController() (*Controller, *fakeHost) {
	h := newFakeHost()
	return New(h), h
}

func testClick(t *testing.T, tt *testpreview.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeHost) RuntimeReady() bool                  { return false }
func (f *fakeHost) UsesGatewayFS(string) bool           { return f.usesGateway }
func (f *fakeHost) HasControlBackendFor(string) bool    { return f.hasBackend }
func (f *fakeHost) CanOpenInLocalHostShell(string) bool { return !f.usesGateway }
func (f *fakeHost) CallServerNode(ctx context.Context, sid, m string, in, out any) (uint64, error) {
	if f.callServerFn != nil {
		return f.callServerFn(ctx, sid, m, in, out)
	}
	if m == "fs.list" {
		if req, ok := in.(kongrpc.FSListInput); ok {
			if resp, ok := out.(*kongrpc.FSListOutput); ok {
				entries, err := os.ReadDir(req.Path)
				if err != nil {
					return 0, err
				}
				for _, de := range entries {
					info, _ := de.Info()
					var sz int64
					var mod string
					if info != nil {
						sz = info.Size()
						mod = info.ModTime().UTC().Format(time.RFC3339)
					}
					resp.Entries = append(resp.Entries, kongrpc.FSEntry{
						Name:    de.Name(),
						Path:    filepath.Join(req.Path, de.Name()),
						IsDir:   de.IsDir(),
						Size:    sz,
						ModTime: mod,
					})
				}
				return 1, nil
			}
		}
	}
	return 0, nil
}
func (f *fakeHost) PreviewNodeCaller(string) previewfs.CallFunc { return f.previewCaller }
func (f *fakeHost) PreviewNodeFS(context.Context, string) previewfs.FS {
	return previewfs.NoopFS{}
}
func (f *fakeHost) ReadNodeFileBytes(context.Context, string, string, int64) ([]byte, int64, bool, error) {
	return nil, 0, false, nil
}
func (f *fakeHost) ReadNodeFileBytesFast(context.Context, string, string, int64, int64) ([]byte, error) {
	return nil, nil
}
func (f *fakeHost) FetchNodeMediaToCache(context.Context, string, string, int64, time.Time, int64, string) (string, error) {
	return "", nil
}
func (f *fakeHost) RemoteMediaStreamURL(string, string) string { return "" }
func (f *fakeHost) CachedFileExists(p string) bool             { return kit.FileExistsOnDisk(p) }
func (f *fakeHost) EvictCodeLinkStatCache(string, string) bool { return false }
func (f *fakeHost) InvalidateCodeLinkCachesForServer(string)   {}
func (f *fakeHost) CacheRemoteAudioPath(string, string)        {}
func (f *fakeHost) Block(id string) (BlockRef, bool)           { b, ok := f.blocks[id]; return b, ok }
func (f *fakeHost) ExplorerBlocks() []BlockRef {
	var out []BlockRef
	for _, b := range f.blocks {
		if b.Kind == "explorer" {
			out = append(out, b)
		}
	}
	return out
}
func (f *fakeHost) BlockWorkspaceServerID(string) string { return kit.LocalServerID }
func (f *fakeHost) SelectedProjectID() string            { return f.selectedProjectID }
func (f *fakeHost) FindProject(id string) (agentproto.Project, bool) {
	p, ok := f.projects[id]
	return p, ok
}
func (f *fakeHost) FindSession(id string) (agentproto.Session, bool) {
	s, ok := f.sessions[id]
	return s, ok
}
func (f *fakeHost) RightPanelOwningSubBlock(string) string { return "" }
func (f *fakeHost) OpenFileInRightPanel(_ string, _ string, target kit.FilePreviewTarget) bool {
	f.openedInRight = append(f.openedInRight, target)
	return false
}
func (f *fakeHost) OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	f.openedInternalURL = append(f.openedInternalURL, [3]string{anchorBlockID, serverID, rawURL})
	return true
}
func (f *fakeHost) EnterPhoneThreadView() {}
func (f *fakeHost) EnsureTiledFilePreviewBlock(string) (string, string, bool) {
	id := "fp-1"
	if _, ok := f.blocks[id]; !ok {
		f.blocks[id] = BlockRef{ID: id, Kind: "file_preview", ServerID: kit.LocalServerID}
	}
	return id, kit.LocalServerID, true
}
func (f *fakeHost) EnsureTiledExplorerBlock(_ string, rootOverride, serverID string) (string, bool, bool) {
	id := "exp-1"
	_, existed := f.blocks[id]
	f.blocks[id] = BlockRef{
		ID:               id,
		Kind:             "explorer",
		ServerID:         kit.NormalizeServerID(serverID),
		ExplorerRoot:     rootOverride,
		ExplorerExpanded: make(map[string]bool),
	}
	return id, existed, true
}
func (f *fakeHost) InitExplorerSplitMeta(newBlockID, srcBlockID string) (string, string, string, bool) {
	src, ok := f.blocks[srcBlockID]
	if !ok {
		return "", "", "", false
	}
	f.blocks[newBlockID] = BlockRef{
		ID:               newBlockID,
		Kind:             "explorer",
		ServerID:         src.ServerID,
		ProjectID:        src.ProjectID,
		ExplorerRoot:     src.ExplorerRoot,
		ExplorerExpanded: make(map[string]bool),
	}
	return src.ServerID, src.ProjectID, src.ExplorerRoot, true
}
func (f *fakeHost) InitFilePreviewFloatMeta(newBlockID, srcBlockID string) (string, bool) {
	src, ok := f.blocks[srcBlockID]
	if !ok {
		return "", false
	}
	f.blocks[newBlockID] = BlockRef{
		ID:        newBlockID,
		Kind:      "file_preview",
		ServerID:  src.ServerID,
		ProjectID: src.ProjectID,
		SessionID: src.SessionID,
		FilePath:  src.FilePath,
	}
	return src.ServerID, true
}
func (f *fakeHost) SetExplorerServerID(id, sid string) {
	b := f.blocks[id]
	b.ServerID = sid
	f.blocks[id] = b
}
func (f *fakeHost) SetExplorerExpanded(id string, expanded map[string]bool) {
	b := f.blocks[id]
	b.ExplorerExpanded = expanded
	f.blocks[id] = b
}
func (f *fakeHost) ToggleExplorerExpanded(id, path string) bool {
	b := f.blocks[id]
	if b.ExplorerExpanded == nil {
		b.ExplorerExpanded = make(map[string]bool)
	}
	if b.ExplorerExpanded[path] {
		delete(b.ExplorerExpanded, path)
		f.blocks[id] = b
		return false
	}
	b.ExplorerExpanded[path] = true
	f.blocks[id] = b
	return true
}
func (f *fakeHost) SetExplorerSelectedPath(id, path string) {
	b := f.blocks[id]
	b.ExplorerSelectedPath = path
	f.blocks[id] = b
}
func (f *fakeHost) SetFilePreviewBlockMeta(id, sid, filePath, turnDiffSID string) {
	b := f.blocks[id]
	b.ServerID = sid
	b.FilePath = filePath
	b.TurnDiffSessionID = turnDiffSID
	f.blocks[id] = b
}
func (f *fakeHost) RecordWorkspaceNav()                                              { f.navRecords++ }
func (f *fakeHost) InvalidateAllWindows()                                            { f.invalidations++ }
func (f *fakeHost) MainWindow() *mygo.Window                                         { return nil }
func (f *fakeHost) OpenImagePreview(string, ui.ImageSource, int, int, int64, []byte) {}
func (f *fakeHost) OpenVideoLightbox(VideoLightboxOpts)                              {}
func (f *fakeHost) IsVideoLightboxPlayer(*ui.VideoPlayer) bool                       { return false }
func (f *fakeHost) ReleaseBorrowedVideoPlayer(*ui.VideoPlayer)                       {}
func (f *fakeHost) PauseInlineMarkdownVideo()                                        {}
func (f *fakeHost) ProbeAudioMeta(string) AudioMeta                                  { return AudioMeta{} }
func (f *fakeHost) AudioPlaybackState(string) (bool, bool, time.Duration, time.Duration, string) {
	return false, false, 0, 0, ""
}
func (f *fakeHost) ToggleAudioPlayback(string)                     {}
func (f *fakeHost) SeekAudioPlayback(float64)                      {}
func (f *fakeHost) StopAudioPlayback()                             {}
func (f *fakeHost) ScheduleAudioPlaybackRefresh(*ui.Context, bool) {}
func (f *fakeHost) NewMarkdownImageLoader(string, string, bool) func(string) (ui.ImageSource, error) {
	return nil
}
func (f *fakeHost) ConfigureMarkdownRichTokens(*markdown.Options, func() ui.Services, func() locales.Messages, bool, kit.Palette) {
}
func (f *fakeHost) ConfigureMarkdownCodeBlock(*markdown.Options, string)                        {}
func (f *fakeHost) ConfigureMarkdownMediaBlock(*markdown.Options, string, string, string, bool) {}
func (f *fakeHost) FilePreviewMarkdownMaxWidth(paneW float32) float32                           { return paneW }
func (f *fakeHost) AgentChatColumnMaxWidth(canvasW float32) float32                             { return canvasW }
func (f *fakeHost) EstimatedCanvasWidth(*ui.Context) float32                                    { return 800 }
func (f *fakeHost) IsDesktopPlatform() bool                                                     { return true }
func (f *fakeHost) IsCompactViewport() bool                                                     { return false }
func (f *fakeHost) IsPhoneWorkspace() bool                                                      { return false }
func (f *fakeHost) UseTouchUI(*ui.Context) bool                                                 { return false }
func (f *fakeHost) TouchControlSize(_ *ui.Context, std float32) float32                         { return std }
func (f *fakeHost) TouchHapticSelection(*ui.Context)                                            {}
func (f *fakeHost) MotionDisabled(*ui.Context) bool                                             { return !f.motionEnabled }
func (f *fakeHost) PillMotionDisabled(*ui.Context) bool                                         { return !f.motionEnabled }
func (f *fakeHost) Language() string                                                            { return "en" }
func (f *fakeHost) Tx(*ui.Context) locales.Messages                                             { return locales.In("en") }
func (f *fakeHost) Msg() locales.Messages                                                       { return locales.In("en") }
func (f *fakeHost) ThemePalette(_ bool, p kit.Palette) kit.Palette                              { return p }
func (f *fakeHost) ChatTones(*ui.Theme, kit.Palette) kit.PreviewTones                           { return kit.PreviewTones{} }
func (f *fakeHost) CardColors(*ui.Theme, kit.Palette, kit.PreviewTones) kit.PreviewCardColors {
	return kit.PreviewCardColors{}
}
func (f *fakeHost) AgentSurfaces(*ui.Theme, kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaceSpec{}
}
func (f *fakeHost) InactivePaneSurface(*ui.Theme, kit.Palette) (ui.Color, bool) {
	return ui.Transparent, false
}
func (f *fakeHost) UIFontFamily() string       { return f.uiFont }
func (f *fakeHost) MonoFontFamily() string     { return f.monoFont }
func (f *fakeHost) MonoFontFamilyPref() string { return f.monoFont }
func (f *fakeHost) ContentFontSize() float32 {
	if f.contentSize > 0 {
		return f.contentSize
	}
	return 14
}
func (f *fakeHost) ContentFontDelta() float32            { return f.contentDelta }
func (f *fakeHost) ScaledCardMonoFont(b float32) float32 { return b }
func (f *fakeHost) ProseLineHeight() float32 {
	if f.proseLH > 0 {
		return f.proseLH
	}
	return kit.DefaultProseLineHeight
}
func (f *fakeHost) QueueToast(string, string, string) {}
func (f *fakeHost) AttachPanelSelectable(*ui.Context, string, kit.TextSelectionSource, ui.Element) {
}
func (f *fakeHost) SyncPanelEditorSelection(*ui.Context, string, kit.TextSelectionSource, *editor.State, ui.Element) {
}
func (f *fakeHost) RenderPanelSelectionOverlay(*ui.Context, ui.Element, SelectionOverlayOpts) {}
