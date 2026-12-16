---
name: lazyver
description: Commit message format and git hook behavior for this repository. Read before running any git commit, amend, squash or merge here, or when .lazyver.yaml changes.
---
<!-- installed by lazyver: remove this line to keep your own edits -->

# Committing in this repository

This repository uses [lazyver](https://github.com/audryus/lazyver). Its git
hooks set the project version from each commit and store it in `.lazyver.yaml`.

## Message format

```text
type(optional scope): short title

Optional body: what changed and why.
```

- **Leave a blank line after the title.** Without it, git joins the body to
  the title, and `git log --oneline` shows it all as one long line.
- Keep the title on one line, ideally under 72 characters.
- For a message with a body, pass the title and body as separate `-m` flags;
  git adds the blank line between them:

```sh
git commit -m "fix: handle empty config file" -m "Loading an empty file crashed. Use the defaults instead."
```

## How the version changes

This repository uses `semver` mode: the message decides the bump.

| Message | Bump |
|---|---|
| `type!:` or `type(scope)!:`, or a line starting with `BREAKING CHANGE:` | major |
| `feat`, `chore`, `build`, `docs`, `ci`, `test`, `style` | minor |
| `fix`, `perf`, `revert`, `refactor` | patch |
| anything else | none |

- Choose the type that describes the change. Use a major bump only for a real
  breaking change.
- Put one logical change in each commit: a commit bumps the version once.
- Types match by prefix, even without a colon: `testing notes` counts as
  `test`. For no bump, start the title with a word that does not begin with a
  type, such as `wip`.

## What the hooks do

- `commit-msg` reads the message, updates `.lazyver.yaml` and stages it.
- `post-commit` amends the new commit to include `.lazyver.yaml`. **The commit
  hash can change**, so get it from `git rev-parse HEAD`, not from the output
  of `git commit`.

## Rules

- Do not edit `.lazyver.yaml` or bump the version by hand. It is normal for
  that file to appear in your commit.
- Do not use `--no-verify`: it skips the version bump.
- Avoid `git commit --amend`: it runs the hook again and can bump the version
  a second time. Get the message right the first time.
