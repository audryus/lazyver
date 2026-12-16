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
	"strings"
	"text/template"

	"github.com/audryus/lazyver/internal/commitmsg"
	"github.com/audryus/lazyver/internal/statefile"
)

// Marker identifies skill files written by lazyver. An existing file without
// it belongs to the user and is never replaced.
const Marker = "<!-- installed by lazyver: remove this line to keep your own edits -->"

// paths lists where the skill is written, relative to the repository root.
var paths = []string{
	filepath.Join(".claude", "skills", "lazyver", "SKILL.md"), // Claude Code
	filepath.Join(".agents", "skills", "lazyver", "SKILL.md"), // shared location read by other agents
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

// Install writes the skill to every location in paths under repoPath. Files
// carrying Marker are refreshed; files without it are left untouched. Unlike
// a foreign git hook, a foreign skill is not an error: versioning works
// without it. The locations are independent: when one fails, the others are
// still written and all errors are returned together.
func Install(repoPath, kind string) error {
	content, err := Render(kind)
	if err != nil {
		return err
	}
	var errs []error
	for _, rel := range paths {
		errs = append(errs, installFile(filepath.Join(repoPath, rel), content))
	}
	return errors.Join(errs...) // nil when every location succeeded
}

// installFile writes content to path unless the file there is already up to
// date or belongs to the user.
func installFile(path string, content []byte) error {
	current, err := os.ReadFile(path)
	switch {
	case err == nil && !bytes.Contains(current, []byte(Marker)):
		return nil
	case err == nil && bytes.Equal(current, content):
		return nil
	case err != nil && !os.IsNotExist(err):
		return fmt.Errorf("read skill: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create skill dir: %w", err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return fmt.Errorf("write skill: %w", err)
	}
	return nil
}

// codeList formats items as comma-separated inline code.
func codeList(items []string) string {
	return "`" + strings.Join(items, "`, `") + "`"
}
