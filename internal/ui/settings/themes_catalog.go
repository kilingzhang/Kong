package settings

import (
	"bufio"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"kong/internal/client/prefs"
	"kong/locales"
	uiresources "kong/resources/ui"
)

// BundledThemes decodes the shipped light/dark themes prepended with Kong's two default themes.
// Entries that ship only their source colors get the derived colors computed here.
func BundledThemes() ([]prefs.AppTheme, error) {
	var themes []prefs.AppTheme
	if err := json.Unmarshal(uiresources.BundledThemesJSON, &themes); err != nil {
		return nil, err
	}
	for i := range themes {
		if len(themes[i].Semantic) == 0 {
			RebuildThemeDerivedColors(&themes[i])
			RegenerateThemePalette(&themes[i])
		}
	}
	return append(defaultBuiltinThemes(), themes...), nil
}

func setThemeDerivedColor(t *prefs.AppTheme, semantic, css string, fullColor bool, c style.Color) {
	alpha := float64(c.A) / 255
	t.Semantic[semantic] = prefs.ThemeColor{
		ColorSpace: "srgb",
		Red:        float64(c.R) / 255,
		Green:      float64(c.G) / 255,
		Blue:       float64(c.B) / 255,
		Alpha:      alpha,
	}
	rgb := fmt.Sprintf("%d %d %d", c.R, c.G, c.B)
	if c.A < 255 {
		t.CSSVariables[css] = fmt.Sprintf("rgb(%s / %.6f)", rgb, alpha)
	} else if fullColor {
		t.CSSVariables[css] = "rgb(" + rgb + ")"
	} else {
		t.CSSVariables[css] = rgb
	}
	t.DisplayP3Variables[css] = ThemeP3CSS(c)
}

func defaultBuiltinThemes() []prefs.AppTheme {
	light := prefs.AppTheme{
		ID:         "starlight-mist",
		Name:       "Starlight Mist",
		Appearance: "light",
		Source: prefs.ThemeSource{
			Background:          "#f6f7fb",
			Foreground:          "#171926",
			Cursor:              "#cc5f43",
			CursorText:          "#ffffff",
			SelectionBackground: "#cc5f43",
			SelectionForeground: "#ffffff",
			ANSI: []string{
				"#171926", "#cc4b56", "#2f855a", "#b07822", "#3178c6", "#7c4dff", "#1f8a9c", "#dfe2ee",
				"#686d85", "#de626d", "#429e6d", "#c78e36", "#488fdb", "#946bff", "#33a3b5", "#f6f7fb",
			},
			PaletteGenerate:   true,
			PaletteHarmonious: true,
			PaletteBase:       map[string]json.RawMessage{},
			PaletteOverrides:  map[string]json.RawMessage{},
		},
	}
	RebuildThemeDerivedColors(&light)
	RegenerateThemePalette(&light)
	setThemeDerivedColor(&light, "surfaceSubtle", "--super-sidebar", false, style.Hex("#eef0f7"))
	setThemeDerivedColor(&light, "surface", "--super-pane", false, style.Hex("#ebedf6"))
	setThemeDerivedColor(&light, "surfaceRaised", "--super-raised", false, style.Hex("#ffffff"))
	setThemeDerivedColor(&light, "strokeSubtle", "--super-border", false, style.Hex("#dfe2ee"))
	setThemeDerivedColor(&light, "stroke", "--super-border-strong", false, style.Hex("#c6cbde"))
	setThemeDerivedColor(&light, "contentSecondary", "--super-text-secondary", false, style.Hex("#555970"))
	setThemeDerivedColor(&light, "contentTertiary", "--super-text-tertiary", false, style.Hex("#82879e"))
	setThemeDerivedColor(&light, "accentContainer", "--super-accent-container", true, style.Hex("#f8e4de"))
	setThemeDerivedColor(&light, "accentOnContainer", "--super-accent-on-container", false, style.Hex("#b84e33"))
	setThemeDerivedColor(&light, "accentOnSolid", "--super-accent-on-solid", false, style.Hex("#ffffff"))

	dark := prefs.AppTheme{
		ID:         "obsidian-dusk",
		Name:       "Obsidian Dusk",
		Appearance: "dark",
		Source: prefs.ThemeSource{
			Background:          "#10131e",
			Foreground:          "#eef0f8",
			Cursor:              "#e07a5f",
			CursorText:          "#ffffff",
			SelectionBackground: "#e07a5f",
			SelectionForeground: "#ffffff",
			ANSI: []string{
				"#10131e", "#ef6b73", "#5ec28f", "#e5ad5b", "#5eb8f7", "#b084f7", "#5fd7e8", "#d8dce9",
				"#4a5068", "#f7888f", "#7ad8a7", "#f2c278", "#7ecaff", "#c6a3ff", "#82e6f5", "#eef0f8",
			},
			PaletteGenerate:   true,
			PaletteHarmonious: false,
			PaletteBase:       map[string]json.RawMessage{},
			PaletteOverrides:  map[string]json.RawMessage{},
		},
	}
	RebuildThemeDerivedColors(&dark)
	RegenerateThemePalette(&dark)
	setThemeDerivedColor(&dark, "surfaceSubtle", "--super-sidebar", false, style.Hex("#161a28"))
	setThemeDerivedColor(&dark, "surface", "--super-pane", false, style.Hex("#131724"))
	setThemeDerivedColor(&dark, "surfaceRaised", "--super-raised", false, style.Hex("#1c2030"))
	setThemeDerivedColor(&dark, "strokeSubtle", "--super-border", false, style.Hex("#24293d"))
	setThemeDerivedColor(&dark, "stroke", "--super-border-strong", false, style.Hex("#343b57"))
	setThemeDerivedColor(&dark, "contentSecondary", "--super-text-secondary", false, style.Hex("#9ca3bd"))
	setThemeDerivedColor(&dark, "contentTertiary", "--super-text-tertiary", false, style.Hex("#6c738f"))
	setThemeDerivedColor(&dark, "accentContainer", "--super-accent-container", true, style.Hex("#2b1e26"))
	setThemeDerivedColor(&dark, "accentOnContainer", "--super-accent-on-container", false, style.Hex("#f29a80"))
	setThemeDerivedColor(&dark, "accentOnSolid", "--super-accent-on-solid", false, style.Hex("#ffffff"))

	return []prefs.AppTheme{light, dark}
}

// ImportGhosttyTheme accepts Ghostty color assignments without executing config directives.
func ImportGhosttyTheme(name string, data []byte) (prefs.AppTheme, error) {
	t := NewImportedTheme(name)
	count := 0
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if index := strings.Index(value, " #"); index >= 0 {
			value = strings.TrimSpace(value[:index])
		}
		if key == "palette" {
			index, color, ok := strings.Cut(value, "=")
			if !ok {
				return prefs.AppTheme{}, fmt.Errorf("invalid palette assignment %q", value)
			}
			n, err := strconv.Atoi(strings.TrimSpace(index))
			if err != nil || n < 0 || n > 255 {
				return prefs.AppTheme{}, fmt.Errorf("invalid palette index %q", index)
			}
			hex, err := NormalizeThemeHex(color)
			if err != nil {
				return prefs.AppTheme{}, err
			}
			if n < 16 {
				t.Source.ANSI[n] = hex
			} else {
				t.Source.PaletteOverrides[strconv.Itoa(n)] = json.RawMessage(strconv.Quote(hex))
			}
			count++
			continue
		}
		var dest *string
		switch key {
		case "background":
			dest = &t.Source.Background
		case "foreground":
			dest = &t.Source.Foreground
		case "cursor-color":
			dest = &t.Source.Cursor
		case "cursor-text":
			dest = &t.Source.CursorText
		case "selection-background":
			dest = &t.Source.SelectionBackground
		case "selection-foreground":
			dest = &t.Source.SelectionForeground
		default:
			continue
		}
		hex, err := NormalizeThemeHex(value)
		if err != nil {
			return prefs.AppTheme{}, err
		}
		*dest = hex
		count++
	}
	if err := scanner.Err(); err != nil {
		return prefs.AppTheme{}, err
	}
	if count == 0 {
		return prefs.AppTheme{}, fmt.Errorf("no supported Ghostty colors found")
	}
	finishImportedTheme(&t)
	return t, nil
}

// NewImportedTheme constructs a base theme pre-populated with safe ANSI defaults for import or test setup.
func NewImportedTheme(name string) prefs.AppTheme {
	name = strings.TrimSpace(strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)))
	if name == "" {
		name = "Imported Theme"
	}
	t := newImportedThemePlaceholder(name)
	return t
}

func finishImportedTheme(t *prefs.AppTheme) {
	rgb, _ := strconv.ParseUint(strings.TrimPrefix(t.Source.Background, "#"), 16, 24)
	if .2126*float64((rgb>>16)&255)+.7152*float64((rgb>>8)&255)+.0722*float64(rgb&255) > 128 {
		t.Appearance = "light"
	}
	RebuildThemeDerivedColors(t)
	RegenerateThemePalette(t)
}

// ImportITermTheme reads XML plist color dictionaries. Binary plists must be converted by the native file importer.
func ImportITermTheme(name string, data []byte) (prefs.AppTheme, error) {
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	t := NewImportedTheme(name)
	count := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return prefs.AppTheme{}, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "key" {
			continue
		}
		var key string
		if err := dec.DecodeElement(&key, &start); err != nil {
			return prefs.AppTheme{}, err
		}
		var dest *string
		switch key {
		case "Background Color":
			dest = &t.Source.Background
		case "Foreground Color":
			dest = &t.Source.Foreground
		case "Cursor Color":
			dest = &t.Source.Cursor
		case "Cursor Text Color":
			dest = &t.Source.CursorText
		case "Selection Color":
			dest = &t.Source.SelectionBackground
		case "Selected Text Color":
			dest = &t.Source.SelectionForeground
		default:
			if strings.HasPrefix(key, "Ansi ") && strings.HasSuffix(key, " Color") {
				n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(key, "Ansi "), " Color"))
				if err == nil && n >= 0 && n < 16 {
					dest = &t.Source.ANSI[n]
				}
			}
		}
		if dest == nil {
			continue
		}
		components := map[string]float64{}
		for {
			tok, err = dec.Token()
			if err != nil {
				return prefs.AppTheme{}, err
			}
			if s, ok := tok.(xml.StartElement); ok {
				if s.Name.Local != "dict" {
					return prefs.AppTheme{}, fmt.Errorf("expected color dictionary for %s", key)
				}
				break
			}
		}
		for {
			tok, err = dec.Token()
			if err != nil {
				return prefs.AppTheme{}, err
			}
			if end, ok := tok.(xml.EndElement); ok && end.Name.Local == "dict" {
				break
			}
			s, ok := tok.(xml.StartElement)
			if !ok || s.Name.Local != "key" {
				continue
			}
			var component string
			if err := dec.DecodeElement(&component, &s); err != nil {
				return prefs.AppTheme{}, err
			}
			for {
				tok, err = dec.Token()
				if err != nil {
					return prefs.AppTheme{}, err
				}
				if value, ok := tok.(xml.StartElement); ok {
					var text string
					if err := dec.DecodeElement(&text, &value); err != nil {
						return prefs.AppTheme{}, err
					}
					if strings.HasSuffix(component, " Component") {
						n, err := strconv.ParseFloat(text, 64)
						if err != nil || n < 0 || n > 1 {
							return prefs.AppTheme{}, fmt.Errorf("invalid %s", component)
						}
						components[component] = n
					}
					break
				}
			}
		}
		for _, c := range []string{"Red Component", "Green Component", "Blue Component"} {
			if _, ok := components[c]; !ok {
				return prefs.AppTheme{}, fmt.Errorf("missing %s in %s", c, key)
			}
		}
		*dest = fmt.Sprintf("#%02x%02x%02x", int(components["Red Component"]*255+.5), int(components["Green Component"]*255+.5), int(components["Blue Component"]*255+.5))
		count++
	}
	if count == 0 {
		return prefs.AppTheme{}, fmt.Errorf("no iTerm color dictionaries found")
	}
	finishImportedTheme(&t)
	return t, nil
}

// ImportThemeData parses an iTerm2 (.itermcolors) or Ghostty theme file payload.
func ImportThemeData(path string, data []byte) (prefs.AppTheme, error) {
	if strings.EqualFold(filepath.Ext(path), ".itermcolors") {
		if strings.HasPrefix(string(data), "bplist") {
			if runtime.GOOS != "darwin" {
				return prefs.AppTheme{}, fmt.Errorf("binary plist .itermcolors files require macOS plutil; export as XML plist first")
			}
			converted, err := exec.Command("/usr/bin/plutil", "-convert", "xml1", "-o", "-", path).Output()
			if err != nil {
				return prefs.AppTheme{}, err
			}
			data = converted
		}
		return ImportITermTheme(path, data)
	}
	return ImportGhosttyTheme(path, data)
}

// OpenImportThemeDialog prompts the user to select a theme file and imports it.
func OpenImportThemeDialog(parent *mygo.Window, m locales.Messages) (prefs.AppTheme, bool, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      parent,
		Title:       m.ThemesDialogImportTitle(),
		ButtonLabel: m.ThemesDialogImportButton(),
		Filters:     []mygo.FileFilter{{Name: m.ThemesDialogFilterName(), Extensions: []string{"itermcolors", "ghostty", "conf", "theme", "*"}}},
	})
	if err != nil {
		return prefs.AppTheme{}, false, err
	}
	if len(paths) == 0 {
		return prefs.AppTheme{}, false, nil
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		return prefs.AppTheme{}, false, err
	}
	t, err := ImportThemeData(paths[0], data)
	if err != nil {
		return prefs.AppTheme{}, false, err
	}
	return t, true, nil
}

// ShowImportThemeError presents a modal error alert when theme import fails.
func ShowImportThemeError(parent *mygo.Window, m locales.Messages, err error) {
	if err == nil {
		return
	}
	_, _ = mygo.Dialog.Message(mygo.MessageOptions{
		Parent:  parent,
		Type:    mygo.MessageError,
		Title:   m.ThemesWindowTitle(),
		Message: m.ErrImportTheme(err.Error()),
		Buttons: []string{m.DialogOK()},
	})
}
