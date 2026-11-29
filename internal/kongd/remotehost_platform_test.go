package kongd

import (
	"context"
	"errors"
	"runtime"
	"testing"

	"kong/internal/kongproto"
)

type failingInfoBackend struct {
	*fakeRemoteHostBackend
}

func (b failingInfoBackend) Info(context.Context) (kongproto.RemoteHostInfo, error) {
	return kongproto.RemoteHostInfo{}, errors.New("unavailable")
}

func TestRemoteHostStatusDefaultsPlatformToRuntimeGOOS(t *testing.T) {
	clock := newFakeClock()
	m, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		Env: kongproto.RemoteHostEnvironment{
			Clock:        clock.Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Backend:      failingInfoBackend{fakeRemoteHostBackend: &fakeRemoteHostBackend{}},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	st := m.Status(remoteHostSubject{})
	if st.Platform != runtime.GOOS {
		t.Fatalf("Platform = %q, want %q", st.Platform, runtime.GOOS)
	}
}

func TestRemoteHostWindowsPlatformTrusted(t *testing.T) {
	clock := newFakeClock()
	be := unsignedRemoteHostBackend{
		fakeRemoteHostBackend: &fakeRemoteHostBackend{
			displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 2560, Height: 1440, Scale: 1.5, IsMain: true}},
		},
		info: kongproto.RemoteHostInfo{
			Platform:        "windows",
			BundleID:        kongproto.ServerBundleID,
			BundlePath:      `C:\Program Files\Kong\Kong.exe`,
			TeamID:          "windows-user",
			CDHash:          "deadbeef",
			ProcessID:       4242,
			HardenedTrusted: true,
		},
	}
	m, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		ServerUI:  true,
		Env: kongproto.RemoteHostEnvironment{
			Clock:        clock.Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Indicator:    &fakeIndicator{},
			Confirmer:    fakeConfirmer{allow: true},
			Backend:      be,
			Permissions:  fakePermissionChecker{granted: true},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup:    func(string) (kongproto.PairedClientSummary, bool) { return kongproto.PairedClientSummary{}, false },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	st := m.Status(remoteHostSubject{})
	if !st.Available || st.Platform != "windows" {
		t.Fatalf("expected available windows host status, got %+v", st)
	}
}
