//go:build !ios && !android

package screenwatch

import (
	"bytes"
	"cmp"
	"image"
	"image/jpeg"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/image/draw"
)

// Pictures get smaller as they age and go after a month. When they take more
// room than the user gave them, the oldest go first. The limits are Alma's
// (recorder/rotator.go).
const (
	picturesDir  = "pictures"
	day          = 24 * time.Hour
	keepPictures = 30 * day
	// KeepWords is how long the words on them are kept.
	KeepWords = keepPictures
	// maxShrink is how many are made smaller in one go.
	maxShrink = 60
)

var shrinkSteps = []struct {
	after   time.Duration
	edge    int
	quality int
}{{7 * day, 640, 30}, {day, 1280, 40}}

func picturePath(dir string, at time.Time) string {
	return filepath.Join(dir, picturesDir, at.Format("2006-01-02"), at.Format("150405.000")+".jpg")
}

type pictureFile struct {
	path string
	at   time.Time
	size int64
}

func listPictures(dir string) (out []pictureFile, total int64) {
	root := filepath.Join(dir, picturesDir)
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".jpg") {
			return nil
		}
		at, err := time.ParseInLocation("2006-01-02/150405.000", strings.TrimSuffix(filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator))), ".jpg"), time.Local)
		info, infoErr := d.Info()
		if err != nil || infoErr != nil {
			return nil
		}
		out = append(out, pictureFile{path, at, info.Size()})
		total += info.Size()
		return nil
	})
	slices.SortFunc(out, func(a, b pictureFile) int { return a.at.Compare(b.at) })
	return out, total
}

// Usage is how many pictures there are and what room they take.
func Usage(dir string) (count int, size int64) {
	list, size := listPictures(dir)
	return len(list), size
}

// Forget deletes every picture and the span under way.
func (w *Watcher) Forget() error {
	w.mu.Lock()
	w.forget = true
	w.mu.Unlock()
	return os.RemoveAll(w.Dir)
}

func tidyPictures(dir string, now time.Time, most int64) {
	list, total := listPictures(dir)
	shrunk := 0
	target := most
	if total > most {
		target = most / 4 * 3
	}
	for _, p := range list {
		age := now.Sub(p.at)
		if age > keepPictures || total > target {
			if os.Remove(p.path) == nil {
				total -= p.size
			}
			continue
		}
		for _, step := range shrinkSteps {
			if age <= step.after || shrunk >= maxShrink {
				continue
			}
			if saved, did := shrink(p, step.edge, step.quality); did {
				total -= saved
				shrunk++
			}
			break
		}
	}
	days, _ := os.ReadDir(filepath.Join(dir, picturesDir))
	for _, d := range days {
		_ = os.Remove(filepath.Join(dir, picturesDir, d.Name())) // only an empty one goes
	}
}

// shrink makes a picture smaller, once: one that has the size is left alone.
func shrink(p pictureFile, edge, quality int) (saved int64, did bool) {
	raw, err := os.ReadFile(p.path)
	if err != nil {
		return 0, false
	}
	size, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	longest := max(size.Width, size.Height)
	if err != nil || longest <= edge {
		return 0, false
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return 0, false
	}
	small := image.NewRGBA(image.Rect(0, 0, cmp.Or(size.Width*edge/longest, 1), cmp.Or(size.Height*edge/longest, 1)))
	draw.ApproxBiLinear.Scale(small, small.Bounds(), img, img.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	if jpeg.Encode(&out, small, &jpeg.Options{Quality: quality}) != nil || out.Len() >= len(raw) {
		return 0, false
	}
	if os.WriteFile(p.path, out.Bytes(), 0o600) != nil {
		return 0, false
	}
	return int64(len(raw) - out.Len()), true
}
