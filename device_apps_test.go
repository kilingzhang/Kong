package main

import "testing"

func TestTimerCancelID(t *testing.T) {
	for link, want := range map[string]string{
		"kong://alarm/cancel?id=6F1A": "6F1A",
		"kong://alarm/cancel":         "",
		"kong://session/6F1A":         "-",
		"https://alarm/cancel?id=1":   "-",
		"kong://alarm/set?id=1":       "-",
	} {
		got, ok := timerCancelID(link)
		if !ok {
			got = "-"
		}
		if got != want {
			t.Errorf("%s = %q, want %q", link, got, want)
		}
	}
}
