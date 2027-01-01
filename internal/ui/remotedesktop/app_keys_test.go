package remotedesktop

import (
	"github.com/egoist/mygo/ui"
	"reflect"
	"slices"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/locales"
)

// The keys over the bar are those of the app on the screen, and press what that
// app understands on that computer.
func TestKeysMatchTheApp(t *testing.T) {
	tx := locales.In("en")
	for _, tc := range []struct {
		platform, app string
		first         string
		press         string
		key           string
		mods          []string
	}{
		{"darwin", "com.apple.safari", "Back", "Reload", "r", []string{"cmd"}},
		{"windows", "chrome.exe", "Back", "Back", "arrowleft", []string{"alt"}},
		{"linux", "google-chrome.google-chrome", "Back", "Close Tab", "w", []string{"ctrl"}},
		{"darwin", "com.apple.terminal", "Stop", "Stop", "c", []string{"ctrl"}},
		{"windows", "windowsterminal.exe", "Stop", "Paste", "v", []string{"ctrl", "shift"}},
		{"darwin", "com.apple.dt.xcode", "Run", "Run", "r", []string{"cmd"}},
		{"darwin", "com.microsoft.vscode", "Save", "Open File", "p", []string{"cmd"}},
		{"darwin", "com.somebody.app", "Undo", "Save", "s", []string{"cmd"}},
		{"darwin", rdComputerKeysFor, "Search", "All Windows", "arrowup", []string{"ctrl"}},
		{"windows", rdComputerKeysFor, "Start Menu", "All Windows", "tab", []string{"cmd"}},
	} {
		r, _ := newTestController(t)
		st := r.remoteDesktopState()
		st.status.Platform = tc.platform
		keys, _ := r.remoteKeys(tc.app)
		row := rdAppKeyRow(tx, keys, r.remoteIsMac(st))
		i := slices.IndexFunc(row, func(k rdAppKeyItem) bool { return k.name == tc.press })
		if len(row) == 0 || row[0].name != tc.first || i < 0 || row[i].combo.key != tc.key || !slices.Equal(row[i].combo.mods, tc.mods) {
			t.Errorf("%s on %s: row %+v, want %q first and %q as %v+%s", tc.app, tc.platform, row, tc.first, tc.press, tc.mods, tc.key)
		}
	}
	for id, k := range rdBuiltInKeys {
		if k.name(tx) == "" || k.mac.key == "" && k.pc.key == "" {
			t.Errorf("%s has no name or no key", id)
		}
	}
	for _, set := range append(rdKeySets, struct{ apps, keys []string }{keys: rdOtherAppKeys}, struct{ apps, keys []string }{keys: rdComputerKeys}) {
		for _, id := range set.keys {
			if _, ok := rdBuiltInKeys[id]; !ok {
				t.Errorf("%v lists %q, which is no key", set.apps, id)
			}
		}
	}
}

func TestShortcutsReadAsOnTheComputer(t *testing.T) {
	tx := locales.In("en")
	combo := rdPress("d", "cmd", "shift")
	if mac, pc := rdComboText(tx, combo, true), rdComboText(tx, combo, false); mac != "⇧⌘D" || pc != "Shift+Win+D" {
		t.Fatalf("written as %q and %q", mac, pc)
	}
	if got := rdComboText(tx, rdPress("space"), true); got != "Space" {
		t.Fatalf("written as %q", got)
	}
}

// types fails unless the next thing the computer gets is want.
func (s *phoneScene) types(want string) {
	s.t.Helper()
	if got := s.typed(); got != want {
		s.t.Fatalf("the computer got %s, want %s", got, want)
	}
}

func TestPhoneRowOfAppKeys(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	tx := locales.In("en")
	s.click("Stop")
	s.types("<ctrl+c>")

	// The list of all apps has no keys, and does not change the app's shape.
	shape := [2]float32{s.st.appStage.appStageW, s.st.appStage.appStageH}
	s.click(tx.RemoteDesktopAppTabAll())
	s.draw()
	if s.tt.HasText("Stop") {
		t.Fatalf("the list of all apps shows an app's keys: %v", s.tt.Texts())
	}
	if now := [2]float32{s.st.appStage.appStageW, s.st.appStage.appStageH}; now != shape {
		t.Fatalf("the app's shape went from %v to %v", shape, now)
	}

	// Another app, other keys.
	s.st.appLib.appModeHome = false
	s.st.appLib.activeAppWindow = &s.st.windows[4]
	s.draw()
	if !s.tt.HasText("Reload") || s.tt.HasText("Stop") {
		t.Fatalf("Safari does not show a browser's keys: %v", s.tt.Texts())
	}

	// With the phone's keyboard up they are over it.
	s.click(tx.RemoteDesktopPhoneType())
	s.tt.SetInsets(59, 0, 336, 0)
	s.draw()
	paste := s.at("esc")
	s.tt.Scroll(ui.Point{X: paste.X + paste.W/2, Y: paste.Y + paste.H/2}, 260, 0)
	s.draw()
	s.click("Reload")
	s.types("<cmd+r>")
	if !s.st.softKB.keyboardOpen {
		t.Fatal("a key put the keyboard away")
	}
}

func (s *phoneScene) holdKey(label string) {
	s.t.Helper()
	at, ok := s.tt.AccessNamed(label)
	if !ok {
		s.t.Fatalf("no %q: %v", label, s.tt.Texts())
	}
	x, y := at.Bounds.X+at.Bounds.W/2, at.Bounds.Y+at.Bounds.H/2
	s.tt.FingerDown(ui.Point{X: x, Y: y})
	s.tt.Advance(600 * time.Millisecond)
	s.draw()
	s.tt.FingerUp(ui.Point{X: x, Y: y})
	s.draw()
}

func (s *phoneScene) rowNames() []string {
	names := []string{}
	for _, k := range s.r.phoneAppKeyRow(s.st, locales.In("en")) {
		names = append(names, k.name)
	}
	return names
}

func TestPhoneRowIsTheUsersToChange(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	tx := locales.In("en")
	own := s.rowNames()

	s.holdKey("Clear")
	s.click(tx.RdKeyMoveFirst())
	if got := s.rowNames(); got[0] != "Clear" || len(got) != len(own) {
		t.Fatalf("row %v after moving Clear to the front of %v", got, own)
	}
	s.holdKey("Stop")
	s.click(tx.RdKeyRemove())
	if got := s.rowNames(); slices.Contains(got, "Stop") || len(got) != len(own)-1 {
		t.Fatalf("row %v after removing Stop", got)
	}

	// A key of the user's own comes first.
	s.click(tx.RdKeyAdd())
	s.draw()
	if !s.tt.HasText(tx.RdKeyAddNamed("Terminal")) {
		t.Fatalf("the form does not name the app: %v", s.tt.Texts())
	}
	s.click("⌘")
	s.click("⇧")
	s.st.phone.appKeys.form.text = "dK"
	s.st.phone.appKeys.form.take()
	s.st.phone.appKeys.form.name = " Split "
	s.draw()
	s.click(tx.RdKeyAddDone())
	want := kongproto.RemoteKey{Name: "Split", Key: "k", Mods: []string{"shift", "cmd"}}
	if got, _ := s.h.RemoteKeys("app.terminal"); len(got) == 0 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("kept %+v, want %+v first", got, want)
	}
	s.click("Split")
	s.types("<shift+cmd+k>") // and holding a key pressed none

	s.holdKey("Split")
	s.click(tx.RdKeyReset())
	if got := s.rowNames(); !slices.Equal(got, own) {
		t.Fatalf("row %v, want Kong's own %v again", got, own)
	}
}
