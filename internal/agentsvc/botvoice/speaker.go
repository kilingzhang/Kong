package botvoice

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Bars is how many levels the drawing of a recording has.
const Bars = 32

// Recording is a message read aloud. Data is an M4A or a WAV file, as Ext says.
type Recording struct {
	Data       []byte
	Ext        string
	DurationMs int64
	Levels     []int // 0 to 100, at most Bars
}

// ErrNoVoice reports a computer that cannot read aloud, or not in this language.
var ErrNoVoice = errors.New("this computer has no voice for that")

// CanSpeak reports whether this computer has voices Kong can use.
func CanSpeak() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "windows" }

// Record has the computer read words into a recording. It makes no sound.
func Record(ctx context.Context, words string) (Recording, error) {
	dir, err := os.MkdirTemp("", "kong-voice-")
	if err != nil {
		return Recording{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	text, wav := filepath.Join(dir, "words.txt"), filepath.Join(dir, "voice.wav")
	if err := os.WriteFile(text, []byte(words), 0o600); err != nil {
		return Recording{}, err
	}
	switch runtime.GOOS {
	case "darwin":
		err = sayOnMac(ctx, words, text, wav)
	case "windows":
		err = sayOnWindows(ctx, words, text, wav)
	default:
		err = ErrNoVoice
	}
	if err != nil {
		return Recording{}, err
	}
	data, err := os.ReadFile(wav)
	if err != nil {
		return Recording{}, err
	}
	rec, err := measure(data)
	if err != nil {
		return Recording{}, err
	}
	if runtime.GOOS == "darwin" {
		// A tenth of the size, for a phone far away.
		small := filepath.Join(dir, "voice.m4a")
		if _, err := run(ctx, "/usr/bin/afconvert", "-f", "m4af", "-d", "aac", "-b", "48000", wav, small); err == nil {
			if data, err := os.ReadFile(small); err == nil && len(data) > 0 {
				rec.Data, rec.Ext = data, ".m4a"
			}
		}
	}
	return rec, nil
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		var failed *exec.ExitError
		if errors.As(err, &failed) && len(failed.Stderr) > 0 {
			return nil, fmt.Errorf("%s: %s", filepath.Base(name), strings.TrimSpace(string(failed.Stderr)))
		}
		return nil, fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return out, nil
}

func sayOnMac(ctx context.Context, words, text, wav string) error {
	args := []string{"-f", text, "-o", wav, "--data-format=LEI16@22050"}
	lang := Language(words)
	own, _ := run(ctx, "/usr/bin/defaults", "read", "-g", "AppleLocale")
	if locale := strings.TrimSpace(string(own)); lang != "" && !strings.HasPrefix(locale, lang) {
		list, err := run(ctx, "/usr/bin/say", "-v", "?")
		if err != nil {
			return err
		}
		voice := macVoice(string(list), lang)
		if voice == "" {
			return ErrNoVoice
		}
		args = append([]string{"-v", voice}, args...)
	}
	// Without a voice named, it is the one the user picked for this computer.
	_, err := run(ctx, "/usr/bin/say", args...)
	return err
}

var macVoiceLine = regexp.MustCompile(`^(.+?)\s+([a-z]{2,3})[_-]([A-Za-z0-9]+)\s+#`)

// oddVoices are the ones made for fun, and the ones that sound like a robot.
var oddVoices = strings.Fields("Albert Bad Bahh Bells Boing Bubbles Cellos Good Jester Junior Kathy Organ Fred Ralph Superstar Trinoids Whisper Wobble Zarvox Eddy Flo Grandma Grandpa Reed Rocko Sandy Shelley")

// The regions to prefer where a language has several.
var homeRegions = map[string]string{"zh": "CN", "en": "US", "es": "ES", "fr": "FR", "de": "DE", "pt": "BR", "nl": "NL"}

// macVoice picks the best voice for a language from the list of say.
func macVoice(list, lang string) string {
	best, most := "", -1
	for _, l := range strings.Split(list, "\n") {
		m := macVoiceLine.FindStringSubmatch(l)
		if m == nil || m[2] != lang {
			continue
		}
		score := 0
		if m[3] == homeRegions[lang] {
			score += 2
		}
		first, _, _ := strings.Cut(m[1], " ")
		if !slices.Contains(oddVoices, first) {
			score += 4
		}
		switch {
		case strings.Contains(m[1], "(Premium)"):
			score += 16
		case strings.Contains(m[1], "(Enhanced)"):
			score += 8
		}
		if score > most {
			best, most = m[1], score
		}
	}
	return best
}

// windowsScript reads a file into another with the voice for a language. The
// paths and the language come as arguments, so no word is ever read as a command.
const windowsScript = `param($text, $wav, $lang)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Speech
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
if ($lang) {
  $v = $s.GetInstalledVoices() | Where-Object { $_.Enabled -and $_.VoiceInfo.Culture.TwoLetterISOLanguageName -eq $lang } | Select-Object -First 1
  if (-not $v) { exit 3 }
  $s.SelectVoice($v.VoiceInfo.Name)
}
$f = New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(22050, 'Sixteen', 'Mono')
$s.SetOutputToWaveFile($wav, $f)
$s.Speak([IO.File]::ReadAllText($text, [Text.Encoding]::UTF8))
$s.Dispose()
`

func sayOnWindows(ctx context.Context, words, text, wav string) error {
	script := filepath.Join(filepath.Dir(text), "say.ps1")
	if err := os.WriteFile(script, []byte(windowsScript), 0o600); err != nil {
		return err
	}
	args := []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script, text, wav}
	if lang := Language(words); lang != "" {
		args = append(args, lang)
	}
	_, err := run(ctx, "powershell.exe", args...)
	if err != nil && strings.Contains(err.Error(), "exit status 3") {
		return ErrNoVoice
	}
	return err
}

// measure reads how long a 16 bit WAV file is, and how loud along the way.
func measure(data []byte) (Recording, error) {
	broken := errors.New("the voice made no recording")
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return Recording{}, broken
	}
	var channels, rate, bits int
	var pcm []byte
	for at := 12; at+8 <= len(data) && pcm == nil; {
		size, body := int(binary.LittleEndian.Uint32(data[at+4:])), data[at+8:]
		switch string(data[at : at+4]) {
		case "fmt ":
			if len(body) < 16 {
				return Recording{}, broken
			}
			channels, rate, bits = int(binary.LittleEndian.Uint16(body[2:])), int(binary.LittleEndian.Uint32(body[4:])), int(binary.LittleEndian.Uint16(body[14:]))
		case "data":
			pcm = body[:min(size, len(body))]
		}
		at += 8 + size + size%2
	}
	if channels < 1 || rate < 1 || bits != 16 || len(pcm) < 2*channels {
		return Recording{}, broken
	}
	samples := len(pcm) / 2
	levels := make([]float64, min(Bars, samples))
	loudest := 0.0
	for i := range levels {
		from, to := i*samples/len(levels), (i+1)*samples/len(levels)
		sum := 0.0
		for n := from; n < to; n++ {
			v := float64(int16(binary.LittleEndian.Uint16(pcm[2*n:])))
			sum += v * v
		}
		levels[i] = math.Sqrt(sum / float64(to-from))
		loudest = max(loudest, levels[i])
	}
	if loudest < 20 {
		return Recording{}, broken // silence
	}
	rec := Recording{Data: data, Ext: ".wav", DurationMs: int64(samples/channels) * 1000 / int64(rate)}
	for _, l := range levels {
		rec.Levels = append(rec.Levels, int(math.Round(l/loudest*100)))
	}
	return rec, nil
}
