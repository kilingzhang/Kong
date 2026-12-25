package mobile

import (
	"testing"
	"time"

	"kong/internal/mobilekeepalive"
)

func (f *fakeKeepAliveBackend) last() (cfg mobilekeepalive.Config) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.configs) > 0 {
		cfg = f.configs[len(f.configs)-1]
	}
	return cfg
}

func (c *Controller) stays() bool {
	c.KeepAlive.mu.Lock()
	defer c.KeepAlive.mu.Unlock()
	return c.KeepAlive.staying && !c.KeepAlive.asleep
}

func phoneThatLeft(t *testing.T, host *fakeMobileHost) (*Controller, *fakeKeepAliveBackend, time.Time) {
	t.Helper()
	host.stateDir = t.TempDir()
	ka := &fakeKeepAliveBackend{}
	ctrl := NewController(host)
	ctrl.KeepAlive.Backend = ka
	ctrl.StartKeepAliveRuntime()
	t.Cleanup(ctrl.StopKeepAliveRuntime)
	ctrl.OnPowerSuspend()
	return ctrl, ka, time.Now()
}

func awaitAsleep(t *testing.T, ka *fakeKeepAliveBackend) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ka.last().ActiveConnections != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the phone is still kept awake: %+v", ka.last())
		}
	}
}

func TestPhoneSleepsSoonAfterItIsPutAway(t *testing.T) {
	host := &fakeMobileHost{keepAliveEnabled: true, activeConnections: 1}
	ctrl, ka, left := phoneThatLeft(t, host)
	if !ctrl.stays() || ka.last().ActiveConnections != 1 {
		t.Fatalf("a glance at another app must cost no reconnect, got %+v", ka.last())
	}
	ctrl.reviewStay(left.Add(backgroundStay))
	awaitAsleep(t, ka)

	// The links that close must not wake it again.
	ctrl.SyncKeepAlive()
	if got := ka.last(); got.ActiveConnections != 0 {
		t.Fatalf("a sleeping phone was kept awake again: %+v", got)
	}

	ctrl.OnPowerResume()
	if ctrl.IsInBackground() || ka.last().ActiveConnections != 1 {
		t.Fatalf("back on screen the phone must be ready for the next time, got %+v", ka.last())
	}
}

// TestPhoneNeverSleepsOverATask covers a task of many hours, with the link to
// the computer lost for a while in the middle of it.
func TestPhoneNeverSleepsOverATask(t *testing.T) {
	host := &fakeMobileHost{keepAliveEnabled: true, activeConnections: 1, tasks: true}
	ctrl, ka, left := phoneThatLeft(t, host)
	for after := backgroundStay; after < 12*time.Hour; after += backgroundStay {
		host.activeConnections = int(after/time.Hour) % 2
		ctrl.SyncKeepAlive()
		ctrl.reviewStay(left.Add(after))
		if !ctrl.stays() || ka.last().ActiveConnections == 0 {
			t.Fatalf("the phone fell asleep over a task after %s", after)
		}
	}
	host.tasks = false
	ctrl.reviewStay(left.Add(12*time.Hour + backgroundStay))
	awaitAsleep(t, ka)
}

func TestTaskKeepsAPhoneAwakeThatJustLostItsComputer(t *testing.T) {
	host := &fakeMobileHost{keepAliveEnabled: true, tasks: true}
	if ctrl, ka, _ := phoneThatLeft(t, host); !ctrl.stays() || ka.last().ActiveConnections == 0 {
		t.Fatal("the phone fell asleep over a task")
	}
}

func TestPhoneWithoutStaySleepsAtOnce(t *testing.T) {
	for name, host := range map[string]*fakeMobileHost{
		"turned off":              {activeConnections: 1, tasks: true},
		"no computer and no task": {keepAliveEnabled: true},
	} {
		t.Run(name, func(t *testing.T) {
			if ctrl, _, _ := phoneThatLeft(t, host); ctrl.stays() {
				t.Fatal("the phone stayed awake")
			}
		})
	}
}

func TestBackBeforeTheStayEnds(t *testing.T) {
	host := &fakeMobileHost{keepAliveEnabled: true, activeConnections: 1}
	ctrl, ka, left := phoneThatLeft(t, host)
	ctrl.OnPowerResume()
	ctrl.reviewStay(left.Add(time.Hour)) // a check that was already on its way
	if ctrl.IsInBackground() || ka.last().ActiveConnections != 1 {
		t.Fatalf("a late check put a phone in use to sleep: %+v", ka.last())
	}
}
