package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	"kong/locales"
)

type configPreviewData struct {
	Format       string
	Root         []configNode
	KeyCount     int
	HasSensitive bool
	Raw          string
	Err          string
}
type configNode struct {
	Key       string
	Kind      string
	Value     string
	Children  []configNode
	Sensitive bool
}
type configUIState struct {
	Expanded map[string]bool
	Reveal   bool
	List     ui.ListState
}

var configSensitiveKey = regexp.MustCompile(`(?i)(secret|token|password|passwd|api[_-]?key|access[_-]?key|private[_-]?key|credential|auth|cookie|session|dsn|webhook|client[_-]?secret|database[_-]?url|db[_-]?url|redis[_-]?url|mongo[_-]?url|connection[_-]?string)`)

func parseConfigPreview(text, path string) *configPreviewData {
	d := &configPreviewData{Raw: text}
	var root configNode
	var err error
	switch strings.ToLower(filepath.Ext(path)) {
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
		d.Root = []configNode{root}
	}
	var mark func([]configNode, bool)
	mark = func(nodes []configNode, inherited bool) {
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

func configJSONNode(dec *json.Decoder, key string) (configNode, error) {
	n := configNode{Key: key}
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

func configYAMLNode(key string, v *yaml.Node, active map[*yaml.Node]bool) (configNode, error) {
	n := configNode{Key: key}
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

func configTOMLNode(key string, v reflect.Value) configNode {
	n := configNode{Key: key}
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

func loadPlistPreview(path string) *configPreviewData {
	raw, err := os.ReadFile(path)
	if err == nil && strings.HasPrefix(string(raw), "bplist00") {
		if runtime.GOOS != "darwin" {
			return &configPreviewData{Format: "plist", Err: "Binary plist preview requires macOS plutil"}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		raw, err = exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "xml1", "-o", "-", "--", path).Output()
	}
	if err != nil {
		return &configPreviewData{Format: "PLIST", Err: err.Error()}
	}
	return parseConfigPreview(string(raw), "preview.plist")
}

func configPlist(r io.Reader) (configNode, error) {
	dec := xml.NewDecoder(r)
	for {
		tok, e := dec.Token()
		if e != nil {
			return configNode{}, e
		}
		if start, ok := tok.(xml.StartElement); ok {
			if start.Name.Local != "plist" {
				return configNode{}, fmt.Errorf("expected plist element")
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
			return configNode{}, e
		}
	}
}

func configPlistNode(dec *xml.Decoder, start xml.StartElement, key string) (configNode, error) {
	n := configNode{Key: key}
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

type envPreviewData struct {
	Entries  []envEntry
	KeyCount int
}
type envEntry struct {
	Key, Value, Comment string
	Sensitive           bool
	IsComment           bool
}
type envUIState struct {
	Reveal    map[int]bool
	RevealAll bool
}

func parseEnvPreview(text string) *envPreviewData {
	d := &envPreviewData{}
	for _, line := range strings.Split(strings.ReplaceAll(strings.TrimPrefix(text, "\uFEFF"), "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			d.Entries = append(d.Entries, envEntry{Comment: s, IsComment: true})
			continue
		}
		if strings.HasPrefix(s, "export ") || strings.HasPrefix(s, "export\t") {
			s = strings.TrimSpace(s[6:])
		}
		k, v, ok := strings.Cut(s, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			d.Entries = append(d.Entries, envEntry{Comment: line, IsComment: true})
			continue
		}
		value, comment := configEnvValue(strings.TrimSpace(v))
		d.Entries = append(d.Entries, envEntry{Key: k, Value: value, Comment: comment, Sensitive: configSensitiveKey.MatchString(k)})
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

func configDisplayValue(value string) string {
	value = strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(value)
	r := []rune(value)
	if len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return value
}

type configVisibleRow struct {
	node  configNode
	path  string
	depth int
}

func configVisibleNodes(nodes []configNode, expanded map[string]bool) []configVisibleRow {
	var rows []configVisibleRow
	var walk func([]configNode, string, int)
	walk = func(ns []configNode, parent string, depth int) {
		for i, n := range ns {
			path := parent + "/" + strconv.Itoa(i) + ":" + n.Key
			rows = append(rows, configVisibleRow{n, path, depth})
			if expanded[path] {
				walk(n.Children, path, depth+1)
			}
		}
	}
	walk(nodes, "", 0)
	return rows
}

func configPreviewToggle(c *ui.Context, p uiPalette, key, label string, fn func()) {
	b := ui.ButtonBase(c.Key(key)).Height(22).Padding(0, 8).Radius(5).Center().Label(label)
	if b.Hovered() {
		b.Background(p.Hover)
	}
	b.Children(func() { ui.Text(c, label).FontSize(11).TextColor(p.Muted).SingleLine() })
	b.OnClick(fn)
}
func configPreviewBadge(c *ui.Context, p uiPalette, label string) {
	ui.Box(c).Padding(2, 7).Radius(5).Background(p.AccentContainer).Children(func() { ui.Text(c, label).FontSize(10).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine() })
}

func (a *app) renderConfigPreviewView(c *ui.Context, p uiPalette, tx locales.Messages, blockID, path string, data *configPreviewData, state *configUIState) {
	if data == nil || data.Err != "" || len(data.Root) == 0 {
		body := tx.FilePreviewConfigEmpty()
		if data != nil && data.Err != "" {
			body = data.Err
		}
		a.renderFilePreviewEmptyCard(c, p, tx, configIcon, filepath.Base(path), body, nil)
		return
	}
	if state.Expanded == nil {
		state.Expanded = map[string]bool{}
		if data.KeyCount <= 100 {
			var expand func([]configNode, string, int)
			expand = func(ns []configNode, parent string, depth int) {
				for i, n := range ns {
					k := parent + "/" + strconv.Itoa(i) + ":" + n.Key
					if depth <= 1 {
						state.Expanded[k] = true
						expand(n.Children, k, depth+1)
					}
				}
			}
			expand(data.Root, "", 0)
		}
	}
	rows := configVisibleNodes(data.Root, state.Expanded)
	state.List.Label = func(i int) string { return rows[i].node.Key }
	ui.Column(c.Key("fp-config-" + blockID)).Fill().MinHeight(0).MinWidth(0).Padding(12).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			configPreviewBadge(c, p, data.Format)
			ui.Text(c, tx.FilePreviewStatusKeys(data.KeyCount)).Font(a.monoFontFamily()).FontFeatures("tnum").FontSize(11).TextColor(p.Muted)
			ui.Box(c).Grow(1)
			if data.HasSensitive {
				label := tx.FilePreviewConfigReveal()
				if state.Reveal {
					label = tx.FilePreviewConfigHide()
				}
				configPreviewToggle(c, p, "fp-config-reveal-"+blockID, label, func() { state.Reveal = !state.Reveal })
			}
		})
		ui.List(c.Key("fp-config-list-"+blockID), &state.List, len(rows)).Grow(1).MinHeight(0).ItemKey(func(i int) any { return rows[i].path }).Rows(func(row ui.ListRow) {
			r := rows[row.Index]
			n := r.node
			b := ui.Row(row.Context.Key("config-node-"+r.path)).FillWidth().Height(28).Padding(0, 8+float32(r.depth)*16).Gap(6).AlignItems(ui.Center)
			b.Children(func() {
				chev := " "
				if n.Kind == "object" || n.Kind == "array" {
					chev = "›"
					if state.Expanded[r.path] {
						chev = "⌄"
					}
				}
				ui.Text(c, chev).Width(12).TextColor(p.Muted).FontSize(12)
				ui.Text(c, n.Key).Font(a.monoFontFamily()).FontSize(12).TextColor(p.Accent).SingleLine().Ellipsis("…").MinWidth(0)
				ui.Text(c, ":").FontSize(12).TextColor(p.Tertiary)
				value := configDisplayValue(n.Value)
				if n.Kind == "object" {
					value = "{…}"
				}
				if n.Kind == "array" {
					value = "[" + strconv.Itoa(len(n.Children)) + "]"
				}
				if n.Sensitive && !state.Reveal {
					value = "••••••"
				}
				ui.Text(c, value).Font(a.monoFontFamily()).FontFeatures("tnum").FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			})
			if n.Kind == "object" || n.Kind == "array" {
				if b.RowClicked() || b.RowDoubleClicked() {
					state.Expanded[r.path] = !state.Expanded[r.path]
				}
			}
		})
	})
}

func (a *app) renderEnvPreviewView(c *ui.Context, p uiPalette, tx locales.Messages, blockID string, data *envPreviewData, state *envUIState, gitTracked bool) {
	if data == nil || len(data.Entries) == 0 {
		a.renderFilePreviewEmptyCard(c, p, tx, envIcon, "ENV", tx.FilePreviewEnvEmpty(), nil)
		return
	}
	if state.Reveal == nil {
		state.Reveal = map[int]bool{}
	}
	keyWidth := float32(0)
	for _, e := range data.Entries {
		if !e.IsComment {
			keyWidth = max(keyWidth, float32(len([]rune(e.Key)))*8.6+4)
		}
	}
	keyWidth = min(keyWidth, 150)
	ui.Column(c.Key("fp-env-"+blockID)).Fill().MinHeight(0).Padding(12).Gap(8).Radius(13).Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			configPreviewBadge(c, p, "ENV")
			ui.Text(c, tx.FilePreviewStatusKeys(data.KeyCount)).Font(a.monoFontFamily()).FontFeatures("tnum").FontSize(11).
				TextColor(p.Muted).SingleLine().Shrink(0)
			ui.Box(c).Grow(1)
			label := tx.FilePreviewConfigReveal()
			if state.RevealAll {
				label = tx.FilePreviewConfigHide()
			}
			configPreviewToggle(c, p, "fp-env-reveal-"+blockID, label, func() { state.RevealAll = !state.RevealAll; clear(state.Reveal) })
		})
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			label := tx.FilePreviewEnvUntracked()
			tone := p.Muted
			icon := gitIcon
			if gitTracked {
				label = tx.FilePreviewEnvTracked()
				tone = p.Danger
				icon = statusErrorIcon
			}
			icon.standardView(c, tone)
			ui.Text(c, label).FontSize(10.5).TextColor(tone).SingleLine()
		})
		ui.Scroll(c.Key("fp-env-scroll-" + blockID)).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				for i, e := range data.Entries {
					ui.Row(c.Key("fp-env-row-" + blockID + "-" + strconv.Itoa(i))).FillWidth().MinHeight(25).Gap(8).AlignItems(ui.Center).Children(func() {
						if e.IsComment {
							ui.Text(c, e.Comment).Font(a.monoFontFamily()).FontSize(11).Italic().TextColor(p.Muted).SingleLine().Ellipsis("…")
							return
						}
						ui.Text(c, e.Key).Width(keyWidth).Font(a.monoFontFamily()).FontSize(12).TextColor(p.Accent).SingleLine().Ellipsis("…")
						ui.Text(c, "=").TextColor(p.Tertiary)
						revealed := state.RevealAll || state.Reveal[i]
						value := configDisplayValue(e.Value)
						if e.Sensitive && !revealed {
							value = "••••••"
						}
						ui.Text(c, value).Font(a.monoFontFamily()).FontFeatures("tnum").FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
						if e.Comment != "" {
							comment := e.Comment
							if e.Sensitive && !revealed {
								comment = "••••••"
							}
							ui.Text(c, comment).FontSize(11).Italic().TextColor(p.Muted).SingleLine().Ellipsis("…")
						}

					})
				}
			})
		})
	})
}
