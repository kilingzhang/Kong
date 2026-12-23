package mountpath

import (
	"encoding/json"
	"testing"

	"kong/internal/kongproto"
)

const (
	macMount     = "/Users/dev/Library/Application Support/Kong/ws/att-0123456789abcdef/shop"
	linuxMount   = "/run/user/1000/kong/ws/att-0123456789abcdef/shop"
	windowsMount = `C:\Users\a\AppData\Local\Kong\ws\att-0123456789abcdef\shop`
)

func TestToHost(t *testing.T) {
	extras := []kongproto.ExtraRoot{{Alias: "ue", HostPath: `D:\Epic Games\UE_5.5`}, {Alias: "*", Scope: kongproto.ExtraRootScopeAll}}
	for _, tc := range []struct{ name, mount, host, in, want string }{
		{"picture in a reply", macMount, `F:\Game\shop`, "![A](<" + macMount + "/out/a.jpg>)", "![A](<F:/Game/shop/out/a.jpg>)"},
		{"the folder itself", macMount, `F:\Game\shop`, "cd " + `"` + macMount + `"` + " && ls", `cd "F:/Game/shop" && ls`},
		{"end of a sentence", linuxMount, "/srv/shop", "see " + linuxMount + ".", "see /srv/shop."},
		{"another folder", linuxMount, "/srv/shop", linuxMount + "-old/a", linuxMount + "-old/a"},
		{"inside a longer path", linuxMount, "/srv/shop", "/backup" + linuxMount, "/backup" + linuxMount},
		{"link with escaped spaces", macMount, "/Users/me/My Game", "[a](/Users/dev/Library/Application%20Support/Kong/ws/att-0123456789abcdef/shop/a.png)", "[a](/Users/me/My%20Game/a.png)"},
		{"shell escapes", macMount, "/Users/me/My Game", `cat /Users/dev/Library/Application\ Support/Kong/ws/att-0123456789abcdef/shop/a`, `cat /Users/me/My\ Game/a`},
		{"from the home folder", macMount, "/srv/shop", "~/Library/Application Support/Kong/ws/att-0123456789abcdef/shop/a", "/srv/shop/a"},
		{"file link", linuxMount, `F:\Game\shop`, "file://" + linuxMount + "/a.png", "file:///F:/Game/shop/a.png"},
		{"diff header", macMount, "/srv/shop", "--- a" + macMount + "/x.go", "--- a/x.go"},
		{"windows runner", windowsMount, "/srv/shop", windowsMount + `\My Art\a b.png and more`, "/srv/shop/My Art/a b.png and more"},
		{"windows runner, other case", windowsMount, "/srv/shop", `c:\users\A\appdata\local\kong\WS\ATT-0123456789abcdef\SHOP\a.png`, "/srv/shop/a.png"},
		{"windows runner, inside JSON", windowsMount, "/srv/shop", `{"p":"C:\\Users\\a\\AppData\\Local\\Kong\\ws\\att-0123456789abcdef\\shop\\a.png\nx"}`, `{"p":"/srv/shop/a.png\nx"}`},
		{"git bash", windowsMount, "/srv/shop", "/c/Users/a/AppData/Local/Kong/ws/att-0123456789abcdef/shop/a", "/srv/shop/a"},
		{"outside folder", macMount, `F:\Game\shop`, macMount + "/.kong-extra/ue/Engine/a.h", "D:/Epic Games/UE_5.5/Engine/a.h"},
		{"any drive", macMount, `F:\Game\shop`, macMount + "/.kong-extra/*/e/tools/a.png", "E:/tools/a.png"},
		{"any folder", macMount, "/srv/shop", macMount + "/.kong-extra/*/opt/a.png", "/opt/a.png"},
	} {
		if got := ToHost(tc.mount, tc.host, extras).Text(tc.in); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

func TestToMount(t *testing.T) {
	extras := []kongproto.ExtraRoot{{Alias: "ue", HostPath: `D:\UE_5.5`}}
	for _, tc := range []struct{ mount, host, in, want string }{
		{macMount, `F:\Game\shop`, `open F:\Game\shop\docs\a.md and f:/game/shop/b`, "open " + macMount + "/docs/a.md and " + macMount + "/b"},
		{macMount, `F:\Game\shop`, `D:\UE_5.5\Engine and F:\Game\shop2`, macMount + `/.kong-extra/ue/Engine and F:\Game\shop2`},
		{windowsMount, "/srv/shop", "/srv/shop/a and /srv/shop", "C:/Users/a/AppData/Local/Kong/ws/att-0123456789abcdef/shop/a and C:/Users/a/AppData/Local/Kong/ws/att-0123456789abcdef/shop"},
		// A project that holds the mount is translated once.
		{macMount, "/Users/dev", "/Users/dev/a", macMount + "/a"},
	} {
		if got := ToMount(tc.mount, tc.host, extras).Text(tc.in); got != tc.want {
			t.Errorf("ToMount(%q):\n got %q\nwant %q", tc.in, got, tc.want)
		}
	}
}

func TestValues(t *testing.T) {
	r := ToHost(linuxMount, "/srv/shop", nil)
	in := struct {
		Text  string          `json:"text"`
		Paths []string        `json:"paths"`
		Args  json.RawMessage `json:"args"`
		At    int64           `json:"at"`
	}{
		Text:  "saw " + linuxMount + "/shot.png",
		Paths: []string{linuxMount + "/a"},
		Args:  json.RawMessage(`{"file":"` + linuxMount + `/b"}`),
		At:    1797924816445123456,
	}
	got := Value(r, in)
	if got.Text != "saw /srv/shop/shot.png" || got.Paths[0] != "/srv/shop/a" || string(got.Args) != `{"file":"/srv/shop/b"}` || got.At != in.At {
		t.Fatalf("Value = %+v, args %s", got, got.Args)
	}
	if ToHost("", "/srv/shop", nil).Text(linuxMount) != linuxMount {
		t.Fatal("an unknown mount must change nothing")
	}
}
