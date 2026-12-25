package explorer

import (
	"context"
	"errors"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// A file is opened before it is known which of two computers has it. The pane
// ends up with the one that does, whether the first lacks it or is off.
func TestPreviewMovesToTheComputerThatHasTheFile(t *testing.T) {
	for name, firstErr := range map[string]error{"lacks it": nil, "cannot be asked": errors.New("no connection")} {
		t.Run(name, func(t *testing.T) {
			ex, h := newTestController()
			h.hasBackend, h.usesGateway = true, true
			h.blocks["pv"] = BlockRef{ID: "pv", Kind: kit.BlockKindFilePreview}
			second := true
			h.callServerFn = func(_ context.Context, sid, method string, _, out any) error {
				if st, ok := out.(*kongrpc.FSStatOutput); ok && method == "fs.stat" {
					if sid == "first" {
						return firstErr
					}
					st.Exists, st.IsDir = second, second
				}
				return nil
			}
			target := kit.FilePreviewTarget{Path: "/tmp/notes", ServerID: "first", OtherServerID: "second"}
			ex.OpenPreviewTarget("pv", target, "")
			if got, _ := ex.PreviewSnapshot("pv"); got.ServerID != "second" || got.KindName != "directory" {
				t.Fatalf("shows %s on %q", got.KindName, got.ServerID)
			}
			second = false
			target.ServerID, target.OtherServerID = "first", "second"
			ex.OpenPreviewTarget("pv", target, "")
			if got, _ := ex.PreviewSnapshot("pv"); got.ServerID != "first" {
				t.Fatalf("a file neither has is shown on %q", got.ServerID)
			}
		})
	}
}

func TestPreviewSaysThatTheComputerIsOff(t *testing.T) {
	ex, h := newTestController()
	h.usesGateway = true
	h.blocks["pv"] = BlockRef{ID: "pv", Kind: kit.BlockKindFilePreview}
	ex.OpenPreviewTarget("pv", kit.FilePreviewTarget{Path: t.TempDir(), ServerID: "laptop"}, "")
	if got, _ := ex.PreviewSnapshot("pv"); got.KindName != "error" || got.ErrText != h.Msg().RemoteHostNotConnected("laptop") {
		t.Fatalf("shows %s, %q", got.KindName, got.ErrText)
	}
}

// A folder link is followed before it is known which of two computers has the
// folder. Windows refuses a path of a Mac.
func TestFilesTabMovesToTheComputerThatHasTheFolder(t *testing.T) {
	const folder = "/Users/someone/Downloads/trial"
	refused := kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path must be absolute or start with ~")
	missing := kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "directory does not exist")
	off := errors.New("no connection")
	for name, tc := range map[string]struct {
		first, second error
		shows, says   string
	}{
		"refuses the path":       {refused, nil, "second", ""},
		"lacks it":               {missing, nil, "second", ""},
		"cannot be asked":        {off, nil, "second", ""},
		"has it":                 {nil, nil, "first", ""},
		"neither has it":         {missing, missing, "first", missing.Error()},
		"only the other matters": {refused, off, "second", off.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			ex, h := newTestController()
			h.hasBackend, h.usesGateway = true, true
			gitAsked := ""
			h.callServerFn = func(_ context.Context, sid, method string, _, out any) error {
				if method == "fs.git_info" {
					gitAsked = sid
				}
				list, ok := out.(*kongrpc.FSListOutput)
				if !ok {
					return nil
				}
				err := map[string]error{"first": tc.first, "second": tc.second}[sid]
				if err == nil {
					*list = kongrpc.FSListOutput{Path: folder, Entries: []kongrpc.FSEntry{{Name: "clip.mp4", Path: folder + "/clip.mp4"}}}
				}
				return err
			}
			ex.OpenFilePreviewFromBlock("chat", "", kit.FilePreviewTarget{Path: folder, IsDir: true, ServerID: "first", OtherServerID: "second"})
			ep, blk := ex.ensureExplorerPane("exp-1"), h.blocks["exp-1"]
			data := ep.dir(folder)
			if data == nil || data.Err != tc.says || (tc.says == "") != (len(data.Entries) == 1) {
				t.Fatalf("shows %+v", data)
			}
			if ep.serverID != tc.shows || blk.ServerID != tc.shows || gitAsked != tc.shows || ep.asking != 0 {
				t.Fatalf("on %q, the tab on %q, Git of %q, %d open questions", ep.serverID, blk.ServerID, gitAsked, ep.asking)
			}
		})
	}
}
