//go:build !ios && !android

package screenwatch

import (
	"math"
	"regexp"
	"strings"
	"time"
)

// These numbers are Alma's (defaults.go, recorder/image.go, g434_power.go).
const (
	pictureGap   = 8 * time.Second  // between two looks at the picture
	visualCheck  = 12 * time.Second // has the picture changed by itself
	wordsGap     = 12 * time.Second // between two looks at the title
	idleAfter    = 30 * time.Second // ends a span
	wordsEvery   = 3                // pictures for one that is read
	wordsRest    = 3                // times that, at the most
	pictureEdge  = 2560
	jpegQuality  = .55
	histogramGap = .05 // a screen that differs less is the same
	pixelGap     = .02
	pixelLeeway  = 30
	histogramLen = 32
)

// pace is how often the watcher does the costly things.
type pace struct {
	timed  bool // pictures that nothing but the time asks for
	visual int  // times visualCheck
	words  int  // times wordsEvery
}

func paceFor(battery, slow bool) pace {
	switch {
	case slow:
		return pace{visual: 1, words: wordsRest}
	case battery:
		return pace{timed: true, visual: 3, words: 2}
	}
	return pace{timed: true, visual: 1, words: 1}
}

// samePicture says that two small pictures show the same screen.
func samePicture(a, b []byte) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	var ha, hb [histogramLen]float64
	differ := 0
	for i := range a {
		ha[int(a[i])*histogramLen/256]++
		hb[int(b[i])*histogramLen/256]++
		if d := int(a[i]) - int(b[i]); d > pixelLeeway || d < -pixelLeeway {
			differ++
		}
	}
	sum := 0.0
	for i := range ha {
		d := math.Sqrt(ha[i]/float64(len(a))) - math.Sqrt(hb[i]/float64(len(b)))
		sum += d * d
	}
	return math.Sqrt(sum)/math.Sqrt2 <= histogramGap && float64(differ)/float64(len(a)) <= pixelGap
}

// secrets are what never gets into a memory, wherever it shows on the screen.
var secrets = []struct {
	kind string
	re   *regexp.Regexp
	ok   func(string) bool
}{
	{"PRIVATE_KEY", regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|\z)`), nil},
	{"API_KEY", regexp.MustCompile(`sk-[A-Za-z0-9_-]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[abeoprs]-[A-Za-z0-9-]+|AIza[0-9A-Za-z_-]{35}|AKIA[0-9A-Z]{16}`), nil},
	{"JWT", regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), nil},
	{"BEARER_TOKEN", regexp.MustCompile(`Bearer\s+[A-Za-z0-9._~+/=-]{20,}`), nil},
	{"CREDIT_CARD", regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`), luhn},
	{"SSN", regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`), nil},
}

func luhn(text string) bool {
	sum, double := 0, false
	for i := len(text) - 1; i >= 0; i-- {
		if text[i] < '0' || text[i] > '9' {
			continue
		}
		n := int(text[i] - '0')
		if double {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum += n
		double = !double
	}
	return sum%10 == 0
}

// hider takes out what must not be remembered: the user's own words and
// patterns, and secrets.
type hider []*regexp.Regexp

// newHider reads the user's rules. One that is no pattern is meant as it is.
func newHider(rules []string) hider {
	var out hider
	for _, rule := range rules {
		if rule = strings.TrimSpace(rule); rule == "" {
			continue
		}
		re, err := regexp.Compile("(?i)" + rule)
		if err != nil {
			re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(rule))
		}
		out = append(out, re)
	}
	return out
}

func (h hider) hide(text string) string {
	for _, re := range h {
		text = re.ReplaceAllStringFunc(text, func(m string) string {
			if m == "" {
				return ""
			}
			return "[REDACTED:CUSTOM]"
		})
	}
	for _, s := range secrets {
		text = s.re.ReplaceAllStringFunc(text, func(m string) string {
			if s.ok != nil && !s.ok(m) {
				return m
			}
			return "[REDACTED:" + s.kind + "]"
		})
	}
	return text
}
