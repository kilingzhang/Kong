//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"kong/internal/kongproto"
)

type dropFakeBackend struct {
	*privacyFakeBackend
	paths     []string
	displayID uint32
	x, y      float64
}

func (f *dropFakeBackend) DropFiles(_ context.Context, paths []string, displayID uint32, x, y float64) (kongproto.RemoteHostFileDrop, error) {
	f.paths, f.displayID, f.x, f.y = paths, displayID, x, y
	return kongproto.RemoteHostFileDrop{App: "Notes", Taken: true}, nil
}

func TestFilesDropWhereTheFingerLetGo(t *testing.T) {
	var fake *dropFakeBackend
	mgr, env, _ := newGlanceTestManager(t, func(b kongproto.RemoteHostBackend) kongproto.RemoteHostBackend {
		fake = &dropFakeBackend{privacyFakeBackend: b.(*glanceFakeBackend).privacyFakeBackend}
		return fake
	})
	phone := env.desktop(mgr, "phone")
	session := attachTestPrivacyViewer(t, mgr, phone)
	in := kongproto.RemoteHostFileDropInput{SessionID: session, Paths: []string{"/Users/me/Desktop/a.jpg"}, X: 0.25, Y: 1.5}
	if _, err := mgr.DropFiles(t.Context(), phone, in); err == nil {
		t.Fatal("files were dropped without the control of the screen")
	}
	lease, _, err := mgr.ControlAcquire(t.Context(), phone, session)
	if err != nil {
		t.Fatal(err)
	}
	in.LeaseID = lease
	got, err := mgr.DropFiles(t.Context(), phone, in)
	if err != nil || got != (kongproto.RemoteHostFileDrop{App: "Notes", Taken: true}) {
		t.Fatalf("drop = %+v, %v", got, err)
	}
	if !slices.Equal(fake.paths, in.Paths) || fake.displayID != 1 || fake.x != 0.25 || fake.y != 1 {
		t.Fatalf("dropped %v on display %d at %v, %v", fake.paths, fake.displayID, fake.x, fake.y)
	}

	fake.paths = nil
	env.locked.Store(true)
	if got, err := mgr.DropFiles(t.Context(), phone, in); err == nil && got.Taken || fake.paths != nil {
		t.Fatalf("a locked screen took files: %+v, %v", got, err)
	}
}

func TestADeviceSendsFilesWithoutOpeningTheScreen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the desktop is a known folder there")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := &Server{}
	s.cfg.StateDir = t.TempDir()
	upload := func(text string) string {
		p := filepath.Join(s.uploadsDir(), "2026-12-31", "up")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	save := func(p kongproto.Principal, path, name string) (string, *kongproto.APIError) {
		payload, _ := json.Marshal(map[string]string{"upload_path": path, "filename": name})
		out, err := s.remoteHostFileSaveDesktop(t.Context(), p, payload)
		if err != nil {
			return "", err
		}
		return out.(map[string]any)["path"].(string), nil
	}
	phone := deviceTestPrincipal("phone")
	for i, want := range []string{"IMG.jpg", "IMG-1.jpg", "IMG-2.jpg"} {
		text := string(rune('a' + i))
		got, err := save(phone, upload(text), "IMG.jpg")
		if err != nil || got != filepath.Join(home, "Desktop", want) {
			t.Fatalf("file %d is at %q, %v; want %q", i, got, err, want)
		}
		if data, _ := os.ReadFile(got); string(data) != text {
			t.Fatalf("%s holds %q, want %q", want, data, text)
		}
	}

	if _, err := save(kongproto.Principal{Admission: kongproto.AdmissionAnonymous}, upload("x"), "x"); err == nil {
		t.Fatal("a stranger put a file on the desktop")
	}
	secret := filepath.Join(home, "secret")
	if err := os.WriteFile(secret, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := save(phone, filepath.Join(s.uploadsDir(), "..", filepath.Base(home), "secret"), "x"); err == nil {
		t.Fatal("a path outside the uploads was moved")
	}
}
