// Package skill installs an agent skill into repositories managed by lazyver.
// AI coding agents do not know lazyver, so the skill tells them which commit
// message format to use and what the git hooks do to their commits.
package skill

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/audryus/lazyver/internal/commitmsg"
	"github.com/audryus/lazyver/internal/statefile"
)

// Marker identifies skill files written by lazyver. An existing file without
// it belongs to the user and is never replaced.
const Marker = "<!-- installed by lazyver: remove this line to keep your own edits -->"

// Target is a place where the skill can be installed.
type Target struct {
	Name  string // Identifies the target in --skills.
	Label string // Describes the target to the user.
	path  string // Skill file, relative to the repository root.
}

// Targets lists every supported target.
var Targets = []Target{
	{"claude", "Claude Code (.claude/skills)", filepath.Join(".claude", "skills", "lazyver", "SKILL.md")},
	{"agents", "Other AI agents (.agents/skills)", filepath.Join(".agents", "skills", "lazyver", "SKILL.md")},
}

// None is the --skills value that selects no target.
const None = "none"

// Names returns the name of every target.
func Names() []string {
	names := make([]string, 0, len(Targets))
	for _, t := range Targets {
		names = append(names, t.Name)
	}
	return names
}

// Parse validates names typed by the user and returns them without duplicates,
// in the order of Targets. None alone gives an empty, non-nil list.
func Parse(names []string) ([]string, error) {
	if len(names) == 1 && names[0] == None {
		return []string{}, nil
	}
	if err := checkNames(names); err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no skill given (use %s or %s)", strings.Join(Names(), ", "), None)
	}
	parsed := []string{}
	for _, name := range Names() {
		if slices.Contains(names, name) {
			parsed = append(parsed, name)
		}
	}
	return parsed, nil
}

// checkNames reports the first name that is not a target.
func checkNames(names []string) error {
	for _, name := range names {
		if !slices.Contains(Names(), name) {
			return fmt.Errorf("unknown skill %q (use %s or %s)", name, strings.Join(Names(), ", "), None)
		}
	}
	return nil
}

// Installed returns the names of the targets that have a skill file in
// repoPath, whether lazyver or the user wrote it.
func Installed(repoPath string) []string {
	var names []string
	for _, t := range Targets {
		if _, err := os.Stat(filepath.Join(repoPath, t.path)); err == nil {
			names = append(names, t.Name)
		}
	}
	return names
}

//go:embed SKILL.md.tmpl
var source string

var skillTemplate = template.Must(template.New("skill").Parse(source))

// Render returns the skill for the given versioning kind. The output depends
// only on the kind, so reinstalling does not create changes to commit.
func Render(kind string) ([]byte, error) {
	var out bytes.Buffer
	err := skillTemplate.Execute(&out, struct {
		Marker, Minor, Patch string
		Lazy                 bool
	}{
		Marker: Marker,
		Minor:  codeList(commitmsg.MinorTypes()),
		Patch:  codeList(commitmsg.PatchTypes()),
		Lazy:   kind == statefile.KindLazy,
	})
	if err != nil {
		return nil, fmt.Errorf("render skill: %w", err)
	}
	return out.Bytes(), nil
}

// Install writes the skill to the named targets under repoPath. Files
// carrying Marker are refreshed; files without it are left untouched. Unlike
// a foreign git hook, a foreign skill is not an error: versioning works
// without it. The locations are independent: when one fails, the others are
// still written and all errors are returned together. It returns the changes
// made; with dryRun they are only described.
func Install(repoPath, kind string, names []string, dryRun bool) ([]string, error) {
	content, err := Render(kind)
	if err != nil {
		return nil, err
	}
	var changes []string
	errs := []error{checkNames(names)}
	for _, t := range Targets {
		if slices.Contains(names, t.Name) {
			action, err := installFile(filepath.Join(repoPath, t.path), content, dryRun)
			if action != "" {
				changes = append(changes, action+" "+filepath.ToSlash(t.path))
			}
			errs = append(errs, err)
		}
	}
	return changes, errors.Join(errs...) // nil when every location succeeded
}

// RemoveOthers deletes the skill from every target not in names. Files without
// Marker belong to the user and stay. It returns the changes made; with dryRun
// they are only described.
func RemoveOthers(repoPath string, names []string, dryRun bool) ([]string, error) {
	var changes []string
	var errs []error
	for _, t := range Targets {
		if !slices.Contains(names, t.Name) {
			removed, err := removeFile(filepath.Join(repoPath, t.path), dryRun)
			if removed {
				changes = append(changes, "remove "+filepath.ToSlash(t.path))
			}
			errs = append(errs, err)
		}
	}
	return changes, errors.Join(errs...)
}

// removeFile deletes the skill at path when lazyver wrote it, together with
// its folder when nothing else is inside.
func removeFile(path string, dryRun bool) (removed bool, err error) {
	current, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read skill: %w", err)
	}
	if !bytes.Contains(current, []byte(Marker)) {
		return false, nil
	}
	if dryRun {
		return true, nil
	}
	if err := os.Remove(path); err != nil {
		return false, fmt.Errorf("remove skill: %w", err)
	}
	_ = os.Remove(filepath.Dir(path)) // Fails, as intended, when not empty.
	return true, nil
}

// installFile writes content to path unless the file there is already up to
// date or belongs to the user. It returns "create", "update" or "" (no change).
func installFile(path string, content []byte, dryRun bool) (action string, err error) {
	action = "update"
	current, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
		action = "create"
	case err != nil:
		return "", fmt.Errorf("read skill: %w", err)
	case !bytes.Contains(current, []byte(Marker)), bytes.Equal(current, content):
		return "", nil
	}
	if dryRun {
		return action, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("create skill dir: %w", err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return "", fmt.Errorf("write skill: %w", err)
	}
	return action, nil
}

// codeList formats items as comma-separated inline code.
func codeList(items []string) string {
	return "`" + strings.Join(items, "`, `") + "`"
}
