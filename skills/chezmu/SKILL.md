---
name: chezmu
description: Back up, restore and sync the user's dotfiles with the chezmu CLI (a tiny chezmoi-like tool, one static Go binary). Use when the user asks to back up dotfiles, save their shell/editor config, restore dotfiles on a new machine, sync dotfiles, or set up chezmu.
---

# chezmu

chezmu copies dotfiles from `$HOME` into a git-versioned backup folder
(`backup`), copies them back (`apply` / `sync restore`), and never pushes.
Source: https://github.com/tito-joe/chezmu

## Before anything

1. Check it is installed: `command -v chezmu`. If not, tell the user how to
   install it (see the README) and stop; do not install it without asking.
2. Run `chezmu where` to see the backup folder, and `chezmu help` to see the
   detected environment and profile.

## Safety rules

- **Always preview first.** Run the command with `-n -v` (dry run, verbose),
  show the user the summary, and only run it for real after they agree.
- **Never push** the backup folder or add a git remote yourself. That is the
  user's choice; remind them to read the preview first.
- **The secret filter is a heuristic.** If the preview lists anything that
  looks like a credential (tokens, `.env`, keys, `credentials`), point it out
  and leave it out (pass explicit paths, or add it to `.chezmu-ignore`).
- **Restore overwrites files in `$HOME`.** Only restore from a repo or folder
  the user names and trusts; dotfiles can run code. Preview with `-n -v`, or
  use `-t /tmp/somedir` to test against a scratch home.
- Do not print the contents of backed-up files into the chat.

## Commands (non-interactive forms; agents have no terminal to answer prompts)

| Goal | Command |
|---|---|
| Show / set backup folder | `chezmu where` / `chezmu where ~/dotfiles` |
| List profiles | `chezmu init -l` |
| Set profile | `chezmu init -s ~/dotfiles zsh ohmyzsh vim git brew` |
| Preview backup | `chezmu backup -n -v` |
| Back up (copy + git commit) | `chezmu backup` |
| Only some paths | `chezmu backup .zshrc .config/nvim` |
| Every top-level dotfile | `chezmu backup -a` |
| Back up, no commit | `chezmu backup -G` |
| One-off folder | `chezmu backup -s ~/other-dotfiles` |
| Preview restore | `chezmu -n -v <repo-url-or-dir>` |
| Restore | `chezmu <repo-url-or-dir>` (or `chezmu apply <dir>`) |
| Restore branch / other home | `chezmu -b main -t /tmp/home <repo>` |
| List backed-up files in README.md | `chezmu add-readme` (ask the user first) |
| Sync with saved folder | `chezmu sync backup` / `chezmu sync restore` |

Plain `chezmu sync` and plain `chezmu init` may ask questions; always pass
the direction or the profile names and `-s` instead.

## Backup folder format

- `dot_x` is `.x`, `private_` means dir mode 0700, `executable_` adds +x.
- `_chezmu/` holds chezmu's own files: `profile`, `Brewfile` (brew),
  `ohmyzsh-clones.txt` (Oh My Zsh plugins re-cloned on restore),
  `prezto-clones.txt` (Prezto re-cloned on restore if `~/.zprezto` is missing).
- Symlinks to files in `$HOME` are backed up as the real file's content; links
  to folders, outside `$HOME` or broken are skipped (`-v` says why).
- `.chezmu-ignore` lists names to skip on restore.

## Typical flows

**First backup:** `chezmu where` → `chezmu init -l` → `chezmu init -s <dir> <profiles>`
→ `chezmu backup -n -v` → user approves → `chezmu backup` → report the commit.

**New machine:** user gives a repo URL → `chezmu -n -v <url>` → user approves
→ `chezmu <url>`. With brew: `brew bundle --file=<dir>/_chezmu/Brewfile` (ask first).

**Not supported:** restoring symlinks (they come back as files), templates, encryption, deleting files that were
removed from the repo. Say so instead of working around it.
