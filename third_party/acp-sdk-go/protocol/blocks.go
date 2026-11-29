package protocol

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// MaxInlineMediaBytes bounds inline base64 image/audio payloads embedded into ACP prompt blocks.
const MaxInlineMediaBytes = 10 << 20

// MediaAttachment describes an image, audio, or file input passed to `session/prompt`.
type MediaAttachment struct {
	Kind     string
	Path     string
	URL      string
	Name     string
	MimeType string
}

// ResourceMention describes an explicit `@file` mention attached to a prompt.
type ResourceMention struct {
	Name string
	Path string
}

// PromptBuildInput provides all inputs used to construct ACP `session/prompt` content blocks.
type PromptBuildInput struct {
	Prompt                string
	DeveloperInstructions string
	HandoffText           string
	AppendContext         []string
	Media                 []MediaAttachment
	Attachments           []string
	Mentions              []ResourceMention
	Capabilities          PromptCapabilities
}

// DetectMediaMimeType determines an explicit or extension-based MIME type for path.
func DetectMediaMimeType(path, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return strings.ToLower(trimmed)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".opus":
		return "audio/opus"
	case ".pdf":
		return "application/pdf"
	}
	if ext := filepath.Ext(path); ext != "" {
		if detected := mime.TypeByExtension(ext); detected != "" {
			if semi := strings.IndexByte(detected, ';'); semi >= 0 {
				detected = detected[:semi]
			}
			return strings.ToLower(strings.TrimSpace(detected))
		}
	}
	return ""
}

// FileURI returns a normalized `file://` URI for path.
func FileURI(path string) string {
	cleaned := filepath.Clean(path)
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(cleaned)}).String()
}

// BuildPromptBlocks builds ACP `session/prompt` content blocks from instructions, media, attachments, and mentions.
func BuildPromptBlocks(in PromptBuildInput) []map[string]any {
	var sections []string
	if trimmed := strings.TrimSpace(in.DeveloperInstructions); trimmed != "" {
		sections = append(sections, trimmed)
	}
	for _, extra := range in.AppendContext {
		if trimmed := strings.TrimSpace(extra); trimmed != "" && !slices.Contains(sections, trimmed) {
			sections = append(sections, trimmed)
		}
	}

	var (
		mediaBlocks      []map[string]any
		fallbackTextRefs []string
		seenPaths        = make(map[string]bool)
	)
	appendMediaItem := func(m MediaAttachment) {
		p := strings.TrimSpace(m.Path)
		if p == "" {
			if u := strings.TrimSpace(m.URL); u != "" {
				fallbackTextRefs = append(fallbackTextRefs, u)
			}
			return
		}
		p = filepath.Clean(p)
		if seenPaths[p] {
			return
		}
		seenPaths[p] = true
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = filepath.Base(p)
		}
		mimeType := DetectMediaMimeType(p, m.MimeType)
		isImg := strings.EqualFold(m.Kind, "local_image") || strings.EqualFold(m.Kind, "image") || strings.HasPrefix(mimeType, "image/")
		isAud := strings.EqualFold(m.Kind, "local_audio") || strings.EqualFold(m.Kind, "audio") || strings.HasPrefix(mimeType, "audio/")

		if isImg && in.Capabilities.Image {
			if raw, ok := readInlineMedia(p); ok {
				if mimeType == "" {
					mimeType = "image/png"
				}
				mediaBlocks = append(mediaBlocks, map[string]any{
					"type":     "image",
					"mimeType": mimeType,
					"data":     base64.StdEncoding.EncodeToString(raw),
				})
				return
			}
		}
		if isAud && in.Capabilities.Audio {
			if raw, ok := readInlineMedia(p); ok {
				if mimeType == "" {
					mimeType = "audio/wav"
				}
				mediaBlocks = append(mediaBlocks, map[string]any{
					"type":     "audio",
					"mimeType": mimeType,
					"data":     base64.StdEncoding.EncodeToString(raw),
				})
				return
			}
		}

		link := map[string]any{
			"type": "resource_link",
			"name": name,
			"uri":  FileURI(p),
		}
		if mimeType != "" {
			link["mimeType"] = mimeType
		}
		mediaBlocks = append(mediaBlocks, link)
		switch {
		case isImg:
			fallbackTextRefs = append(fallbackTextRefs, fmt.Sprintf("[Image: %s]", p))
		case isAud:
			fallbackTextRefs = append(fallbackTextRefs, fmt.Sprintf("[Audio: %s]", p))
		}
	}

	for _, m := range in.Media {
		appendMediaItem(m)
	}
	for _, att := range in.Attachments {
		if p := strings.TrimSpace(att); p != "" {
			appendMediaItem(MediaAttachment{Path: p, Name: filepath.Base(p)})
		}
	}

	promptText := in.Prompt
	if len(fallbackTextRefs) > 0 {
		refBlock := strings.Join(fallbackTextRefs, "\n")
		if strings.TrimSpace(promptText) != "" {
			promptText = strings.TrimRight(promptText, "\n") + "\n\n" + refBlock
		} else {
			promptText = refBlock
		}
	}

	var buf bytes.Buffer
	if strings.TrimSpace(in.HandoffText) != "" {
		buf.WriteString(in.HandoffText)
		if !strings.HasSuffix(in.HandoffText, "\n\n") {
			buf.WriteString("\n\n")
		}
	}
	isSlash := strings.HasPrefix(strings.TrimLeft(promptText, " \t\r\n"), "/")
	if len(sections) > 0 && !isSlash {
		buf.WriteString("<kong_instructions>\n")
		buf.WriteString(strings.Join(sections, "\n\n"))
		buf.WriteString("\n</kong_instructions>\n\n<user_request>\n")
		buf.WriteString(promptText)
		buf.WriteString("\n</user_request>")
	} else {
		buf.WriteString(promptText)
	}

	blocks := []map[string]any{
		{
			"type": "text",
			"text": buf.String(),
		},
	}
	blocks = append(blocks, mediaBlocks...)
	for _, m := range in.Mentions {
		if p := strings.TrimSpace(m.Path); p != "" && !seenPaths[filepath.Clean(p)] {
			seenPaths[filepath.Clean(p)] = true
			blocks = append(blocks, map[string]any{
				"type": "resource_link",
				"name": strings.TrimSpace(m.Name),
				"uri":  "file://" + p,
			})
		}
	}
	return blocks
}

func readInlineMedia(path string) ([]byte, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > MaxInlineMediaBytes {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	return raw, true
}
