package lazyver

import (
	"fmt"

	"github.com/audryus/lazyver/internal/app"
	"github.com/audryus/lazyver/internal/prompt"
	"github.com/audryus/lazyver/internal/skill"
	"github.com/audryus/lazyver/internal/statefile"
	"github.com/spf13/cobra"
)

// pathFlag is shared by the semver and lazy commands and holds the target
// repository directory.
var pathFlag string

// printFlag controls whether the computed version is written to stdout.
var printFlag bool

// dryRunFlag shows the changes instead of making them.
var dryRunFlag bool

// skillsFlag holds the agent skills given with --skills.
var skillsFlag []string

// runOptions turns the flags into run options. Without the flag, the user is
// asked when a terminal is available.
func runOptions(cmd *cobra.Command) (app.Options, error) {
	var opts app.Options
	if dryRunFlag {
		opts.DryRun = cmd.ErrOrStderr() // stdout only carries the version (-o).
	}
	if cmd.Flags().Changed("skills") {
		var err error
		opts.Skills, err = skill.Parse(skillsFlag)
		return opts, err
	}
	if prompt.Available() {
		opts.AskSkills = askSkills
	}
	return opts, nil
}

// askSkills lets the user pick the agent skills, all preselected.
func askSkills() ([]string, error) {
	var options []prompt.Option
	for _, t := range skill.Targets {
		options = append(options, prompt.Option{Value: t.Name, Label: t.Label, Checked: true})
	}
	return prompt.Checkboxes("Install the lazyver skill, which teaches AI agents your commit format, for:", options)
}

// newModeCmd builds a cobra command for one of the versioning modes
// ("semver" or "lazy"), reusing the shared flags and run logic. Both modes
// initialize the repository when no .lazyver.yaml exists, update it
// afterwards and (re)install the commit-msg hook.
func newModeCmd(kind, alias, short string) *cobra.Command {
	return &cobra.Command{
		Use:     kind,
		Aliases: []string{alias},
		Short:   short,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := runOptions(cmd)
			if err != nil {
				return err
			}
			version, err := app.Run(kind, pathFlag, opts)
			if err != nil {
				return err
			}
			if printFlag {
				fmt.Println(version)
			}
			return nil
		},
	}
}

// semverCmd bumps the version following conventional-commit message types.
var semverCmd *cobra.Command

// lazyCmd bumps the version based purely on the number of commits.
var lazyCmd *cobra.Command

func init() {
	semverCmd = newModeCmd(statefile.KindSemver, "s",
		"Version from conventional commit types (feat/fix/...)")
	semverCmd.Long = `Bump (or initialize) the version using conventional commit types.

Rules applied to each commit message not yet accounted for:
  major  "feat!:", "fix!:", any "<type>!:" or a footer "BREAKING CHANGE:"
  minor  feat, chore, build, docs, ci, test, style
  patch  fix, perf, revert, refactor
  none   anything else (e.g. "merge", "wip") — no bump

On the first run the whole history is scanned once and .lazyver.yaml is
created. Later runs only read commits newer than the stored hash. The
commit-msg hook is (re)installed so future commits bump the version
automatically, along with a "lazyver" skill that teaches AI agents the
commit message format. The first run in a terminal asks which agents get the
skill; use --skills to answer without the question or to change it later.

Examples:
  lazyver semver                     # update version in the current repo
  lazyver semver -o                  # also print the version, e.g. v1.2.3
  lazyver semver --dry-run           # only show what would change
  lazyver semver --path ../other     # operate on another repository`

	lazyCmd = newModeCmd(statefile.KindLazy, "l",
		"Version from the total commit count (lazy mode)")
	lazyCmd.Long = `Bump (or initialize) the version using the total commit count.

The flat commit count is split across the three version digits:
  hundreds -> major, tens -> minor, units -> patch
    5 commits -> v0.0.5     42 commits -> v0.4.2    339 commits -> v3.3.9

On the first run the whole history is counted once and .lazyver.yaml is
created. Later runs only count new commits. The commit-msg hook is
(re)installed so future commits bump the version automatically, along with
a "lazyver" skill that teaches AI agents the commit message format. The first
run in a terminal asks which agents get the skill; use --skills to answer
without the question or to change it later.

Examples:
  lazyver lazy                       # update version in the current repo
  lazyver lazy -o                    # also print the version, e.g. v0.4.2
  lazyver lazy --dry-run             # only show what would change
  lazyver lazy --path ../other       # operate on another repository`

	for _, c := range []*cobra.Command{semverCmd, lazyCmd} {
		c.Flags().StringVar(&pathFlag, "path", "./", "Path to the repository, or any folder inside it")
		c.Flags().BoolVarP(&printFlag, "output", "o", false, "Print the resulting version to stdout")
		c.Flags().StringSliceVar(&skillsFlag, "skills", nil,
			"AI agent skills to install: claude, agents or none (comma-separated)")
		c.Flags().BoolVar(&dryRunFlag, "dry-run", false, "Show what would change without writing anything")
	}

	rootCmd.AddCommand(semverCmd)
	rootCmd.AddCommand(lazyCmd)
	rootCmd.Version = resolvedVersion()
}
