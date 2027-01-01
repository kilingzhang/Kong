//go:build windows

package remotehostsvc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"kong/internal/remotehost/reach"
)

// SetUpReach starts the helper's program with administrator rights, and lets it
// install itself. ShellExecute returns once the person has answered Windows'
// question, or at once where Windows asks none.
func (w *winHostAdapter) SetUpReach(context.Context) error {
	exe, err := reachProgram()
	if err != nil {
		return err
	}
	// The administrator who agrees may be another account, so the one that may
	// talk to the helper is named here.
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	verb, file, args, err := utf16s("runas", exe, "install "+user.User.Sid.String())
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, args, nil, windows.SW_HIDE)
}

func utf16s(a, b, c string) (pa, pb, pc *uint16, err error) {
	for _, s := range []struct {
		text string
		to   **uint16
	}{{a, &pa}, {b, &pb}, {c, &pc}} {
		if *s.to, err = windows.UTF16PtrFromString(s.text); err != nil {
			return nil, nil, nil, err
		}
	}
	return pa, pb, pc, nil
}

// reachProgram finds the helper's program, which ships beside the server.
func reachProgram() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(self)
	for _, at := range []string{dir, filepath.Join(dir, "lib"), filepath.Join(filepath.Dir(dir), "lib")} {
		exe := filepath.Join(at, reach.ExeName)
		if info, err := os.Stat(exe); err == nil && info.Mode().IsRegular() {
			return exe, nil
		}
	}
	return "", fmt.Errorf("%s is missing beside %s", reach.ExeName, self)
}
