package lazyver

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/audryus/lazyver/internal/statefile"
)

// git runs a git command in dir, failing the test on error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo creates a repository with one "feat" commit. Its git hooks are
// disabled: the installed ones point at the test binary, so running them
// would start the whole suite again.
func newRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-b", "main")
	git(t, dir, "config", "user.email", "test@lazyver.local")
	git(t, dir, "config", "user.name", "lazyver test")
	git(t, dir, "config", "core.hooksPath", t.TempDir())
	git(t, dir, "commit", "--allow-empty", "-m", "feat: first")
	return dir
}

// execute runs the CLI with args and returns what it wrote to stdout.
func execute(t *testing.T, args ...string) (string, error) {
	t.Helper()
	stdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	rootCmd.SetArgs(args)
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		pathFlag, printFlag = "./", false
	})
	runErr := rootCmd.Execute()
	os.Stdout = stdout
	w.Close()
	var out bytes.Buffer
	if _, err := io.Copy(&out, r); err != nil {
		t.Fatal(err)
	}
	return out.String(), runErr
}

// TestModeCommands checks that each mode prints only the version with -o, so
// scripts can use the output, and records its kind.
func TestModeCommands(t *testing.T) {
	for kind, want := range map[string]string{
		statefile.KindSemver: "v0.1.0\n",
		statefile.KindLazy:   "v0.0.1\n",
	} {
		t.Run(kind, func(t *testing.T) {
			repo := newRepo(t)
			out, err := execute(t, kind, "--path", repo, "-o")
			if err != nil {
				t.Fatal(err)
			}
			if out != want {
				t.Errorf("output = %q, want %q", out, want)
			}
			state, err := statefile.Load(repo)
			if err != nil || state == nil || state.Kind != kind {
				t.Errorf("state = %+v, err = %v, want kind %s", state, err, kind)
			}
		})
	}
}

// TestModeIsSilentByDefault ensures nothing is printed without -o.
func TestModeIsSilentByDefault(t *testing.T) {
	out, err := execute(t, "semver", "--path", newRepo(t))
	if err != nil || out != "" {
		t.Errorf("output = %q, err = %v, want no output", out, err)
	}
}

// TestModeOutsideRepository ensures the failure reaches the caller.
func TestModeOutsideRepository(t *testing.T) {
	if out, err := execute(t, "semver", "--path", t.TempDir(), "-o"); err == nil || out != "" {
		t.Errorf("output = %q, err = %v, want an error and no version", out, err)
	}
}

// TestHookCommands drives a commit through the two commands git hooks call.
func TestHookCommands(t *testing.T) {
	repo := newRepo(t)
	if _, err := execute(t, "semver", "--path", repo); err != nil {
		t.Fatal(err)
	}
	message := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	if err := os.WriteFile(message, []byte("fix: second\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(t, "hook", "--path", repo, message); err != nil {
		t.Fatal(err)
	}
	// Leave the version file out, as in a real commit, where git has already
	// built the tree when commit-msg runs.
	git(t, repo, "reset")
	git(t, repo, "commit", "--allow-empty", "-m", "fix: second")
	if _, err := execute(t, "hook-post", "--path", repo); err != nil {
		t.Fatal(err)
	}
	if got := git(t, repo, "show", "HEAD:"+statefile.FileName); !strings.Contains(got, "version: v0.1.1") {
		t.Errorf("HEAD does not carry v0.1.1:\n%s", got)
	}
}

// TestBareCommandShowsHelp ensures running lazyver alone lists both modes.
func TestBareCommandShowsHelp(t *testing.T) {
	out, err := execute(t)
	if err != nil || !strings.Contains(out, "lazyver semver") || !strings.Contains(out, "lazyver lazy") {
		t.Errorf("help is incomplete (err = %v):\n%s", err, out)
	}
}
