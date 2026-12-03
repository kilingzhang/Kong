package prefs

import "encoding/json"

// AppTheme preserves the original theme schema, including wide-gamut values.
type AppTheme struct {
	ID                 string                `json:"id"`
	Name               string                `json:"name"`
	Appearance         string                `json:"appearance"`
	Source             ThemeSource           `json:"source"`
	Palette            []ThemeColor          `json:"palette"`
	Semantic           map[string]ThemeColor `json:"semantic"`
	CSSVariables       map[string]string     `json:"cssVariables"`
	DisplayP3Variables map[string]string     `json:"displayP3Variables"`
}

type ThemeColor struct {
	ColorSpace string  `json:"colorSpace"`
	Red        float64 `json:"red"`
	Green      float64 `json:"green"`
	Blue       float64 `json:"blue"`
	Alpha      float64 `json:"alpha"`
}

type ThemeSource struct {
	Background          string                     `json:"background"`
	Foreground          string                     `json:"foreground"`
	Cursor              string                     `json:"cursor"`
	CursorText          string                     `json:"cursorText"`
	SelectionBackground string                     `json:"selectionBackground"`
	SelectionForeground string                     `json:"selectionForeground"`
	ANSI                []string                   `json:"ansi"`
	PaletteGenerate     bool                       `json:"paletteGenerate"`
	PaletteHarmonious   bool                       `json:"paletteHarmonious"`
	PaletteBase         map[string]json.RawMessage `json:"paletteBase"`
	PaletteOverrides    map[string]json.RawMessage `json:"paletteOverrides"`
	DisplayP3           map[string]json.RawMessage `json:"displayP3,omitempty"`
}

// ThemePreferences is serializable independently of the application window state.
type ThemePreferences struct {
	LightExtended bool             `json:"lightExtended"`
	DarkExtended  bool             `json:"darkExtended"`
	LightID       string           `json:"lightID"`
	DarkID        string           `json:"darkID"`
	Custom        []AppTheme       `json:"custom,omitempty"`
	DeletedIDs    map[string]int64 `json:"deletedIDs,omitempty"`
}

func DefaultThemePreferences() ThemePreferences {
	return ThemePreferences{
		LightID:       "starlight-mist",
		DarkID:        "obsidian-dusk",
		LightExtended: true,
		DarkExtended:  true,
	}
}

func NormalizeThemeID(id string) string {
	switch id {
	case "galactic-pixel-light":
		return "starlight-mist"
	case "galactic-pixel-dark":
		return "obsidian-dusk"
	default:
		return id
	}
}

func CloneTheme(t AppTheme) AppTheme {
	b, _ := json.Marshal(t)
	var out AppTheme
	_ = json.Unmarshal(b, &out)
	return out
}
