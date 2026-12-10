//go:build !ios && !android

package antigravity

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

func isAntigravityNativeImageMime(mimeType string) bool {
	switch mimeType {
	case "image/bmp", "image/jpeg", "image/png", "image/webp":
		return true
	default:
		return false
	}
}

func isAntigravityNativeAudioMime(mimeType string) bool {
	switch mimeType {
	case "audio/aac", "audio/flac", "audio/mp3", "audio/mpeg", "audio/mp4",
		"audio/m4a", "audio/x-m4a", "audio/ogg", "audio/wav", "audio/x-wav", "audio/webm":
		return true
	default:
		return false
	}
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// antigravityModelAcceptsVideo matches T3 Code AntigravityAcpSupport.antigravityModelAcceptsVideo:
// only Gemini models take linked MP4 video attachments.
func antigravityModelAcceptsVideo(modelID, modelDisplayName string) bool {
	idLower := strings.ToLower(strings.TrimSpace(modelID))
	if strings.HasPrefix(idLower, "gemini-") {
		return true
	}
	nameLower := strings.ToLower(strings.TrimSpace(modelDisplayName))
	if nameLower == "gemini" {
		return true
	}
	return strings.HasPrefix(nameLower, "gemini") && len(nameLower) > len("gemini") && !isASCIIWordByte(nameLower[len("gemini")])
}

// decodeAntigravityTextAttachment decodes UTF-8, UTF-16LE (BOM), or UTF-16BE (BOM) text files,
// rejecting invalid encodings, unpaired UTF-16 surrogates, or binary NUL bytes (#39456, #42594).
func decodeAntigravityTextAttachment(raw []byte) (string, bool) {
	if len(raw) >= 2 && ((raw[0] == 0xFF && raw[1] == 0xFE) || (raw[0] == 0xFE && raw[1] == 0xFF)) {
		bigEndian := raw[0] == 0xFE
		body := raw[2:]
		if len(body)%2 != 0 {
			return "", false
		}
		units := make([]uint16, len(body)/2)
		for i := range units {
			if bigEndian {
				units[i] = binary.BigEndian.Uint16(body[2*i:])
			} else {
				units[i] = binary.LittleEndian.Uint16(body[2*i:])
			}
		}
		for i := 0; i < len(units); i++ {
			u := units[i]
			if u >= 0xD800 && u <= 0xDBFF {
				if i+1 >= len(units) || units[i+1] < 0xDC00 || units[i+1] > 0xDFFF {
					return "", false
				}
				i++
			} else if u >= 0xDC00 && u <= 0xDFFF {
				return "", false
			}
		}
		decoded := string(utf16.Decode(units))
		if strings.ContainsRune(decoded, 0) {
			return "", false
		}
		return decoded, true
	}
	if !utf8.Valid(raw) {
		return "", false
	}
	decoded := string(raw)
	if strings.ContainsRune(decoded, 0) {
		return "", false
	}
	return decoded, true
}

type antigravityPromptBuildInput struct {
	prompt           string
	media            []agentproto.MediaInput
	skills           []agentproto.SkillInput
	mentions         []agentproto.MentionInput
	caps             agyInitResult
	runtimeVer       string
	modelID          string
	modelDisplayName string
}

func buildAntigravityPromptBlocks(in antigravityPromptBuildInput) ([]map[string]any, error) {
	prompt, media, skills, mentions := in.prompt, in.media, in.skills, in.mentions
	caps, runtimeVer, modelID, modelDisplayName := in.caps, in.runtimeVer, in.modelID, in.modelDisplayName
	var textParts []string
	if strings.TrimSpace(prompt) != "" {
		textParts = append(textParts, prompt)
	}
	for _, sk := range skills {
		switch {
		case sk.Name != "" && sk.Path != "":
			textParts = append(textParts, fmt.Sprintf("[Skill: %s (%s)]", sk.Name, sk.Path))
		case sk.Name != "":
			textParts = append(textParts, fmt.Sprintf("[Skill: %s]", sk.Name))
		}
	}
	for _, mn := range mentions {
		switch {
		case mn.Name != "" && mn.Path != "":
			textParts = append(textParts, fmt.Sprintf("[@%s: %s]", mn.Name, mn.Path))
		case mn.Path != "":
			textParts = append(textParts, fmt.Sprintf("[@%s]", mn.Path))
		}
	}

	var blocks []map[string]any
	var totalBytes int64
	qualifiedVideoRuntime := initResultAgentVersion(caps, runtimeVer) == "1.4.5" &&
		runtime.GOOS != "windows" &&
		antigravityModelAcceptsVideo(modelID, modelDisplayName)

	for _, m := range media {
		if m.Path == "" {
			if m.URL != "" {
				textParts = append(textParts, m.URL)
			}
			continue
		}
		st, err := os.Stat(m.Path)
		if err != nil || st.IsDir() {
			return nil, fmt.Errorf("attachment unavailable: %s", filepath.Base(m.Path))
		}
		sz := st.Size()
		mimeType := detectAntigravityMimeType(m.Path, m.MimeType)

		switch {
		case m.Kind == agentproto.MediaKindLocalImage || strings.HasPrefix(mimeType, "image/"):
			if !caps.AgentCapabilities.PromptCapabilities.Image || !isAntigravityNativeImageMime(mimeType) {
				textParts = append(textParts, fmt.Sprintf("[Image: %s]", m.Path))
				continue
			}
			if sz > agyMaxImageBytes || totalBytes+sz > agyMaxTotalMediaBytes {
				return nil, fmt.Errorf("image %q exceeds Antigravity's 10 MiB image limit", filepath.Base(m.Path))
			}
			raw, rErr := os.ReadFile(m.Path)
			if rErr != nil {
				return nil, rErr
			}
			totalBytes += int64(len(raw))
			blocks = append(blocks, map[string]any{
				"type":     "image",
				"mimeType": mimeType,
				"data":     base64.StdEncoding.EncodeToString(raw),
			})

		case m.Kind == agentproto.MediaKindLocalAudio || strings.HasPrefix(mimeType, "audio/"):
			if !caps.AgentCapabilities.PromptCapabilities.Audio || !isAntigravityNativeAudioMime(mimeType) || sz > agyMaxAudioBytes || totalBytes+sz > agyMaxTotalMediaBytes {
				textParts = append(textParts, fmt.Sprintf("[Audio: %s]", m.Path))
				continue
			}
			raw, rErr := os.ReadFile(m.Path)
			if rErr != nil {
				return nil, rErr
			}
			totalBytes += int64(len(raw))
			blocks = append(blocks, map[string]any{
				"type":     "audio",
				"mimeType": mimeType,
				"data":     base64.StdEncoding.EncodeToString(raw),
			})

		case m.Kind == agentproto.MediaKindLocalVideo || mimeType == "video/mp4" || strings.HasPrefix(mimeType, "video/"):
			if mimeType == "video/mp4" && qualifiedVideoRuntime && sz <= agyMaxVideoBytes && totalBytes+sz <= agyMaxTotalMediaBytes {
				totalBytes += sz
				blocks = append(blocks, map[string]any{
					"type":     "resource_link",
					"uri":      filePathToFileURI(m.Path),
					"name":     agentsvc.FirstNonEmptyString(m.Name, filepath.Base(m.Path)),
					"mimeType": mimeType,
					"size":     sz,
				})
			} else {
				textParts = append(textParts, fmt.Sprintf("[File: %s]", m.Path))
			}

		case mimeType == "application/pdf":
			if caps.AgentCapabilities.PromptCapabilities.EmbeddedContext && totalBytes+sz <= agyMaxTotalMediaBytes {
				totalBytes += sz
				blocks = append(blocks, map[string]any{
					"type":     "resource_link",
					"uri":      filePathToFileURI(m.Path),
					"name":     agentsvc.FirstNonEmptyString(m.Name, filepath.Base(m.Path)),
					"mimeType": mimeType,
					"size":     sz,
				})
			} else {
				textParts = append(textParts, fmt.Sprintf("[File: %s]", m.Path))
			}

		default:
			if caps.AgentCapabilities.PromptCapabilities.EmbeddedContext && sz <= agyMaxTextFileBytes && totalBytes+sz <= agyMaxTotalMediaBytes && isLikelyTextAttachment(m.Path, mimeType) {
				if raw, rErr := os.ReadFile(m.Path); rErr == nil {
					if decoded, ok := decodeAntigravityTextAttachment(raw); ok {
						totalBytes += int64(len(raw))
						blocks = append(blocks, map[string]any{
							"type": "resource",
							"resource": map[string]any{
								"uri":      filePathToFileURI(m.Path),
								"mimeType": agentsvc.FirstNonEmptyString(mimeType, "text/plain"),
								"text":     decoded,
							},
						})
						continue
					}
				}
			}
			textParts = append(textParts, fmt.Sprintf("[File: %s]", m.Path))
		}
	}

	joinedText := strings.TrimSpace(strings.Join(textParts, "\n"))
	if joinedText != "" {
		blocks = append([]map[string]any{{
			"type": "text",
			"text": joinedText,
		}}, blocks...)
	}
	if len(blocks) == 0 {
		return nil, errors.New("prompt must not be empty")
	}
	return blocks, nil
}

func detectAntigravityMimeType(path, hint string) string {
	if clean := strings.ToLower(strings.TrimSpace(strings.Split(hint, ";")[0])); clean != "" {
		return clean
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	case ".heic":
		return "image/heic"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a":
		return "audio/mp4"
	case ".ogg":
		return "audio/ogg"
	case ".aac":
		return "audio/aac"
	case ".flac":
		return "audio/flac"
	case ".mp4":
		return "video/mp4"
	case ".pdf":
		return "application/pdf"
	case ".md", ".mdx":
		return "text/markdown"
	case ".json", ".jsonl":
		return "application/json"
	default:
		if guessed := mime.TypeByExtension(ext); guessed != "" {
			return strings.ToLower(strings.Split(guessed, ";")[0])
		}
		return "application/octet-stream"
	}
}

func isLikelyTextAttachment(path, mimeType string) bool {
	if strings.HasPrefix(mimeType, "text/") || mimeType == "application/json" || mimeType == "application/xml" {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".txt", ".md", ".mdx", ".json", ".jsonl", ".yaml", ".yml", ".toml", ".xml", ".csv", ".tsv",
		".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".swift", ".c", ".h", ".cc", ".cpp", ".java",
		".kt", ".rb", ".sh", ".zsh", ".sql", ".html", ".css", ".diff", ".patch", ".log":
		return true
	default:
		return false
	}
}

func filePathToFileURI(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{Scheme: "file", Path: slashed}
	return u.String()
}
