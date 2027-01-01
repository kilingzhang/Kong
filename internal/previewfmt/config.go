package previewfmt

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/egoist/mygo/ui"
	"github.com/tailscale/hujson"
	"go.yaml.in/yaml/v3"

	"kong/internal/childproc"
)

type ConfigData struct {
	Format       string
	Root         []ConfigNode
	KeyCount     int
	HasSensitive bool
	Raw          string
	Err          string
}
type ConfigNode struct {
	Key       string
	Kind      string
	Value     string
	Children  []ConfigNode
	Sensitive bool
}

type ConfigUIState struct {
	Expanded map[string]bool
	Reveal   bool
	Scroll   *ui.ScrollState
}

var configSensitiveKey = regexp.MustCompile(`(?i)(secret|token|password|passwd|api[_-]?key|access[_-]?key|private[_-]?key|credential|auth|cookie|session|dsn|webhook|client[_-]?secret|database[_-]?url|db[_-]?url|redis[_-]?url|mongo[_-]?url|connection[_-]?string)`)

func ParseConfig(text, path string) *ConfigData {
	d := &ConfigData{Raw: text}
	var root ConfigNode
	var err error
	switch strings.ToLower(pathExt(path)) {
	case ".yaml", ".yml":
		d.Format = "YAML"
		dec := yaml.NewDecoder(strings.NewReader(text))
		var doc yaml.Node
		if err = dec.Decode(&doc); err == nil && len(doc.Content) > 0 {
			root, err = configYAMLNode("", doc.Content[0], map[*yaml.Node]bool{})
		}
		if err == nil {
			var extra yaml.Node
			if e := dec.Decode(&extra); e != io.EOF {
				if e != nil {
					err = e
				} else {
					err = fmt.Errorf("multiple YAML documents")
				}
			}
		}
	case ".toml":
		d.Format = "TOML"
		var v map[string]any
		if _, err = toml.Decode(text, &v); err == nil {
			root = configTOMLNode("", reflect.ValueOf(v))
		}
	case ".plist":
		d.Format = "PLIST"
		root, err = configPlist(strings.NewReader(text))
	default:
		d.Format = "JSON"
		var raw []byte
		raw, err = hujson.Standardize([]byte(text))
		if err == nil {
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.UseNumber()
			root, err = configJSONNode(dec, "")
			if err == nil {
				if _, e := dec.Token(); e != io.EOF {
					err = fmt.Errorf("unexpected trailing JSON content")
				}
			}
		}
	}
	if err != nil {
		d.Err = err.Error()
		return d
	}
	if root.Kind == "object" || root.Kind == "array" {
		d.Root = root.Children
	} else if root.Kind != "" {
		d.Root = []ConfigNode{root}
	}
	var mark func([]ConfigNode, bool)
	mark = func(nodes []ConfigNode, inherited bool) {
		for i := range nodes {
			n := &nodes[i]
			n.Sensitive = inherited || configSensitiveKey.MatchString(n.Key)
			d.HasSensitive = d.HasSensitive || n.Sensitive
			d.KeyCount++
			mark(n.Children, n.Sensitive)
		}
	}
	mark(d.Root, false)
	return d
}

func configJSONNode(dec *json.Decoder, key string) (ConfigNode, error) {
	n := ConfigNode{Key: key}
	tok, err := dec.Token()
	if err != nil {
		return n, err
	}
	switch v := tok.(type) {
	case json.Delim:
		n.Kind = "array"
		if v == '{' {
			n.Kind = "object"
		}
		for dec.More() {
			k := fmt.Sprintf("[%d]", len(n.Children))
			if v == '{' {
				t, e := dec.Token()
				if e != nil {
					return n, e
				}
				k = t.(string)
			}
			child, e := configJSONNode(dec, k)
			if e != nil {
				return n, e
			}
			n.Children = append(n.Children, child)
		}
		_, err = dec.Token()
	case string:
		n.Kind = "string"
		n.Value = v
	case json.Number:
		n.Kind = "number"
		n.Value = string(v)
	case bool:
		n.Kind = "bool"
		n.Value = strconv.FormatBool(v)
	case nil:
		n.Kind = "null"
		n.Value = "null"
	}
	return n, err
}

func configYAMLNode(key string, v *yaml.Node, active map[*yaml.Node]bool) (ConfigNode, error) {
	n := ConfigNode{Key: key}
	if active[v] {
		return n, fmt.Errorf("cyclic YAML alias")
	}
	active[v] = true
	defer delete(active, v)
	if v.Kind == yaml.AliasNode {
		return configYAMLNode(key, v.Alias, active)
	}
	switch v.Kind {
	case yaml.MappingNode:
		n.Kind = "object"
		for i := 0; i < len(v.Content); i += 2 {
			child, e := configYAMLNode(v.Content[i].Value, v.Content[i+1], active)
			if e != nil {
				return n, e
			}
			n.Children = append(n.Children, child)
		}
	case yaml.SequenceNode:
		n.Kind = "array"
		for i, c := range v.Content {
			child, e := configYAMLNode(fmt.Sprintf("[%d]", i), c, active)
			if e != nil {
				return n, e
			}
			n.Children = append(n.Children, child)
		}
	default:
		n.Value = v.Value
		n.Kind = "string"
		switch v.Tag {
		case "!!int", "!!float":
			n.Kind = "number"
		case "!!bool":
			n.Kind = "bool"
		case "!!null":
			n.Kind = "null"
			n.Value = "null"
		case "!!timestamp":
			n.Kind = "date"
		case "!!binary":
			n.Kind = "data"
		}
	}
	return n, nil
}

func configTOMLNode(key string, v reflect.Value) ConfigNode {
	n := ConfigNode{Key: key}
	if v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	if v.IsValid() {
		if t, ok := v.Interface().(time.Time); ok {
			n.Kind = "date"
			n.Value = t.Format(time.RFC3339Nano)
			return n
		}
	}
	switch v.Kind() {
	case reflect.Map:
		n.Kind = "object"
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		for _, k := range keys {
			n.Children = append(n.Children, configTOMLNode(k.String(), v.MapIndex(k)))
		}
	case reflect.Slice, reflect.Array:
		n.Kind = "array"
		for i := 0; i < v.Len(); i++ {
			n.Children = append(n.Children, configTOMLNode(fmt.Sprintf("[%d]", i), v.Index(i)))
		}
	case reflect.Bool:
		n.Kind = "bool"
		n.Value = strconv.FormatBool(v.Bool())
	case reflect.Int, reflect.Int64:
		n.Kind = "number"
		n.Value = strconv.FormatInt(v.Int(), 10)
	case reflect.Float64:
		n.Kind = "number"
		n.Value = strconv.FormatFloat(v.Float(), 'g', -1, 64)
	case reflect.String:
		n.Kind = "string"
		n.Value = v.String()
	default:
		n.Kind = "null"
		n.Value = "null"
	}
	return n
}

func LoadPlist(path string) *ConfigData {
	raw, err := os.ReadFile(path)
	if err == nil && strings.HasPrefix(string(raw), "bplist00") {
		if runtime.GOOS != "darwin" {
			return &ConfigData{Format: "plist", Err: "Binary plist preview requires macOS plutil"}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		raw, err = childproc.Command(ctx, "/usr/bin/plutil", "-convert", "xml1", "-o", "-", "--", path).Output()
	}
	if err != nil {
		return &ConfigData{Format: "PLIST", Err: err.Error()}
	}
	return ParseConfig(string(raw), "preview.plist")
}

func configPlist(r io.Reader) (ConfigNode, error) {
	dec := xml.NewDecoder(r)
	for {
		tok, e := dec.Token()
		if e != nil {
			return ConfigNode{}, e
		}
		if start, ok := tok.(xml.StartElement); ok {
			if start.Name.Local != "plist" {
				return ConfigNode{}, fmt.Errorf("expected plist element")
			}
			tok, e = dec.Token()
			for e == nil {
				if s, ok := tok.(xml.StartElement); ok {
					n, e := configPlistNode(dec, s, "")
					if e != nil {
						return n, e
					}
					for {
						tok, e = dec.Token()
						if e == io.EOF {
							return n, nil
						}
						if e != nil {
							return n, e
						}
						if s, ok := tok.(xml.StartElement); ok {
							return n, fmt.Errorf("unexpected plist element %s", s.Name.Local)
						}
					}
				}
				tok, e = dec.Token()
			}
			return ConfigNode{}, e
		}
	}
}

func configPlistNode(dec *xml.Decoder, start xml.StartElement, key string) (ConfigNode, error) {
	n := ConfigNode{Key: key}
	tag := start.Name.Local
	if tag == "dict" || tag == "array" {
		n.Kind = "object"
		if tag == "array" {
			n.Kind = "array"
		}
		pending := ""
		hasKey := false
		for {
			tok, e := dec.Token()
			if e != nil {
				return n, e
			}
			switch t := tok.(type) {
			case xml.EndElement:
				if tag == "dict" && hasKey {
					return n, fmt.Errorf("plist key missing value")
				}
				return n, nil
			case xml.StartElement:
				if tag == "dict" && !hasKey {
					if t.Name.Local != "key" {
						return n, fmt.Errorf("expected plist key")
					}
					if e := dec.DecodeElement(&pending, &t); e != nil {
						return n, e
					}
					hasKey = true
					continue
				}
				k := pending
				if tag == "array" {
					k = fmt.Sprintf("[%d]", len(n.Children))
				}
				child, e := configPlistNode(dec, t, k)
				if e != nil {
					return n, e
				}
				n.Children = append(n.Children, child)
				hasKey = false
			}
		}
	}
	switch tag {
	case "string":
		n.Kind = "string"
	case "integer", "real":
		n.Kind = "number"
	case "true", "false":
		n.Kind = "bool"
	case "date":
		n.Kind = "date"
	case "data":
		n.Kind = "data"
	default:
		return n, fmt.Errorf("unsupported plist element %s", tag)
	}
	if e := dec.DecodeElement(&n.Value, &start); e != nil {
		return n, e
	}
	if n.Kind == "bool" {
		n.Value = tag
	}
	if n.Kind != "string" {
		n.Value = strings.TrimSpace(n.Value)
	}
	return n, nil
}

type EnvData struct {
	Entries  []EnvEntry
	KeyCount int
}
type EnvEntry struct {
	Key, Value, Comment string
	Sensitive           bool
	IsComment           bool
}
type EnvUIState struct {
	Reveal    map[int]bool
	RevealAll bool
	Scroll    *ui.ScrollState
}

func ParseEnv(text string) *EnvData {
	d := &EnvData{}
	for _, line := range strings.Split(strings.ReplaceAll(strings.TrimPrefix(text, "\uFEFF"), "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			d.Entries = append(d.Entries, EnvEntry{Comment: s, IsComment: true})
			continue
		}
		if strings.HasPrefix(s, "export ") || strings.HasPrefix(s, "export\t") {
			s = strings.TrimSpace(s[6:])
		}
		k, v, ok := strings.Cut(s, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			d.Entries = append(d.Entries, EnvEntry{Comment: line, IsComment: true})
			continue
		}
		value, comment := configEnvValue(strings.TrimSpace(v))
		d.Entries = append(d.Entries, EnvEntry{Key: k, Value: value, Comment: comment, Sensitive: configSensitiveKey.MatchString(k)})
		d.KeyCount++
	}
	return d
}

func configEnvValue(s string) (string, string) {
	if len(s) > 0 && (s[0] == '\'' || s[0] == '"') {
		q := s[0]
		for i := 1; i < len(s); i++ {
			if q == '"' && s[i] == '\\' {
				i++
				continue
			}
			if s[i] == q {
				v := s[1:i]
				if q == '"' {
					v = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\"`, `"`, `\\`, `\`).Replace(v)
				}
				return v, strings.TrimSpace(s[i+1:])
			}
		}
		return s, ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i]), s[i:]
		}
	}
	return s, ""
}

func ConfigDisplayValue(value string) string {
	value = strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(value)
	r := []rune(value)
	if len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return value
}

type ConfigVisibleRow struct {
	Node  ConfigNode
	Path  string
	Depth int
}

func ConfigVisibleNodes(nodes []ConfigNode, expanded map[string]bool) []ConfigVisibleRow {
	var rows []ConfigVisibleRow
	var walk func([]ConfigNode, string, int)
	walk = func(ns []ConfigNode, parent string, depth int) {
		for i, n := range ns {
			path := parent + "/" + strconv.Itoa(i) + ":" + n.Key
			rows = append(rows, ConfigVisibleRow{n, path, depth})
			if expanded[path] {
				walk(n.Children, path, depth+1)
			}
		}
	}
	walk(nodes, "", 0)
	return rows
}
