package citation

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// A file citation points at a file, a folder or an excerpt of a file the user
// attached to a message. It carries Path instead of a thread and message, and
// sets EnvironmentID only when the file lives on another machine than the
// thread. A folder's Path ends with a slash.

const (
	fileHrefPath   = "file"
	fileLinkLabel  = "Attached file"
	quoteLinkLabel = "Assistant quote"
	filePreviewLen = 28
)

// IsFile reports whether c attaches a file or media item rather than quoting a reply.
func (c Citation) IsFile() bool {
	return c.Path != "" || c.MediaKind != "" || c.MediaURL != "" || c.FileID != ""
}

// IsMedia reports whether c carries structured multimodal attachment metadata.
func (c Citation) IsMedia() bool {
	return strings.TrimSpace(c.MediaKind) != ""
}

// Location is the cited path with its line range, as in "src/a.go:3-9".
func (c Citation) Location() string {
	if c.Path != "" {
		return c.Path + c.lineSuffix()
	}
	if c.MediaURL != "" {
		return c.MediaURL
	}
	return c.Name
}

func (c Citation) lineSuffix() string {
	switch {
	case c.StartLine <= 0:
		return ""
	case c.EndLine > c.StartLine:
		return ":" + strconv.Itoa(c.StartLine) + "-" + strconv.Itoa(c.EndLine)
	default:
		return ":" + strconv.Itoa(c.StartLine)
	}
}

func (c Citation) fileValid() bool {
	hasTarget := strings.TrimSpace(c.Path) != "" ||
		(strings.TrimSpace(c.MediaKind) != "" && (strings.TrimSpace(c.MediaURL) != "" || strings.TrimSpace(c.FileID) != ""))
	if c.Version != Version || !hasTarget || RuneLen(c.Path) > MaxIDLength {
		return false
	}
	if RuneLen(c.MediaURL) > MaxIDLength || RuneLen(c.FileID) > MaxIDLength || RuneLen(c.Name) > MaxIDLength {
		return false
	}
	if c.DurationMs < 0 {
		return false
	}
	if c.EnvironmentID != "" && !idValid(c.EnvironmentID) {
		return false
	}
	if RuneLen(c.Text) > MaxTextLength {
		return false
	}
	if c.StartLine == 0 {
		return c.EndLine == 0
	}
	return c.StartLine > 0 && c.EndLine >= c.StartLine
}

// fileLabel names the file, then the lines or, for an excerpt without line
// numbers, how it begins.
func fileLabel(c Citation) string {
	name := strings.TrimSpace(c.Name)
	if name == "" {
		if c.Path != "" {
			name = filepath.Base(c.Path)
			if strings.HasSuffix(c.Path, "/") {
				name += "/"
			}
		} else if c.MediaURL != "" {
			name = c.MediaURL
		} else {
			name = c.FileID
		}
	}
	if c.StartLine > 0 {
		return name + c.lineSuffix()
	}
	preview := []rune(strings.Join(strings.Fields(c.Text), " "))
	switch {
	case len(preview) == 0:
		return name
	case len(preview) > filePreviewLen:
		return name + " · " + string(preview[:filePreviewLen]) + "…"
	default:
		return name + " · " + string(preview)
	}
}

func fileHref(c Citation) string {
	q := url.Values{}
	if c.Path != "" {
		q.Set("path", c.Path)
	}
	if c.StartLine > 0 {
		q.Set("line", strconv.Itoa(c.StartLine))
		q.Set("end_line", strconv.Itoa(c.EndLine))
	}
	if c.Text != "" {
		q.Set("text", c.Text)
	}
	if c.Diff {
		q.Set("diff", "1")
	}
	if c.EnvironmentID != "" {
		q.Set("env", c.EnvironmentID)
	}
	if c.MediaKind != "" {
		q.Set("mk", c.MediaKind)
	}
	if c.MediaURL != "" {
		q.Set("url", c.MediaURL)
	}
	if c.FileID != "" {
		q.Set("fid", c.FileID)
	}
	if c.Name != "" {
		q.Set("name", c.Name)
	}
	if c.Detail != "" {
		q.Set("detail", c.Detail)
	}
	if c.DurationMs > 0 {
		q.Set("dur", strconv.FormatInt(c.DurationMs, 10))
	}
	if c.MimeType != "" {
		q.Set("mime", c.MimeType)
	}
	return HrefPrefix + fileHrefPath + "?" + q.Encode()
}

func parseFileHref(values url.Values) (Citation, bool) {
	c := Citation{Version: Version}
	for key, list := range values {
		if len(list) != 1 {
			return Citation{}, false
		}
		switch value := list[0]; key {
		case "path":
			c.Path = value
		case "text":
			c.Text = value
		case "env":
			c.EnvironmentID = value
		case "diff":
			c.Diff = value == "1"
		case "mk":
			c.MediaKind = value
		case "url":
			c.MediaURL = value
		case "fid":
			c.FileID = value
		case "name":
			c.Name = value
		case "detail":
			c.Detail = value
		case "mime":
			c.MimeType = value
		case "dur":
			if !digitRE.MatchString(value) {
				return Citation{}, false
			}
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 {
				return Citation{}, false
			}
			c.DurationMs = n
		case "line", "end_line":
			if !digitRE.MatchString(value) {
				return Citation{}, false
			}
			n, err := strconv.Atoi(value)
			if err != nil {
				return Citation{}, false
			}
			if key == "line" {
				c.StartLine = n
			} else {
				c.EndLine = n
			}
		default:
			return Citation{}, false
		}
	}
	if !c.fileValid() {
		return Citation{}, false
	}
	return c, true
}

// MarshalJSON leaves the quote-only fields out of a file entry, so the provider
// is not shown an empty thread and message.
func (c Citation) MarshalJSON() ([]byte, error) {
	if !c.IsFile() {
		type quote Citation
		return json.Marshal(quote(c))
	}
	return json.Marshal(struct {
		Version       int    `json:"version"`
		Path          string `json:"path,omitempty"`
		StartLine     int    `json:"startLine,omitempty"`
		EndLine       int    `json:"endLine,omitempty"`
		Text          string `json:"text,omitempty"`
		Diff          bool   `json:"fromDiff,omitempty"`
		EnvironmentID string `json:"environmentId,omitempty"`
		MediaKind     string `json:"mediaKind,omitempty"`
		MediaURL      string `json:"mediaUrl,omitempty"`
		FileID        string `json:"fileId,omitempty"`
		Name          string `json:"name,omitempty"`
		Detail        string `json:"detail,omitempty"`
		DurationMs    int64  `json:"durationMs,omitempty"`
		MimeType      string `json:"mimeType,omitempty"`
	}{
		c.Version, c.Path, c.StartLine, c.EndLine, c.Text, c.Diff, c.EnvironmentID,
		c.MediaKind, c.MediaURL, c.FileID, c.Name, c.Detail, c.DurationMs, c.MimeType,
	})
}
