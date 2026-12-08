# archive: the old C version of chezmu

This is the older version of chezmu, written in C (`chezmu.c`, about 1,200 lines).
`chezmu-c` is its last build. It is kept for reference and comparison only.

The current version is the Go port in the parent folder (`../chezmu.go`). It does
everything this one does, plus `chezmu sync`. Fixes and new features go there, not here.

Build this one, if you need to: `make archive/chezmu-c` from the parent folder
(output: `archive/chezmu-c`), or `cc -O2 -o chezmu-c chezmu.c` in this folder.

## How the C version works

(This was the main README while the C version was current.)

Main job: **back up** your dotfiles (common ones: bash/zsh/fish,
tmux, terminals, git, npm/cargo/pip, vim/nvim/emacs/VS Code; `-a` = every dotfile) into a dotfiles
folder, versioned with git (git must be installed). Restoring is the smaller
`apply` command. No templates, no encryption, no state db.

    ./chezmu-c backup -n -v      # preview; nothing is written
    ./chezmu-c backup -a         # every top-level dotfile instead of the common list
    ./chezmu-c backup            # copy into ~/.local/share/chezmu/src, then git commit
    ./chezmu-c backup -s ~/dotfiles .config/nvim .zshrc   # chosen folder / only these paths

`backup` skips: secrets (.ssh, .aws, .gnupg, tokens, keys, any file whose content
has `token:`, `password:`, a private key...), caches, history, nested git clones,
heavy stores (.pnpm-store, .claude/plugins...) and files over 1 MiB (`-m KiB`).
Use `-v` to see each skip. It never pushes; `-G` skips the git commit. Files
removed from $HOME are not removed from the backup (git history keeps them anyway).
The secret check is a heuristic: read `-n -v` output before adding a remote.

Restore / fetch from a repo:

    ./chezmu-c https://example.com/me/dotfiles.git    # clone/update, apply to $HOME
    ./chezmu-c -n -v <repo>                           # dry run, list changes
    ./chezmu-c -t /tmp/home -b main <repo>            # other target / branch

- Shallow clone (`--depth 1`) into `~/.local/share/chezmu/src`; later runs fetch and reset.
- A plain local directory (no `.git`) is used as the source directly.
- Names: `dot_x` -> `.x`, `private_` -> dir 0700, `executable_` -> +x (combinable).
- Skipped: `.git`, `README*`, `LICENSE*`, names listed in `.chezmu-ignore`.
- Files with identical content are not rewritten; writes go through a temp file + rename.
- Not handled: symlinks, templates, `exact_`, deletions of removed files.

### Why

The original idea: a faster, simpler chezmoi. Download or clone your dotfiles
into a target folder. It started as a plain C program and
is now a single Go binary (see the parent folder).
