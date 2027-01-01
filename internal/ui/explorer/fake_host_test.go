package explorer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/client/previewfs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

// fakeTranslation is a request the test answers.
type fakeTranslation struct {
	ctx  context.Context
	req  DocumentTranslation
	done func([]string, string)
}

type fakeHost struct {
	runtimeReady                   bool
	videoURL, lightURL             string
	videoLine                      VideoProgress
	videoLook                      kongproto.VideoLook
	translationOn, translationOnly bool
	translations                   []fakeTranslation
	translationSettings            []string
	blocks                         map[string]BlockRef
	projects                       map[string]agentproto.Project
	sessions                       map[string]agentproto.Session
	selectedProjectID              string
	invalidations                  int
	navRecords                     int
	ex                             *Controller
	openedInternalURL              [][3]string
	usesGateway                    bool
	hasBackend                     bool
	failSearch                     bool
	previewCaller                  previewfs.CallFunc
	gitInfo                        kongrpc.FSGitInfoOutput
	openedRightPanel               []kit.FilePreviewTarget
	splitWidenedRP                 []string
	recentDocs                     []string
	motionEnabled                  bool
	uiFont                         string
	monoFont                       string
	contentSize                    float32
	contentDelta                   float32
	proseLH                        float32
	audioSource                    string
	audioActive                    bool
	audioStops                     int
	callServerFn                   func(ctx context.Context, serverID, method string, in, out any) error
	viewer                         PictureView
	toasts                         []string
	// savesTo are the ways to save a file, and saves what was saved.
	savesTo, saves []string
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
	h.ex = New(h)
	return h.ex, h
}

func testClick(t *testing.T, tt *testpreview.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeHost) RuntimeReady() bool { return f.runtimeReady }
func (f *fakeHost) FileSaveItems(serverID, path string) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	for _, label := range f.savesTo {
		items = append(items, kit.ActionSheetItem{Label: label, Run: func() { f.saves = append(f.saves, label+" "+serverID+":"+path) }})
	}
	return items
}

func (f *fakeHost) AttachContextMenu(_ *ui.Context, _ kit.Palette, el ui.Element, _, _ string, items func() []kit.ActionSheetItem) {
	el.ContextMenu(func(menu *ui.Menu) { addSaveItems(menu, items()) })
}
func (f *fakeHost) UsesGatewayFS(string) bool           { return f.usesGateway }
func (f *fakeHost) HasControlBackendFor(string) bool    { return f.hasBackend }
func (f *fakeHost) CanOpenInLocalHostShell(string) bool { return !f.usesGateway }
func (f *fakeHost) CallServerNode(ctx context.Context, sid, m string, in, out any) error {
	if f.callServerFn != nil {
		return f.callServerFn(ctx, sid, m, in, out)
	}
	switch m {
	case "fs.list":
		if req, ok := in.(kongrpc.FSListInput); ok {
			if resp, ok := out.(*kongrpc.FSListOutput); ok {
				entries, err := os.ReadDir(req.Path)
				if err != nil {
					return err
				}
				for _, de := range entries {
					if !req.IncludeHidden && strings.HasPrefix(de.Name(), ".") {
						continue
					}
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
				return nil
			}
		}
	case "fs.git_info":
		if resp, ok := out.(*kongrpc.FSGitInfoOutput); ok {
			*resp = f.gitInfo
			return nil
		}
	case "fs.search":
		if f.failSearch {
			return errors.New("method not found: fs.search")
		}
		if req, ok := in.(kongrpc.FSSearchInput); ok {
			if resp, ok := out.(*kongrpc.FSSearchOutput); ok {
				q := strings.ToLower(strings.TrimSpace(req.Query))
				resp.Root = req.Path
				_ = filepath.WalkDir(req.Path, func(p string, d os.DirEntry, err error) error {
					if err != nil || p == req.Path {
						return nil
					}
					if !req.IncludeHidden && strings.HasPrefix(d.Name(), ".") {
						if d.IsDir() {
							return filepath.SkipDir
						}
						return nil
					}
					rel, _ := filepath.Rel(req.Path, p)
					rel = filepath.ToSlash(rel)
					if strings.Contains(strings.ToLower(rel), q) {
						info, _ := d.Info()
						var sz int64
						var mod string
						if info != nil {
							sz = info.Size()
							mod = info.ModTime().UTC().Format(time.RFC3339)
						}
						resp.Entries = append(resp.Entries, kongrpc.FSSearchEntry{
							Name: d.Name(), RelPath: rel, Path: p, IsDir: d.IsDir(), Size: sz, ModTime: mod,
						})
					}
					return nil
				})
				return nil
			}
		}
	case "fs.write":
		if req, ok := in.(kongrpc.FSWriteInput); ok {
			if req.CreateOnly {
				if _, err := os.Stat(req.Path); err == nil {
					return errors.New("409 file already exists")
				}
			}
			if err := os.MkdirAll(filepath.Dir(req.Path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(req.Path, []byte(req.Content), 0o644); err != nil {
				return err
			}
			if resp, ok := out.(*kongrpc.FSWriteOutput); ok {
				resp.Path = req.Path
				resp.Size = int64(len(req.Content))
				resp.ModTime = time.Now().UTC().Format(time.RFC3339)
			}
			return nil
		}
	case "fs.mkdir":
		if req, ok := in.(kongrpc.FSMkdirInput); ok {
			return os.MkdirAll(req.Path, 0o755)
		}
	case "fs.rename":
		if req, ok := in.(kongrpc.FSRenameInput); ok {
			if _, err := os.Stat(req.NewPath); err == nil {
				return errors.New("409 target already exists")
			}
			if err := os.Rename(req.OldPath, req.NewPath); err != nil {
				return err
			}
			if resp, ok := out.(*kongrpc.FSRenameOutput); ok {
				resp.OldPath = req.OldPath
				resp.NewPath = req.NewPath
			}
			return nil
		}
	case "fs.delete":
		if req, ok := in.(kongrpc.FSDeleteInput); ok {
			var err error
			if req.Recursive {
				err = os.RemoveAll(req.Path)
			} else {
				err = os.Remove(req.Path)
			}
			if err != nil {
				return err
			}
			if resp, ok := out.(*kongrpc.FSDeleteOutput); ok {
				resp.Path = req.Path
				resp.Deleted = true
			}
			return nil
		}
	}
	return nil
}
func (f *fakeHost) PreviewNodeCaller(string) previewfs.CallFunc { return f.previewCaller }
func (f *fakeHost) PreviewNodeFS(context.Context, string) previewfs.FS {
	return previewfs.NoopFS{}
}
func (f *fakeHost) ReadNodeFile(context.Context, string, kongrpc.FileAsk, io.Writer) (kongrpc.FileSent, error) {
	return kongrpc.FileSent{Size: -1}, nil
}
func (f *fakeHost) ReadNodeImage(context.Context, string, kongrpc.ImageAsk, io.Writer) (kongrpc.ImagePreviewMeta, bool, error) {
	return kongrpc.ImagePreviewMeta{}, true, nil
}
func (f *fakeHost) FetchNodeMediaToCache(context.Context, pathfmt.MediaFile) (string, error) {
	return "", nil
}
func (f *fakeHost) RemoteMediaStreamURL(string, string) string { return f.videoURL }
func (f *fakeHost) RemoteLightVideoURL(string, string) string  { return f.lightURL }
func (f *fakeHost) RemoteVideoProgress(string, string) VideoProgress {
	return f.videoLine
}
func (f *fakeHost) RemoteVideoLook(context.Context, string, string) (kongproto.VideoLook, bool, error) {
	return f.videoLook, len(f.videoLook.Light) > 0, nil
}
func (f *fakeHost) ProxyNodeFile(_ context.Context, w http.ResponseWriter, r *http.Request, _, _ string) error {
	http.NotFound(w, r)
	return nil
}
func (f *fakeHost) CachedPathForServer(_ string, p string) (pathfmt.PathStat, bool) {
	info, err := os.Stat(p)
	if err != nil {
		return pathfmt.PathStat{}, false
	}
	if info.IsDir() {
		return pathfmt.PathStat{Kind: pathfmt.PathDir}, false
	}
	return pathfmt.PathStat{Kind: pathfmt.PathFile}, false
}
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
func (f *fakeHost) ServerLabel(serverID string) string          { return serverID }
func (f *fakeHost) FileServers(string, string) (string, string) { return kit.LocalServerID, "" }
func (f *fakeHost) SelectedProjectID() string                   { return f.selectedProjectID }
func (f *fakeHost) FindProject(id string) (agentproto.Project, bool) {
	p, ok := f.projects[id]
	return p, ok
}
func (f *fakeHost) FindSession(id string) (agentproto.Session, bool) {
	s, ok := f.sessions[id]
	return s, ok
}
func (f *fakeHost) OpenFileInRightPanel(_ string, projectRoot string, target kit.FilePreviewTarget) bool {
	f.openedRightPanel = append(f.openedRightPanel, target)
	id := "fp-1"
	if _, ok := f.blocks[id]; !ok {
		f.blocks[id] = BlockRef{ID: id, Kind: "file_preview", ServerID: kit.LocalServerID}
	}
	f.ex.OpenPreviewTarget(id, target, projectRoot)
	return true
}
func (f *fakeHost) ShowOpenFileTab(string, string, kit.FilePreviewTarget) bool { return false }
func (f *fakeHost) OpenWebRoute(string) (kit.WebRoute, bool)                   { return nil, false }
func (f *fakeHost) HeldKeys() ui.Modifiers                                     { return 0 }
func (f *fakeHost) WebLinkWorksOutside(string, string) bool                    { return true }
func (f *fakeHost) OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	f.openedInternalURL = append(f.openedInternalURL, [3]string{anchorBlockID, serverID, rawURL})
	return true
}
func (f *fakeHost) EnterPhoneThreadView() {}
func (f *fakeHost) EnsureRightPanel(string) (string, string, bool) {
	return "rp-1", "chat-1", true
}
func (f *fakeHost) OpenRightPanelExplorer(_ string, rootOverride, serverID string) (string, bool) {
	id := "exp-1"
	prev := f.blocks[id]
	cleanRoot := filepath.Clean(rootOverride)
	selected := prev.ExplorerSelectedPath
	expanded := prev.ExplorerExpanded
	if expanded == nil || prev.ExplorerRoot != cleanRoot {
		expanded = make(map[string]bool)
		selected = ""
	}
	f.blocks[id] = BlockRef{
		ID:                   id,
		Kind:                 "explorer",
		ServerID:             kit.NormalizeServerID(serverID),
		ExplorerRoot:         cleanRoot,
		ExplorerExpanded:     expanded,
		ExplorerSelectedPath: selected,
	}
	return id, true
}
func (f *fakeHost) EnsureRightPanelSplitViewerWidth(rpID string) {
	f.splitWidenedRP = append(f.splitWidenedRP, rpID)
}
func (f *fakeHost) EnsureRightPanelSplitViewerWidthForPane(explorerBlockID string) {
	f.splitWidenedRP = append(f.splitWidenedRP, explorerBlockID)
}
func (f *fakeHost) AddRecentDocument(path string) {
	f.recentDocs = append(f.recentDocs, path)
}
func (f *fakeHost) SetExplorerServerID(id, sid string) {
	b := f.blocks[id]
	b.ServerID = sid
	f.blocks[id] = b
}
func (f *fakeHost) SetExplorerRoot(id, rootPath string) {
	b := f.blocks[id]
	b.ExplorerRoot = rootPath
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
func (f *fakeHost) ToggleExplorerShowHidden(id string) bool {
	b := f.blocks[id]
	b.ExplorerShowHidden = !b.ExplorerShowHidden
	f.blocks[id] = b
	return b.ExplorerShowHidden
}
func (f *fakeHost) SetExplorerSelectedPath(id, path string) {
	b := f.blocks[id]
	b.ExplorerSelectedPath = path
	f.blocks[id] = b
}
func (f *fakeHost) RevealFileInExplorer(sourceBlockID, projectRoot, targetPath, serverID string) {
	expID, ok := f.OpenRightPanelExplorer(sourceBlockID, projectRoot, serverID)
	if ok && f.ex != nil {
		f.ex.RevealPathInExplorer(expID, targetPath)
	}
}
func (f *fakeHost) SetFilePreviewBlockMeta(id, sid, filePath, turnDiffSID string) {
	b := f.blocks[id]
	b.ServerID = sid
	b.FilePath = filePath
	b.TurnDiffSessionID = turnDiffSID
	f.blocks[id] = b
}
func (f *fakeHost) RecordWorkspaceNav() { f.navRecords++ }
func (f *fakeHost) PostUIUpdate(fn func()) {
	if fn != nil {
		fn()
	}
}
func (f *fakeHost) InvalidateAllWindows()                        { f.invalidations++ }
func (f *fakeHost) MainWindow() *mygo.Window                     { return nil }
func (f *fakeHost) OpenImagePreview(view PictureView)            { f.viewer = view }
func (f *fakeHost) OpenVideoLightbox(VideoLightboxOpts)          {}
func (f *fakeHost) IsVideoLightboxPlayer(*ui.VideoPlayer) bool   { return false }
func (f *fakeHost) ReleaseBorrowedVideoPlayer(*ui.VideoPlayer)   {}
func (f *fakeHost) SwapVideoLightboxPlayer(_, _ *ui.VideoPlayer) {}
func (f *fakeHost) PauseInlineMarkdownVideo()                    {}
func (f *fakeHost) ProbeAudioMeta(string) AudioMeta              { return AudioMeta{} }
func (f *fakeHost) AudioPlaybackState(source string) (bool, bool, time.Duration, time.Duration, string) {
	active := f.audioActive && f.audioSource == source
	return active, active, 0, 0, ""
}
func (f *fakeHost) ToggleAudioPlayback(string) {}
func (f *fakeHost) SeekAudioPlayback(float64)  {}
func (f *fakeHost) StopAudioPlayback() {
	f.audioStops++
	f.audioActive = false
}
func (f *fakeHost) ScheduleAudioPlaybackRefresh(*ui.Context, bool) {}
func (f *fakeHost) NewMarkdownImageLoader(string, string, bool) func(string) (ui.ImageSource, error) {
	return nil
}
func (f *fakeHost) ConfigureMarkdownRichTokens(*markdown.Options, func() ui.Services, func() locales.Messages, bool, kit.Palette) {
}
func (f *fakeHost) ConfigureMarkdownCodeBlock(*markdown.Options, string) {}
func (f *fakeHost) ConfigureMarkdownMediaBlock(*markdown.Options, string, string, string, bool, func() string) {
}
func (f *fakeHost) FilePreviewMarkdownMaxWidth(paneW float32) float32   { return paneW }
func (f *fakeHost) AgentChatColumnMaxWidth(canvasW float32) float32     { return canvasW }
func (f *fakeHost) EstimatedCanvasWidth(*ui.Context) float32            { return 800 }
func (f *fakeHost) IsDesktopPlatform() bool                             { return true }
func (f *fakeHost) IsCompactViewport() bool                             { return false }
func (f *fakeHost) IsPhoneWorkspace() bool                              { return false }
func (f *fakeHost) UseTouchUI(*ui.Context) bool                         { return false }
func (f *fakeHost) TouchControlSize(_ *ui.Context, std float32) float32 { return std }
func (f *fakeHost) TouchHapticSelection(*ui.Context)                    {}
func (f *fakeHost) MotionDisabled(*ui.Context) bool                     { return !f.motionEnabled }
func (f *fakeHost) PillMotionDisabled(*ui.Context) bool                 { return !f.motionEnabled }
func (f *fakeHost) Language() string                                    { return "en" }
func (f *fakeHost) Tx(*ui.Context) locales.Messages                     { return locales.In("en") }
func (f *fakeHost) Msg() locales.Messages                               { return locales.In("en") }
func (f *fakeHost) ThemePalette(_ bool, p kit.Palette) kit.Palette      { return p }
func (f *fakeHost) ChatTones(*ui.Theme, kit.Palette) kit.PreviewTones   { return kit.PreviewTones{} }
func (f *fakeHost) CardColors(*ui.Theme, kit.Palette, kit.PreviewTones) kit.PreviewCardColors {
	return kit.PreviewCardColors{}
}
func (f *fakeHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(0, t, p)
}
func (f *fakeHost) InactivePaneSurface(*ui.Theme, kit.Palette) ui.Color {
	return ui.Transparent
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
func (f *fakeHost) QueueToast(kind, title, body string) {
	f.toasts = append(f.toasts, kind+": "+title+": "+body)
}
func (f *fakeHost) AttachPanelSelectable(*ui.Context, string, kit.TextSelectionSource, ui.Element) {
}
func (f *fakeHost) SyncPanelEditorSelection(*ui.Context, string, kit.TextSelectionSource, *editor.State, ui.Element) {
}
func (f *fakeHost) CanAddToChat(string) bool { return false }
func (f *fakeHost) PanelSelection(string) (kit.TextSelectionSource, string, bool) {
	return kit.TextSelectionSource{}, "", false
}
func (f *fakeHost) AddToChat(*ui.Context, string, kit.TextSelectionSource, string) {}

func (f *fakeHost) DocumentTranslationMode(string) (bool, bool) {
	return f.translationOn, f.translationOnly
}
func (f *fakeHost) TranslateDocument(ctx context.Context, req DocumentTranslation, done func([]string, string)) {
	f.translations = append(f.translations, fakeTranslation{ctx: ctx, req: req, done: done})
}
func (f *fakeHost) OpenTranslationSettings(serverID string) {
	f.translationSettings = append(f.translationSettings, serverID)
}
