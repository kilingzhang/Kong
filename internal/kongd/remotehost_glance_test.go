//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"iter"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// glanceFakeBackend is a computer that answers what a phone asks besides the
// live picture.
type glanceFakeBackend struct {
	*privacyFakeBackend
	unused    time.Duration
	unusedErr error
	field     kongproto.RemoteHostTextField
	asked     []kongproto.RemoteHostCaptureOptions
	refused   error
}

func (f *glanceFakeBackend) Capture(ctx context.Context, id string, opts kongproto.RemoteHostCaptureOptions, limits kongproto.RemoteHostStreamLimits) iter.Seq2[kongproto.RemoteHostFrame, error] {
	if opts.Mode != kongproto.RemoteHostCaptureSnapshot {
		return f.fakeRemoteHostBackend.Capture(ctx, id, opts, limits)
	}
	f.asked = append(f.asked, opts)
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		if f.refused != nil {
			yield(kongproto.RemoteHostFrame{}, f.refused)
			return
		}
		yield(kongproto.RemoteHostFrame{Data: []byte("jpeg"), Codec: kongproto.RemoteHostCodecJPEG}, nil)
	}
}

func (f *glanceFakeBackend) UnusedFor(context.Context) (time.Duration, error) {
	return f.unused, f.unusedErr
}

func (f *glanceFakeBackend) TextField(context.Context, uint32) (kongproto.RemoteHostTextField, error) {
	return f.field, nil
}

func newGlanceTestManager(t *testing.T, change func(kongproto.RemoteHostBackend) kongproto.RemoteHostBackend) (*RemoteHostManager, *remoteHostTestEnv, *glanceFakeBackend) {
	t.Helper()
	withFakePrivacyGuardProvider(t, &fakePrivacyGuardHandle{}, nil)
	env := &remoteHostTestEnv{
		backend: &fakeRemoteHostBackend{
			displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
		},
		indicator: &fakeIndicator{},
		clock:     newFakeClock(),
	}
	fake := &glanceFakeBackend{privacyFakeBackend: &privacyFakeBackend{fakeRemoteHostBackend: env.backend, mode: kongproto.RemoteHostPrivacyOff}}
	var backend kongproto.RemoteHostBackend = fake
	if change != nil {
		backend = change(backend)
	}
	mgr, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir: t.TempDir(), ServerDir: t.TempDir(), ServerUI: true,
		Env: kongproto.RemoteHostEnvironment{
			Clock: env.clock.Now, Indicator: env.indicator, Confirmer: fakeConfirmer{allow: true},
			ScreenLocked: func() bool { return env.locked.Load() },
			Backend:      backend, Permissions: fakePermissionChecker{granted: true},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)
	return mgr, env, fake
}

func TestScreenNobodySitsAtIsCovered(t *testing.T) {
	const curtain, off = kongproto.RemoteHostPrivacyCurtain, kongproto.RemoteHostPrivacyOff
	for name, c := range map[string]struct {
		unused  time.Duration
		locked  bool
		viewers bool
		want    kongproto.RemoteHostPrivacyMode
	}{
		"nobody there":              {unused: time.Hour, viewers: true, want: curtain},
		"somebody works on it":      {unused: 20 * time.Second, viewers: true, want: off},
		"it was used a while ago":   {unused: 4*time.Minute + 50*time.Second, viewers: true, want: off},
		"locked, so nothing to see": {unused: time.Hour, locked: true, viewers: true, want: off},
		"nobody watches from afar":  {unused: time.Hour, want: off},
	} {
		t.Run(name, func(t *testing.T) {
			mgr, env, fake := newGlanceTestManager(t, nil)
			phone := env.desktop(mgr, "phone")
			if c.viewers {
				attachTestPrivacyViewer(t, mgr, phone)
			}
			env.locked.Store(c.locked)
			fake.unused = c.unused
			st, err := mgr.CoverIfUnused(t.Context(), phone)
			if err != nil || st.Mode != c.want {
				t.Fatalf("mode %q, %v; want %q", st.Mode, err, c.want)
			}
			if c.want == curtain && !st.GuardActive {
				t.Fatal("the cover came without the guard that takes it away after a crash")
			}
		})
	}
}

func TestCoverStaysAsTheUserSetIt(t *testing.T) {
	mgr, env, fake := newGlanceTestManager(t, nil)
	phone := env.desktop(mgr, "phone")
	attachTestPrivacyViewer(t, mgr, phone)
	if _, err := mgr.SetPrivacyMode(t.Context(), phone, kongproto.RemoteHostPrivacyScreenOff, nil); err != nil {
		t.Fatal(err)
	}
	fake.unused = time.Hour
	if st, err := mgr.CoverIfUnused(t.Context(), phone); err != nil || st.Mode != kongproto.RemoteHostPrivacyScreenOff {
		t.Fatalf("mode %q, %v; want the one that was on", st.Mode, err)
	}
}

// plainBackend is a computer that answers nothing but the basics.
type plainBackend struct{ kongproto.RemoteHostBackend }

func TestOlderComputersSayTheyCannot(t *testing.T) {
	mgr, env, _ := newGlanceTestManager(t, func(b kongproto.RemoteHostBackend) kongproto.RemoteHostBackend { return plainBackend{b} })
	phone := env.desktop(mgr, "phone")
	_, coverErr := mgr.CoverIfUnused(t.Context(), phone)
	_, fieldErr := mgr.TextField(t.Context(), phone, 1)
	for what, err := range map[string]error{"the cover": coverErr, "the text field": fieldErr} {
		if e, ok := kongproto.AsAPIError(err); !ok || e.Code != kongproto.ErrCodeRemoteHostUnsupported {
			t.Errorf("%s: %v, want %s", what, err, kongproto.ErrCodeRemoteHostUnsupported)
		}
	}
}

func TestPreviewIsASmallPicture(t *testing.T) {
	mgr, env, fake := newGlanceTestManager(t, nil)
	phone := env.desktop(mgr, "phone")
	for _, c := range []struct {
		in     kongproto.RemoteHostPreviewInput
		target kongproto.RemoteHostTarget
		width  int
	}{
		{kongproto.RemoteHostPreviewInput{WindowID: 9}, kongproto.RemoteHostTarget{Kind: "window", WindowID: 9}, 360},
		{kongproto.RemoteHostPreviewInput{DisplayID: 1, Width: 4000}, kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}, 1024},
	} {
		fake.asked = nil
		out, err := mgr.Preview(t.Context(), phone, c.in)
		if err != nil || string(out.JPEG) != "jpeg" {
			t.Fatalf("%+v: %q, %v", c.in, out.JPEG, err)
		}
		if len(fake.asked) != 1 || fake.asked[0].Target != c.target || fake.asked[0].MaxWidth != c.width || fake.asked[0].Codec != kongproto.RemoteHostCodecJPEG {
			t.Fatalf("%+v asked for %+v", c.in, fake.asked)
		}
	}
	fake.refused = errors.New("the window is gone")
	if _, err := mgr.Preview(t.Context(), phone, kongproto.RemoteHostPreviewInput{WindowID: 9}); err == nil {
		t.Fatal("a window that is gone has a picture")
	}
}

func TestTextFieldIsAskedOnlyByTheUsersDevices(t *testing.T) {
	mgr, env, fake := newGlanceTestManager(t, nil)
	fake.field = kongproto.RemoteHostTextField{Editable: true, HasSpot: true, X: 0.2, Y: 0.4}
	if got, err := mgr.TextField(t.Context(), env.desktop(mgr, "phone"), 1); err != nil || got != fake.field {
		t.Fatalf("got %+v, %v", got, err)
	}
	stranger := remoteHostSubject{kind: remoteHostSubjectUnverified, key: "unverified"}
	if _, err := mgr.TextField(t.Context(), stranger, 1); err == nil {
		t.Fatal("a stranger learned where the user types")
	}
	if _, err := mgr.Preview(t.Context(), stranger, kongproto.RemoteHostPreviewInput{WindowID: 9}); err == nil {
		t.Fatal("a stranger got a picture of a window")
	}
	if _, err := mgr.CoverIfUnused(t.Context(), stranger); err == nil {
		t.Fatal("a stranger covered the screen")
	}
}
