//go:build !ios && !android

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type knownOpenInAppSpec struct {
	id         string
	name       string
	candidates []string
	icon       iconRef
}

var knownOpenInApps = []knownOpenInAppSpec{
	{
		id:         "cursor",
		name:       "Cursor",
		candidates: []string{"/Applications/Cursor.app"},
		icon:       cursorBrandIcon,
	},
	{
		id:         "vscode",
		name:       "VS Code",
		candidates: []string{"/Applications/Visual Studio Code.app", "/Applications/Visual Studio Code - Insiders.app"},
		icon:       openInEditorIcon,
	},
	{
		id:         "windsurf",
		name:       "Windsurf",
		candidates: []string{"/Applications/Windsurf.app"},
		icon:       openInEditorIcon,
	},
	{
		id:         "zed",
		name:       "Zed",
		candidates: []string{"/Applications/Zed.app", "/Applications/Zed Preview.app"},
		icon:       openInEditorIcon,
	},
	{
		id:         "antigravity",
		name:       "Antigravity",
		candidates: []string{"/Applications/Antigravity.app"},
		icon:       antigravityBrandIcon,
	},
	{
		id:         "xcode",
		name:       "Xcode",
		candidates: []string{"/Applications/Xcode.app"},
		icon:       openInEditorIcon,
	},
	{
		id:         "ghostty",
		name:       "Ghostty",
		candidates: []string{"/Applications/Ghostty.app"},
		icon:       terminalIcon,
	},
	{
		id:         "iterm",
		name:       "iTerm",
		candidates: []string{"/Applications/iTerm.app"},
		icon:       terminalIcon,
	},
	{
		id:         "warp",
		name:       "Warp",
		candidates: []string{"/Applications/Warp.app"},
		icon:       terminalIcon,
	},
	{
		id:         "terminal",
		name:       "Terminal",
		candidates: []string{"/System/Applications/Utilities/Terminal.app", "/Applications/Utilities/Terminal.app"},
		icon:       terminalIcon,
	},
	{
		id:         "sublime",
		name:       "Sublime Text",
		candidates: []string{"/Applications/Sublime Text.app"},
		icon:       openInEditorIcon,
	},
	{
		id:         "goland",
		name:       "GoLand",
		candidates: []string{"/Applications/GoLand.app"},
		icon:       openInEditorIcon,
	},
}

var (
	installedAppsOnce sync.Once
	installedAppsList []openInAppOption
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

func discoverWindowsOpenInApps() []openInAppOption {
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	progFiles := strings.TrimSpace(os.Getenv("ProgramFiles"))
	progFiles86 := strings.TrimSpace(os.Getenv("ProgramFiles(x86)"))

	list := []openInAppOption{
		{ID: "finder", Name: "File Explorer", Icon: openInFinderIcon},
	}
	add := func(id, name string, icon iconRef, paths []string, pathBins ...string) {
		found := firstExistingFile(paths...)
		if found == "" {
			found = firstPathBinary(pathBins...)
		}
		if found != "" {
			list = append(list, openInAppOption{
				ID:      id,
				Name:    name,
				AppPath: found,
				Icon:    icon,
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

	add("cursor", "Cursor", cursorBrandIcon, []string{
		joinIf(localAppData, "Programs", "cursor", "Cursor.exe"),
		joinIf(progFiles, "cursor", "Cursor.exe"),
	}, "cursor.exe", "cursor.cmd", "cursor")
	add("vscode", "VS Code", openInEditorIcon, []string{
		joinIf(localAppData, "Programs", "Microsoft VS Code", "Code.exe"),
		joinIf(progFiles, "Microsoft VS Code", "Code.exe"),
		joinIf(localAppData, "Programs", "Microsoft VS Code Insiders", "Code - Insiders.exe"),
	}, "code.exe", "code.cmd", "code")
	add("windsurf", "Windsurf", openInEditorIcon, []string{
		joinIf(localAppData, "Programs", "Windsurf", "Windsurf.exe"),
	}, "windsurf.exe", "windsurf.cmd", "windsurf")
	add("zed", "Zed", openInEditorIcon, []string{
		joinIf(localAppData, "Programs", "Zed", "Zed.exe"),
	}, "zed.exe", "zed")
	add("antigravity", "Antigravity", antigravityBrandIcon, []string{
		joinIf(localAppData, "Programs", "Antigravity", "Antigravity.exe"),
	}, "antigravity.exe", "antigravity.cmd", "antigravity")
	add("wt", "Windows Terminal", terminalIcon, nil, "wt.exe")
	add("powershell", "PowerShell", terminalIcon, nil, "pwsh.exe", "powershell.exe")
	add("sublime", "Sublime Text", openInEditorIcon, []string{
		joinIf(progFiles, "Sublime Text", "sublime_text.exe"),
		joinIf(progFiles86, "Sublime Text", "sublime_text.exe"),
	}, "subl.exe")
	add("goland", "GoLand", openInEditorIcon, []string{
		joinIf(localAppData, "Programs", "GoLand", "bin", "goland64.exe"),
	}, "goland64.exe", "goland.cmd", "goland")

	return list
}

func installedOpenInApps() []openInAppOption {
	installedAppsOnce.Do(func() {
		if runtime.GOOS == "windows" {
			installedAppsList = discoverWindowsOpenInApps()
			return
		}
		home, _ := os.UserHomeDir()
		list := []openInAppOption{
			{ID: "finder", Name: "Finder", Icon: openInFinderIcon},
		}
		for _, spec := range knownOpenInApps {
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
				list = append(list, openInAppOption{
					ID:      spec.id,
					Name:    spec.name,
					AppPath: found,
					Icon:    spec.icon,
				})
			}
		}
		installedAppsList = list
	})
	out := make([]openInAppOption, len(installedAppsList))
	copy(out, installedAppsList)
	return out
}

func openPathInExternalApp(appID, dirPath string) error {
	cleanDir := strings.TrimSpace(dirPath)
	if cleanDir == "" {
		return errors.New("project directory is empty")
	}
	id := strings.ToLower(strings.TrimSpace(appID))
	if runtime.GOOS == "windows" {
		if id == "" || id == "finder" {
			return exec.Command("explorer.exe", cleanDir).Start()
		}
		for _, opt := range installedOpenInApps() {
			if opt.ID != id || opt.AppPath == "" {
				continue
			}
			switch opt.ID {
			case "wt":
				return exec.Command(opt.AppPath, "-d", cleanDir).Start()
			case "powershell":
				cmd := exec.Command(opt.AppPath, "-NoExit")
				cmd.Dir = cleanDir
				return cmd.Start()
			default:
				return exec.Command(opt.AppPath, cleanDir).Start()
			}
		}
		return exec.Command("explorer.exe", cleanDir).Start()
	}
	if id == "" || id == "finder" {
		return exec.Command("open", cleanDir).Start()
	}
	for _, opt := range installedOpenInApps() {
		if opt.ID == id && opt.AppPath != "" {
			return exec.Command("open", "-a", opt.AppPath, cleanDir).Start()
		}
	}
	return exec.Command("open", cleanDir).Start()
}
