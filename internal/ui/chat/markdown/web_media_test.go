package markdown

import "testing"

func TestWebMediaItem(t *testing.T) {
	for address, want := range map[string]MediaKind{
		"https://pictures.test/a.png":            MediaImage,
		"https://pictures.test/photo?id=7&w=640": MediaImage,
		"https://pictures.test/clip.mp4?token=x": MediaVideo,
		"https://pictures.test/":                 MediaImage,
		"https://sounds.test/song.mp3":           MediaNone, // Kong's player takes files only
		"http://pictures.test/a.png":             MediaNone,
		"assets/a.png":                           MediaNone,
		"file:///tmp/a.png":                      MediaNone,
	} {
		item, ok := webMediaItem(address)
		if ok != (want != MediaNone) || item.kind != want {
			t.Errorf("%s is %v, %v; want %v", address, item.kind, ok, want)
		}
	}
}
