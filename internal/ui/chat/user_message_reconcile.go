package chat

import (
	"fmt"
	"net/url"
	"strings"

	"kong/internal/citation"
	"kong/internal/ui/kit"
)

// agentUserTextForOptimisticMatch normalizes attachment citations before comparing
// a locally inserted user bubble with its server echo. Remote hosts rewrite local
// media paths after upload, so the same attachment arrives with a different path.
func agentUserTextForOptimisticMatch(text string) string {
	matches := citation.Collect(text)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	cursor := 0
	for _, match := range matches {
		b.WriteString(text[cursor:match.Start])
		if match.Citation.IsMedia() {
			b.WriteString(agentMediaCitationMatchKey(match.Citation))
		} else {
			b.WriteString(match.Source)
		}
		cursor = match.End
	}
	b.WriteString(text[cursor:])
	return b.String()
}

func agentMediaCitationMatchKey(c citation.Citation) string {
	name := strings.TrimSpace(c.Name)
	if name == "" {
		if c.Path != "" {
			name = kit.RemotePathBase(c.Path)
		} else if c.MediaURL != "" {
			name = pathBaseFromURL(c.MediaURL)
		}
	}
	target := ""
	switch {
	case strings.TrimSpace(c.FileID) != "":
		target = "file:" + strings.TrimSpace(c.FileID)
	case strings.TrimSpace(c.MediaURL) != "" && strings.TrimSpace(c.Path) == "":
		target = "url:" + strings.TrimSpace(c.MediaURL)
	}
	return "\x00media:" + strings.Join([]string{
		strings.TrimSpace(c.MediaKind),
		name,
		strings.TrimSpace(c.Detail),
		fmt.Sprintf("%d", c.DurationMs),
		strings.TrimSpace(c.MimeType),
		target,
	}, "|") + "\x00"
}

func pathBaseFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return kit.RemotePathBase(raw)
	}
	base := kit.RemotePathBase(u.Path)
	if base == "." || base == "/" {
		return ""
	}
	return base
}
