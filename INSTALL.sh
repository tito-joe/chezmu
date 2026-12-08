#!/bin/sh
# Build and install chezmu (Go version) as one static binary.
#
#   ./INSTALL.sh              installs to ~/.local/bin/chezmu
#   PREFIX=/usr/local ./INSTALL.sh   installs to /usr/local/bin/chezmu
#
# Needs: Go 1.22+ to build. At run time it needs only git (for versioning the backup).
set -eu
here=$(cd "$(dirname "$0")" && pwd)
prefix=${PREFIX:-$HOME/.local}
bin=$prefix/bin

command -v go >/dev/null 2>&1 || {
	echo "Go is not installed. Get it from https://go.dev/dl/ (or: brew install go), then rerun." >&2
	exit 1
}
command -v git >/dev/null 2>&1 || echo "note: git not found; backups will work but won't be versioned." >&2

echo "building chezmu..."
(cd "$here" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o chezmu .)

mkdir -p "$bin"
install -m 755 "$here/chezmu" "$bin/chezmu"
echo "installed $bin/chezmu"

case ":$PATH:" in
*":$bin:"*) ;;
*) echo "
$bin is not in your PATH. Add this to your ~/.zshrc or ~/.bashrc:
  export PATH=\"$bin:\$PATH\"" ;;
esac

cat <<'EOF'

First time:
  chezmu init            asks where to keep the backup folder, detects your setup (zsh, vim, brew...)
  chezmu backup -n -v    preview what would be copied and what is skipped

Every day after that:
  chezmu sync            asks which way:
                           1) backup   $HOME -> backup folder (then a git commit, never pushed)
                           2) restore  backup folder -> $HOME
  chezmu sync backup     same, no question (for scripts or cron)
  chezmu sync restore

On a new machine:
  git clone <your-backup-repo> ~/dotfiles
  chezmu where ~/dotfiles
  chezmu sync restore
  brew bundle --file=~/dotfiles/_chezmu/Brewfile   # your brew tools (fd, fzf, bat...)

More: chezmu help
EOF
