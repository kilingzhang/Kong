package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const kongProcPath = "/Applications/Kong.app/Contents/MacOS/Kong"

type crashFiles struct {
	t    *testing.T
	opts DetectCrashOpts
}

func newCrashFiles(t *testing.T) *crashFiles {
	return &crashFiles{t: t, opts: DetectCrashOpts{
		StateDir: t.TempDir(), MyGoLogDir: t.TempDir(), CrashDir: t.TempDir(),
		CurrentAppVersion: "0.2.70", Now: time.Now(),
	}}
}

func (f *crashFiles) write(path, text string, age time.Duration) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
	at := f.opts.Now.Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		f.t.Fatal(err)
	}
}

func (f *crashFiles) mygoLog(text string, age time.Duration) {
	f.t.Helper()
	f.write(filepath.Join(f.opts.MyGoLogDir, "crash.log"), text, age)
}

func (f *crashFiles) macOSReport(version string, age time.Duration) {
	f.t.Helper()
	report := makeSyntheticIPSReport(version, kongAppBundleID, "SIGABRT", kongProcPath, "")
	f.write(filepath.Join(f.opts.CrashDir, "Kong-2026-12-23-010739.ips"), string(report), age)
}

func TestCrashInMyGoLogIsFound(t *testing.T) {
	f := newCrashFiles(t)
	f.mygoLog("panic: the older crash\n\ngoroutine 1 [running]:\nmain.old()\n"+
		"panic: ui: Handle bound to two controls in one build\n\ngoroutine 17 [running, locked to thread]:\n"+
		strings.Repeat("kong/internal/ui/chat.draw()\n", 3000), time.Hour)
	found := detectPendingCrashReport(f.opts)
	if found == nil || found.Source != "crash.log" {
		t.Fatalf("the crash in MyGo's log was not found: %+v", found)
	}
	if !strings.HasPrefix(found.Trace, "panic: ui: Handle bound") {
		t.Fatalf("the trace does not start with the newest crash: %.80q", found.Trace)
	}
	if len(found.Trace) > maxFeedbackCrashTraceBytes {
		t.Fatalf("the trace is %d bytes", len(found.Trace))
	}
}

func TestOneCrashInTwoRecordsIsReportedOnce(t *testing.T) {
	f := newCrashFiles(t)
	f.mygoLog("panic: boom\n", time.Hour)
	first := detectPendingCrashReport(f.opts)
	f.macOSReport("0.2.70", time.Hour-5*time.Second)
	second := detectPendingCrashReport(f.opts)
	if first == nil || second == nil || first.Key != second.Key {
		t.Fatalf("the macOS report made it another crash: %+v, then %+v", first, second)
	}
	for _, r := range findCrashRecords(f.opts) {
		opts := f.opts
		opts.LastReportedKey = r.key
		if again := detectPendingCrashReport(opts); again != nil {
			t.Fatalf("after %s was reported, the crash came back as %s", r.source, again.Source)
		}
	}
	f.mygoLog("panic: boom\npanic: another\n", time.Minute)
	f.opts.LastReportedKey = first.Key
	if next := detectPendingCrashReport(f.opts); next == nil || !strings.HasPrefix(next.Trace, "panic: another") {
		t.Fatalf("the next crash was not found: %+v", next)
	}
}

func TestCrashOfAnOlderVersionIsNotReported(t *testing.T) {
	f := newCrashFiles(t)
	f.mygoLog("panic: boom\n", time.Hour)
	f.macOSReport("0.2.69", time.Hour-5*time.Second)
	if found := detectPendingCrashReport(f.opts); found != nil {
		t.Fatalf("a crash the update left behind was reported: %+v", found)
	}
}

// macOS writes its report after the next launch has looked.
func TestCrashWatchNoticesALateReport(t *testing.T) {
	f := newCrashFiles(t)
	watch := &crashWatch{opts: f.opts}
	if watch.changed(f.opts.Now) {
		t.Fatal("no records, but the watch saw a change")
	}
	f.macOSReport("0.2.70", time.Second)
	if !watch.changed(f.opts.Now) {
		t.Fatal("the late report went unnoticed")
	}
	if found := detectPendingCrashReport(f.opts); found == nil || !strings.HasSuffix(found.Source, ".ips") {
		t.Fatalf("the late report was not read: %+v", found)
	}
	if watch.changed(f.opts.Now.Add(crashCheckInterval)) {
		t.Fatal("the watch saw the same report as new")
	}
}

func TestPendingCrashIsAnnouncedOnce(t *testing.T) {
	ctl := New(newFakeHost())
	crash := &PendingCrashReport{Key: "crash.log|1|1", Trace: "panic: boom"}
	ctl.showPendingCrash(crash)
	capture := &ctl.Feedback.Capture
	if capture.PendingCrash != crash || !capture.CrashBannerVisible {
		t.Fatal("the crash was not announced")
	}
	capture.CrashBannerVisible = false
	ctl.showPendingCrash(&PendingCrashReport{Key: crash.Key})
	if capture.CrashBannerVisible {
		t.Fatal("the crash on show was announced again")
	}
	ctl.dismissPendingCrashReport()
	ctl.showPendingCrash(&PendingCrashReport{Key: crash.Key})
	if capture.PendingCrash != nil {
		t.Fatal("a dismissed crash came back")
	}
}
