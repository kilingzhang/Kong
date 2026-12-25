//go:build !ios && !android

package codehost

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"go.yaml.in/yaml/v3"
)

// Hosts are the code hosts gh and glab know on this computer, read from their
// settings without asking any of them. github.com and gitlab.com are always
// known.
func Hosts() map[string]Site {
	out := map[string]Site{"github.com": GitHub, "gitlab.com": GitLab}
	for _, dir := range configDirs("GH_CONFIG_DIR", "gh", "GitHub CLI") {
		var hosts map[string]yaml.Node
		if readYAML(filepath.Join(dir, "hosts.yml"), &hosts) {
			for host := range maps.Keys(hosts) {
				out[host] = GitHub
			}
			break
		}
	}
	for _, dir := range configDirs("GLAB_CONFIG_DIR", "glab-cli", "glab-cli") {
		var conf struct {
			Hosts map[string]yaml.Node `yaml:"hosts"`
		}
		if readYAML(filepath.Join(dir, "config.yml"), &conf) {
			for host := range maps.Keys(conf.Hosts) {
				out[host] = GitLab
			}
			break
		}
	}
	return out
}

// configDirs are where a tool can keep its settings, in the order in which it
// looks for them.
func configDirs(env, name, windowsName string) []string {
	if dir := os.Getenv(env); dir != "" {
		return []string{dir}
	}
	var out []string
	add := func(root string, parts ...string) {
		if root != "" {
			out = append(out, filepath.Join(append([]string{root}, parts...)...))
		}
	}
	add(os.Getenv("XDG_CONFIG_HOME"), name)
	home, _ := os.UserHomeDir()
	add(home, ".config", name)
	switch runtime.GOOS {
	case "darwin":
		add(home, "Library", "Application Support", name)
	case "windows":
		add(os.Getenv("AppData"), windowsName)
		add(os.Getenv("LocalAppData"), windowsName)
	}
	return slices.Compact(out)
}

func readYAML(path string, into any) bool {
	data, err := os.ReadFile(path)
	return err == nil && yaml.Unmarshal(data, into) == nil
}
