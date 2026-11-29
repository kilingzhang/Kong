//go:build !ios && !android

package openapp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type knownAppSpec struct {
	id         string
	name       string
	candidates []string
	icon       IconKind
}

var knownApps = []knownAppSpec{
	{
		id:         "cursor",
		name:       "Cursor",
		candidates: []string{"/Applications/Cursor.app"},
		icon:       IconCursor,
	},
	{
		id:         "vscode",
		name:       "VS Code",
		candidates: []string{"/Applications/Visual Studio Code.app", "/Applications/Visual Studio Code - Insiders.app"},
		icon:       IconEditor,
	},
	{
		id:         "windsurf",
		name:       "Windsurf",
		candidates: []string{"/Applications/Windsurf.app"},
		icon:       IconEditor,
	},
	{
		id:         "zed",
		name:       "Zed",
		candidates: []string{"/Applications/Zed.app", "/Applications/Zed Preview.app"},
		icon:       IconEditor,
	},
	{
		id:         "antigravity",
		name:       "Antigravity",
		candidates: []string{"/Applications/Antigravity.app"},
		icon:       IconAntigravity,
	},
	{
		id:         "xcode",
		name:       "Xcode",
		candidates: []string{"/Applications/Xcode.app"},
		icon:       IconEditor,
	},
	{
		id:         "ghostty",
		name:       "Ghostty",
		candidates: []string{"/Applications/Ghostty.app"},
		icon:       IconTerminal,
	},
	{
		id:         "iterm",
		name:       "iTerm",
		candidates: []string{"/Applications/iTerm.app"},
		icon:       IconTerminal,
	},
	{
		id:         "warp",
		name:       "Warp",
		candidates: []string{"/Applications/Warp.app"},
		icon:       IconTerminal,
	},
	{
		id:         "terminal",
		name:       "Terminal",
		candidates: []string{"/System/Applications/Utilities/Terminal.app", "/Applications/Utilities/Terminal.app"},
		icon:       IconTerminal,
	},
	{
		id:         "sublime",
		name:       "Sublime Text",
		candidates: []string{"/Applications/Sublime Text.app"},
		icon:       IconEditor,
	},
	{
		id:         "goland",
		name:       "GoLand",
		candidates: []string{"/Applications/GoLand.app"},
		icon:       IconEditor,
	},
}

var (
	installedAppsOnce sync.Once
	installedAppsList []Option
)

func firstExistingFile(paths ...string) string {
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func firstPathBinary(names ...string) string {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil && strings.TrimSpace(p) != "" {
			return p
		}
	}
	return ""
}

func discoverWindowsApps() []Option {
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	progFiles := strings.TrimSpace(os.Getenv("ProgramFiles"))
	progFiles86 := strings.TrimSpace(os.Getenv("ProgramFiles(x86)"))

	list := []Option{
		{ID: "finder", Name: "File Explorer", IconKind: IconFinder},
	}
	add := func(id, name string, icon IconKind, paths []string, pathBins ...string) {
		found := firstExistingFile(paths...)
		if found == "" {
			found = firstPathBinary(pathBins...)
		}
		if found != "" {
			list = append(list, Option{
				ID:       id,
				Name:     name,
				AppPath:  found,
				IconKind: icon,
			})
		}
	}
	joinIf := func(base string, elems ...string) string {
		if base == "" {
			return ""
		}
		parts := append([]string{base}, elems...)
		return filepath.Join(parts...)
	}

	add("cursor", "Cursor", IconCursor, []string{
		joinIf(localAppData, "Programs", "cursor", "Cursor.exe"),
		joinIf(progFiles, "cursor", "Cursor.exe"),
	}, "cursor.exe", "cursor.cmd", "cursor")
	add("vscode", "VS Code", IconEditor, []string{
		joinIf(localAppData, "Programs", "Microsoft VS Code", "Code.exe"),
		joinIf(progFiles, "Microsoft VS Code", "Code.exe"),
		joinIf(localAppData, "Programs", "Microsoft VS Code Insiders", "Code - Insiders.exe"),
	}, "code.exe", "code.cmd", "code")
	add("windsurf", "Windsurf", IconEditor, []string{
		joinIf(localAppData, "Programs", "Windsurf", "Windsurf.exe"),
	}, "windsurf.exe", "windsurf.cmd", "windsurf")
	add("zed", "Zed", IconEditor, []string{
		joinIf(localAppData, "Programs", "Zed", "Zed.exe"),
	}, "zed.exe", "zed")
	add("antigravity", "Antigravity", IconAntigravity, []string{
		joinIf(localAppData, "Programs", "Antigravity", "Antigravity.exe"),
	}, "antigravity.exe", "antigravity.cmd", "antigravity")
	add("wt", "Windows Terminal", IconTerminal, nil, "wt.exe")
	add("powershell", "PowerShell", IconTerminal, nil, "pwsh.exe", "powershell.exe")
	add("sublime", "Sublime Text", IconEditor, []string{
		joinIf(progFiles, "Sublime Text", "sublime_text.exe"),
		joinIf(progFiles86, "Sublime Text", "sublime_text.exe"),
	}, "subl.exe")
	add("goland", "GoLand", IconEditor, []string{
		joinIf(localAppData, "Programs", "GoLand", "bin", "goland64.exe"),
	}, "goland64.exe", "goland.cmd", "goland")

	return list
}

func installed() []Option {
	installedAppsOnce.Do(func() {
		if runtime.GOOS == "windows" {
			installedAppsList = discoverWindowsApps()
			return
		}
		home, _ := os.UserHomeDir()
		list := []Option{
			{ID: "finder", Name: "Finder", IconKind: IconFinder},
		}
		for _, spec := range knownApps {
			found := ""
			for _, cand := range spec.candidates {
				if _, err := os.Stat(cand); err == nil {
					found = cand
					break
				}
				if home != "" {
					userApp := filepath.Join(home, "Applications", filepath.Base(cand))
					if _, err := os.Stat(userApp); err == nil {
						found = userApp
						break
					}
				}
			}
			if found != "" {
				list = append(list, Option{
					ID:       spec.id,
					Name:     spec.name,
					AppPath:  found,
					IconKind: spec.icon,
				})
			}
		}
		installedAppsList = list
	})
	out := make([]Option, len(installedAppsList))
	copy(out, installedAppsList)
	return out
}

func openPath(appID, dirPath string) error {
	cleanDir := strings.TrimSpace(dirPath)
	if cleanDir == "" {
		return errors.New("project directory is empty")
	}
	id := strings.ToLower(strings.TrimSpace(appID))
	if runtime.GOOS == "windows" {
		if id == "" || id == "finder" {
			return exec.Command("explorer.exe", cleanDir).Start()
		}
		var matched *Option
		for _, opt := range installed() {
			if opt.ID == id && opt.AppPath != "" {
				cp := opt
				matched = &cp
				break
			}
		}
		if matched != nil {
			switch matched.ID {
			case "wt":
				return exec.Command(matched.AppPath, "-d", cleanDir).Start()
			case "powershell":
				cmd := exec.Command(matched.AppPath, "-NoExit")
				cmd.Dir = cleanDir
				return cmd.Start()
			default:
				return exec.Command(matched.AppPath, cleanDir).Start()
			}
		}
		return exec.Command("explorer.exe", cleanDir).Start()
	}
	if id == "" || id == "finder" {
		return exec.Command("open", cleanDir).Start()
	}
	var matchedAppPath string
	for _, opt := range installed() {
		if opt.ID == id && opt.AppPath != "" {
			matchedAppPath = opt.AppPath
			break
		}
	}
	if matchedAppPath != "" {
		return exec.Command("open", "-a", matchedAppPath, cleanDir).Start()
	}
	return exec.Command("open", cleanDir).Start()
}
