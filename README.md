# chezmu

[![build](https://github.com/tito-joe/chezmu/actions/workflows/build.yml/badge.svg)](https://github.com/tito-joe/chezmu/actions/workflows/build.yml)

A tiny take on [chezmoi](https://www.chezmoi.io/): one static Go binary that
**backs up** your dotfiles into a git-versioned folder, **restores** them
from a repo, and **syncs** either way with one command. No templates, no encryption, no state database.

## Install

Needs Go 1.26+ to build, and git at runtime.

    git clone https://github.com/tito-joe/chezmu.git && cd chezmu
    task build          # or: make
    task install        # copies to ~/.local/bin (override with PREFIX=...)

Without [Task](https://taskfile.dev): `CGO_ENABLED=0 go build -o chezmu .`

## Back up

Only your login shell's files are picked (zsh user: `.zshrc`, `.zprofile`...,
not `.bashrc`); chezmu reads it from the system, not from `$SHELL`.

**Prezto and Oh My Zsh** are detected for zsh users. Their config is copied,
and the framework clone itself is recorded (URL + commit) and re-cloned on
restore. **Symlinks** to files inside `$HOME` are followed: the real file's
content is backed up (Prezto keeps `~/.zprofile` etc. as links into
`~/.zprezto/runcoms`). Links to folders, outside `$HOME` or broken are skipped.

Copies the common dotfiles (bash/zsh/fish, tmux, terminals, git, npm/cargo/pip,
vim/nvim/emacs/VS Code) into `~/dotfiles`, then makes a git commit. The first
run asks which folder to use (Enter keeps `~/dotfiles`) and remembers the answer.

    chezmu backup -n -v      # preview; nothing is written
    chezmu backup            # copy, then git commit
    chezmu backup -a         # every top-level dotfile instead of the common list
    chezmu backup -s ~/dotfiles .config/nvim .zshrc   # chosen folder, only these paths

`backup` skips:

- secrets: `.ssh`, `.aws`, `.gnupg`, tokens, keys, and any file whose content
  has `token:`, `password:`, a private key...
- caches, history, nested git clones, heavy stores (`.pnpm-store`, `.claude/plugins`...)
- files over 1 MiB (change with `-m KiB`)

**File list:** after the first backup in a terminal, chezmu asks once whether
to keep a `README.md` in the backup folder that lists the backed-up files as a
tree (names as in `$HOME`, e.g. `.zshrc`). It remembers the answer; turn it on
later with `chezmu add-readme`. Restore never copies that README into `$HOME`.

**Git:** a new backup folder becomes a git repo only if you have a global git
name/email; in a terminal chezmu asks first (`[Y/n]`). Without an identity it
backs up the files unversioned and tells you how to set one.

Use `-v` to see each skip. It never pushes; `-G` skips the git commit. Files
removed from `$HOME` stay in the backup (git history keeps them anyway).

> The secret check is a heuristic. Read the `-n -v` output before you add a remote.

## Restore

    chezmu https://example.com/me/dotfiles.git    # clone/update, apply to $HOME
    chezmu -n -v <repo>                           # dry run, list changes
    chezmu -t /tmp/home -b main <repo>            # other target / branch

- Shallow clone (`--depth 1`) into `~/.local/share/chezmu/src`; later runs fetch and reset.
- A plain local directory (no `.git`) is used as the source directly.
- Names: `dot_x` → `.x`, `private_` → dir 0700, `executable_` → +x (combinable).
- Skipped: `.git`, `README*`, `LICENSE*`, names listed in `.chezmu-ignore`.
- Files with identical content are not rewritten; writes go through a temp file + rename.
- Not handled: restoring symlinks (followed links come back as regular files), templates, `exact_`, deleting files removed from the repo.

## Sync

One command for both directions, using your saved backup folder:

    chezmu where ~/dotfiles   # set the backup folder (run `chezmu where` to show it)
    chezmu sync               # asks: 1) backup  $HOME -> folder, 2) restore  folder -> $HOME
    chezmu sync backup        # no question, for scripts and cron
    chezmu sync restore

Plain `chezmu sync` needs a terminal to ask; in scripts, name the direction.

## For AI agents

[`skills/chezmu/SKILL.md`](skills/chezmu/SKILL.md) teaches a coding agent
(Claude Code and others that read SKILL.md) to use chezmu safely: preview
first, never push. Install it for Claude Code:

    mkdir -p ~/.claude/skills/chezmu
    curl -fsSL https://raw.githubusercontent.com/tito-joe/chezmu/main/skills/chezmu/SKILL.md \
      -o ~/.claude/skills/chezmu/SKILL.md

## Development

    task --list     # all tasks
    task vet        # gofmt check + go vet
    task test       # build, then run ./test.sh end to end
    task ci         # what the GitHub pipeline runs

Pull requests are welcome. Run `task ci` before you open one.

## Why

The original idea: a faster, simpler chezmoi. Download or clone your dotfiles
into a target folder. It started as a plain C program (kept in
[`archive/`](archive/)) and is now a single Go binary.

## License

See [LICENSE](LICENSE).
