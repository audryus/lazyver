// Package app orchestrates lazyver's workflows on top of the lower-level
// packages: git access, message classification, state persistence and hook
// management.
//
// Two entry points exist:
//
//   - Run: invoked by the CLI commands "lazyver semver" and "lazyver lazy".
//     It initializes the control file when missing (reading the full commit
//     history once) and afterwards only inspects commits newer than the
//     stored hash. It also (re)installs the git hooks and the agent skill on
//     every run.
//
//   - HandleHookMessage: invoked by the commit-msg hook itself. It applies a
//     single bump based on the message being committed, marks the state as
//     pending and stages the version file so it travels with the commit.
package app

import (
	"fmt"
	"io"
	"os"

	"github.com/audryus/lazyver/internal/calculator"
	"github.com/audryus/lazyver/internal/gitrepo"
	"github.com/audryus/lazyver/internal/hookmgr"
	"github.com/audryus/lazyver/internal/skill"
	"github.com/audryus/lazyver/internal/statefile"
)

// Options adjusts Run. The zero value never asks anything.
type Options struct {
	// Skills replaces the installed agent skills (see skill.Names). Nil keeps
	// them; an empty list means no skill.
	Skills []string
	// AskSkills asks the user which skills to install. It is only called when
	// none is installed and the user never refused them. Nil means nobody can
	// answer. An error stops Run before it changes anything.
	AskSkills func() ([]string, error)
	// DryRun, when set, receives a description of what Run would do. Nothing
	// is written to the repository and nothing is asked.
	DryRun io.Writer
}

// Run synchronizes the version file of the repository containing dir (the root
// or any subdirectory) using the given versioning kind,
// installs the git hooks and the agent skill, and returns the current version
// string (e.g. "v1.2.3").
//
// Behaviour:
//
//   - When no ".lazyver.yaml" exists, the full repository history is read
//     once and the version is computed from scratch (initialization).
//   - When the file exists, only commits after the stored hash are examined.
//     If the previous operation was a hook-driven bump (pending flag), the
//     very first of those commits is skipped because it was already counted.
//   - The hook is installed/refreshed unconditionally so the binary path is
//     always up to date.
//   - The skill teaching AI agents the commit format is written to the
//     working tree but not staged: committing it is up to the user. The
//     installed files are the user's choice of skills; only "none" is saved
//     in the version file.
func Run(kind, dir string, opts Options) (string, error) {
	kind, err := calculator.NormalizeKind(kind)
	if err != nil {
		return "", err
	}
	// The version file, hooks and skill belong at the root, even when lazyver
	// runs from a subdirectory.
	root, err := gitrepo.Root(dir)
	if err != nil {
		return "", fmt.Errorf("%q is not inside a git working tree: %w", dir, err)
	}
	dir = root

	state, err := statefile.Load(dir)
	if err != nil {
		return "", err
	}

	// dirty tracks whether the state materially changed and therefore must
	// be persisted. Pure bookkeeping (zeroing pendingCount, advancing
	// lastHash with no new commits to apply) is deferred to the next hook
	// invocation, so a manual run never leaves the working tree dirty.
	dirty := false
	previous := ""
	var changes []string

	if state == nil {
		state, err = initialize(dir, kind)
		if err != nil {
			return "", err
		}
		dirty = true
	} else {
		if state.Kind != "" && state.Kind != kind {
			return "", fmt.Errorf("repository initialized with kind %q; refusing to run with %q (delete %s to reset)",
				state.Kind, kind, statefile.FileName)
		}
		previous = state.Version
		if err := increment(dir, state); err != nil {
			return "", err
		}
		dirty = state.Version != previous
	}

	skills, chosen, err := chooseSkills(dir, state.Skills == statefile.SkillsNone, opts)
	if err != nil {
		return "", err
	}
	if chosen {
		saved := ""
		if len(skills) == 0 {
			saved = statefile.SkillsNone
		}
		dirty = dirty || state.Skills != saved
		state.Skills = saved
	}
	dryRun := opts.DryRun != nil

	hookChanges, err := installHook(dir, dryRun)
	if err != nil {
		return "", err
	}
	if dirty {
		action := "update "
		if previous == "" {
			action = "create "
		}
		changes = append(changes, action+statefile.FileName)
		if !dryRun {
			if err := statefile.Save(dir, state); err != nil {
				return "", err
			}
		}
	}
	changes = append(changes, hookChanges...)
	// The skill only helps AI agents; versioning works without it.
	skillChanges, err := skill.Install(dir, state.Kind, skills, dryRun)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lazyver: warning: AI agent skill not installed: %v\n", err)
	}
	if chosen {
		removed, err := skill.RemoveOthers(dir, skills, dryRun)
		if err != nil {
			fmt.Fprintf(os.Stderr, "lazyver: warning: AI agent skill not removed: %v\n", err)
		}
		skillChanges = append(skillChanges, removed...)
	}
	if dryRun {
		describe(opts.DryRun, previous, state.Version, append(changes, skillChanges...))
	}
	return state.Version, nil
}

// describe writes the result of a dry run to w.
func describe(w io.Writer, previous, version string, changes []string) {
	switch previous {
	case "":
		fmt.Fprintf(w, "version: %s (new)\n", version)
	case version:
		fmt.Fprintf(w, "version: %s (unchanged)\n", version)
	default:
		fmt.Fprintf(w, "version: %s -> %s\n", previous, version)
	}
	for _, change := range changes {
		fmt.Fprintf(w, "would %s\n", change)
	}
	if len(changes) == 0 {
		fmt.Fprintln(w, "nothing to change")
	}
}

// chooseSkills decides which skills to install: the ones in opts, the ones
// already in the repository, or the user's answer. refused tells that the user
// said "none" before. chosen tells whether the user decided just now. When
// nobody can answer, every skill is installed.
func chooseSkills(dir string, refused bool, opts Options) (skills []string, chosen bool, err error) {
	if opts.Skills != nil {
		return opts.Skills, true, nil
	}
	if installed := skill.Installed(dir); len(installed) > 0 || refused {
		return installed, false, nil
	}
	if opts.AskSkills == nil {
		return skill.Names(), false, nil
	}
	if opts.DryRun != nil {
		fmt.Fprintln(opts.DryRun, "would ask which AI agents get the skill (all are listed below)")
		return skill.Names(), false, nil
	}
	skills, err = opts.AskSkills()
	return skills, err == nil, err
}

// HandleHookMessage is the entry point used by the commit-msg hook. It reads
// the commit message from messageFile (the path git passes as $1), applies
// exactly one version bump for it and marks the state pending. The bumped
// version file is staged right away, but git has already snapshotted the
// tree by the time commit-msg runs, so the staged copy only reaches the
// commit through the post-commit amend (HandlePostCommit) — verified
// empirically: ls-tree HEAD shows no version file until the amend lands.
//
// If the repository was never initialized, initialization happens first so
// that even the very first commit of a brand-new repository gets a correct
// baseline version (an unborn branch is tolerated).
func HandleHookMessage(dir, messageFile string) error {
	data, err := os.ReadFile(messageFile)
	if err != nil {
		return fmt.Errorf("read commit message file: %w", err)
	}
	message := string(data)

	state, err := statefile.Load(dir)
	if err != nil {
		return err
	}
	if state == nil {
		if state, err = initialize(dir, statefile.KindSemver); err != nil {
			return err
		}
	} else if !gitrepo.IsRepository(dir) {
		return fmt.Errorf("%q is not inside a git working tree", dir)
	}

	bumped := false
	switch state.Kind {
	case statefile.KindLazy:
		calculator.ApplyLazy(state, 1)
		bumped = true
	default:
		bumped = calculator.ApplySemVerSingle(state, message)
	}

	if bumped {
		// The commit being created does not have a hash yet; counting it
		// as pending tells the post-commit hook to anchor the state at the
		// rewritten HEAD once this commit exists (and, defensively, to fold
		// the version file in when it missed the commit).
		state.PendingCount++
	}
	if err := statefile.Save(dir, state); err != nil {
		return err
	}
	return gitrepo.StageFile(dir, statefile.FileName)
}

// HandlePostCommit is the entry point used by the post-commit hook. When a
// bump is pending (set by the commit-msg phase), it amends HEAD so the
// version file becomes part of the commit that triggered it.
//
// It deliberately does NOT rewrite the state file afterwards: the file staged
// before the amend already carries the correct bump, and saving different
// content would either dirty the working tree or require another amend whose
// own post-commit run would see stale state again. Reconciliation of
// lastHash/pendingCount happens on the next Run.
//
// Safety rules:
//   - nothing happens when no bump is pending;
//   - nothing happens when HEAD already contains a byte-identical version
//     file. This is what bounds the cycle: the ordinary staging during
//     commit-msg usually puts the file in the commit directly, and when the
//     defensive amend does run, its own post-commit invocation finds the
//     file already folded in and returns — no infinite amend recursion;
//   - the amend is skipped when HEAD is already reachable from a remote,
//     i.e. the commit was pushed — rewriting public history is never done.
func HandlePostCommit(dir string) error {
	state, err := statefile.Load(dir)
	if err != nil || state == nil || state.PendingCount == 0 {
		return err
	}
	// Never rewrite commits that are already public.
	if gitrepo.IsPublished(dir) {
		return nil
	}
	// Break the amend/post-commit recursion: once HEAD carries the very same
	// version file, either the index staging during commit-msg already
	// included it or a previous post-commit run folded it in — there is
	// nothing left to do.
	if gitrepo.HeadContainsFile(dir, statefile.FileName) {
		return nil
	}
	if err := gitrepo.StageFile(dir, statefile.FileName); err != nil {
		return err
	}
	if err := gitrepo.AmendHead(dir); err != nil {
		return fmt.Errorf("amend commit to include %s: %w", statefile.FileName, err)
	}
	return nil
}

// initialize performs the one-time full-history scan: every commit message
// since the beginning of the repository is replayed through the chosen
// strategy and the resulting state is anchored at the current HEAD.
func initialize(dir, kind string) (*statefile.State, error) {
	// An unborn branch (brand-new repository, e.g. during the commit-msg
	// phase of its very first commit) cannot resolve HEAD yet. Anchoring is
	// then deferred: lastHash stays empty and is recorded on the next
	// reconciliation instead of failing the whole operation.
	headHash, _ := gitrepo.HeadHash(dir)

	commits, err := gitrepo.CommitsBetween(dir, "")
	if err != nil {
		return nil, err
	}

	state := &statefile.State{Kind: kind}
	messages := make([]string, 0, len(commits))
	for _, c := range commits {
		messages = append(messages, c.Message)
	}

	switch kind {
	case statefile.KindLazy:
		calculator.ApplyLazy(state, len(commits))
	default:
		calculator.ApplySemVer(state, messages)
	}

	state.LastHash = headHash
	state.PendingCount = 0
	state.Version = state.Format()
	return state, nil
}

// increment brings an existing state up to date, in memory, by inspecting only
// the commits created after state.LastHash. The state needs saving only when
// the version changed: otherwise the next run reaches the same result again.
func increment(dir string, state *statefile.State) error {
	commits, err := gitrepo.CommitsBetween(dir, state.LastHash)
	if err != nil {
		return err
	}
	messages := make([]string, 0, len(commits))
	for _, c := range commits {
		messages = append(messages, c.Message)
	}
	messages = dropPending(messages, state.Kind, state.PendingCount)

	switch state.Kind {
	case statefile.KindLazy:
		calculator.ApplyLazy(state, len(messages))
	default:
		calculator.ApplySemVer(state, messages)
	}

	headHash, err := gitrepo.HeadHash(dir)
	if err != nil {
		return fmt.Errorf("resolve HEAD: %w", err)
	}
	state.LastHash = headHash
	state.PendingCount = 0
	return nil
}

// dropPending removes from messages (oldest first) the most recent commits the
// hook already counted. pending counts only commits that bumped the version, so
// the ones that never bump must not use it up: that would leave an older,
// already counted commit in the list.
func dropPending(messages []string, kind string, pending int) []string {
	end := len(messages)
	for end > 0 && pending > 0 {
		end--
		if kind == statefile.KindLazy || calculator.ApplySemVerSingle(new(statefile.State), messages[end]) {
			pending--
		}
	}
	return messages[:end]
}

// installHook delegates to hookmgr, resolving the running binary path so
// the generated script keeps working even after `go install` upgrades move
// the binary around.
func installHook(dir string, dryRun bool) ([]string, error) {
	binaryPath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve lazyver executable path: %w", err)
	}
	return hookmgr.Install(dir, binaryPath, dryRun)
}
