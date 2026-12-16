package app

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/audryus/lazyver/internal/skill"
	"github.com/audryus/lazyver/internal/statefile"
)

// gitAvailable skips the suite when the git binary is missing.
func gitAvailable(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
}

// newRepo creates a temp git repository with a test identity configured
// and real git hooks disabled (core.hooksPath points at an empty dir).
// Disabling by config (instead of deleting hook files) matters because the
// post-commit hook runs even during `commit --amend --no-verify`, and the
// installed hook points at the test binary itself — invoking it would
// recursively re-run the whole suite.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	// Reserve the temp dir before any other TempDir call so cleanup order
	// does not matter.
	noHooks := filepath.Join(t.TempDir(), "disabled-hooks")
	if err := os.MkdirAll(noHooks, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "init", "-b", "main")
	run(t, dir, "config", "user.email", "test@lazyver.local")
	run(t, dir, "config", "user.name", "lazyver test")
	run(t, dir, "config", "core.hooksPath", noHooks)
	return dir
}

// run executes a git command inside dir, failing the test on error. It
// always disables real git hooks: the hook installed by app.Run points to
// os.Executable(), which during tests is the test binary itself — letting
// git invoke it would recursively re-run the whole suite.
func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	hooksPath := filepath.Join(t.TempDir(), "no-hooks") // empty dir = no hooks run
	full := append([]string{"-c", "core.hooksPath=" + hooksPath}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// commit writes a file and commits it with the given message.
func commit(t *testing.T, dir, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(message), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "file.txt")
	run(t, dir, "commit", "-m", message)
}

// addSkill stages the agent skill written by the first Run, like a user would,
// so it joins the next commit.
func addSkill(t *testing.T, dir string) {
	t.Helper()
	run(t, dir, "add", ".claude", ".agents")
}

// loadState is a test helper that must succeed.
func loadState(t *testing.T, dir string) *statefile.State {
	t.Helper()
	state, err := statefile.Load(dir)
	if err != nil || state == nil {
		t.Fatalf("state missing or unreadable: %v", err)
	}
	return state
}

// TestRunInitializesFromFullHistory covers the one-time full scan: three
// commits (feat, fix, fix) must produce v0.1.2 and install the hook.
func TestRunInitializesFromFullHistory(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: add core")
	commit(t, repo, "fix: patch core")
	commit(t, repo, "fix: patch again")

	version, err := Run(statefile.KindSemver, repo, Options{})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if version != "v0.1.2" {
		t.Errorf("version = %q, want v0.1.2", version)
	}
	if state := loadState(t, repo); state.PendingCount != 0 {
		t.Error("pendingCount should be zero after initialization")
	}
	if !hookInstalled(t, repo) {
		t.Error("commit-msg hook not installed")
	}
}

// hookInstalled reads the commit-msg hook to confirm installation.
func hookInstalled(t *testing.T, repo string) bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, ".git", "hooks", "commit-msg"))
	return err == nil && strings.Contains(string(data), "lazyver")
}

// TestRunInitializesFromFullHistory also verifies that BOTH managed hooks
// (commit-msg and post-commit) get installed.
func TestBothHooksInstalled(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: one")
	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"commit-msg", "post-commit"} {
		data, err := os.ReadFile(filepath.Join(repo, ".git", "hooks", name))
		if err != nil || !strings.Contains(string(data), "lazyver") {
			t.Errorf("hook %s not installed", name)
		}
	}
}

// TestRunIncrementalOnlyNewCommits ensures a second Run does not recount the
// whole history: only commits after the stored hash are applied.
func TestRunIncrementalOnlyNewCommits(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: one")
	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil {
		t.Fatal(err)
	}

	commit(t, repo, "fix: two")
	commit(t, repo, "chore: three")
	version, err := Run(statefile.KindSemver, repo, Options{})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if version != "v0.2.0" {
		t.Errorf("version = %q, want v0.2.0", version)
	}
}

// TestHookBumpThenRunNoDoubleCount is the critical end-to-end scenario:
// the commit-msg hook bumps and marks the bump pending, the post-commit
// hook amends HEAD so the version file joins the commit, and a later Run
// must NOT count that commit again. It also verifies the working tree stays
// clean after the whole cycle.
func TestHookBumpThenRunNoDoubleCount(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: base")
	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil { // v0.1.0
		t.Fatal(err)
	}

	addSkill(t, repo)

	// Simulate the commit-msg hook: message file written by git.
	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	if err := os.WriteFile(msgFile, []byte("feat: hook driven change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := HandleHookMessage(repo, msgFile); err != nil {
		t.Fatalf("HandleHookMessage() error = %v", err)
	}

	// Finish the commit like git would after a successful commit-msg hook,
	// then simulate the post-commit hook (amend).
	run(t, repo, "commit", "-m", "feat: hook driven change")
	if err := HandlePostCommit(repo); err != nil {
		t.Fatalf("HandlePostCommit() error = %v", err)
	}

	state := loadState(t, repo)
	if state.Version != "v0.2.0" {
		t.Fatalf("after hook version = %q, want v0.2.0", state.Version)
	}
	if state.PendingCount != 1 {
		t.Fatalf("pendingCount = %d, want 1 (awaiting reconciliation)", state.PendingCount)
	}

	// The version file must be inside the amended commit...
	shown, _ := exec.Command("git", "-C", repo, "show", "--stat", "--format=", "HEAD").CombinedOutput()
	if !strings.Contains(string(shown), ".lazyver.yaml") {
		t.Errorf("version file not part of the commit:\n%s", shown)
	}
	// ...and the working tree must be clean (seamless experience).
	status, _ := exec.Command("git", "-C", repo, "status", "--porcelain").CombinedOutput()
	if strings.TrimSpace(string(status)) != "" {
		t.Errorf("working tree dirty after commit cycle:\n%s", status)
	}

	// Reconciliation run: nothing new to count, no double bump.
	version, err := Run(statefile.KindSemver, repo, Options{})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if version != "v0.2.0" {
		t.Errorf("version after reconcile = %q, want v0.2.0", version)
	}
}

// TestManualRunKeepsTreeClean ensures that running lazyver manually when
// there is nothing new to apply (pure bookkeeping) does NOT modify the
// state file on disk, leaving the working tree clean.
func TestManualRunKeepsTreeClean(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: one")
	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil {
		t.Fatal(err)
	}

	addSkill(t, repo)

	// Simulate a hook-bumped commit cycle.
	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	os.WriteFile(msgFile, []byte("fix: two\n"), 0o644)
	if err := HandleHookMessage(repo, msgFile); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "commit", "-m", "fix: two")
	if err := HandlePostCommit(repo); err != nil {
		t.Fatal(err)
	}

	// A manual run right after must not dirty the working tree.
	version, err := Run(statefile.KindSemver, repo, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if version != "v0.1.1" {
		t.Errorf("version = %q, want v0.1.1", version)
	}
	status, _ := exec.Command("git", "-C", repo, "status", "--porcelain").CombinedOutput()
	if strings.TrimSpace(string(status)) != "" {
		t.Errorf("manual run dirtied the working tree:\n%s", status)
	}

	// And the file content on disk must be identical to HEAD.
	headFile, _ := exec.Command("git", "-C", repo, "show", "HEAD:.lazyver.yaml").Output()
	diskFile, _ := os.ReadFile(filepath.Join(repo, ".lazyver.yaml"))
	if string(headFile) != string(diskFile) {
		t.Error("state file on disk differs from committed version after manual run")
	}
}

// TestHandlePostCommitWithoutPending ensures the post-commit handler is a
// no-op when there is no pending bump (also prevents amend recursion).
func TestHandlePostCommitWithoutPending(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: one")
	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil {
		t.Fatal(err)
	}
	headBefore := headHash(t, repo)

	if err := HandlePostCommit(repo); err != nil {
		t.Fatalf("HandlePostCommit() error = %v", err)
	}
	if headAfter := headHash(t, repo); headAfter != headBefore {
		t.Error("post-commit without pending must not amend HEAD")
	}
}

// headHash returns the current HEAD hash or fails the test.
func headHash(t *testing.T, dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// TestLazyModeEndToEnd validates initialization, hook bump and
// reconciliation for the lazy (commit-count) mode.
func TestLazyModeEndToEnd(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "first")
	commit(t, repo, "second")
	commit(t, repo, "third")
	commit(t, repo, "fourth")
	commit(t, repo, "fifth")

	version, err := Run(statefile.KindLazy, repo, Options{})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if version != "v0.0.5" {
		t.Errorf("version = %q, want v0.0.5", version)
	}

	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	os.WriteFile(msgFile, []byte("sixth\n"), 0o644)
	if err := HandleHookMessage(repo, msgFile); err != nil {
		t.Fatalf("HandleHookMessage() error = %v", err)
	}
	run(t, repo, "commit", "-m", "sixth")
	if err := HandlePostCommit(repo); err != nil {
		t.Fatalf("HandlePostCommit() error = %v", err)
	}

	if version, _ = Run(statefile.KindLazy, repo, Options{}); version != "v0.0.6" {
		t.Errorf("version = %q, want v0.0.6", version)
	}
}

// TestRunKindMismatch refuses to operate on a repository initialized with a
// different mode.
func TestRunKindMismatch(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: one")
	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(statefile.KindLazy, repo, Options{}); err == nil {
		t.Error("Run with different kind should fail")
	}
}

// TestRunOutsideRepository fails fast on non-git directories.
func TestRunOutsideRepository(t *testing.T) {
	if _, err := Run(statefile.KindSemver, t.TempDir(), Options{}); err == nil {
		t.Error("Run outside a repository should fail")
	}
}

// amendReflogCount returns how many amend operations are recorded in the
// HEAD reflog, regardless of whether they changed the commit hash.
func amendReflogCount(t *testing.T, dir string) int {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "reflog", "show", "--format=%gs", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "commit (amend)") {
			count++
		}
	}
	return count
}

// bumpCycle drives one hook-driven commit without letting the post-commit
// handler run yet. When dropStagedFile is true, the version file is removed
// from the index before committing so that HEAD does not contain it,
// simulating flows where the commit-msg staging was lost.
//
// Note: these tests call the handlers directly, so the index behaves like a
// plain `git add` — unlike a real commit-msg hook, where git snapshots the
// tree beforehand and the staged file only reaches the commit through the
// post-commit fold-in.
func bumpCycle(t *testing.T, repo, message string, dropStagedFile bool) {
	t.Helper()
	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	if err := os.WriteFile(msgFile, []byte(message+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := HandleHookMessage(repo, msgFile); err != nil {
		t.Fatalf("HandleHookMessage() error = %v", err)
	}
	// Give the commit content of its own so it never becomes empty.
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte(message), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "add", "file.txt")
	if dropStagedFile {
		run(t, repo, "restore", "--staged", statefile.FileName)
	}
	run(t, repo, "commit", "-m", message)
}

// headContains reports whether HEAD tracks the given path.
func headContains(t *testing.T, dir, path string) bool {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "show", "--stat", "--format=", "HEAD").CombinedOutput()
	return err == nil && strings.Contains(string(out), path)
}

// TestHandlePostCommitFoldsOnceThenStops is the regression test for the
// infinite amend/post-commit loop: the defensive fold-in must happen exactly
// once, and every subsequent invocation must be a no-op even though
// pendingCount is still awaiting reconciliation.
func TestHandlePostCommitFoldsOnceThenStops(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: base")
	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil {
		t.Fatal(err)
	}

	bumpCycle(t, repo, "fix: hooked change", true) // file misses the commit

	if err := HandlePostCommit(repo); err != nil {
		t.Fatalf("first HandlePostCommit() error = %v", err)
	}
	if amends := amendReflogCount(t, repo); amends != 1 {
		t.Fatalf("amends after first post-commit = %d, want 1", amends)
	}
	if !headContains(t, repo, statefile.FileName) {
		t.Error("version file still missing from HEAD after fold-in")
	}

	for i := 0; i < 3; i++ {
		if err := HandlePostCommit(repo); err != nil {
			t.Fatalf("repeat HandlePostCommit() #%d error = %v", i+1, err)
		}
	}
	if amends := amendReflogCount(t, repo); amends != 1 {
		t.Errorf("post-commit amended %d extra times on repeat invocations (loop!)", amends-1)
	}
	state := loadState(t, repo)
	if state.Version != "v0.1.1" || state.PendingCount != 1 {
		t.Errorf("state = %s pending %d, want v0.1.1 pending 1", state.Version, state.PendingCount)
	}
}

// TestHandlePostCommitNoOpWhenFileAlreadyInCommit ensures that when HEAD
// already tracks the exact version file — e.g. after a previous fold-in
// amend fired its own post-commit run — the handler is a strict no-op.
func TestHandlePostCommitNoOpWhenFileAlreadyInCommit(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: base")
	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil {
		t.Fatal(err)
	}

	bumpCycle(t, repo, "fix: normal flow", false) // file travels in the commit

	headBefore := headHash(t, repo)
	if err := HandlePostCommit(repo); err != nil {
		t.Fatalf("HandlePostCommit() error = %v", err)
	}
	if headHash(t, repo) != headBefore {
		t.Error("HEAD changed although the version file was already committed")
	}
	if amends := amendReflogCount(t, repo); amends != 0 {
		t.Errorf("amends = %d, want 0 (fold-in unnecessary)", amends)
	}
}

// TestRunOnUnbornBranch covers initialization on a brand-new repository:
// there is nothing to anchor yet, so lazyver must store an empty lastHash
// instead of failing.
func TestRunOnUnbornBranch(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t) // zero commits

	version, err := Run(statefile.KindSemver, repo, Options{})
	if err != nil {
		t.Fatalf("Run() on unborn branch error = %v", err)
	}
	if version != "v0.0.0" {
		t.Errorf("version = %q, want v0.0.0", version)
	}
	state := loadState(t, repo)
	if state.LastHash != "" {
		t.Errorf("lastHash = %q, want empty on unborn branch", state.LastHash)
	}
}

// TestHookInitializesOnFirstCommit is the chicken-and-egg regression test:
// on a fresh repository the very first commit has no HEAD to resolve while
// the commit-msg hook runs, and it must still succeed end to end.
func TestHookInitializesOnFirstCommit(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t) // zero commits

	bumpCycle(t, repo, "feat: very first commit", false)

	state := loadState(t, repo)
	if state.Version != "v0.1.0" {
		t.Errorf("version = %q, want v0.1.0", state.Version)
	}
	if !headContains(t, repo, statefile.FileName) {
		t.Error("version file did not travel inside the first commit")
	}
	if err := HandlePostCommit(repo); err != nil {
		t.Fatalf("HandlePostCommit() error = %v", err)
	}
	if amends := amendReflogCount(t, repo); amends != 0 {
		t.Errorf("amends = %d, want 0 (file already folded by index staging)", amends)
	}

	status, _ := exec.Command("git", "-C", repo, "status", "--porcelain").CombinedOutput()
	if strings.TrimSpace(string(status)) != "" {
		t.Errorf("working tree dirty after first-commit cycle:\n%s", status)
	}

	// Reconciliation must not recount the hook-bumped commit.
	version, err := Run(statefile.KindSemver, repo, Options{})
	if err != nil {
		t.Fatalf("reconcile Run() error = %v", err)
	}
	if version != "v0.1.0" {
		t.Errorf("version after reconcile = %q, want v0.1.0", version)
	}
}

// TestHandlePostCommitNeverAmendsPublished ensures a pushed commit is never
// rewritten, even when the version file is missing from it.
func TestHandlePostCommitNeverAmendsPublished(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: base")
	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil {
		t.Fatal(err)
	}
	bumpCycle(t, repo, "fix: pushed", true)
	run(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")

	before := headHash(t, repo)
	if err := HandlePostCommit(repo); err != nil {
		t.Fatal(err)
	}
	if headHash(t, repo) != before {
		t.Error("a published commit was amended")
	}
}

// TestRunRefusesForeignHook ensures a failed install leaves no version file.
func TestRunRefusesForeignHook(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: base")
	hook := filepath.Join(repo, ".git", "hooks", "commit-msg")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho mine\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(statefile.KindSemver, repo, Options{}); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Errorf("Run() error = %v, want a refusal", err)
	}
	if state, err := statefile.Load(repo); state != nil || err != nil {
		t.Errorf("state = %+v, err = %v, want none", state, err)
	}
}

// TestInvalidInput ensures bad input is reported by every entry point, so the
// hooks stop the commit instead of writing a wrong version.
func TestInvalidInput(t *testing.T) {
	gitAvailable(t)
	if _, err := Run("calver", newRepo(t), Options{}); err == nil {
		t.Error("Run() with an unknown kind = nil error")
	}
	if err := HandleHookMessage(newRepo(t), filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("HandleHookMessage() without a message file = nil error")
	}

	message := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	if err := os.WriteFile(message, []byte("fix: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	corrupt := newRepo(t)
	if err := os.WriteFile(filepath.Join(corrupt, statefile.FileName), []byte("major: [oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(statefile.KindSemver, corrupt, Options{}); err == nil {
		t.Error("Run() with a corrupt version file = nil error")
	}
	if err := HandleHookMessage(corrupt, message); err == nil {
		t.Error("HandleHookMessage() with a corrupt version file = nil error")
	}
	if err := HandlePostCommit(corrupt); err == nil {
		t.Error("HandlePostCommit() with a corrupt version file = nil error")
	}

	outside := t.TempDir()
	if err := statefile.Save(outside, &statefile.State{Kind: statefile.KindSemver}); err != nil {
		t.Fatal(err)
	}
	if err := HandleHookMessage(outside, message); err == nil {
		t.Error("HandleHookMessage() outside a repository = nil error")
	}
}

// TestRunWorksWithoutSkill ensures a skill that can't be written does not stop
// versioning.
func TestRunWorksWithoutSkill(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: base")
	blocked := filepath.Join(repo, ".claude", "skills", "lazyver", "SKILL.md")
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	if version, err := Run(statefile.KindSemver, repo, Options{}); err != nil || version != "v0.1.0" {
		t.Errorf("Run() = %q, %v, want v0.1.0", version, err)
	}
	if state := loadState(t, repo); state.Version != "v0.1.0" {
		t.Errorf("saved version = %q, want v0.1.0", state.Version)
	}
}

// TestRunFromSubdirectory ensures everything is written at the repository
// root, and that a later run from the root uses the same version file.
func TestRunFromSubdirectory(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: base")
	sub := filepath.Join(repo, "some", "folder")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	if version, err := Run(statefile.KindSemver, sub, Options{}); err != nil || version != "v0.1.0" {
		t.Fatalf("Run() = %q, %v, want v0.1.0", version, err)
	}
	if entries, err := os.ReadDir(sub); err != nil || len(entries) != 0 {
		t.Errorf("files written in the subdirectory: %v (err = %v)", entries, err)
	}
	loadState(t, repo)
	if !hookInstalled(t, repo) {
		t.Error("hook not installed at the root")
	}
	if _, err := os.Stat(filepath.Join(repo, ".claude", "skills", "lazyver", "SKILL.md")); err != nil {
		t.Errorf("skill not installed at the root: %v", err)
	}

	commit(t, repo, "fix: more")
	if version, err := Run(statefile.KindSemver, repo, Options{}); err != nil || version != "v0.1.1" {
		t.Errorf("Run() from the root = %q, %v, want v0.1.1", version, err)
	}
}

// snapshot returns the content of every file under dir, hooks included.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestRunSkillChoice asks once; afterwards the installed files, or a saved
// "none", are the answer.
func TestRunSkillChoice(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: first")

	cancelled := errors.New("cancelled")
	before := snapshot(t, repo)
	_, err := Run(statefile.KindSemver, repo, Options{AskSkills: func() ([]string, error) { return nil, cancelled }})
	if !errors.Is(err, cancelled) || !maps.Equal(before, snapshot(t, repo)) {
		t.Fatalf("Run() error = %v, want the cancellation and no change", err)
	}

	asked := 0
	answer := func(skills ...string) Options {
		return Options{AskSkills: func() ([]string, error) {
			asked++
			return append([]string{}, skills...), nil
		}}
	}
	for _, step := range []struct {
		name  string
		opts  Options
		asked int
		want  []string
		saved string
	}{
		{"answer", answer("claude"), 1, []string{"claude"}, ""},
		{"not asked again", answer("agents"), 1, []string{"claude"}, ""},
		{"no terminal", Options{}, 1, []string{"claude"}, ""},
		{"switch", Options{Skills: []string{"agents"}}, 1, []string{"agents"}, ""},
		{"refuse", Options{Skills: []string{}}, 1, nil, statefile.SkillsNone},
		{"refusal remembered", answer("claude"), 1, nil, statefile.SkillsNone},
		{"change of mind", Options{Skills: []string{"claude"}}, 1, []string{"claude"}, ""},
	} {
		if version, err := Run(statefile.KindSemver, repo, step.opts); err != nil || version != "v0.1.0" {
			t.Fatalf("%s: Run() = %q, %v, want v0.1.0", step.name, version, err)
		}
		if got := skill.Installed(repo); asked != step.asked || !slices.Equal(got, step.want) || loadState(t, repo).Skills != step.saved {
			t.Errorf("%s: asked %d times, installed %v, saved %q; want %d, %v, %q",
				step.name, asked, got, loadState(t, repo).Skills, step.asked, step.want, step.saved)
		}
	}
}

// TestDryRun ensures the changes are described but never made.
func TestDryRun(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	commit(t, repo, "feat: first")

	check := func(opts Options, version string, wants ...string) {
		t.Helper()
		var out strings.Builder
		opts.DryRun = &out
		before := snapshot(t, repo)
		got, err := Run(statefile.KindSemver, repo, opts)
		if err != nil || got != version {
			t.Fatalf("Run() = %q, %v, want %s", got, err, version)
		}
		if !maps.Equal(before, snapshot(t, repo)) {
			t.Error("the dry run changed the repository")
		}
		for _, want := range wants {
			if !strings.Contains(out.String(), want+"\n") {
				t.Errorf("missing %q in:\n%s", want, out.String())
			}
		}
	}

	ask := func() ([]string, error) { t.Error("the dry run asked a question"); return nil, nil }
	check(Options{AskSkills: ask}, "v0.1.0", "version: v0.1.0 (new)", "would create .lazyver.yaml",
		"would create .git/hooks/commit-msg", "would create .git/hooks/post-commit",
		"would create .claude/skills/lazyver/SKILL.md", "would create .agents/skills/lazyver/SKILL.md")

	if _, err := Run(statefile.KindSemver, repo, Options{}); err != nil {
		t.Fatal(err)
	}
	check(Options{}, "v0.1.0", "version: v0.1.0 (unchanged)", "nothing to change")

	commit(t, repo, "fix: second")
	check(Options{Skills: []string{"claude"}}, "v0.1.1", "version: v0.1.0 -> v0.1.1",
		"would update .lazyver.yaml", "would remove .agents/skills/lazyver/SKILL.md")
}

// TestRunPendingWithUntypedCommits reproduces a real upgrade: the hook counted
// commits with untyped ones in between, and a later run counted the oldest of
// them twice.
func TestRunPendingWithUntypedCommits(t *testing.T) {
	gitAvailable(t)
	repo := newRepo(t)
	for _, message := range []string{"Scaffold", "docs: readme", "Add sign-in", "Add forwards", "fix: login"} {
		commit(t, repo, message)
	}
	state := &statefile.State{Version: "v0.1.1", Minor: 1, Patch: 1, Kind: statefile.KindSemver, PendingCount: 2}
	if err := statefile.Save(repo, state); err != nil {
		t.Fatal(err)
	}
	before := loadState(t, repo)
	if version, err := Run(statefile.KindSemver, repo, Options{}); err != nil || version != "v0.1.1" {
		t.Errorf("Run() = %q, %v, want v0.1.1", version, err)
	}
	if after := loadState(t, repo); !after.Last.Equal(before.Last) {
		t.Error("the version file was rewritten without a new version")
	}
	// A commit the hook did not see, older than the pending ones, still counts.
	if err := statefile.Save(repo, &statefile.State{Version: "v0.0.1", Patch: 1, Kind: statefile.KindSemver, PendingCount: 1}); err != nil {
		t.Fatal(err)
	}
	if version, err := Run(statefile.KindSemver, repo, Options{}); err != nil || version != "v0.1.0" {
		t.Errorf("Run() = %q, %v, want v0.1.0", version, err)
	}
}
