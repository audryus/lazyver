package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/audryus/lazyver/internal/commitmsg"
	"github.com/audryus/lazyver/internal/statefile"
)

func read(t *testing.T, repo, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestInstall checks the content each mode must teach, in every location.
func TestInstall(t *testing.T) {
	for kind, modeText := range map[string]string{
		statefile.KindSemver: "`semver` mode",
		statefile.KindLazy:   "`lazy` mode",
	} {
		repo := t.TempDir()
		if err := Install(repo, kind); err != nil {
			t.Fatalf("Install(%s) error = %v", kind, err)
		}
		wants := []string{"blank line after the title", "commit-msg", "post-commit", Marker, modeText}
		for _, typ := range append(commitmsg.MinorTypes(), commitmsg.PatchTypes()...) {
			wants = append(wants, "`"+typ+"`")
		}
		for _, rel := range paths {
			got := read(t, repo, rel)
			// Agents only discover the skill if the frontmatter comes first.
			if !strings.HasPrefix(got, "---\nname: lazyver\ndescription: ") {
				t.Errorf("%s %s: bad frontmatter", kind, rel)
			}
			for _, want := range wants {
				if !strings.Contains(got, want) {
					t.Errorf("%s %s: missing %q", kind, rel, want)
				}
			}
		}
	}
}

// TestInstallOwnership refreshes managed files and keeps the user's own.
func TestInstallOwnership(t *testing.T) {
	repo := t.TempDir()
	if err := Install(repo, statefile.KindSemver); err != nil {
		t.Fatal(err)
	}
	custom, managed := paths[0], paths[1]
	for rel, content := range map[string]string{custom: "my own skill", managed: "old\n" + Marker} {
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := Install(repo, statefile.KindSemver); err != nil {
		t.Fatal(err)
	}
	if got := read(t, repo, custom); got != "my own skill" {
		t.Errorf("custom skill was overwritten: %q", got)
	}
	if got := read(t, repo, managed); strings.HasPrefix(got, "old") {
		t.Error("managed skill was not refreshed")
	}
}

// TestInstallKeepsUnchangedFile ensures an up-to-date skill is not rewritten.
func TestInstallKeepsUnchangedFile(t *testing.T) {
	repo := t.TempDir()
	if err := Install(repo, statefile.KindSemver); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(repo, paths[0])
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Install(repo, statefile.KindSemver); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Error("unchanged skill was rewritten")
	}
}

// TestInstallUnreadable ensures a path that can't be read is reported, and
// does not stop the other location from being written.
func TestInstallUnreadable(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, paths[0]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Install(repo, statefile.KindSemver); err == nil {
		t.Error("Install() with a directory in place of the skill = nil error")
	}
	if got := read(t, repo, paths[1]); !strings.Contains(got, Marker) {
		t.Error("the other location was not installed")
	}
}
