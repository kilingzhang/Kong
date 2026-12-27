// Bridge target gitpanel drives a real gitpanel.Controller against a scripted
// host, so the model can observe pane lifecycle, summary/branch/diff refresh,
// generation guards that drop stale async callbacks, and repo invalidation.
package main

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/chat/gitpanel"
	"kong/internal/ui/kit"
	"kong/locales"
)

type gitAction struct {
	Op       string `json:"op"`
	BlockID  string `json:"blockId"`
	ServerID string `json:"serverId"`
	RootPath string `json:"rootPath"`
	BaseRef  string `json:"baseRef"`
	Force    bool   `json:"force"`
	On       bool   `json:"on"`
	Root     string `json:"root"`
	File     string `json:"file"`
	Mode     string `json:"mode"`
}

type gitFileView struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type gitDiffView struct {
	Path      string `json:"path"`
	Binary    bool   `json:"binary"`
	HasData   bool   `json:"hasData"`
	DataFiles int    `json:"dataFiles"`
}

type gitPaneView struct {
	BlockID        string        `json:"blockId"`
	ServerID       string        `json:"serverId"`
	RootPath       string        `json:"rootPath"`
	BaseRef        string        `json:"baseRef"`
	HasLoaded      bool          `json:"hasLoaded"`
	SummaryLoading bool          `json:"summaryLoading"`
	SummaryErr     string        `json:"summaryErr"`
	SummaryRoot    string        `json:"summaryRoot"`
	SummaryBranch  string        `json:"summaryBranch"`
	SummaryFiles   []gitFileView `json:"summaryFiles"`
	SelectedPath   string        `json:"selectedPath"`
	Diffs          []gitDiffView `json:"diffs"`
	Branches       []string      `json:"branches"`
}

type gitCounters struct {
	Summary     int `json:"summary"`
	Branches    int `json:"branches"`
	Diffs       int `json:"diffs"`
	Invalidates int `json:"invalidates"`
}

// ---------------------------------------------------------------- scripted host

type gitTarget struct {
	serverID       string
	rootPath       string
	baseRef        string
	fileListHeight float32
	lastHeight     float32
}

type branchPayload struct {
	isRepo bool
	names  []string
	err    error
}

type diffPayload struct {
	diff      string
	truncated bool
	err       error
}

type heldBranch struct {
	root    string
	payload branchPayload
	done    func(kongrpc.FSGitBranchesOutput, error)
}

type heldDiff struct {
	blockID string
	file    string
	payload diffPayload
	done    func(kongrpc.FSGitDiffOutput, error)
}

type modelGitHost struct {
	targets map[string]*gitTarget

	summaryModes map[string]string // root -> ok/async/error
	branchModes  map[string]string // root -> ok/norepo/error
	diffModes    map[string]string // file -> ok/binary/error

	holdBranches    bool
	holdDiffs       bool
	pendingBranches []heldBranch
	pendingDiffs    []heldDiff

	counters gitCounters
}

func newModelGitHost() *modelGitHost {
	return &modelGitHost{
		targets:      map[string]*gitTarget{},
		summaryModes: map[string]string{},
		branchModes:  map[string]string{},
		diffModes:    map[string]string{},
	}
}

func (f *modelGitHost) ResolveTarget(blockID string) (string, string, string, bool) {
	t := f.targets[blockID]
	if t == nil {
		return "", "", "", false
	}
	return t.serverID, t.rootPath, t.baseRef, true
}

func (f *modelGitHost) SetBlockBaseRef(blockID, baseRef string) {
	if t := f.targets[blockID]; t != nil {
		t.baseRef = baseRef
	}
}

func (f *modelGitHost) BlockFileListHeight(blockID string) float32 {
	if t := f.targets[blockID]; t != nil {
		return t.fileListHeight
	}
	return 0
}

func (f *modelGitHost) SetBlockFileListHeight(blockID string, h float32) {
	if t := f.targets[blockID]; t != nil {
		t.fileListHeight = h
	}
}

func (f *modelGitHost) BlockLastHeight(blockID string) float32 {
	if t := f.targets[blockID]; t != nil {
		return t.lastHeight
	}
	return 0
}

func (f *modelGitHost) NormalizeServerID(serverID string) string {
	s := strings.TrimSpace(serverID)
	if s == "" {
		return "local"
	}
	return s
}

func gitSummaryFiles(rootPath string) []kongrpc.FSGitFileChange {
	switch rootPath {
	case "rootA":
		return []kongrpc.FSGitFileChange{
			{Path: "a.txt", Status: "M", Additions: 2, Deletions: 1},
			{Path: "b.txt", Status: "A", Additions: 4},
			{Path: "art.bin", Status: "M"},
			{Path: "u.txt", Status: "U"},
		}
	case "rootB":
		return []kongrpc.FSGitFileChange{{Path: "c.txt", Status: "D", Deletions: 3}}
	default:
		return []kongrpc.FSGitFileChange{{Path: "x.txt", Status: "M", Additions: 1}}
	}
}

func gitSummaryFor(rootPath string) kongrpc.FSGitSummaryOutput {
	files := gitSummaryFiles(rootPath)
	adds, dels := 0, 0
	for _, f := range files {
		adds += f.Additions
		dels += f.Deletions
	}
	return kongrpc.FSGitSummaryOutput{
		IsRepo:         true,
		Root:           rootPath,
		Branch:         "branch-" + rootPath,
		TotalAdditions: adds,
		TotalDeletions: dels,
		ChangedFiles:   len(files),
		Files:          files,
	}
}

func (f *modelGitHost) GitSummary(_, rootPath, _ string, _ bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	f.counters.Summary++
	switch f.summaryModes[rootPath] {
	case "async":
		return gitSummaryFor(rootPath), true, ""
	case "error":
		return kongrpc.FSGitSummaryOutput{}, false, "summary failed"
	default:
		return gitSummaryFor(rootPath), false, ""
	}
}

func (f *modelGitHost) branchPayload(rootPath string) branchPayload {
	switch f.branchModes[rootPath] {
	case "norepo":
		return branchPayload{isRepo: false}
	case "error":
		return branchPayload{err: errors.New("branches failed")}
	}
	switch rootPath {
	case "rootA":
		return branchPayload{isRepo: true, names: []string{"main", "feat"}}
	case "rootB":
		return branchPayload{isRepo: true, names: []string{"dev"}}
	default:
		return branchPayload{isRepo: true, names: []string{"main"}}
	}
}

func (f *modelGitHost) FetchBranches(_, rootPath string, onDone func(kongrpc.FSGitBranchesOutput, error)) {
	f.counters.Branches++
	held := heldBranch{root: rootPath, payload: f.branchPayload(rootPath), done: onDone}
	if f.holdBranches {
		f.pendingBranches = append(f.pendingBranches, held)
		return
	}
	f.deliverBranch(held)
}

func (f *modelGitHost) deliverBranch(h heldBranch) {
	if h.done == nil {
		return
	}
	if h.payload.err != nil {
		h.done(kongrpc.FSGitBranchesOutput{}, h.payload.err)
		return
	}
	out := kongrpc.FSGitBranchesOutput{IsRepo: h.payload.isRepo, Root: h.root}
	for _, name := range h.payload.names {
		out.Branches = append(out.Branches, kongrpc.FSGitBranchItem{Name: name, Current: name == h.payload.names[0]})
	}
	h.done(out, nil)
}

func (f *modelGitHost) diffPayload(file string) diffPayload {
	switch f.diffModes[file] {
	case "error":
		return diffPayload{err: errors.New("diff failed")}
	case "binary":
		return diffPayload{diff: "diff --git a/" + file + " b/" + file + "\nBinary files a/" + file + " and b/" + file + " differ\n"}
	case "ok":
		return diffPayload{diff: "diff --git a/" + file + " b/" + file + "\n--- a/" + file + "\n+++ b/" + file + "\n@@ -1 +1,2 @@\n-old\n+new\n"}
	default:
		if strings.HasSuffix(file, ".bin") {
			return diffPayload{diff: "diff --git a/" + file + " b/" + file + "\nBinary files a/" + file + " and b/" + file + " differ\n"}
		}
		return diffPayload{diff: "diff --git a/" + file + " b/" + file + "\n--- a/" + file + "\n+++ b/" + file + "\n@@ -1 +1,2 @@\n-old\n+new\n"}
	}
}

func (f *modelGitHost) FetchDiff(_ string, in kongrpc.FSGitDiffInput, onDone func(kongrpc.FSGitDiffOutput, error)) {
	f.counters.Diffs++
	held := heldDiff{file: in.File, payload: f.diffPayload(in.File), done: onDone}
	if f.holdDiffs {
		f.pendingDiffs = append(f.pendingDiffs, held)
		return
	}
	f.deliverDiff(held)
}

func (f *modelGitHost) deliverDiff(h heldDiff) {
	if h.done == nil {
		return
	}
	if h.payload.err != nil {
		h.done(kongrpc.FSGitDiffOutput{}, h.payload.err)
		return
	}
	h.done(kongrpc.FSGitDiffOutput{Diff: h.payload.diff, Truncated: h.payload.truncated}, nil)
}

func (f *modelGitHost) InvalidateAllWindows() {
	f.counters.Invalidates++
}

func (f *modelGitHost) flushBranch() bool {
	if len(f.pendingBranches) == 0 {
		return false
	}
	h := f.pendingBranches[0]
	f.pendingBranches = f.pendingBranches[1:]
	f.deliverBranch(h)
	return true
}

func (f *modelGitHost) flushDiff() bool {
	if len(f.pendingDiffs) == 0 {
		return false
	}
	h := f.pendingDiffs[0]
	f.pendingDiffs = f.pendingDiffs[1:]
	f.deliverDiff(h)
	return true
}

// The remaining methods satisfy gitpanel.Host with inert UI behavior; the
// controller only reaches them from rendering, which these tests never do.

func (f *modelGitHost) Tx(_ *ui.Context) locales.Messages { return locales.In("en") }
func (f *modelGitHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(1, t, p)
}
func (f *modelGitHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(1, t, p)
}
func (f *modelGitHost) CardColors(_ *ui.Theme, p kit.Palette, _ kit.AgentTones) gitpanel.CardPalette {
	return gitpanel.CardPalette{HeaderBg: p.SurfaceRaised, Sep: p.Border}
}
func (f *modelGitHost) MotionDisabled(_ *ui.Context) bool { return true }
func (f *modelGitHost) DisclosureAnim() ui.Animation      { return ui.Animation{} }
func (f *modelGitHost) AnimateProgress(el ui.Element, key string, open bool, _ *ui.Context) float32 {
	return el.Jump(key, kit.BoolToFloat(open))
}
func (f *modelGitHost) UseTouchUI(_ *ui.Context) bool                     { return false }
func (f *modelGitHost) TouchControlSize(_ *ui.Context, s float32) float32 { return s }
func (f *modelGitHost) TouchHapticSelection(_ *ui.Context)                {}
func (f *modelGitHost) TouchHapticLight(_ *ui.Context)                    {}
func (f *modelGitHost) TouchHapticSuccess(_ *ui.Context)                  {}
func (f *modelGitHost) MonoFontFamily() string                            { return "Menlo" }
func (f *modelGitHost) ScaledCardMonoFont(base float32) float32           { return base }
func (f *modelGitHost) DockedComposerBottomInset() float32                { return 0 }
func (f *modelGitHost) Msg() locales.Messages                             { return locales.In("en") }
func (f *modelGitHost) Viewport() kit.ViewportProfile                     { return kit.ViewportProfile{} }
func (f *modelGitHost) IsRightPanelSubBlock(_ string) bool                { return false }
func (f *modelGitHost) AttachSelectable(_ *ui.Context, _ string, _ kit.TextSelectionSource, _ ui.Element) {
}
func (f *modelGitHost) RenderSelectionOverlay(_ *ui.Context, _ ui.Element, _ gitpanel.SelectionOverlayArgs) {
}
func (f *modelGitHost) RenderSummaryActionButton(_ *ui.Context, _ kit.Palette, _ kit.AgentSurfaceSpec, _ locales.Messages, _ string, _ bool) {
}
func (f *modelGitHost) OpenFilePreview(_, _, _, _ string) {}
func (f *modelGitHost) AttachFileMenu(*ui.Context, kit.Palette, ui.Element, string, string, string, string) {
}
func (f *modelGitHost) RenderMobileTopScrollEdge(_ *ui.Context, _ string, _ ui.Color, _ float32) {
}
func (f *modelGitHost) SendReviewCommentsToAgent(_ *ui.Context, _, _ string) bool { return false }
func (f *modelGitHost) BindAdaptiveSheetGesture(_ *ui.Context, _ ui.Element, _ ui.Element, _ gitpanel.AdaptiveSheetGestureOpts) bool {
	return false
}

// ---------------------------------------------------------------- server

type gitpanelServer struct {
	host *modelGitHost
	ctl  *gitpanel.Controller
}

func newGitpanelServer() *gitpanelServer {
	h := newModelGitHost()
	return &gitpanelServer{host: h, ctl: gitpanel.New(h)}
}

func (s *gitpanelServer) paneView(blockID string) (gitPaneView, bool) {
	p := s.ctl.Pane(blockID)
	if p == nil {
		return gitPaneView{}, false
	}
	view := gitPaneView{
		BlockID:        blockID,
		ServerID:       p.ServerID,
		RootPath:       p.RootPath,
		BaseRef:        p.BaseRef,
		HasLoaded:      p.HasLoaded,
		SummaryLoading: p.SummaryLoading,
		SummaryErr:     p.SummaryErr,
		SummaryRoot:    p.Summary.Root,
		SummaryBranch:  p.Summary.Branch,
		SelectedPath:   p.SelectedPath,
		SummaryFiles:   []gitFileView{},
		Diffs:          []gitDiffView{},
	}
	for _, f := range p.Summary.Files {
		view.SummaryFiles = append(view.SummaryFiles, gitFileView{Path: f.Path, Status: f.Status})
	}
	paths := make([]string, 0, len(p.FileDiffs))
	for path := range p.FileDiffs {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		entry := p.FileDiffs[path]
		if entry == nil {
			continue
		}
		dv := gitDiffView{Path: path, Binary: entry.Binary, HasData: entry.Data != nil}
		if entry.Data != nil {
			dv.DataFiles = len(entry.Data.Files)
		}
		view.Diffs = append(view.Diffs, dv)
	}
	if p.Branches != nil {
		view.Branches = []string{}
		for _, b := range p.Branches {
			view.Branches = append(view.Branches, b.Name)
		}
	}
	return view, true
}

func (s *gitpanelServer) panesView() []gitPaneView {
	out := []gitPaneView{}
	for _, blockID := range []string{"b1", "b2"} {
		if view, ok := s.paneView(blockID); ok {
			out = append(out, view)
		}
	}
	return out
}

func (s *gitpanelServer) handle(req request) response {
	var a gitAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	result := map[string]any{}
	switch req.Op {
	case "set_target":
		s.host.targets[a.BlockID] = &gitTarget{serverID: a.ServerID, rootPath: a.RootPath, baseRef: a.BaseRef}
	case "clear_target":
		delete(s.host.targets, a.BlockID)
	case "ensure_pane":
		s.ctl.EnsurePane(a.BlockID)
	case "destroy_pane":
		s.ctl.DestroyPane(a.BlockID)
	case "pane":
		if view, ok := s.paneView(a.BlockID); ok {
			result["found"] = true
			result["pane"] = view
		} else {
			result["found"] = false
		}
	case "refresh":
		s.ctl.RefreshPane(a.BlockID, a.Force)
	case "invalidate_repo":
		s.ctl.InvalidateRepo(a.ServerID, a.RootPath)
	case "set_summary_mode":
		s.host.summaryModes[a.Root] = a.Mode
	case "set_branch_mode":
		s.host.branchModes[a.Root] = a.Mode
	case "set_diff_mode":
		s.host.diffModes[a.File] = a.Mode
	case "hold_branches":
		s.host.holdBranches = a.On
	case "hold_diffs":
		s.host.holdDiffs = a.On
	case "flush_branch":
		result["flushed"] = s.host.flushBranch()
	case "flush_diff":
		result["flushed"] = s.host.flushDiff()
	case "snapshot":
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
	result["panes"] = s.panesView()
	result["counters"] = s.host.counters
	result["pendingBranches"] = len(s.host.pendingBranches)
	result["pendingDiffs"] = len(s.host.pendingDiffs)
	result["holdBranches"] = s.host.holdBranches
	result["holdDiffs"] = s.host.holdDiffs
	return response{ID: req.ID, OK: true, Result: result}
}
