# Security Policy

## Supported versions

Only the latest release (or the `main` branch) gets security fixes.

## Reporting a vulnerability

Please do **not** open a public issue for security problems. Report them
privately through GitHub's
[private vulnerability reporting](https://github.com/tito-joe/chezmu/security/advisories/new).

Include what you found, how to reproduce it, and the chezmu version or commit.
You should get a reply within 7 days. Once a fix is out, you'll be credited
in the release notes unless you'd rather not be.

## Your dotfiles are your responsibility

chezmu copies files from your home directory into a folder and, when you
restore, writes files from a repository into your home directory. Please
keep in mind:

- **The secret filter is a best-effort heuristic.** It skips common secret
  files and content patterns, but it can miss things. Review what `backup`
  collected (`chezmu backup -n -v`, `git diff`) before you push the folder
  anywhere, and keep the repository private if you are unsure.
- **Only restore from repositories you trust.** Dotfiles such as `.bashrc`,
  `.zshrc`, `.gitconfig` or editor configs can run commands on your machine.
  Applying someone else's dotfiles is the same as running their code.
- **Where you push and what you publish is up to you.** The maintainers are
  not responsible for secrets, credentials or personal data that end up in a
  repository you create, or for the effects of dotfiles you download and
  apply.

chezmu is provided "as is", without warranty of any kind; see [LICENSE](LICENSE).
