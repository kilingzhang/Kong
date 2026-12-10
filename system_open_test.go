package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseOpenPathArgs(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sample.xxxx")
	if err := os.WriteFile(file, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	args := []string{
		"Kong",
		"-psn_0_12345",
		"--slot", "slot-a",
		"--canary-out=/tmp/out.json",
		dir,
		file,
		filepath.Join(dir, "missing.xxxx"),
		"file://" + file,
	}
	got := parseOpenPathArgs(args)
	want := []string{dir, file, file}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseOpenPathArgs = %v, want %v", got, want)
	}
}
