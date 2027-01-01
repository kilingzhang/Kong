package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

// A reply from a session on another computer names a web page, files and
// folders, in code and in prose. Each one that exists there is a link.
func TestTranscriptLinksAddressesFilesAndFolders(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a, svc, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	a.prefs.Interface.Language = "zh-Hans"
	gw := a.setTestAgentService(svc)

	const sid = "host:mac"
	const home = "/Users/dev"
	gw.bootstrap.MeshNodes = append(gw.bootstrap.MeshNodes, kongrpc.MeshNodeSummary{
		ID: sid, HostID: "hostid:mac", Label: "Mac", Online: true, LinkState: "up",
	})
	a.gwMgr().ApplyBootstrapSnapshot(gw.bootstrap)

	files := map[string]bool{ // path on the Mac: is a folder
		"/usr/local/bin/ledger": false,
		"~/Ledger":              true,
		"~/Library/LaunchAgents/com.example.ledger.plist": false,
		"~/Library/Logs/ledger/serve.err.log":             false,
		home + "/app/docs/setup.md":                       false,
		"/srv/data":                                       true,
		"/srv/data/":                                      true,
		"/bin":                                            true,
		"/opt/pkg/__init__.py":                            false,
	}
	down := true // the first check of one path fails
	gw.HandleNode(sid, "fs.stat", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSStatInput
		_ = json.Unmarshal(raw, &in)
		path := strings.Replace(in.Path, "~", home, 1)
		if in.Path == "/tmp/flaky.log" && down {
			return nil, errors.New("connection lost")
		}
		dir, found := files[in.Path]
		if !found {
			return kongrpc.FSStatOutput{Path: path, Kind: "missing"}, nil
		}
		kind := "text"
		if dir {
			kind = "directory"
		}
		return kongrpc.FSStatOutput{Path: path, Exists: true, IsDir: dir, Kind: kind, Size: 6}, nil
	})
	gw.HandleNode(sid, "fs.read", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSReadInput
		_ = json.Unmarshal(raw, &in)
		return kongrpc.FSReadOutput{Path: in.Path, Content: "hello\n", Size: 6, EOF: true}, nil
	})
	gw.HandleNode(sid, "fs.list", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSListInput
		_ = json.Unmarshal(raw, &in)
		return kongrpc.FSListOutput{Path: in.Path, Entries: []kongrpc.FSEntry{{Name: "README.md", Path: in.Path + "/README.md", Size: 6}}}, nil
	})
	gw.HandleNode(sid, "fs.git_info", func(context.Context, string, json.RawMessage) (any, error) {
		return kongrpc.FSGitInfoOutput{}, nil
	})

	sessID := kit.QualifyServerEntityID(sid, "sess-ledger")
	a.gwMgr().RecordServerAgentIndex(sid, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-app", Name: "app", RootPath: home + "/app"}},
		Sessions: []agentproto.Session{{ID: "sess-ledger", ProjectID: "proj-app", Title: "Ledger", Status: "idle"}},
	})
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{{
		ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed",
		Text: "部署到 ~/Ledger 并看 docs/setup.md",
	}, {
		ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
		Text: "- WebUI：`http://127.0.0.1:8080/ui/?token=0123456789abcdef`（仅监听本机 `127.0.0.1`）\n" +
			"- 命令行：`/usr/local/bin/ledger`，版本 `ledger 1.2.0`\n" +
			"- 源码在 `~/Ledger`，配置 `~/Library/LaunchAgents/com.example.ledger.plist`\n" +
			"- 日志在~/Library/Logs/ledger/serve.err.log里，接口 `/api/chat/sessions`，稍后生成 /tmp/later.log。\n" +
			"- 放到 /srv/data/<name>/bin 或 /srv/data/__init__.py，别链到上一层。\n" +
			"- 入口是 /opt/pkg/__init__.py 文件。\n",
	}}
	sv.ContentSeq++
	a.chatCtrl().BindActivePaneToSession(sessID)

	tt := newTester(t, a)
	tt.Frame()
	tt.Frame()

	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	surfaces := func() []*workspace.RightPanelSurface {
		wl := a.wsCtrl().EnsureLayout()
		rp := a.wsCtrl().FindOwnedRightPanelBlock(wl.ActiveWindow(), wl.Blocks[chatID])
		if rp == nil {
			return nil
		}
		return a.wsCtrl().EnsureRightPanelPane(rp.ID).Surfaces
	}
	click := func(text string) {
		t.Helper()
		if err := tt.Click(text); err != nil {
			t.Fatalf("click %q: %v (texts=%q)", text, err, tt.Texts())
		}
		tt.Frame()
		tt.Frame()
	}
	fileTab := func(path string) {
		t.Helper()
		for _, s := range surfaces() {
			if s.Kind == workspace.RPKindFile && s.FilePath == path {
				return
			}
		}
		t.Fatalf("no file tab for %q", path)
	}

	for _, plain := range []string{"127.0.0.1", "ledger 1.2.0", "/api/chat/sessions", "/tmp/later.log", "/srv/data/", "/bin"} {
		if err := tt.Click(plain); err == nil {
			t.Fatalf("%q became a link", plain)
		}
	}
	click("http://127.0.0.1:8080/ui/?token=0123456789abcdef")
	// This app is not a desktop one, so the page opens in its browser sheet.
	if page := a.subsystems.browser.MobilePreview; page == nil || !strings.HasPrefix(page.BrowserURL, "http://127.0.0.1:8080/ui/?token=") || page.BrowserNodeID != sid {
		t.Fatalf("the address did not open in the browser: %+v", page)
	}
	a.subsystems.browser.CloseMobilePreview()
	tt.Frame()
	// Another computer's localhost is not in this computer's browser.
	if err := tt.ClickWith(ui.Cmd, "http://127.0.0.1:8080/ui/?token=0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if page := a.subsystems.browser.MobilePreview; page == nil || len(tt.OpenedURLs()) != 0 {
		t.Fatalf("another computer's localhost left Kong: %v", tt.OpenedURLs())
	}
	a.subsystems.browser.CloseMobilePreview()
	tt.Frame()
	click("/usr/local/bin/ledger")
	fileTab("/usr/local/bin/ledger")
	click("~/Library/Logs/ledger/serve.err.log")
	fileTab(home + "/Library/Logs/ledger/serve.err.log")
	click("docs/setup.md")
	fileTab(home + "/app/docs/setup.md")
	// Underscores that Markdown reads as emphasis stay part of the name.
	click("/opt/pkg/__init__.py")
	fileTab("/opt/pkg/__init__.py")
	click("~/Ledger")
	found := false
	for _, s := range surfaces() {
		if s.Kind == workspace.RPKindFiles {
			blk := a.wsCtrl().EnsureLayout().Blocks[s.SubBlockID]
			found = blk != nil && blk.ExplorerRoot == home+"/Ledger" && blk.ServerID == sid
		}
	}
	if !found {
		t.Fatal("the folder did not open in the Files tab")
	}

	// Each reply is a turn of its own, as sent by the person.
	reply := func(id, text string) {
		sv.Items = append(sv.Items,
			&chat.AgentRenderItem{ID: "u-" + id, TurnID: "t-" + id, Kind: "user", Completed: true, Status: "completed", Text: "go on"},
			&chat.AgentRenderItem{ID: id, TurnID: "t-" + id, Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: text})
		sv.ContentSeq++
		for range 4 {
			tt.Frame()
		}
	}

	// A check that fails is asked again, and its words become a link in place.
	reply("a2", "散文里的 /tmp/flaky.log 文件。")
	if err := tt.Click("/tmp/flaky.log"); err == nil {
		t.Fatal("linked before the Mac answered")
	}
	down = false
	files["/tmp/flaky.log"] = false
	a.gwMgr().EvictCodeLinkStatCache(sid, "/tmp/flaky.log") // its retry is due
	tt.Frame()
	tt.Frame()
	click("/tmp/flaky.log")
	fileTab("/tmp/flaky.log")

	// A file made after it was first named links once the turn ends.
	reply("a3", "我将创建 /tmp/later.log 和 `/tmp/made.log`")
	files["/tmp/later.log"], files["/tmp/made.log"] = false, false
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sessID, TurnID: "t-a3", Status: "completed"})
	for range 4 {
		tt.Frame()
	}
	click("/tmp/made.log")
	fileTab("/tmp/made.log")
	click("/tmp/later.log")
	fileTab("/tmp/later.log")
}

// A web link opens in Kong for a click, and in the computer's own browser for a
// click with Command or Control held, or from the link's menu.
func TestWebLinkOpensInTheDefaultBrowserWithAKeyHeld(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a, svc, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	gw := a.setTestAgentService(svc)
	a.gwMgr().ApplyBootstrapSnapshot(gw.bootstrap)
	const address = "https://git.example.com/app/-/merge_requests/1313"
	const sessID = "sess-links"
	a.gwMgr().RecordServerAgentIndex(kit.LocalServerID, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-app", Name: "app", RootPath: "/tmp/app"}},
		Sessions: []agentproto.Session{{ID: sessID, ProjectID: "proj-app", Title: "Links", Status: "idle"}},
	})
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "go"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "See [MR 1313](" + address + ")."},
	}
	sv.ContentSeq++
	a.chatCtrl().BindActivePaneToSession(sessID)
	tt := newTester(t, a)
	tt.Frame()
	tt.Frame()

	opened := func(how string, want int, inKong bool) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		urls := tt.OpenedURLs()
		if len(urls) != want || (want > 0 && urls[want-1] != address) {
			t.Fatalf("%s: the default browser got %v, want %d", how, urls, want)
		}
		if page := a.subsystems.browser.MobilePreview; (page != nil) != inKong {
			t.Fatalf("%s: shown in Kong = %v, want %v", how, page != nil, inKong)
		}
		a.subsystems.browser.CloseMobilePreview()
		tt.Frame()
	}
	do := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	do(tt.Click("MR 1313"))
	opened("click", 0, true)
	do(tt.ClickWith(ui.Cmd, "MR 1313"))
	opened("Command-click", 1, false)
	do(tt.ClickWith(ui.Ctrl, "MR 1313"))
	opened("Control-click", 2, false)

	n := 2
	if ui.Cmd == ui.Super { // a Mac sends a Control-click as a secondary click
		tt.HoldModifiers(ui.Ctrl)
		do(tt.RightClick("MR 1313"))
		n++
		opened("Control-click on a Mac", n, false)
		if menu := tt.Menu(); len(menu) != 0 {
			t.Fatalf("a Control-click also opened a menu: %v", menu)
		}
		tt.HoldModifiers(0)
	}
	do(tt.RightClick("MR 1313"))
	tt.Frame()
	do(tt.ChooseMenuItem(a.msg().RpBrowserOpenExternal()))
	opened("menu", n+1, false)
}
