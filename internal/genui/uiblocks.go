package genui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	// FragmentKindHTML identifies an HTML fragment card saved by render_html.
	FragmentKindHTML = "html"
	// FragmentKindUI identifies a declarative native UI block spec saved by render_ui.
	FragmentKindUI = "ui"

	maxUIBlocks      = 64
	maxUIBlockDepth  = 3
	maxUIMetrics     = 12
	maxUIChartPoints = 64
	maxUIChartSeries = 8
	maxUITableCols   = 12
	maxUITableRows   = 200
	maxUIListItems   = 100
	maxUICompareCols = 4
	maxUICompareRows = 32
	maxUITabs        = 8
	maxUIActions     = 8
)

var (
	// ErrInvalidUISpec reports a malformed or unsupported native UI block spec.
	ErrInvalidUISpec = errors.New("genui: invalid native UI spec")
)

// UISpec is the declarative JSON payload written by render_ui and drawn
// natively by Kong without a WebView.
type UISpec struct {
	Title    string    `json:"title,omitempty"`
	Subtitle string    `json:"subtitle,omitempty"`
	Blocks   []UIBlock `json:"blocks"`
}

// UIBlock is one declarative native UI block inside a UISpec.
type UIBlock struct {
	Type string `json:"type"`

	// metrics
	Items []UIBlockItem `json:"items,omitempty"`

	// chart
	Kind    string          `json:"kind,omitempty"`
	Labels  []string        `json:"labels,omitempty"`
	Series  []UIChartSeries `json:"series,omitempty"`
	Unit    string          `json:"unit,omitempty"`
	Stacked bool            `json:"stacked,omitempty"`

	// table
	Columns  []UITableColumn `json:"columns,omitempty"`
	Rows     [][]string      `json:"rows,omitempty"`
	Sortable bool            `json:"sortable,omitempty"`

	// list / steps / checklist / kv
	Variant string `json:"variant,omitempty"`

	// comparison
	Compare []UICompareColumn `json:"compare,omitempty"`

	// tabs
	Tabs []UITab `json:"tabs,omitempty"`

	// callout / text
	Tone  string `json:"tone,omitempty"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	Text  string `json:"text,omitempty"`
	Muted bool   `json:"muted,omitempty"`
}

// UIBlockItem serves metrics, lists, steps, checklists, and actions uniformly.
type UIBlockItem struct {
	Label    string `json:"label,omitempty"`
	Value    string `json:"value,omitempty"`
	Delta    string `json:"delta,omitempty"`
	Tone     string `json:"tone,omitempty"`
	Title    string `json:"title,omitempty"`
	Subtitle string `json:"subtitle,omitempty"`
	Badge    string `json:"badge,omitempty"`
	Status   string `json:"status,omitempty"`
	Checked  bool   `json:"checked,omitempty"`
	Style    string `json:"style,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
	CopyText string `json:"copy_text,omitempty"`
}

// UIChartSeries describes one data series in a bar, line, or progress chart.
type UIChartSeries struct {
	Name   string    `json:"name"`
	Tone   string    `json:"tone,omitempty"`
	Values []float64 `json:"values"`
}

// UITableColumn describes one column header and alignment in a table block.
type UITableColumn struct {
	Label string `json:"label"`
	Align string `json:"align,omitempty"`
}

// UICompareColumn describes one column in a comparison block.
type UICompareColumn struct {
	Title       string       `json:"title"`
	Badge       string       `json:"badge,omitempty"`
	Recommended bool         `json:"recommended,omitempty"`
	Rows        []UIKeyValue `json:"rows"`
}

// UIKeyValue is one labeled row inside a comparison column.
type UIKeyValue struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// UITab is one tab panel in a tabs block.
type UITab struct {
	Label  string    `json:"label"`
	Blocks []UIBlock `json:"blocks"`
}

// ValidateUISpec parses and validates a raw JSON native UI spec.
func ValidateUISpec(raw string) (*UISpec, error) {
	if len(raw) > MaxFragmentBytes {
		return nil, ErrFragmentTooLarge
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, ErrFragmentUndefined
	}
	var spec UISpec
	if err := json.Unmarshal([]byte(trimmed), &spec); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidUISpec, err)
	}
	spec.Title = clampRunes(strings.TrimSpace(spec.Title), maxTitleRunes)
	spec.Subtitle = clampRunes(strings.TrimSpace(spec.Subtitle), 240)
	if len(spec.Blocks) == 0 {
		return nil, fmt.Errorf("%w: blocks must be non-empty", ErrInvalidUISpec)
	}
	count := 0
	if err := validateBlocks(spec.Blocks, 1, &count); err != nil {
		return nil, err
	}
	return &spec, nil
}

// NormalizeUIBlock checks and normalizes one block on its own, as
// ValidateUISpec does each block of a spec: an answer's data component is
// drawn as the block its attributes make.
func NormalizeUIBlock(b *UIBlock) error {
	count := 0
	return validateBlock(b, 1, &count)
}

func validateBlocks(blocks []UIBlock, depth int, count *int) error {
	if depth > maxUIBlockDepth {
		return fmt.Errorf("%w: nesting exceeds %d levels", ErrInvalidUISpec, maxUIBlockDepth)
	}
	for i := range blocks {
		*count++
		if *count > maxUIBlocks {
			return fmt.Errorf("%w: total blocks exceed %d", ErrInvalidUISpec, maxUIBlocks)
		}
		if err := validateBlock(&blocks[i], depth, count); err != nil {
			return err
		}
	}
	return nil
}

func validateBlock(b *UIBlock, depth int, count *int) error {
	b.Type = strings.ToLower(strings.TrimSpace(b.Type))
	switch b.Type {
	case "metrics":
		if len(b.Items) == 0 || len(b.Items) > maxUIMetrics {
			return fmt.Errorf("%w: metrics requires 1..%d items", ErrInvalidUISpec, maxUIMetrics)
		}
		for i := range b.Items {
			b.Items[i].Tone = normalizeTone(b.Items[i].Tone)
		}
	case "chart":
		b.Kind = strings.ToLower(strings.TrimSpace(b.Kind))
		if b.Kind == "" {
			b.Kind = "bar"
		}
		if b.Kind != "bar" && b.Kind != "line" && b.Kind != "progress" {
			return fmt.Errorf("%w: unsupported chart kind %q", ErrInvalidUISpec, b.Kind)
		}
		if len(b.Series) == 0 || len(b.Series) > maxUIChartSeries {
			return fmt.Errorf("%w: chart requires 1..%d series", ErrInvalidUISpec, maxUIChartSeries)
		}
		if len(b.Labels) > maxUIChartPoints {
			return fmt.Errorf("%w: chart labels exceed %d", ErrInvalidUISpec, maxUIChartPoints)
		}
		for i := range b.Series {
			if len(b.Series[i].Values) == 0 || len(b.Series[i].Values) > maxUIChartPoints {
				return fmt.Errorf("%w: chart series requires 1..%d values", ErrInvalidUISpec, maxUIChartPoints)
			}
			b.Series[i].Tone = normalizeTone(b.Series[i].Tone)
		}
	case "table":
		if len(b.Columns) == 0 || len(b.Columns) > maxUITableCols {
			return fmt.Errorf("%w: table requires 1..%d columns", ErrInvalidUISpec, maxUITableCols)
		}
		if len(b.Rows) > maxUITableRows {
			return fmt.Errorf("%w: table rows exceed %d", ErrInvalidUISpec, maxUITableRows)
		}
		for i := range b.Columns {
			align := strings.ToLower(strings.TrimSpace(b.Columns[i].Align))
			if align != "end" && align != "center" {
				align = "start"
			}
			b.Columns[i].Align = align
		}
	case "list":
		b.Variant = strings.ToLower(strings.TrimSpace(b.Variant))
		if b.Variant == "" {
			b.Variant = "kv"
		}
		if b.Variant != "kv" && b.Variant != "timeline" && b.Variant != "checklist" {
			return fmt.Errorf("%w: unsupported list variant %q", ErrInvalidUISpec, b.Variant)
		}
		if len(b.Items) == 0 || len(b.Items) > maxUIListItems {
			return fmt.Errorf("%w: list requires 1..%d items", ErrInvalidUISpec, maxUIListItems)
		}
	case "comparison":
		// Support both "compare" and "columns" in comparison blocks cleanly by
		// keeping Compare canonical and allowing UITableColumn fallback when Compare is empty.
		if len(b.Compare) == 0 && len(b.Columns) > 0 {
			return fmt.Errorf("%w: comparison requires compare columns", ErrInvalidUISpec)
		}
		if len(b.Compare) == 0 || len(b.Compare) > maxUICompareCols {
			return fmt.Errorf("%w: comparison requires 1..%d columns", ErrInvalidUISpec, maxUICompareCols)
		}
		for i := range b.Compare {
			if len(b.Compare[i].Rows) > maxUICompareRows {
				return fmt.Errorf("%w: comparison rows exceed %d", ErrInvalidUISpec, maxUICompareRows)
			}
		}
	case "tabs":
		if len(b.Tabs) == 0 || len(b.Tabs) > maxUITabs {
			return fmt.Errorf("%w: tabs requires 1..%d tabs", ErrInvalidUISpec, maxUITabs)
		}
		for i := range b.Tabs {
			if len(b.Tabs[i].Blocks) == 0 {
				return fmt.Errorf("%w: tab %q requires blocks", ErrInvalidUISpec, b.Tabs[i].Label)
			}
			if err := validateBlocks(b.Tabs[i].Blocks, depth+1, count); err != nil {
				return err
			}
		}
	case "callout":
		b.Tone = normalizeTone(b.Tone)
		if strings.TrimSpace(b.Title) == "" && strings.TrimSpace(b.Body) == "" && strings.TrimSpace(b.Text) == "" {
			return fmt.Errorf("%w: callout requires title or body", ErrInvalidUISpec)
		}
	case "actions":
		if len(b.Items) == 0 || len(b.Items) > maxUIActions {
			return fmt.Errorf("%w: actions requires 1..%d items", ErrInvalidUISpec, maxUIActions)
		}
		for i := range b.Items {
			if strings.TrimSpace(b.Items[i].Label) == "" {
				return fmt.Errorf("%w: action requires label", ErrInvalidUISpec)
			}
			if strings.TrimSpace(b.Items[i].Prompt) == "" && strings.TrimSpace(b.Items[i].CopyText) == "" {
				return fmt.Errorf("%w: action %q requires prompt or copy_text", ErrInvalidUISpec, b.Items[i].Label)
			}
		}
	case "text":
		if strings.TrimSpace(b.Text) == "" && strings.TrimSpace(b.Body) == "" {
			return fmt.Errorf("%w: text block requires text", ErrInvalidUISpec)
		}
	case "divider":
	default:
		return fmt.Errorf("%w: unsupported block type %q", ErrInvalidUISpec, b.Type)
	}
	return nil
}

func normalizeTone(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "positive", "success", "good":
		return "positive"
	case "negative", "danger", "error":
		return "negative"
	case "warn", "warning":
		return "warn"
	case "accent", "info", "primary":
		return "accent"
	default:
		return "neutral"
	}
}

func clampRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

// SaveUISpec validates a declarative native UI block JSON spec and stores it
// under stateDir/cards/<session hash>/, returning the saved descriptor.
func SaveUISpec(stateDir, sessionID, rawSpec, title string) (SavedFragment, error) {
	spec, err := ValidateUISpec(rawSpec)
	if err != nil {
		return SavedFragment{}, err
	}
	if strings.TrimSpace(title) != "" {
		spec.Title = clampRunes(strings.TrimSpace(title), maxTitleRunes)
	}
	stateDir = strings.TrimSpace(stateDir)
	if stateDir == "" {
		return SavedFragment{}, ErrFragmentStore
	}
	normalized, err := json.Marshal(spec)
	if err != nil {
		return SavedFragment{}, err
	}
	dir := filepath.Join(stateDir, "cards", fragmentSessionDir(sessionID))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SavedFragment{}, err
	}
	path := filepath.Join(dir, fragmentFileNameWithExt(spec.Title, string(normalized), ".json"))
	if err := os.WriteFile(path, normalized, 0o600); err != nil {
		return SavedFragment{}, err
	}
	pruneFragments(dir)
	return SavedFragment{
		Path:  path,
		Title: spec.Title,
		Kind:  FragmentKindUI,
	}, nil
}
