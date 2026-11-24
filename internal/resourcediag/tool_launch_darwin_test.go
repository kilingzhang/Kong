//go:build darwin && !ios

package resourcediag

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResourceToolLimitsBeforeExec(t *testing.T) {
	if os.Getenv("KONG_TEST_EXEC_RLIMIT") == "1" {
		for i, arg := range os.Args {
			if arg == "--" {
				os.Exit(RunLimitedTool(os.Args[i+1:], os.Stderr))
			}
		}
		os.Exit(99)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	test := func(cpu, address, command string) (string, error) {
		c := exec.Command(self, "-test.run=^TestResourceToolLimitsBeforeExec$", "--", address, cpu, "/bin/sh", "-c", command)
		c.Env = append(os.Environ(), "KONG_TEST_EXEC_RLIMIT=1", "KONG_TEST_TARGET_ENV=passed")
		out, err := c.CombinedOutput()
		return string(out), err
	}
	out, err := test("2", "0", `printf '%s/%s/' "$KONG_TEST_TARGET_ENV" "$(ulimit -Ht)"; /bin/sh -c 'ulimit -Ht'; exit 37`)
	if err == nil || err.(*exec.ExitError).ExitCode() != 37 || out != "passed/2/2\n" {
		t.Fatalf("exec result: %q %v", out, err)
	}
	out, err = test("0", "18446744073709551615", `echo should-not-run`)
	if err == nil || !strings.Contains(out, "address space") || strings.Contains(out, "should-not-run") {
		t.Fatalf("invalid limit result: %q %v", out, err)
	}

	reader, sender, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `ulimit -S -t 1 || exit 99; exec "$@"`, "test",
		self, "-test.run=^TestResourceToolLimitsBeforeExec$", "--", toolLimitReportFlag, "0", "2",
		"/bin/sh", "-c", `printf '%s/%s' "$(ulimit -St)" "$(ulimit -Ht)"`)
	cmd.Env = append(os.Environ(), "KONG_TEST_EXEC_RLIMIT=1")
	cmd.ExtraFiles = []*os.File{sender}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err = cmd.Start()
	_ = sender.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil || output.String() != "1/2" {
		t.Fatalf("inherited limit result: %q %v", output.String(), err)
	}
	got, confirmed := ReadInstalledToolLimits(reader)
	if !confirmed || got.AddressSpaceBytes != nil || got.CPUSeconds == nil || *got.CPUSeconds != (ToolLimitPair{Soft: 1, Hard: 2}) {
		t.Fatalf("inherited limit receipt: %+v, confirmed=%v", got, confirmed)
	}
}

func TestAntigravityMarkerHookPreservesCommandAndPolicy(t *testing.T) {
	markers := NewSessionMarkers(t.TempDir())
	t.Cleanup(markers.Close)
	pathA, err := markers.SessionPath("antigravity", "A")
	if err != nil {
		t.Fatal(err)
	}
	pathB, err := markers.SessionPath("antigravity", "B")
	if err != nil {
		t.Fatal(err)
	}
	aliasDir, err := markers.AntigravityAliasDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := markers.BindAntigravity("native-b", "B"); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	input := `{"conversationId":"native-b","toolCall":{"name":"run_command","args":{"CommandLine":"printf '%s' \"$PWD\"; exit 37","Cwd":"/tmp","WaitMsBeforeAsync":5,"RunPersistent":true}}}`
	if err := RunAntigravityMarkerHook(aliasDir, strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	result := output.String()
	for _, want := range []string{`"decision":"allow"`, quoteToolShell(pathB), `"CommandLine":`, `exit 37`} {
		if !strings.Contains(result, want) {
			t.Fatalf("response %q missing %q", result, want)
		}
	}
	for _, unwanted := range []string{pathA, "Cwd", "WaitMsBeforeAsync", "RunPersistent", "auto_approve"} {
		if strings.Contains(result, unwanted) {
			t.Fatalf("response %q should preserve %q", result, unwanted)
		}
	}
	if filepath.Dir(pathB) != filepath.Dir(pathA) || pathB == pathA {
		t.Fatalf("unexpected session paths: %s %s", pathA, pathB)
	}
	if err := markers.BindAntigravity("native-b", "A"); err == nil {
		t.Fatal("rebound native ID to a different session")
	}
	output.Reset()
	if err := RunAntigravityMarkerHook(aliasDir, strings.NewReader(input), &output); err != nil || output.String() != "{\"decision\":\"allow\"}\n" {
		t.Fatalf("ambiguous binding produced %q, %v", output.String(), err)
	}
}
