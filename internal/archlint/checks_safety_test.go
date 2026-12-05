package archlint

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSafetyAndScrollInvariants(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"go.mod": "module kong\n\ngo 1.24\n",
		"bad_ui.go": `package main

import (
	"math"
	"os/exec"
	"github.com/egoist/mygo/ui"
)

type pane struct {
	Scroll ui.ScrollState
}

func main() {
	var p pane
	p.renderBad(nil)
	p.renderGoodIf(nil)
	p.renderGoodEarlyReturn(nil)
	p.renderGoodOnClick(nil)
	p.badExec()
}

func (p *pane) renderBad(c *ui.Context) {
	p.Scroll.Y = math.MaxFloat32
}

func (p *pane) renderGoodIf(c *ui.Context) {
	if !p.Scroll.Scrolling() {
		p.Scroll.Y = math.MaxFloat32
	}
}

func (p *pane) renderGoodEarlyReturn(c *ui.Context) {
	if p.Scroll.Active() || p.Scroll.Scrolling() {
		return
	}
	p.Scroll.Y = math.MaxFloat32
}

func (p *pane) renderGoodOnClick(c *ui.Context) {
	btn := ui.ButtonBase(c)
	btn.OnClick(func() {
		p.Scroll.Y = math.MaxFloat32
	})
}

func (p *pane) badExec() {
	_ = exec.Command("launchctl", "submit", "-l", "bad")
}
`,
		"bad_claude_test.go": `package main

import (
	"os/exec"
	"testing"
)

func TestSpawnRealClaude(t *testing.T) {
	_ = exec.Command("claude", "-p", "hi")
}
`,
		"internal/ui/kit/bad_tcc.go": `package kit

func badCamera() {
	_ = AVCaptureDevice
}

var AVCaptureDevice = 1
`,
		"script/bad_release.sh": `#!/bin/sh
# safe comment: codesign --sign -
if [ "$SIGN_ID" = "-" ]; then exit 1; fi
codesign --force --sign - build/Kong.app
launchctl submit -l app.kong.loop -- /bin/true
`,
		"script/good_release.sh": `#!/bin/sh
if [ "$SIGN_ID" = "-" ]; then exit 1; fi
codesign --force --sign "$KONG_SIGN_IDENTITY" build/Kong.app
launchctl bootstrap gui/501 /tmp/job.plist
`,
	})

	viols, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatalf("CheckRepo: %v", err)
	}

	want := map[string]bool{
		"bad_ui.go:23:" + CodeScrollGuard:           false,
		"bad_ui.go:47:" + CodeUnsafeExec:            false,
		"bad_claude_test.go:9:" + CodeSubproc:       false,
		"internal/ui/kit/bad_tcc.go:4:" + CodeTCC:   false,
		"script/bad_release.sh:4:" + CodeUnsafeExec: false,
		"script/bad_release.sh:5:" + CodeUnsafeExec: false,
	}
	for _, v := range viols {
		if v.File == "script/good_release.sh" {
			t.Fatalf("unexpected violation on clean script: %+v", v)
		}
		if v.File == "bad_ui.go" && v.Line != 23 && v.Line != 47 {
			t.Fatalf("unexpected false positive in bad_ui.go: %+v", v)
		}
		key := filepath.ToSlash(v.File) + ":" + itoa(v.Line) + ":" + v.Code
		if _, ok := want[key]; ok {
			want[key] = true
		}
	}
	for k, hit := range want {
		if !hit {
			t.Fatalf("missing expected violation %s; got %+v", k, viols)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func init() {
	_ = os.DevNull
}
