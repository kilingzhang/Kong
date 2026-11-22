//go:build !ios && !android

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

func installedOpenInApps() []openInAppOption {
	installedAppsOnce.Do(func() {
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
