//go:build ios || android

package terminal

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

func TestMobilePaneTerminalRowCoalescingAndTrim(t *testing.T) {
	em := vt.NewEmulator(24, 4)
	_, _ = em.WriteString("hello   \r\n")
	_, _ = em.WriteString("\x1b[31mred\x1b[0mblue\x1b[32mg\x1b[0m   \r\n")
	term := &PaneTerminal{vt: em}
	th := platformTheme(true)
	for i := range th.Palette {
		th.Palette[i] = terminalUIColor(ansi.BasicColor(i), th.Foreground)
	}

	row0 := term.row(0, th)
	if len(row0) != 1 || row0[0].Text != "hello" {
		t.Fatalf("expected row 0 trimmed & coalesced into 1 span 'hello', got %+v", row0)
	}

	row1 := term.row(1, th)
	if len(row1) != 3 || row1[0].Text != "red" || row1[1].Text != "blue" || row1[2].Text != "g" {
		t.Fatalf("expected row 1 coalesced into 3 styled spans [red blue g], got %+v", row1)
	}

	row2 := term.row(2, th)
	if len(row2) != 0 {
		t.Fatalf("expected all-blank row 2 trimmed to empty spans, got %+v", row2)
	}
}
