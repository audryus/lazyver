package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMainVersion runs the real entry point; --version needs no repository.
func TestMainVersion(t *testing.T) {
	args := os.Args
	t.Cleanup(func() { os.Args = args })
	os.Args = []string{"lazyver", "--version"}
	main()
}

// TestMainFailureExitsNonZero re-runs the test binary as lazyver, because a
// failing command ends the process. Git hooks rely on this exit status.
func TestMainFailureExitsNonZero(t *testing.T) {
	if os.Getenv("LAZYVER_TEST_MAIN") == "1" {
		os.Args = []string{"lazyver", "no-such-command"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainFailureExitsNonZero$")
	cmd.Env = append(os.Environ(), "LAZYVER_TEST_MAIN=1")
	out, err := cmd.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 {
		t.Fatalf("exit = %v, want status 1\n%s", err, out)
	}
	if !strings.Contains(string(out), "lazyver: unknown command") {
		t.Errorf("error not reported:\n%s", out)
	}
}
