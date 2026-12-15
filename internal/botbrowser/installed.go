//go:build !ios && !android

package botbrowser

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// installed is a browser of this computer that Kong can start for bots.
type installed struct {
	name string // as people know it
	dir  string // of its profile for bots, below Options.ProfileDir
	exe  string
}

type browserKind struct {
	name, dir, mac, windows string
	linux                   []string
}

// known are the browsers Kong can drive, the first one found first. Safari
// and Firefox do not speak their protocol.
var known = []browserKind{
	{"Google Chrome", "chrome", "Google Chrome", `Google\Chrome\Application\chrome.exe`, []string{"google-chrome-stable", "google-chrome"}},
	{"Microsoft Edge", "edge", "Microsoft Edge", `Microsoft\Edge\Application\msedge.exe`, []string{"microsoft-edge-stable", "microsoft-edge"}},
	{"Brave", "brave", "Brave Browser", `BraveSoftware\Brave-Browser\Application\brave.exe`, []string{"brave-browser-stable", "brave-browser"}},
	{"Vivaldi", "vivaldi", "Vivaldi", `Vivaldi\Application\vivaldi.exe`, []string{"vivaldi-stable", "vivaldi"}},
	{"Chromium", "chromium", "Chromium", `Chromium\Application\chrome.exe`, []string{"chromium", "chromium-browser"}},
}

// findInstalled returns the browser of this computer that bots can use.
func findInstalled() (installed, bool) {
	for _, k := range known {
		for _, exe := range k.places() {
			if info, err := os.Stat(exe); err == nil && info.Mode().IsRegular() {
				return installed{name: k.name, dir: k.dir, exe: exe}, true
			}
		}
	}
	return installed{}, false
}

// places lists where the browser may be.
func (k browserKind) places() (out []string) {
	switch runtime.GOOS {
	case "darwin":
		dirs := []string{"/Applications"}
		if home, err := os.UserHomeDir(); err == nil {
			dirs = append(dirs, filepath.Join(home, "Applications"))
		}
		for _, dir := range dirs {
			out = append(out, filepath.Join(dir, k.mac+".app", "Contents", "MacOS", k.mac))
		}
	case "windows":
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if dir := os.Getenv(env); dir != "" {
				out = append(out, filepath.Join(dir, k.windows))
			}
		}
	default:
		for _, name := range k.linux {
			if exe, err := exec.LookPath(name); err == nil {
				out = append(out, exe)
			}
		}
	}
	return out
}
