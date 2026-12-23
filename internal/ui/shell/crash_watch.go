package shell

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

const (
	// crashCheckInterval is how often a running app looks for a new crash. macOS
	// writes its report seconds after a crash, when the next launch has often
	// looked already, and a remote computer's own app can crash while this one
	// runs.
	crashCheckInterval = time.Minute
	// sameCrashWindow is how far apart the Go text and the macOS report of one
	// crash are written at most.
	sameCrashWindow = time.Minute
	// maxGoCrashLogBytes covers MyGo's crash log, which starts over past 1 MiB,
	// with a crash on top.
	maxGoCrashLogBytes = 2 << 20
)

// crashRecord is a file that tells of a crash: what Go wrote as it ended the
// app, or the .ips report of macOS.
type crashRecord struct {
	path   string
	source string
	key    string
	size   int64
	mtime  time.Time
	ips    bool
}

// sameCrash reports whether a Go text and a macOS report tell of one crash.
func (r crashRecord) sameCrash(o crashRecord) bool {
	return r.ips != o.ips && r.mtime.Sub(o.mtime).Abs() < sameCrashWindow
}

// findCrashRecords lists the crash records of the last days, newest first:
// Kong's own log of the previous run, MyGo's log, which gets what fails before
// Kong's is in place and the crashes of screen apps, and the macOS reports.
func findCrashRecords(opts DetectCrashOpts) []crashRecord {
	cutoff := opts.Now.Add(-maxDiagCrashAge)
	var records []crashRecord
	add := func(path string, info os.FileInfo, ips bool) {
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.ModTime().Before(cutoff) {
			return
		}
		name := filepath.Base(path)
		records = append(records, crashRecord{
			path: path, source: name, ips: ips, size: info.Size(), mtime: info.ModTime(),
			key: fmt.Sprintf("%s|%d|%d", name, info.Size(), info.ModTime().Unix()),
		})
	}
	var goLogs []string
	if dir := strings.TrimSpace(opts.StateDir); dir != "" {
		goLogs = append(goLogs, filepath.Join(dir, "diagnostics", "go-crash.log.1"))
	}
	if dir := strings.TrimSpace(opts.MyGoLogDir); dir != "" {
		goLogs = append(goLogs, filepath.Join(dir, "crash.log"))
	}
	for _, path := range goLogs {
		if info, err := os.Lstat(path); err == nil {
			add(path, info, false)
		}
	}
	if dir := strings.TrimSpace(opts.CrashDir); dir != "" {
		entries, _ := os.ReadDir(dir)
		for _, ent := range entries {
			if ent.IsDir() || !isKongCrashFileName(ent.Name()) {
				continue
			}
			if info, err := ent.Info(); err == nil {
				add(filepath.Join(dir, ent.Name()), info, strings.HasSuffix(strings.ToLower(ent.Name()), ".ips"))
			}
		}
	}
	slices.SortStableFunc(records, func(a, b crashRecord) int { return b.mtime.Compare(a.mtime) })
	return records
}

// crashHeadline starts what Go writes of a crash.
var crashHeadline = regexp.MustCompile(`(?m)^(?:panic: |fatal error: |SIG(?:SEGV|BUS|ABRT|ILL|TRAP|FPE|SYS): )`)

// lastGoCrash returns the newest crash of a log that keeps several.
func lastGoCrash(log string) string {
	if all := crashHeadline.FindAllStringIndex(log, -1); len(all) > 0 {
		return log[all[len(all)-1][0]:]
	}
	return log
}

// crashWatch notices when the crash records change, so a check that finds
// nothing new only lists files.
type crashWatch struct {
	opts DetectCrashOpts
	seen string
}

func (w *crashWatch) changed(now time.Time) bool {
	w.opts.Now = now
	var keys strings.Builder
	for _, r := range findCrashRecords(w.opts) {
		keys.WriteString(r.key + "\n")
	}
	if keys.String() == w.seen {
		return false
	}
	w.seen = keys.String()
	return true
}

// StartCrashWatch tells the user of a crash they have not seen yet: one of the
// previous run, and whatever turns up while the app runs.
func (ctl *Controller) StartCrashWatch() {
	if ctl == nil || ctl.host.IsCanary() || ctl.Feedback.Capture.CrashWatchStarted {
		return
	}
	ctl.Feedback.Capture.CrashWatchStarted = true
	watch := &crashWatch{opts: ctl.detectCrashOpts()}
	if watch.opts.StateDir == "" {
		return
	}
	go func() {
		for {
			if watch.changed(time.Now()) {
				mygo.RunOnMain(ctl.checkForCrash)
			}
			time.Sleep(crashCheckInterval)
		}
	}()
}

func (ctl *Controller) detectCrashOpts() DetectCrashOpts {
	env := ctl.crashEnvContext()
	mygoLogs, _ := mygo.App.Path(mygo.PathLogs)
	return DetectCrashOpts{
		StateDir:          env.StateDir,
		MyGoLogDir:        mygoLogs,
		CrashDir:          env.CrashDir,
		Home:              env.Home,
		Projects:          env.Projects,
		LastReportedKey:   ctl.host.Prefs().Developer.LastReportedCrashKey,
		CurrentAppVersion: ctl.AppVersion(),
		Now:               time.Now(),
	}
}

// checkForCrash runs on the main thread, for the projects whose paths a trace
// must not show, and reads the records off it.
func (ctl *Controller) checkForCrash() {
	opts := ctl.detectCrashOpts()
	go func() {
		if found := detectPendingCrashReport(opts); found != nil {
			mygo.RunOnMain(func() { ctl.showPendingCrash(found) })
		}
	}()
}

func (ctl *Controller) showPendingCrash(found *PendingCrashReport) {
	capture := &ctl.Feedback.Capture
	shown := ctl.host.Prefs().Developer.LastReportedCrashKey
	if capture.PendingCrash != nil {
		shown = cmp.Or(capture.PendingCrash.Key, shown)
	}
	if ctl.host.AllowQuit() || shown == found.Key {
		return
	}
	capture.PendingCrash = found
	capture.CrashBannerVisible = true
	tx := ctl.host.Messages(nil)
	ctl.QueueToast("warning", tx.FeedbackCrashDetectedTitle(), tx.FeedbackCrashDetectedDetail())
	ctl.host.InvalidateAllWindows()
}
