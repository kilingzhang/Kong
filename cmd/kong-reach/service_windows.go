package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"kong/internal/remotehost/reach"
)

const (
	stopWait = 10 * time.Second
	// lookEvery is how often the service looks for the screen in use, and how
	// long it rests before it starts a worker that ended again.
	lookEvery = time.Second
	// pressAttention is what a worker asks of the service. Windows leaves the
	// numbers from 128 to every service.
	pressAttention svc.Cmd = 128
)

func install(user string) error {
	programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return err
	}
	dir := filepath.Join(programs, reach.FolderName)
	exe := filepath.Join(dir, reach.ExeName)
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := remove(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := copyFile(self, exe); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.CreateService(reach.ServiceName, exe, mgr.Config{
		StartType:   mgr.StartAutomatic,
		DisplayName: reach.DisplayName,
		Description: "Lets Kong press the windows of programs with administrator rights, the question for those rights, and the lock screen, when you or an agent you allowed use remote control.",
	}, "service", user)
	if err != nil {
		return err
	}
	defer s.Close()
	again := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: 5 * time.Second}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{again, again, again}, 24*60*60); err != nil {
		return err
	}
	return s.Start()
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// remove stops and deletes the service. It is no error when there is none.
func remove() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(reach.ServiceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	status, err := s.Control(svc.Stop)
	for end := time.Now().Add(stopWait); err == nil && status.State != svc.Stopped && time.Now().Before(end); {
		time.Sleep(100 * time.Millisecond)
		status, err = s.Query()
	}
	err = s.Delete()
	_ = s.Close()
	if err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return err
	}
	// Windows forgets the name a moment after the last handle is closed.
	for end := time.Now().Add(stopWait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		left, err := m.OpenService(reach.ServiceName)
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		}
		if err == nil {
			_ = left.Close()
		}
	}
	return fmt.Errorf("Windows still holds the old %s", reach.DisplayName)
}

func serve(user string) error {
	return svc.Run(reach.ServiceName, service{user})
}

type service struct{ user string }

// Execute keeps one worker at the screen in use. A service itself has none.
func (s service) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	status <- svc.Status{State: svc.Running, Accepts: accepts}
	var at worker
	defer at.stop()
	look := time.NewTicker(lookEvery)
	defer look.Stop()
	for {
		if session, ok := sessionInUse(); ok && (at.session != session || at.ended()) {
			at.stop()
			// Without a worker the next look tries again.
			at, _ = startWorker(s.user, session)
		}
		select {
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				return false, 0
			case pressAttention:
				_ = attention() // the next picture shows whether it came
			}
		case <-look.C:
		}
	}
}

// attentionTaken is how long Windows may take to look at its rule for the keys.
const attentionTaken = 500 * time.Millisecond

var procSendSAS = windows.NewLazySystemDLL("sas.dll").NewProc("SendSAS")

// attention presses Ctrl+Alt+Delete. Windows takes these keys from a service
// only while a rule allows it, so the rule is there for this moment alone.
func attention() error {
	if err := procSendSAS.Find(); err != nil {
		return err
	}
	rules, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer rules.Close()
	const rule, services = "SoftwareSASGeneration", 1
	before, _, err := rules.GetIntegerValue(rule)
	had := err == nil
	if before&services == 0 {
		if err := rules.SetDWordValue(rule, uint32(before)|services); err != nil {
			return err
		}
		defer func() {
			if had {
				_ = rules.SetDWordValue(rule, uint32(before))
			} else {
				_ = rules.DeleteValue(rule)
			}
		}()
	}
	_, _, _ = procSendSAS.Call(0)
	time.Sleep(attentionTaken)
	return nil
}

// sessionInUse is the one somebody works in: at the computer itself, or else
// from afar with Windows' own remote desktop.
func sessionInUse() (uint32, bool) {
	var first *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &first, &count); err != nil {
		return 0, false
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(first)))
	console := windows.WTSGetActiveConsoleSessionId()
	found, ok := uint32(0), false
	for _, s := range unsafe.Slice(first, count) {
		if s.State == windows.WTSActive && (!ok || s.SessionID == console) {
			found, ok = s.SessionID, true
		}
	}
	return found, ok
}

type worker struct {
	session uint32
	process windows.Handle
	job     windows.Handle
}

func (w *worker) ended() bool {
	if w.process == 0 {
		return true
	}
	event, err := windows.WaitForSingleObject(w.process, 0)
	return err != nil || event == windows.WAIT_OBJECT_0
}

func (w *worker) stop() {
	if w.job != 0 {
		_ = windows.CloseHandle(w.job) // ends the worker with it
	}
	if w.process != 0 {
		_, _ = windows.WaitForSingleObject(w.process, 2000)
		_ = windows.CloseHandle(w.process)
	}
	*w = worker{}
}

// startWorker starts this program with the rights of the service, but at the
// screen of a session.
func startWorker(user string, session uint32) (worker, error) {
	var none worker
	exe, err := os.Executable()
	if err != nil {
		return none, err
	}
	var own, token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &own); err != nil {
		return none, err
	}
	defer own.Close()
	if err := windows.DuplicateTokenEx(own, windows.TOKEN_ALL_ACCESS, nil, windows.SecurityImpersonation, windows.TokenPrimary, &token); err != nil {
		return none, err
	}
	defer token.Close()
	if err := windows.SetTokenInformation(token, windows.TokenSessionId, (*byte)(unsafe.Pointer(&session)), uint32(unsafe.Sizeof(session))); err != nil {
		return none, err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return none, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
		return none, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "worker", user}))
	if err != nil {
		_ = windows.CloseHandle(job)
		return none, err
	}
	start := windows.StartupInfo{Desktop: windows.StringToUTF16Ptr(`winsta0\default`)}
	start.Cb = uint32(unsafe.Sizeof(start))
	var info windows.ProcessInformation
	const flags = windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.CREATE_UNICODE_ENVIRONMENT
	if err := windows.CreateProcessAsUser(token, nil, line, nil, nil, false, flags, nil, nil, &start, &info); err != nil {
		_ = windows.CloseHandle(job)
		return none, err
	}
	defer windows.CloseHandle(info.Thread)
	w := worker{session: session, process: info.Process, job: job}
	if err := windows.AssignProcessToJobObject(job, info.Process); err != nil {
		_ = windows.TerminateProcess(info.Process, 1)
		w.stop()
		return none, err
	}
	if _, err := windows.ResumeThread(info.Thread); err != nil {
		w.stop()
		return none, err
	}
	return w, nil
}
