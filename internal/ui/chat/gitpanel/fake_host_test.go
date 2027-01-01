package gitpanel

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeTarget struct {
	serverID       string
	rootPath       string
	baseRef        string
	fileListHeight float32
	lastHeight     float32
}

type fakeHost struct {
	targets      map[string]*fakeTarget
	summaryCalls int
	summaryFn    func(serverID, rootPath, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string)
	diffCalls    int
	branchCalls  int
	invalids     int
	touch        bool

	holdBranches    bool
	holdDiffs       bool
	pendingBranches []func(kongrpc.FSGitBranchesOutput, error)
	pendingDiffs    []func(kongrpc.FSGitDiffOutput, error)
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		targets: make(map[string]*fakeTarget),
	}
}

func (f *fakeHost) ResolveTarget(blockID string) (string, string, string, bool) {
	t, ok := f.targets[blockID]
	if !ok {
		return "", "", "", false
	}
	return t.serverID, t.rootPath, t.baseRef, true
}

func (f *fakeHost) SetBlockBaseRef(blockID, baseRef string) {
	if t := f.targets[blockID]; t != nil {
		t.baseRef = baseRef
	}
}

func (f *fakeHost) BlockFileListHeight(blockID string) float32 {
	if t := f.targets[blockID]; t != nil {
		return t.fileListHeight
	}
	return 0
}

func (f *fakeHost) SetBlockFileListHeight(blockID string, h float32) {
	if t := f.targets[blockID]; t != nil {
		t.fileListHeight = h
	}
}

func (f *fakeHost) BlockLastHeight(blockID string) float32 {
	if t := f.targets[blockID]; t != nil {
		return t.lastHeight
	}
	return 0
}

func (f *fakeHost) NormalizeServerID(serverID string) string {
	s := strings.TrimSpace(serverID)
	if s == "" {
		return localServerID
	}
	return s
}

func (f *fakeHost) GitSummary(serverID, rootPath, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	f.summaryCalls++
	if f.summaryFn != nil {
		return f.summaryFn(serverID, rootPath, baseRef, force)
	}
	return kongrpc.FSGitSummaryOutput{}, false, ""
}

func (f *fakeHost) FetchBranches(_, _ string, onDone func(kongrpc.FSGitBranchesOutput, error)) {
	f.branchCalls++
	if f.holdBranches {
		f.pendingBranches = append(f.pendingBranches, onDone)
		return
	}
	if onDone != nil {
		onDone(kongrpc.FSGitBranchesOutput{IsRepo: true}, nil)
	}
}

// flushBranch delivers the oldest held branch response, modelling an async
// fetch that completes after the pane state moved on.
func (f *fakeHost) flushBranch(out kongrpc.FSGitBranchesOutput, err error) {
	if len(f.pendingBranches) == 0 {
		return
	}
	cb := f.pendingBranches[0]
	f.pendingBranches = f.pendingBranches[1:]
	cb(out, err)
}

func (f *fakeHost) FetchDiff(_ string, _ kongrpc.FSGitDiffInput, onDone func(kongrpc.FSGitDiffOutput, error)) {
	f.diffCalls++
	if f.holdDiffs {
		f.pendingDiffs = append(f.pendingDiffs, onDone)
		return
	}
	if onDone != nil {
		onDone(kongrpc.FSGitDiffOutput{}, nil)
	}
}

// flushDiff delivers the oldest held diff response.
func (f *fakeHost) flushDiff(out kongrpc.FSGitDiffOutput, err error) {
	if len(f.pendingDiffs) == 0 {
		return
	}
	cb := f.pendingDiffs[0]
	f.pendingDiffs = f.pendingDiffs[1:]
	cb(out, err)
}

func (f *fakeHost) InvalidateAllWindows() {
	f.invalids++
}

func (f *fakeHost) Tx() locales.Messages {
	return locales.In("en")
}

func (f *fakeHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(1, t, p)
}

func (f *fakeHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(1, t, p)
}

func (f *fakeHost) CardColors(_ *ui.Theme, p kit.Palette, _ kit.AgentTones) CardPalette {
	return CardPalette{HeaderBg: p.SurfaceRaised, Sep: p.Border}
}

func (f *fakeHost) MonoFontFamily() string                  { return "Menlo" }
func (f *fakeHost) ScaledCardMonoFont(base float32) float32 { return base }
func (f *fakeHost) DockedComposerBottomInset() float32      { return 0 }
func (f *fakeHost) Viewport() kit.ViewportProfile           { return kit.ViewportProfile{} }
func (f *fakeHost) IsRightPanelSubBlock(_ string) bool      { return false }
func (f *fakeHost) AttachSelectable(_ string, _ kit.TextSelectionSource, _ ui.Element) {
}
func (f *fakeHost) RenderSelectionOverlay(_ ui.Element, _ SelectionOverlayArgs) {}
func (f *fakeHost) RenderSummaryActionButton(_ kit.Palette, _ kit.AgentSurfaceSpec, _ locales.Messages, _ string) {
}
func (f *fakeHost) OpenFilePreview(_, _, _, _ string) {}
func (f *fakeHost) AttachFileMenu(kit.Palette, ui.Element, string, string, string, string) {
}
func (f *fakeHost) SendReviewCommentsToAgent(_, _ string) bool { return false }
