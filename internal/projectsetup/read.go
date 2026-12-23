package projectsetup

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/tailscale/hujson"
	"go.yaml.in/yaml/v3"
)

// A file that is missing or cannot be read sets nothing up, as in a local chat.

// maxSettings is the largest settings file that is read.
const maxSettings = 4 << 20

func readFile(file string) []byte {
	info, err := os.Stat(file)
	if err != nil || info.IsDir() || info.Size() > maxSettings {
		return nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	return raw
}

// standardJSON reads a settings file and takes the comments out.
func standardJSON(file string) []byte {
	raw, err := hujson.Standardize(readFile(file))
	if err != nil {
		return nil
	}
	return raw
}

// readJSON reads a settings file, with or without comments.
func readJSON(file string) map[string]any {
	var out map[string]any
	if json.Unmarshal(standardJSON(file), &out) != nil {
		return nil
	}
	return out
}

// joined adds the entries of b to those of a, in the order they are written,
// when both are lists or both are objects. Otherwise it is b.
func joined(a, b json.RawMessage) json.RawMessage {
	a, b = bytes.TrimSpace(a), bytes.TrimSpace(b)
	if len(a) < 2 || len(b) < 2 || a[0] != b[0] || a[0] != '{' && a[0] != '[' {
		return b
	}
	first, second := bytes.TrimSpace(a[1:len(a)-1]), bytes.TrimSpace(b[1:len(b)-1])
	between := []byte(",")
	if len(first) == 0 || len(second) == 0 {
		between = nil
	}
	return slices.Concat(a[:1], first, between, second, a[len(a)-1:])
}

func readTOML(file string) map[string]any {
	var out map[string]any
	if toml.Unmarshal(readFile(file), &out) != nil {
		return nil
	}
	settings, _ := plain(out).(map[string]any)
	return settings
}

// head reads the lines between the first two "---" of a text.
func head(content string) map[string]any {
	content = strings.ReplaceAll(strings.TrimPrefix(content, "\ufeff"), "\r\n", "\n")
	rest, ok := strings.CutPrefix(content, "---\n")
	if !ok {
		return nil
	}
	block, _, ok := strings.Cut("\n"+rest, "\n---")
	if !ok {
		return nil
	}
	var out map[string]any
	if yaml.Unmarshal([]byte(block), &out) != nil {
		return nil
	}
	return out
}
