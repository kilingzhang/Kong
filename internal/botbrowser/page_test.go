//go:build !ios && !android

package botbrowser

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lines(text string) []line {
	var out []line
	for _, s := range strings.Split(strings.TrimSpace(text), "\n") {
		trimmed := strings.TrimLeft(s, " ")
		l := line{depth: (len(s) - len(trimmed)) / 2, text: strings.TrimPrefix(trimmed, "- ")}
		if _, ref, ok := strings.Cut(l.text, "[ref="); ok {
			l.ref, _, _ = strings.Cut(ref, "]")
		}
		out = append(out, l)
	}
	return out
}

const samplePage = `
- navigation
  - link "Home" [ref=e1]
- main
  - form [ref=e9]
    - textbox "Name" [ref=e2]
    - button "Send" [ref=e3]
  - Thank you`

func TestPartsOfAPage(t *testing.T) {
	page := lines(samplePage)
	if got := limited(within(page, "e9"), 1000); got != "- form [ref=e9]\n  - textbox \"Name\" [ref=e2]\n  - button \"Send\" [ref=e3]\n" {
		t.Fatalf("within:\n%s", got)
	}
	if within(page, "e77") != nil {
		t.Fatal("a ref that is gone has no part")
	}
	if got := limited(matching(page, "send"), 1000); got != "- main\n  - form [ref=e9]\n    - button \"Send\" [ref=e3]\n" {
		t.Fatalf("matching:\n%s", got)
	}
	if got := limited(page, 40); !strings.Contains(got, "5 more lines") {
		t.Fatalf("limited:\n%s", got)
	}
}

func TestNewsOfAPage(t *testing.T) {
	var before []string
	for _, l := range lines(samplePage) {
		before = append(before, l.key())
	}
	now := lines(samplePage + "\n  - Sent")
	now[4].text += " [focused]"
	changed, all := news(before, now)
	if len(changed) != 1 || changed[0].text != "Sent" || all {
		t.Fatalf("changed: %v %v", changed, all)
	}
	if _, all := news(nil, now); !all {
		t.Fatal("a page that is all new should be told in full")
	}
}

func TestSimplerTables(t *testing.T) {
	row := simpler("row", 1, lines("- x\n  - y")[:0])
	if row != nil {
		t.Fatal("an empty row stays")
	}
	got := simpler("row", 0, []line{{depth: 1, text: "cell: 1"}, {depth: 1, text: "cell: two"}})
	if len(got) != 1 || got[0].text != "row: 1 | two" {
		t.Fatalf("row: %v", got)
	}
	got = simpler("listitem", 0, []line{{depth: 1, text: `link "A"`, ref: "e1"}, {depth: 2, text: "image"}})
	if len(got) != 2 || got[0].depth != 0 || got[1].depth != 1 {
		t.Fatalf("listitem: %v", got)
	}
}

func TestKeys(t *testing.T) {
	for text, want := range map[string]string{"Enter": "Enter", "esc": "Escape", "Shift+Tab": "Tab", "ctrl+A": "a", "PAGEDOWN": "PageDown", "é": "é"} {
		k, err := parseKey(text)
		if err != nil || k["key"] != want {
			t.Fatalf("%s: %v %v", text, k, err)
		}
	}
	for _, text := range []string{"", "Hyper+A", "Foo"} {
		if _, err := parseKey(text); err == nil {
			t.Fatalf("%q is no key", text)
		}
	}
	if k, _ := parseKey("Control+c"); k["text"] != nil {
		t.Fatal("a key held with Control types nothing")
	}
}

func TestAddresses(t *testing.T) {
	for in, want := range map[string]string{"example.com": "https://example.com", " http://a.b/c ": "http://a.b/c", "localhost:3000/x": "http://localhost:3000/x"} {
		if got, err := CleanAddress(in); err != nil || got != want {
			t.Fatalf("%s: %s %v", in, got, err)
		}
	}
	for _, in := range []string{"", "file:///etc/passwd", "chrome://settings", "javascript:alert(1)"} {
		if got, err := CleanAddress(in); err == nil {
			t.Fatalf("%s opened as %s", in, got)
		}
	}
	if got := SiteOf("https://Example.com:8443/a?b"); got != "https://example.com:8443" {
		t.Fatal(got)
	}
}

func TestDownloadsKeepTheirPlace(t *testing.T) {
	dir := t.TempDir()
	for i, want := range []string{"a.txt", "a (2).txt"} {
		from := filepath.Join(t.TempDir(), "x")
		if err := os.WriteFile(from, []byte{byte(i)}, 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := keepFile(from, dir, `..\..//a.txt`); err != nil || got != filepath.Join(dir, want) {
			t.Fatalf("%s: %v", got, err)
		}
	}
}

func TestInstallerUnpacksAndUpdates(t *testing.T) {
	name, inside := platformBuild()
	if name == "" {
		t.Skip("no browser for this system")
	}
	version := "100.0.1.2"
	archive := func(evil bool) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: "chrome-" + name + "/" + inside})
		fmt.Fprint(w, version)
		if evil {
			w, _ := zw.Create("../outside")
			fmt.Fprint(w, "x")
		}
		_ = zw.Close()
		return buf.Bytes()
	}
	evil := false
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/list", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"channels":{"Stable":{"version":%q,"downloads":{"chrome":[{"platform":%q,"url":"%s/zip"}]}}}}`, version, name, srv.URL)
	})
	mux.HandleFunc("/zip", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive(evil)) })
	in := Installer{Dir: filepath.Join(t.TempDir(), "browser"), Client: srv.Client(), Releases: srv.URL + "/list"}
	got, exe, err := in.Ensure(t.Context(), nil)
	if err != nil || got != version {
		t.Fatalf("%s %v", got, err)
	}
	if raw, err := os.ReadFile(exe); err != nil || string(raw) != version {
		t.Fatalf("%q %v", raw, err)
	}
	version = "100.0.10.0"
	if err := in.Update(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, _ := in.Installed(); got != version {
		t.Fatalf("the newer one should be used: %s", got)
	}
	evil, version = true, "101.0.0.0"
	if err := in.update(t.Context(), nil); err == nil {
		t.Fatal("an archive that reaches outside must not unpack")
	}
	if got, _ := in.Installed(); got != "100.0.10.0" {
		t.Fatalf("a bad archive must change nothing: %s", got)
	}
}
