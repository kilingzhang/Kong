//go:build !ios && !android

package macnotices

import (
	"database/sql"
	"encoding/binary"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"kong/internal/agentproto"
)

// plistOf writes a binary property list of texts, times, and maps.
func plistOf(root any) []byte {
	var objects [][]byte
	var add func(v any) byte
	length := func(kind byte, n int) []byte {
		if n < 15 {
			return []byte{kind | byte(n)}
		}
		return []byte{kind | 0x0f, 0x11, byte(n >> 8), byte(n)}
	}
	add = func(v any) byte {
		at := len(objects)
		objects = append(objects, nil)
		switch v := v.(type) {
		case string:
			units := utf16.Encode([]rune(v))
			raw := length(0x60, len(units))
			for _, u := range units {
				raw = binary.BigEndian.AppendUint16(raw, u)
			}
			objects[at] = raw
		case float64:
			objects[at] = binary.BigEndian.AppendUint64([]byte{0x23}, math.Float64bits(v))
		case map[string]any:
			var keys, values []byte
			for k, x := range v {
				keys, values = append(keys, add(k)), append(values, add(x))
			}
			objects[at] = append(append(length(0xd0, len(v)), keys...), values...)
		}
		return byte(at)
	}
	add(root)
	out := []byte("bplist00")
	var table []byte
	for _, o := range objects {
		table = binary.BigEndian.AppendUint16(table, uint16(len(out)))
		out = append(out, o...)
	}
	start := len(out)
	out = append(append(out, table...), 0, 0, 0, 0, 0, 0, 2, 1)
	for _, n := range []int{len(objects), 0, start} {
		out = binary.BigEndian.AppendUint64(out, uint64(n))
	}
	return out
}

type center struct {
	t    *testing.T
	db   *sql.DB
	path string
	apps map[string]int
}

func newCenter(t *testing.T) *center {
	t.Helper()
	c := &center{t: t, path: filepath.Join(t.TempDir(), "db"), apps: map[string]int{}}
	db, err := sql.Open("sqlite", c.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	c.db = db
	c.exec(`PRAGMA journal_mode=WAL`)
	c.exec(`CREATE TABLE app (app_id INTEGER PRIMARY KEY, identifier TEXT)`)
	c.exec(`CREATE TABLE record (rec_id INTEGER PRIMARY KEY AUTOINCREMENT, app_id INTEGER, data BLOB)`)
	return c
}

func (c *center) exec(q string, args ...any) {
	c.t.Helper()
	if _, err := c.db.Exec(q, args...); err != nil {
		c.t.Fatal(err)
	}
}

func (c *center) show(app, title, body string) {
	c.t.Helper()
	if c.apps[app] == 0 {
		c.apps[app] = len(c.apps) + 1
		c.exec(`INSERT INTO app VALUES (?, ?)`, c.apps[app], app)
	}
	c.exec(`INSERT INTO record (app_id, data) VALUES (?, ?)`, c.apps[app], plistOf(map[string]any{"app": app, "date": 788000000.5, "req": map[string]any{"titl": title, "body": body}}))
}

func TestWatcherHandsOnWhatIsNew(t *testing.T) {
	c := newCenter(t)
	c.show("com.apple.MobileSMS", "Mum", "Old news")
	var got []Batch
	w := &Watcher{Dir: t.TempDir(), Paths: []string{filepath.Join(t.TempDir(), "gone", "db"), c.path}, OnBatch: func(b Batch) { got = append(got, b) }}
	w.Poll()
	if status, _ := w.State(); status != agentproto.NoticesOff {
		t.Fatalf("off, it says %q", status)
	}
	w.Set(true)
	w.Poll()
	status, apps := w.State()
	if status != agentproto.NoticesOK || len(got) != 0 || len(apps) != 1 || apps[0].Name != "Messages" || apps[0].Count != 0 {
		t.Fatalf("the first look: %q, %d batches, %+v", status, len(got), apps)
	}
	c.show("com.apple.MobileSMS", "Mum", "Call me 📞")
	c.show("com.tinyspeck.slackmacgap", "#design", "Ana: new icons")
	c.show("com.apple.MobileSMS", "Mum", "Now please")
	c.show("app.kong", "Assistant", "Hello")
	c.show("com.apple.wifi.menu", "Wi-Fi", "Joined")
	w.Poll()
	if len(got) != 2 || len(got[0].Items) != 2 || got[0].Items[0].Body != "Call me 📞" || got[1].App != "Slack" {
		t.Fatalf("got %+v", got)
	}
	if subject, text, thread := got[0].Words(); subject != "2 notifications" || text != "- Mum: Call me 📞\n- Mum: Now please" || thread != "com.apple.mobilesms:mum" {
		t.Fatalf("words %q, %q, %q", subject, text, thread)
	}
	if subject, text, _ := got[1].Words(); subject != "#design" || text != "Ana: new icons" {
		t.Fatalf("words %q, %q", subject, text)
	}
	if _, apps = w.State(); apps[0].ID != "com.apple.mobilesms" || apps[0].Count != 2 || apps[0].Chats[0] != (agentproto.NoticeChat{Name: "Mum", Count: 2}) {
		t.Fatalf("apps %+v", apps)
	}
	got = nil
	w.Poll()
	w.Set(false)
	w.Poll()
	c.show("com.apple.MobileSMS", "Mum", "While it was off")
	w.Set(true)
	w.Poll()
	if len(got) != 0 {
		t.Fatalf("not news: %+v", got)
	}
	w.Paths = []string{filepath.Join(t.TempDir(), "db")}
	w.Poll()
	if status, _ := w.State(); status != agentproto.NoticesUnsupported {
		t.Fatalf("without a database it says %q", status)
	}
}

func TestFilterLeavesOut(t *testing.T) {
	b := Batch{BundleID: "com.tinyspeck.slackmacgap", App: "Slack", Items: []Notice{
		{BundleID: "com.tinyspeck.slackmacgap", Title: "#design", Body: "Ana: icons"},
		{BundleID: "com.tinyspeck.slackmacgap", Title: "#random", Body: "Bob: cats"},
	}}
	for name, tc := range map[string]struct {
		f    Filter
		want string
	}{
		"nothing": {Filter{}, "#design #random"},
		"app":     {Filter{MutedApps: []string{"COM.tinyspeck.slackmacgap"}}, ""},
		"chat":    {Filter{MutedChats: []string{ChatKey("com.tinyspeck.slackmacgap", "#Random")}}, "#design"},
		"person":  {Filter{IgnoreFrom: []string{" ana "}}, "#random"},
		"only":    {Filter{OnlyFrom: []string{"", "bob"}}, "#random"},
		"blank":   {Filter{OnlyFrom: []string{" "}, IgnoreFrom: []string{""}}, "#design #random"},
	} {
		var titles []string
		for _, n := range tc.f.Keep(b).Items {
			titles = append(titles, n.Title)
		}
		if got := strings.Join(titles, " "); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if len(b.Items) != 2 {
		t.Error("the filter changed what it was given")
	}
}

func TestDamagedPlistIsRefused(t *testing.T) {
	whole := plistOf(map[string]any{"a": "text", "b": map[string]any{"c": 1.5}})
	if v, err := parsePlist(whole); err != nil || v.(map[string]any)["a"] != "text" {
		t.Fatalf("whole: %v, %v", v, err)
	}
	for i := range whole {
		for _, b := range []byte{0, 0xff, whole[i] ^ 0x10} {
			broken := slices.Clone(whole)
			broken[i] = b
			_, _ = parsePlist(broken) // must end, and not panic
		}
		_, _ = parsePlist(whole[:i])
	}
}
