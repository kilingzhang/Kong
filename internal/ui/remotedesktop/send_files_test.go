package remotedesktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/remoteview"
)

func TestFilesGoIntoTheWindowTheyAreDroppedOn(t *testing.T) {
	m := newPhoneScene(t, 390, 844, true).h.Msg()
	const computer = "Mac Studio"
	for name, c := range map[string]struct {
		drop any
		want string
	}{
		"taken":              {kongproto.RemoteHostFileDrop{App: "Mail", Taken: true}, m.RemoteDesktopFilesDropped(1, "Mail")},
		"turned down":        {kongproto.RemoteHostFileDrop{App: "Clock"}, m.RemoteDesktopFilesNotTaken("Clock", computer)},
		"the bare desktop":   {kongproto.RemoteHostFileDrop{}, m.RemoteDesktopFilesOnDesktop(1, computer)},
		"an older computer":  {nil, m.RemoteDesktopFilesOnDesktop(1, computer)},
		"nothing was loaded": {nil, m.RemoteDesktopFilesFailed()},
	} {
		t.Run(name, func(t *testing.T) {
			s := newPhoneScene(t, 390, 844, true)
			s.answer("remotehost.file.save_desktop", map[string]string{"path": "/Users/me/Desktop/IMG.jpg"})
			if c.drop != nil {
				s.answer("remotehost.file.drop", c.drop)
			}
			var paths []string
			copies := filepath.Join(t.TempDir(), rdDroppedCopies+"1")
			if name != "nothing was loaded" {
				paths = []string{filepath.Join(copies, "0", "IMG.jpg")}
				if err := os.MkdirAll(filepath.Dir(paths[0]), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(paths[0], []byte("jpeg"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			text, _ := json.Marshal(paths)
			s.r.handleRemoteDesktopStateAction(s.st, s.st.gen, remoteview.InputAction{Kind: "drop_files", X: 0.25, Y: 0.75, Text: string(text)})
			s.until(c.want, func() bool { return slices.Contains(s.tt.Texts(), c.want) })
			if paths == nil {
				return
			}
			var in kongproto.RemoteHostFileDropInput
			if err := json.Unmarshal([]byte(s.told("remotehost.file.drop")), &in); err != nil {
				t.Fatal(err)
			}
			if in.X != 0.25 || in.Y != 0.75 || in.LeaseID != "l" || !slices.Equal(in.Paths, []string{"/Users/me/Desktop/IMG.jpg"}) {
				t.Fatalf("dropped with %+v", in)
			}
			if _, err := os.Stat(copies); !os.IsNotExist(err) {
				t.Fatal("the phone keeps its copy of the file")
			}
		})
	}
}

func TestSendingPhotosFromMore(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	s.answer("remotehost.file.save_desktop", map[string]string{"path": "/Users/me/Desktop/IMG.jpg"})
	m := s.h.Msg()
	for i := range 2 {
		photo := filepath.Join(t.TempDir(), "IMG.jpg")
		if err := os.WriteFile(photo, []byte{byte(i)}, 0o600); err != nil {
			t.Fatal(err)
		}
		s.h.photos = append(s.h.photos, photo)
	}
	s.click(m.RemoteDesktopPhoneMore())
	s.click(m.RemoteDesktopPhoneSend() + ", " + m.RemoteDesktopPhoneSendPhotos())
	want := m.RemoteDesktopFilesOnDesktop(2, "Mac Studio")
	s.until(want, func() bool { return slices.Contains(s.tt.Texts(), want) })
	if s.st.phone.panel != rdPhoneNoPanel {
		t.Fatal("the menu stays open")
	}
	if s.asked("remotehost.file.drop") > 0 {
		t.Fatal("the photos were dropped somewhere")
	}
}
