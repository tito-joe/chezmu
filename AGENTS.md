# AGENTS.md

Notes for AI coding agents (and humans) working on chezmu.

## What this is

chezmu is a tiny chezmoi-like dotfile tool: one static Go binary that backs up
dotfiles into a git-versioned folder (`chezmu backup`) and restores them from a
repo or directory (`chezmu <repo>`). See README.md for user-facing behaviour.

## Layout

- `chezmu.go`: all the code, one file, `package main`.
- `test.sh`: end-to-end tests against the built binary.
- `Taskfile.yml`: build/vet/test/install tasks; `Makefile` is a fallback.
- `.github/workflows/build.yml`: CI, runs `task ci`.
- `archive/`: the original C version. Reference only: do not edit or build it.

## Commands

    task build      # CGO_ENABLED=0 static binary ./chezmu
    task vet        # gofmt check + go vet
    task test       # build, then ./test.sh
    task ci         # vet + test, same as CI

Run `task ci` before saying a change is done.

## Rules

- Keep it one static binary: `CGO_ENABLED=0`, no cgo, few dependencies.
  Ask before adding a new module to go.mod.
- Run git and brew via `os/exec` with an argument list, never through a shell
  or `script.Exec` (it splits like a shell and breaks paths with spaces).
- `backup` must never push, and must never copy secrets. When touching the
  secret filter, only make it stricter, and add a case to `test.sh`.
- Restores write through a temp file + rename; keep that.
- Every new flag or behaviour gets a `test.sh` case and a README line.
- Tests must use temp directories, never the real `$HOME`.
- No `.c` files in the repo root (Go refuses to build with them there).
