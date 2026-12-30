package kit

import (
	"net/url"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

// IsWebAddress reports whether s is an https address: the only kind of
// address Kong loads pictures and videos from by itself.
func IsWebAddress(s string) bool {
	const scheme = "https://"
	s = strings.TrimSpace(s)
	return len(s) > len(scheme) && strings.EqualFold(s[:len(scheme)], scheme)
}

// WebAddressFile is the file name an address ends in, without its query, ""
// when it ends in none.
func WebAddressFile(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return ""
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" {
		return ""
	}
	return name
}

// OpenVideo opens the video at source, a file's path or a web address.
func OpenVideo(source string) (*ui.VideoPlayer, error) {
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		return video.OpenURL(source)
	}
	return video.Open(source)
}
