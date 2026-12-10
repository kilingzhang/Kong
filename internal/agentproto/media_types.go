package agentproto

import (
	"path/filepath"
	"strings"
)

// IsImageAttachmentExt reports whether path carries a raster image extension sent as LocalImageUserInput.
// Vector .svg files intentionally return false so they are sent as file mentions instead.
func IsImageAttachmentExt(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff":
		return true
	default:
		return false
	}
}

// IsAudioAttachmentExt reports whether path carries an audio extension sent as LocalAudioUserInput.
func IsAudioAttachmentExt(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".wav", ".mp3", ".m4a", ".aac", ".ogg", ".oga", ".flac", ".webm", ".opus", ".mpga", ".mpeg":
		return true
	default:
		return false
	}
}

// IsVideoAttachmentExt reports whether path carries a video extension sent as localVideo.
func IsVideoAttachmentExt(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".mp4", ".m4v", ".mov", ".mkv", ".avi", ".mpg", ".3gp", ".ogv", ".m2ts":
		return true
	default:
		return false
	}
}

// NormalizeImageDetail maps raw image detail strings to canonical ImageDetail constants, or "" if invalid.
func NormalizeImageDetail(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ImageDetailAuto:
		return ImageDetailAuto
	case ImageDetailLow:
		return ImageDetailLow
	case ImageDetailHigh:
		return ImageDetailHigh
	case ImageDetailOriginal:
		return ImageDetailOriginal
	default:
		return ""
	}
}
