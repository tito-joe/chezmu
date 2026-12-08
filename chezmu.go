// chezmu - a tiny, fast subset of chezmoi (Go port of chezmu.c).
//
// Shallow-clones (or fast-forwards) a dotfiles repo into a cache dir, then
// copies its files into a target dir (default $HOME). No templates, no
// encryption, no state database. Files whose content already matches are
// left untouched, so a re-run is cheap and idempotent.
//
// Source name mapping (chezmoi-compatible subset), applied per path part:
//
//	dot_foo         -> .foo
//	private_x       -> x, mode 0600 (dirs 0700)
//	executable_x    -> x, mode +x
//	prefixes may be combined: private_dot_ssh -> .ssh
//
// Skipped: .git, names listed in .chezmu-ignore, README*, LICENSE*.
//
// Shell-like file plumbing (read lines, first line, write) uses
// github.com/bitfield/script. Programs (git, brew) run through os/exec with
// an explicit argv, never a parsed command string, so odd paths stay safe.
//
// Commands: init (pick profiles), backup (home -> dotfiles dir), apply (repo -> home; default).
// Build: make (CGO_ENABLED=0, one static binary)     Usage: chezmu -h
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bitfield/script"
)

var (
	target           string
	srcRoot          string
	dryRun, verbose  bool
	nNew, nChanged   int
	nSame            int
	ignoreNames      []string
	homeRoot, dotdir string
	bNew, bChanged   int
	bSame, bSkipped  int
	noGit, allDots   bool
	maxSize          int64 = 1 << 20 // 1 MiB: configs are small, blobs are not
	sel              []string
)

func die(msg, arg string, err error) {
	s := "chezmu: " + msg
	if arg != "" {
		s += " '" + arg + "'"
	}
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		s += err.Error()
	}
	fmt.Fprintln(os.Stderr, s)
	os.Exit(1)
}

// run executes a program with inherited stdio and returns its exit code.
func run(argv ...string) int {
	c := exec.Command(argv[0], argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if ee.ExitCode() < 0 {
				return 1
			}
			return ee.ExitCode()
		}
		return 127
	}
	return 0
}

// lines reads a file into lines (no newlines, \r trimmed); ok=false if unreadable.
func lines(path string) ([]string, bool) {
	if !exists(path) {
		return nil, false
	}
	ls, err := script.File(path).Slice()
	if err != nil {
		return nil, false
	}
	for i := range ls {
		ls[i] = strings.TrimRight(ls[i], "\r")
	}
	return ls, true
}

func writeFile(path, content string) {
	if _, err := script.Echo(content).WriteFile(path); err != nil {
		die("cannot write ", path, nil)
	}
}

// ------------------------------------------------------------ getopt

type opt struct {
	c   byte
	arg string
}

// getopt parses like GNU getopt(3): options may follow operands, "--" ends options.
// Returns the options, the operands, and '?' on a bad option (0 if none).
func getopt(args []string, spec string) ([]opt, []string, byte) {
	var opts []opt
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			rest = append(rest, a)
			continue
		}
		for j := 1; j < len(a); j++ {
			c := a[j]
			k := strings.IndexByte(spec, c)
			if k < 0 || c == ':' {
				fmt.Fprintf(os.Stderr, "chezmu: invalid option -- '%c'\n", c)
				return opts, rest, '?'
			}
			if k+1 < len(spec) && spec[k+1] == ':' {
				if j+1 < len(a) {
					opts = append(opts, opt{c, a[j+1:]})
				} else if i+1 < len(args) {
					i++
					opts = append(opts, opt{c, args[i]})
				} else {
					fmt.Fprintf(os.Stderr, "chezmu: option requires an argument -- '%c'\n", c)
					return opts, rest, '?'
				}
				break
			}
			opts = append(opts, opt{c, ""})
		}
	}
	return opts, rest, 0
}

// atol: leading optional sign and digits, like C atol.
func atol(s string) int64 {
	s = strings.TrimLeft(s, " \t\n")
	neg := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg = s[0] == '-'
		s = s[1:]
	}
	var n int64
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int64(r-'0')
	}
	if neg {
		return -n
	}
	return n
}

func realpath(p string) (string, error) {
	a, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(a)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func parentDir(p string) string {
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return ""
}

// ------------------------------------------------------------- apply

func loadIgnore() {
	ls, _ := lines(srcRoot + "/.chezmu-ignore")
	for _, l := range ls {
		if l != "" && l[0] != '#' {
			ignoreNames = append(ignoreNames, l)
		}
	}
}

func ignored(name string) bool {
	if name == ".git" || strings.HasPrefix(name, "README") || strings.HasPrefix(name, "LICENSE") ||
		name == ".chezmu-ignore" || name == "_chezmu" {
		return true
	}
	for _, n := range ignoreNames {
		if n == name {
			return true
		}
	}
	return false
}

// mapPart maps one source path component to its target name and flags.
func mapPart(in string) (out string, priv, exe bool) {
	for {
		if strings.HasPrefix(in, "private_") {
			priv, in = true, in[8:]
		} else if strings.HasPrefix(in, "executable_") {
			exe, in = true, in[11:]
		} else {
			break
		}
	}
	if strings.HasPrefix(in, "dot_") {
		return "." + in[4:], priv, exe
	}
	return in, priv, exe
}

// mapPath translates a source path (relative to srcRoot) into a target path.
// ok is false if any component is ignored; priv/exe reflect the last part.
func mapPath(rel string) (dst string, priv, exe, ok bool) {
	dst = target
	for _, tok := range strings.Split(rel, "/") {
		if tok == "" {
			continue
		}
		if ignored(tok) {
			return "", false, false, false
		}
		var part string
		part, priv, exe = mapPart(tok)
		dst += "/" + part
	}
	return dst, priv, exe, true
}

func sameContent(a, b string) bool {
	x, err1 := os.ReadFile(a)
	y, err2 := os.ReadFile(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

func mkdirs(path string, mode os.FileMode) {
	for i := 1; i < len(path); i++ {
		if path[i] != '/' {
			continue
		}
		if err := os.Mkdir(path[:i], 0755); err != nil && !errors.Is(err, fs.ErrExist) {
			die("mkdir failed: ", path[:i], err)
		}
	}
	if err := os.Mkdir(path, mode); err != nil && !errors.Is(err, fs.ErrExist) {
		die("mkdir failed: ", path, err)
	}
}

// copyFile writes through a temp file + rename, so readers never see half a file.
func copyFile(from, to string, mode os.FileMode) {
	tmp := to + ".chezmu-tmp"
	in, err := os.Open(from)
	if err != nil {
		die("open failed: ", from, err)
	}
	defer in.Close()
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		die("open failed: ", tmp, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		die("write failed: ", tmp, err)
	}
	if err := out.Chmod(mode); err != nil {
		die("chmod failed: ", tmp, err)
	}
	out.Close()
	if err := os.Rename(tmp, to); err != nil {
		die("rename failed: ", to, err)
	}
}

func visit(path string, d fs.DirEntry, err error) error {
	if err != nil || len(path) <= len(srcRoot) {
		return nil // root itself, or unreadable entry
	}
	dst, priv, exe, ok := mapPath(path[len(srcRoot)+1:])
	if !ok {
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	if d.IsDir() {
		if !dryRun {
			m := os.FileMode(0755)
			if priv {
				m = 0700
			}
			mkdirs(dst, m)
		}
		return nil
	}
	if !d.Type().IsRegular() {
		return nil // symlinks etc. are not handled
	}
	sb, err := d.Info()
	if err != nil {
		return nil
	}
	mode := os.FileMode(0644)
	if sb.Mode()&0111 != 0 || exe {
		mode = 0755
	}
	if priv {
		mode &= 0700
	}
	if ds, err := os.Stat(dst); err == nil {
		if ds.Size() == sb.Size() && sameContent(path, dst) {
			nSame++
			if !dryRun && ds.Mode().Perm() != mode {
				os.Chmod(dst, mode)
			}
			return nil
		}
		nChanged++
		if verbose || dryRun {
			fmt.Printf("update %s\n", dst)
		}
	} else {
		nNew++
		if verbose || dryRun {
			fmt.Printf("add    %s\n", dst)
		}
	}
	if !dryRun {
		if dir := parentDir(dst); dir != "" {
			mkdirs(dir, 0755)
		}
		copyFile(path, dst, mode)
	}
	return nil
}

func defaultDir() string {
	x, h := os.Getenv("XDG_DATA_HOME"), os.Getenv("HOME")
	if x != "" {
		return x + "/chezmu/src"
	}
	if h != "" {
		return h + "/.local/share/chezmu/src"
	}
	die("set -s/-c, HOME is unset", "", nil)
	return ""
}

// backupDefault is the suggested backup folder: ~/dotfiles.
func backupDefault() string {
	h := os.Getenv("HOME")
	if h == "" {
		die("set -s, HOME is unset", "", nil)
	}
	return h + "/dotfiles"
}

// ------------------------------------------------------------ backup

type profile struct {
	name  string
	paths []string
}

var profiles = []profile{
	{"bash", []string{".bashrc", ".bash_profile", ".bash_login", ".bash_logout", ".bash_aliases", ".profile", ".inputrc"}},
	{"zsh", []string{".zshrc", ".zprofile", ".zshenv", ".zlogin", ".zlogout", ".p10k.zsh"}},
	{"ohmyzsh", []string{".zshrc", ".zprofile", ".zshenv", ".p10k.zsh", ".oh-my-zsh/custom"}},
	{"prezto", []string{".zshrc", ".zpreztorc", ".zprofile", ".zshenv", ".zlogin", ".zlogout", ".p10k.zsh"}},
	{"fish", []string{".config/fish"}},
	{"tmux", []string{".tmux.conf", ".config/tmux", ".screenrc"}},
	{"git", []string{".gitconfig", ".gitignore_global", ".gitattributes_global", ".config/git"}},
	{"vim", []string{".vimrc", ".gvimrc", ".vim", ".ideavimrc"}},
	{"nvim", []string{".config/nvim"}},
	{"emacs", []string{".emacs", ".emacs.d/init.el", ".config/emacs", ".spacemacs"}},
	{"nano", []string{".nanorc", ".config/nano"}},
	{"helix", []string{".config/helix"}},
	{"vscode", []string{".config/Code/User/settings.json", ".config/Code/User/keybindings.json",
		".config/Code/User/snippets"}},
	{"terminals", []string{".config/alacritty", ".alacritty.toml", ".config/kitty", ".wezterm.lua",
		".config/wezterm", ".config/foot", ".config/ghostty"}},
	{"starship", []string{".config/starship.toml"}},
	{"npm", []string{".npmrc", ".yarnrc"}},
	{"cargo", []string{".cargo/config.toml", ".cargo/config"}},
	{"pip", []string{".pip/pip.conf", ".config/pip/pip.conf"}},
	{"editorconfig", []string{".editorconfig"}},
	{"brew", nil}, // no files: runs `brew bundle dump` into _chezmu/Brewfile
}

func findProfile(name string) *profile {
	for i := range profiles {
		if profiles[i].name == name {
			return &profiles[i]
		}
	}
	return nil
}

// Relative paths never backed up: secrets, caches, history, big app data.
var skipPaths = []string{
	".ssh", ".gnupg", ".aws", ".kube", ".docker", ".password-store",
	".cache", ".npm", ".nvm", ".rustup", ".cargo/registry", ".pyenv",
	".local/share", ".local/state", ".vscode-server", ".claude/projects",
	".config/chromium", ".config/google-chrome", ".config/Code/User/globalStorage",
	".git", "node_modules", ".Trash", ".vim/undo", ".vim/swap", ".vim/backup", ".vim/view",
	".viminfo", ".oh-my-zsh/custom/example.zsh", ".oh-my-zsh/custom/plugins/example",
	".oh-my-zsh/custom/themes/example.zsh-theme", ".config/nvim/undo", ".config/nvim/swap", ".pnpm-store", ".yarn", ".bun", ".gradle", ".m2",
	".claude/file-history", ".claude/plugins", ".claude/plugins-src", ".claude/paste-cache",
	".claude/jobs", ".claude/shell-snapshots", ".claude/todos", ".claude/statsig",
	".codex/packages", ".codex/worktrees", ".codex/sessions", ".codex/plugins",
	".copilot/logs", "logs", "log", "tmp", "Cache", "CachedData", "plugged"}

// Name fragments that suggest a secret.
var skipWords = []string{"token", "secret", "credential", "id_rsa",
	"id_ed25519", "_history", ".history", "hosts.yml",
	".netrc", ".pem", ".key"}

func skipRel(rel string) bool {
	for _, sp := range skipPaths {
		// match as a path prefix, or as any component for bare names
		if rel == sp || strings.HasPrefix(rel, sp+"/") {
			return true
		}
		if !strings.Contains(sp, "/") {
			for _, part := range strings.Split(rel, "/") {
				if part == sp {
					return true
				}
			}
		}
	}
	base := strings.ToLower(rel[strings.LastIndexByte(rel, '/')+1:])
	for _, w := range skipWords {
		if strings.Contains(base, w) {
			return true
		}
	}
	return false
}

// revPath builds the dotfiles-dir path for a path under $HOME (reverse of mapPath).
func revPath(abs string) string {
	walk, out := homeRoot, dotdir
	for _, tok := range strings.Split(abs[len(homeRoot)+1:], "/") {
		if tok == "" {
			continue
		}
		walk += "/" + tok
		pre1, pre2 := "", ""
		if ds, err := os.Stat(walk); err == nil {
			if ds.IsDir() && ds.Mode().Perm()&077 == 0 {
				pre1 = "private_"
			} else if ds.Mode().IsRegular() && ds.Mode()&0111 != 0 {
				pre2 = "executable_"
			}
		}
		if strings.HasPrefix(tok, ".") {
			out += "/" + pre1 + pre2 + "dot_" + tok[1:]
		} else {
			out += "/" + pre1 + pre2 + tok
		}
	}
	return out
}

// Content markers of credentials; a hit skips the file (see -v).
var secretMarks = []string{"PRIVATE KEY-----", "token:", "oauth_token", "password:",
	"password=", "api_key", "apikey", "secret:", "\"token\"",
	"AKIA", "_authToken", "authToken"}

func hasSecret(path string) bool {
	buf, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	for _, m := range secretMarks {
		if bytes.Contains(buf, []byte(m)) {
			return true
		}
	}
	return false
}

func bvisit(path string, d fs.DirEntry, err error) error {
	if err != nil && d == nil {
		return nil
	}
	rel := path[len(homeRoot)+1:]
	isDir := d.IsDir()
	if skipRel(rel) {
		bSkipped++
		if verbose {
			fmt.Printf("skip   %s\n", path)
		}
		if isDir {
			return filepath.SkipDir
		}
		return nil
	}
	if err != nil { // unreadable directory
		bSkipped++
		if verbose {
			fmt.Printf("skip   %s (not a regular file)\n", path)
		}
		return filepath.SkipDir
	}
	if isDir {
		if exists(path + "/.git") { // a git clone (plugin, project): not a config
			bSkipped++
			if verbose {
				fmt.Printf("skip   %s (git clone)\n", path)
			}
			return filepath.SkipDir
		}
		return nil
	}
	src, via := path, "" // src: where the content is read from
	if d.Type()&fs.ModeSymlink != 0 {
		real, why := followLink(path)
		if why != "" {
			bSkipped++
			if verbose {
				fmt.Printf("skip   %s (%s)\n", path, why)
			}
			return nil
		}
		src, via = real, real
	}
	sb, ierr := os.Stat(src)
	if ierr != nil || !sb.Mode().IsRegular() || sb.Size() > maxSize {
		bSkipped++
		if verbose {
			why := "too big"
			if ierr != nil || !sb.Mode().IsRegular() {
				why = "not a regular file"
			}
			fmt.Printf("skip   %s (%s)\n", path, why)
		}
		return nil
	}
	if hasSecret(src) {
		bSkipped++
		if verbose {
			fmt.Printf("skip   %s (looks like a secret)\n", path)
		}
		return nil
	}
	dst := revPath(path)
	mode := os.FileMode(0644)
	if sb.Mode()&0111 != 0 {
		mode = 0755
	}
	if ds, err := os.Stat(dst); err == nil {
		if ds.Size() == sb.Size() && sameContent(src, dst) {
			bSame++
			return nil
		}
		bChanged++
		if verbose || dryRun {
			fmt.Printf("update %s%s\n", dst, viaNote(via))
		}
	} else {
		bNew++
		if verbose || dryRun {
			fmt.Printf("add    %s%s\n", dst, viaNote(via))
		}
	}
	if !dryRun {
		if dir := parentDir(dst); dir != "" {
			mkdirs(dir, 0755)
		}
		copyFile(src, dst, mode)
	}
	return nil
}

// followLink resolves a symlink found during backup. Only links to a regular
// file inside $HOME are followed (Prezto keeps ~/.zprofile etc. as links into
// ~/.zprezto/runcoms); why says why a link is skipped.
func followLink(path string) (real, why string) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "broken link"
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", "broken link"
	}
	if st.IsDir() {
		return "", "link to a folder"
	}
	if !strings.HasPrefix(real, homeRoot+"/") {
		return "", "link outside home"
	}
	if skipRel(real[len(homeRoot)+1:]) { // e.g. ~/.zshenv -> ~/.ssh/config or ~/.netrc
		return "", "link into a skipped path"
	}
	return real, ""
}

func viaNote(via string) string {
	if via == "" {
		return ""
	}
	return " (via link -> ~" + strings.TrimPrefix(via, homeRoot) + ")"
}

// cleanURL drops credentials from a git remote URL before it is recorded in
// a manifest (https://user:TOKEN@host/x -> https://host/x). An ssh user name
// without a password (ssh://git@host/x) is kept.
func cleanURL(u string) string {
	for _, sch := range []string{"https://", "http://", "ssh://"} {
		if !strings.HasPrefix(u, sch) {
			continue
		}
		rest := u[len(sch):]
		host := rest
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			host = rest[:i]
		}
		at := strings.LastIndexByte(host, '@')
		if at < 0 {
			return u
		}
		if sch == "ssh://" && !strings.Contains(host[:at], ":") {
			return u
		}
		return sch + rest[at+1:]
	}
	return u
}

// ---------------------------------------------------- backup location

func locationFile() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return x + "/chezmu/location"
	}
	return os.Getenv("HOME") + "/.config/chezmu/location"
}

func savedLocation() (string, bool) {
	ls, ok := lines(locationFile())
	if !ok || len(ls) == 0 || ls[0] == "" {
		return "", false
	}
	return ls[0], true
}

func saveLocation(dir string) {
	path := locationFile()
	mkdirs(parentDir(path), 0755)
	writeFile(path, dir+"\n")
}

// absolutize turns what the user typed (~, relative) into an absolute path.
func absolutize(in string) string {
	h := os.Getenv("HOME")
	if strings.HasPrefix(in, "~") && (len(in) == 1 || in[1] == '/') && h != "" {
		return h + in[1:]
	}
	if strings.HasPrefix(in, "/") {
		return in
	}
	cwd, err := os.Getwd()
	if err != nil {
		die("cannot resolve path: ", in, nil)
	}
	return cwd + "/" + in
}

func isTTY(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// readLine reads one line from stdin byte by byte (no buffering past the newline).
func readLine() string {
	var b []byte
	one := make([]byte, 1)
	for {
		n, err := os.Stdin.Read(one)
		if n == 0 || err != nil || one[0] == '\n' {
			break
		}
		b = append(b, one[0])
	}
	return strings.TrimRight(string(b), "\r")
}

// resolveDir: -s wins; else the saved choice; else ask once (when run in a
// terminal) and remember the answer; else the default.
func resolveDir(optDir string, mayAsk bool) string {
	if optDir != "" {
		return optDir
	}
	if s, ok := savedLocation(); ok {
		return s
	}
	def := backupDefault()
	if !mayAsk || dryRun || !isTTY(os.Stdin) || !isTTY(os.Stdout) {
		return def
	}
	fmt.Printf("Where should chezmu store your backup (a folder; it becomes a git repo)?\n[%s]: ", def)
	ans := readLine()
	if ans == "" {
		ans = def
	}
	buf := absolutize(ans)
	saveLocation(buf)
	fmt.Println("Saved. Change it later with: chezmu where <folder>")
	return buf
}

func cmdWhere(args []string) int {
	if len(args) > 1 {
		abs := absolutize(args[1])
		saveLocation(abs)
		fmt.Printf("backup folder set to %s\n", abs)
		return 0
	}
	if s, ok := savedLocation(); ok {
		fmt.Println(s)
	} else {
		fmt.Printf("%s (default; set one with: chezmu where <folder>)\n", backupDefault())
	}
	return 0
}

// --------------------------------------------------- profiles / init

func profilePath() string { return dotdir + "/_chezmu/profile" }

func loadProfile() {
	ls, _ := lines(profilePath())
	for _, l := range ls {
		if len(sel) < 32 && l != "" && l[0] != '#' && findProfile(l) != nil {
			sel = append(sel, l)
		}
	}
}

func selected(name string) bool {
	for _, s := range sel {
		if s == name {
			return true
		}
	}
	return false
}

func existsHome(rel string) bool {
	_, err := os.Lstat(homeRoot + "/" + rel)
	return err == nil
}

func inPath(prog string) bool { _, err := exec.LookPath(prog); return err == nil }

func sysname() string {
	switch runtime.GOOS {
	case "darwin":
		return "Darwin"
	case "linux":
		return "Linux"
	case "freebsd":
		return "FreeBSD"
	}
	return runtime.GOOS
}

// detectProfiles guesses profiles from the shell, tools and OS into sel.
// loginShell is the user's real login shell: /etc/passwd first (the shell
// running chezmu may differ, e.g. bash in an IDE when you log in with zsh),
// then $SHELL. CHEZMU_SHELL overrides both (tests).
func loginShell() string {
	if s := os.Getenv("CHEZMU_SHELL"); s != "" {
		return s
	}
	uid := fmt.Sprint(os.Getuid())
	if ls, ok := lines("/etc/passwd"); ok {
		for _, l := range ls {
			f := strings.Split(l, ":")
			if len(f) >= 7 && f[2] == uid && f[6] != "" {
				return f[6]
			}
		}
	}
	return os.Getenv("SHELL")
}

var shellProfiles = map[string]bool{"bash": true, "zsh": true, "fish": true, "ohmyzsh": true, "prezto": true}

// zshAddon: frameworks that are picked only for a zsh login shell.
var zshAddon = map[string]bool{"ohmyzsh": true, "prezto": true}

func detectProfiles() {
	rules := []struct {
		name  string
		probe []string
	}{
		{"bash", []string{".bashrc", ".bash_profile"}}, {"zsh", []string{".zshrc", ".zprofile"}},
		{"ohmyzsh", []string{".oh-my-zsh"}}, {"prezto", []string{".zprezto"}}, {"fish", []string{".config/fish"}},
		{"tmux", []string{".tmux.conf", ".config/tmux"}}, {"git", []string{".gitconfig", ".config/git"}},
		{"vim", []string{".vimrc", ".vim"}}, {"nvim", []string{".config/nvim"}},
		{"emacs", []string{".emacs", ".emacs.d", ".config/emacs"}}, {"nano", []string{".nanorc"}},
		{"helix", []string{".config/helix"}}, {"vscode", []string{".config/Code/User/settings.json"}},
		{"terminals", []string{".config/alacritty", ".config/kitty", ".wezterm.lua", ".config/ghostty"}},
		{"starship", []string{".config/starship.toml"}}, {"npm", []string{".npmrc"}},
		{"cargo", []string{".cargo/config.toml"}}, {"pip", []string{".pip/pip.conf", ".config/pip/pip.conf"}},
		{"editorconfig", []string{".editorconfig"}},
	}
	sel = nil
	shell := loginShell()
	base := shell[strings.LastIndexByte(shell, '/')+1:]
	for _, r := range rules {
		hit := base != "" && r.name == base // the login shell counts
		if shellProfiles[r.name] && !hit && !(zshAddon[r.name] && base == "zsh") {
			continue // only the login shell's files: zsh user -> .zshrc etc, not .bashrc
		}
		for _, p := range r.probe {
			if hit {
				break
			}
			hit = existsHome(p)
		}
		if hit {
			sel = append(sel, r.name)
		}
	}
	if runtime.GOOS == "darwin" || inPath("brew") {
		sel = append(sel, "brew") // mac, or brew is installed
	}
}

func setHome(home, msg string) {
	var err error
	if home == "" {
		die(msg, home, nil)
	}
	if homeRoot, err = realpath(home); err != nil {
		die(msg, home, nil)
	}
}

func cmdInit(args []string) int {
	home, dir, list := os.Getenv("HOME"), "", false
	opts, rest, bad := getopt(args[1:], "s:t:lh")
	for _, o := range opts {
		switch o.c {
		case 's':
			dir = o.arg
		case 't':
			home = o.arg
		case 'l':
			list = true
		case 'h':
			bad = 'h'
		}
	}
	if bad != 0 {
		fmt.Println("usage: chezmu init [-s dotfiles-dir] [-t home] [-l] [profile...]\n" +
			"  Record which environment you use; backup then copies only that.\n" +
			"  No profile names = detect from $SHELL, installed tools and the OS (mac -> brew).\n" +
			"  -l lists the profiles. Example: chezmu init zsh ohmyzsh vim git brew")
		if bad == 'h' {
			return 0
		}
		return 2
	}
	if list {
		for _, p := range profiles {
			fmt.Printf("%-13s", p.name)
			for _, x := range p.paths {
				fmt.Printf(" %s", x)
			}
			if p.paths == nil {
				fmt.Println(" (brew bundle dump -> _chezmu/Brewfile)")
			} else {
				fmt.Println()
			}
		}
		return 0
	}
	setHome(home, "bad home dir")
	dotdir = resolveDir(dir, true)
	if len(rest) > 0 {
		sel = nil
		for _, a := range rest {
			if len(sel) >= 32 {
				break
			}
			if findProfile(a) == nil {
				die("unknown profile (see: chezmu init -l): ", a, nil)
			}
			if !selected(a) {
				sel = append(sel, a)
			}
		}
	} else {
		detectProfiles()
		fmt.Print("detected:")
	}
	if len(sel) == 0 {
		die("nothing selected or detected; name profiles, e.g. chezmu init bash vim", "", nil)
	}
	path := profilePath()
	mkdirs(dotdir+"/_chezmu", 0755)
	if _, err := script.Slice(sel).WriteFile(path); err != nil {
		die("cannot write ", path, nil)
	}
	for _, s := range sel {
		fmt.Printf(" %s", s)
	}
	fmt.Printf("\nprofile saved to %s (edit it, or rerun init with names)\n", path)
	return 0
}

// gitOut runs `git -C dir <args>` and returns the first line of its output.
func gitOut(dir string, args ...string) (string, bool) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	line := strings.TrimRight(strings.SplitN(string(out), "\n", 2)[0], "\r")
	return line, err == nil && line != ""
}

// preztoManifest records the ~/.zprezto clone (and contrib/ clones) so
// restore can re-clone them; the clones themselves are never copied.
func preztoManifest() {
	var out strings.Builder
	add := func(name, dir string) {
		u, ok1 := gitOut(dir, "remote", "get-url", "origin")
		r, ok2 := gitOut(dir, "rev-parse", "HEAD")
		if ok1 && ok2 {
			fmt.Fprintf(&out, "%s %s %s\n", name, cleanURL(u), r)
		}
	}
	base := homeRoot + "/.zprezto"
	if !exists(base + "/.git") { // not a clone (copied, tarball): git -C would find a parent repo
		return
	}
	add("prezto", base)
	if ents, err := os.ReadDir(base + "/contrib"); err == nil {
		for _, e := range ents {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && exists(base+"/contrib/"+e.Name()+"/.git") {
				add("contrib/"+e.Name(), base+"/contrib/"+e.Name())
			}
		}
	}
	if out.Len() == 0 {
		return
	}
	if dryRun {
		fmt.Print("prezto clones (would record):\n" + out.String())
		return
	}
	mkdirs(dotdir+"/_chezmu", 0755)
	writeFile(dotdir+"/_chezmu/prezto-clones.txt", out.String())
}

// omzManifest: Oh My Zsh custom plugins/themes are usually git clones, which
// backup skips. Record where each came from (url + commit) so it can be cloned again.
func omzManifest() {
	var out strings.Builder
	base := homeRoot + "/.oh-my-zsh"
	if u, ok := gitOut(base, "remote", "get-url", "origin"); ok {
		if r, ok := gitOut(base, "rev-parse", "HEAD"); ok {
			fmt.Fprintf(&out, "ohmyzsh %s %s\n", cleanURL(u), r)
		}
	}
	for _, sub := range []string{"plugins", "themes"} {
		dir := homeRoot + "/.oh-my-zsh/custom/" + sub
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			clone := dir + "/" + e.Name()
			u, ok1 := gitOut(clone, "remote", "get-url", "origin")
			r, ok2 := gitOut(clone, "rev-parse", "HEAD")
			if !ok1 || !ok2 {
				continue
			}
			fmt.Fprintf(&out, "custom/%s/%s %s %s\n", sub, e.Name(), cleanURL(u), r)
		}
	}
	if out.Len() == 0 {
		return
	}
	if verbose || dryRun {
		fmt.Printf("manifest _chezmu/ohmyzsh-clones.txt:\n%s", out.String())
	}
	if dryRun {
		return
	}
	mkdirs(dotdir+"/_chezmu", 0755)
	writeFile(dotdir+"/_chezmu/ohmyzsh-clones.txt", out.String())
}

func brewDump() {
	d := dotdir + "/_chezmu"
	path := d + "/Brewfile"
	if dryRun {
		fmt.Printf("brew   would write %s\n", path)
		return
	}
	mkdirs(d, 0755)
	if run("brew", "bundle", "dump", "--file", path, "--force") != 0 {
		fmt.Fprintln(os.Stderr, "chezmu: brew bundle dump failed (is brew installed?)")
	} else {
		fmt.Printf("brew: wrote %s\n", path)
	}
}

// gitVersion versions the dotfiles dir with git: init if needed, commit when changed.
func gitVersion() {
	stamp := time.Now().Format("backup 2006-01-02 15:04:05")
	if !exists(dotdir + "/.git") {
		// New folder: only version it with the user's own git identity, and
		// ask first when there is a terminal (scripts keep auto-commit).
		name, ok1 := gitOut(dotdir, "config", "--global", "user.name")
		mail, ok2 := gitOut(dotdir, "config", "--global", "user.email")
		if !ok1 || !ok2 || name == "" || mail == "" {
			fmt.Println("git: not versioned (no global git name/email). To version it, run:\n" +
				"  git config --global user.name \"Your Name\"\n" +
				"  git config --global user.email you@example.com\n" +
				"then `chezmu backup` again.")
			return
		}
		if isTTY(os.Stdin) && isTTY(os.Stdout) {
			fmt.Printf("Make %s a git repo and commit it as %s <%s>? [Y/n]: ", dotdir, name, mail)
			if a := strings.ToLower(strings.TrimSpace(readLine())); a == "n" || a == "no" {
				fmt.Println("git: not versioned (add -G to skip this question)")
				return
			}
		}
		if run("git", "-C", dotdir, "init", "-q") != 0 {
			fmt.Fprintln(os.Stderr, "chezmu: git not available, backup is unversioned")
			return
		}
	}
	if run("git", "-C", dotdir, "add", "-A") != 0 {
		die("git add failed", "", nil)
	}
	if run("git", "-C", dotdir, "diff", "--cached", "--quiet") == 0 {
		fmt.Println("git: nothing new to commit")
		return
	}
	if run("git", "-C", dotdir, "commit", "-q", "-m", stamp) != 0 { // no git identity: local fallback
		if run("git", "-C", dotdir, "-c", "user.name=chezmu", "-c",
			"user.email=chezmu@localhost", "commit", "-q", "-m", stamp) != 0 {
			die("git commit failed", "", nil)
		}
	}
	fmt.Printf("git: committed \"%s\" (not pushed)\n", stamp)
}

// --------------------------------------------------------- README.md

func readmePrefFile() string { return parentDir(locationFile()) + "/readme" }

// readmeWanted: the saved answer, else ask once in a terminal and save it.
// Scripts and agents (no terminal) are never asked: no README unless turned on.
func readmeWanted() bool {
	if ls, ok := lines(readmePrefFile()); ok && len(ls) > 0 {
		return ls[0] == "yes"
	}
	if !isTTY(os.Stdin) || !isTTY(os.Stdout) {
		return false
	}
	fmt.Print("Keep a README.md in the backup folder that lists the backed-up files? [y/N]: ")
	a := strings.ToLower(strings.TrimSpace(readLine()))
	yes := a == "y" || a == "yes"
	saveReadmePref(yes)
	fmt.Println("Saved. Turn it on later with: chezmu add-readme")
	return yes
}

func saveReadmePref(yes bool) {
	ans := "no"
	if yes {
		ans = "yes"
	}
	mkdirs(parentDir(readmePrefFile()), 0755)
	writeFile(readmePrefFile(), ans+"\n")
}

// writeReadme writes dotdir/README.md: a tree of what is backed up, each
// name shown as it appears in $HOME (dot_zshrc -> .zshrc).
func writeReadme() {
	var b strings.Builder
	b.WriteString("# dotfiles\n\nBacked up with [chezmu](https://github.com/tito-joe/chezmu). " +
		"Names are shown as they appear in your home folder.\n\n" +
		"Restore: `chezmu apply <this folder>` (add `-n -v` to preview).\n\n```\n~/\n")
	filepath.WalkDir(dotdir, func(path string, d os.DirEntry, err error) error {
		if err != nil || path == dotdir {
			return nil
		}
		rel := strings.TrimPrefix(path, dotdir+"/")
		if rel == ".git" || rel == "README.md" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		name, _, _ := mapPart(d.Name())
		if strings.HasPrefix(rel, "_chezmu") {
			name = d.Name() // chezmu's own files keep their names
		}
		if d.IsDir() {
			name += "/"
		}
		b.WriteString(strings.Repeat("  ", strings.Count(rel, "/")+1) + name + "\n")
		return nil
	})
	b.WriteString("```\n")
	writeFile(dotdir+"/README.md", b.String())
}

// cmdAddReadme turns the README on and writes it now.
func cmdAddReadme(args []string) int {
	setHome(os.Getenv("HOME"), "HOME is unset or unreadable")
	dotdir = resolveDir("", true)
	if !exists(dotdir) {
		die("backup folder does not exist yet (run chezmu backup first): ", dotdir, nil)
	}
	saveReadmePref(true)
	writeReadme()
	fmt.Printf("wrote %s/README.md; every backup now refreshes it\n", dotdir)
	return 0
}

func cmdBackup(args []string) int {
	home, dir := os.Getenv("HOME"), ""
	opts, rest, bad := getopt(args[1:], "s:t:m:nvGah")
	for _, o := range opts {
		switch o.c {
		case 'G':
			noGit = true
		case 'a':
			allDots = true
		case 's':
			dir = o.arg
		case 't':
			home = o.arg
		case 'm':
			maxSize = atol(o.arg) * 1024
		case 'n':
			dryRun = true
		case 'v':
			verbose = true
		case 'h':
			bad = 'h'
		}
	}
	if bad != 0 {
		fmt.Println("usage: chezmu backup [-s dotfiles-dir] [-t home] [-m max-KiB] [-n] [-v] [-G] [-a] [paths...]\n" +
			"  Copies the files of your profile (set it with `chezmu init`) from $HOME;\n" +
			"  -a = every top-level .* instead; paths given = just those. Goes into the\n" +
			"  dotfiles dir (default: $XDG_DATA_HOME/chezmu/src), named dot_x / private_ / executable_.\n" +
			"  Secrets (.ssh, .aws, tokens, keys...), caches, git clones and files over 1 MiB are\n" +
			"  skipped. Afterwards the dotfiles dir is git-committed (needs git; -G to skip, never pushes).")
		if bad == 'h' {
			return 0
		}
		return 2
	}
	setHome(home, "bad home dir")
	dotdir = resolveDir(dir, true)
	if !dryRun {
		mkdirs(dotdir, 0755)
	}

	if len(rest) > 0 {
		for _, a := range rest {
			abs, err := realpath(a)
			if err != nil || !strings.HasPrefix(abs, homeRoot+"/") {
				die("not under home: ", a, nil)
			}
			filepath.WalkDir(abs, bvisit)
		}
	} else if !allDots {
		loadProfile()
		if len(sel) == 0 {
			die("no profile yet: run `chezmu init` (detect) or `chezmu init bash vim ...` first", "", nil)
		}
		fmt.Print("profile:")
		for _, s := range sel {
			fmt.Printf(" %s", s)
		}
		fmt.Println()
		seen := map[string]bool{} // profiles share files (zsh, ohmyzsh, prezto): visit once
		for _, s := range sel {
			for _, p := range findProfile(s).paths {
				if seen[p] {
					continue
				}
				seen[p] = true
				abs := homeRoot + "/" + p
				if _, err := os.Lstat(abs); err == nil {
					filepath.WalkDir(abs, bvisit)
				}
			}
		}
		if selected("ohmyzsh") {
			omzManifest()
		}
		if selected("prezto") {
			preztoManifest()
		}
		if selected("brew") {
			brewDump()
		}
	} else {
		ents, err := os.ReadDir(homeRoot)
		if err != nil {
			die("cannot read ", homeRoot, nil)
		}
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") {
				filepath.WalkDir(homeRoot+"/"+e.Name(), bvisit)
			}
		}
	}
	suffix := ""
	if dryRun {
		suffix = " (dry run)"
	}
	fmt.Printf("%d new, %d updated, %d unchanged, %d skipped%s -> %s\n", bNew, bChanged,
		bSame, bSkipped, suffix, dotdir)
	if !dryRun && readmeWanted() {
		writeReadme()
	}
	if !dryRun && !noGit {
		gitVersion()
	}
	return 0
}

// ------------------------------------------------- oh-my-zsh restore

const omzDefaultURL = "https://github.com/ohmyzsh/ohmyzsh.git"

// The manifest may come from a repo pulled elsewhere: trust nothing in it.
func safeURL(u string) bool {
	return (strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "ssh://") || strings.HasPrefix(u, "git@")) &&
		!strings.ContainsAny(u, " \t'\";|&$`\\")
}

func safeRev(r string) bool {
	return len(r) >= 7 && len(r) <= 64 && strings.Trim(r, "0123456789abcdefABCDEF") == ""
}

func safeRelPath(r string) bool {
	var name string
	if strings.HasPrefix(r, "custom/plugins/") {
		name = r[15:]
	} else if strings.HasPrefix(r, "custom/themes/") {
		name = r[14:]
	} else {
		return false
	}
	return name != "" && name[0] != '.' && !strings.Contains(name, "/")
}

func short(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// omzRestore phase 0 installs oh-my-zsh itself when ~/.oh-my-zsh is missing;
// phase 1 re-clones each recorded custom plugin/theme, pinned to its commit.
// Reads <source>/_chezmu/ohmyzsh-clones.txt; does nothing if it is absent.
func omzRestore(phase int) {
	ls, ok := lines(srcRoot + "/_chezmu/ohmyzsh-clones.txt")
	if !ok {
		return
	}
	base := target + "/.oh-my-zsh"
	baseThere := exists(base)

	if phase == 0 {
		url := omzDefaultURL
		for _, line := range ls {
			f := strings.Fields(line)
			if len(f) >= 3 && f[0] == "ohmyzsh" && safeURL(f[1]) {
				url = f[1]
			}
		}
		if baseThere {
			fmt.Println("oh-my-zsh: already installed")
			return
		}
		if dryRun {
			fmt.Printf("oh-my-zsh: would install %s -> %s\n", url, base)
			return
		}
		if run("git", "clone", "--depth", "1", "-q", url, base) != 0 {
			fmt.Fprintf(os.Stderr, "chezmu: could not install oh-my-zsh from %s\n", url)
		} else {
			fmt.Printf("oh-my-zsh: installed %s\n", base)
		}
		return
	}

	done, have, bad := 0, 0, 0
	for _, line := range ls {
		f := strings.Fields(line)
		if len(f) < 3 || f[0] == "ohmyzsh" {
			continue
		}
		rel, url, rev := f[0], f[1], f[2]
		if !safeRelPath(rel) || !safeURL(url) || !safeRev(rev) {
			fmt.Fprintf(os.Stderr, "chezmu: refusing unsafe manifest line: %s\n", line)
			bad++
			continue
		}
		dest := base + "/" + rel
		if exists(dest) {
			have++
			continue
		}
		if dryRun {
			fmt.Printf("oh-my-zsh: would clone %s -> %s @ %s\n", url, dest, short(rev, 8))
			continue
		}
		mkdirs(parentDir(dest), 0755)
		if run("git", "clone", "-q", url, dest) != 0 {
			fmt.Fprintf(os.Stderr, "chezmu: clone failed: %s\n", url)
			continue
		}
		if run("git", "-C", dest, "checkout", "-q", rev) != 0 {
			fmt.Fprintf(os.Stderr, "chezmu: %s: commit %s not found, left at the default branch\n", rel, short(rev, 8))
		}
		done++
	}
	if done > 0 || have > 0 || bad > 0 {
		fmt.Printf("oh-my-zsh plugins/themes: %d restored, %d already there, %d refused\n", done, have, bad)
	}
}

// preztoRestore clones Prezto (and contrib/ clones) at the recorded commits
// when ~/.zprezto is missing. An existing ~/.zprezto is never touched.
func preztoRestore() {
	ls, ok := lines(srcRoot + "/_chezmu/prezto-clones.txt")
	if !ok {
		return
	}
	base := target + "/.zprezto"
	if exists(base) {
		fmt.Println("prezto: already installed")
		return
	}
	for _, line := range ls {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		name, url, rev := f[0], f[1], f[2]
		okName := name == "prezto" || (len(name) > 8 && strings.HasPrefix(name, "contrib/") && !strings.ContainsAny(name[8:], "/. "))
		if !okName || !safeURL(url) || !safeRev(rev) {
			fmt.Fprintf(os.Stderr, "chezmu: refusing unsafe manifest line: %s\n", line)
			continue
		}
		dest := base
		if name != "prezto" {
			dest = base + "/" + name
		}
		if dryRun {
			fmt.Printf("prezto: would clone %s -> %s @ %s\n", url, dest, short(rev, 8))
			continue
		}
		if run("git", "clone", "-q", "--recursive", url, dest) != 0 {
			fmt.Fprintf(os.Stderr, "chezmu: clone failed: %s\n", url)
			if name == "prezto" {
				return
			}
			continue
		}
		if run("git", "-C", dest, "checkout", "-q", rev) != 0 {
			fmt.Fprintf(os.Stderr, "chezmu: %s: commit %s not found, left at the default branch\n", name, short(rev, 8))
		} else {
			run("git", "-C", dest, "submodule", "update", "-q", "--init", "--recursive")
		}
		fmt.Printf("prezto: restored %s\n", dest)
	}
}

// cmdHelp: instructions tailored to the machine it is running on.
func cmdHelp() int {
	shell := loginShell()
	setHome(os.Getenv("HOME"), "HOME is unset or unreadable")
	dotdir = resolveDir("", false)
	sel = nil
	loadProfile()
	have := sel
	detectProfiles()
	mac := runtime.GOOS == "darwin"

	fmt.Print("chezmu: back up your dotfiles into a git-versioned folder.\n\n")
	fmt.Println("Your environment")
	fmt.Printf("  system:        %s\n", sysname())
	sh := shell
	if sh == "" {
		sh = "unknown"
	}
	fmt.Printf("  shell:         %s\n", sh)
	fmt.Printf("  home:          %s\n", homeRoot)
	state := "not created yet"
	if exists(dotdir + "/.git") {
		state = "exists, git-versioned"
	}
	fmt.Printf("  backup folder: %s (%s)\n", dotdir, state)
	fmt.Print("  profile:      ")
	if len(have) > 0 {
		for _, h := range have {
			fmt.Printf(" %s", h)
		}
	} else {
		fmt.Print(" not set yet")
	}
	fmt.Print("\n  detected here:")
	zsh, omz, prezto, hasBrew := false, false, false, false
	for _, s := range sel {
		fmt.Printf(" %s", s)
		zsh = zsh || s == "zsh"
		omz = omz || s == "ohmyzsh"
		prezto = prezto || s == "prezto"
		hasBrew = hasBrew || s == "brew"
	}
	fmt.Print("\n\n\n")

	fmt.Println("Do this")
	if len(have) == 0 {
		fmt.Println("  1. chezmu init            asks where to store the backup (once), then picks your profile")
		fmt.Println("     chezmu init zsh vim git   ...or say it yourself (chezmu init -l lists all)")
	} else {
		fmt.Println("  1. chezmu init ...        only if your setup changed (rewrites the profile)")
	}
	fmt.Println("  2. chezmu backup -n -v    preview: lists what would be copied and what is skipped")
	fmt.Println("  3. chezmu backup          copy it, then git-commit the folder (nothing is sent anywhere)")
	fmt.Print("  4. optional: in the backup folder run `git remote add origin <url>` and send it yourself\n" +
		"     (read the preview first, the secret check is a heuristic)\n\n")

	fmt.Println("For your setup")
	if mac {
		fmt.Println("  macOS:  Terminal runs login shells, so with bash put things in .bash_profile too.")
	}
	if hasBrew {
		fmt.Println("  brew:   backup writes _chezmu/Brewfile (what `brew bundle dump` lists).\n" +
			"          Restore on a new Mac: brew bundle --file=<backup folder>/_chezmu/Brewfile")
	} else if mac {
		fmt.Println("  brew:   not found in PATH; install Homebrew, then `chezmu init ... brew`.")
	}
	if prezto {
		fmt.Println("  Prezto: your runcoms (.zpreztorc, .zprofile, .zshenv...) are copied through\n" +
			"          their links into ~/.zprezto; the clone itself is recorded in\n" +
			"          _chezmu/prezto-clones.txt and re-cloned by `chezmu apply` if missing.")
	}
	if omz {
		fmt.Println("  Oh My Zsh: .oh-my-zsh/custom is copied (your own files); plugins and themes that\n" +
			"          are git clones are recorded in _chezmu/ohmyzsh-clones.txt (url + commit).\n" +
			"          On a new machine `chezmu apply` installs oh-my-zsh if missing, then\n" +
			"          re-clones each plugin/theme at its recorded commit. Nothing else to do.")
	} else if zsh && !prezto {
		fmt.Println("  zsh:    .zshrc .zprofile .zshenv are backed up. Using Oh My Zsh? chezmu init zsh ohmyzsh")
	}
	if strings.Contains(shell, "bash") && !mac {
		fmt.Println("  bash:   .bashrc .bash_profile .bash_aliases .profile .inputrc are backed up.")
	}
	if strings.Contains(shell, "fish") {
		fmt.Println("  fish:   ~/.config/fish is backed up (secrets in it are skipped).")
	}
	fmt.Print("  Never backed up: .ssh, .aws, .gnupg, tokens, keys, history, caches, node_modules,\n" +
		"          .pnpm-store, nested git clones, files over 1 MiB.\n\n")

	fmt.Println("Restore on another machine")
	fmt.Print("  git clone <your-backup-repo> ~/dotfiles && chezmu apply ~/dotfiles\n" +
		"  (apply copies dot_zshrc back to ~/.zshrc, and so on; add -n to preview)\n\n")
	fmt.Println("Other: chezmu backup -a (every top-level dotfile), chezmu backup <paths> (just those),\n" +
		"       chezmu where [dir] (show/change the backup folder), chezmu add-readme (list files in README.md), -s <dir> (one-off folder),\n" +
		"       -t <dir> (other home), -G (skip the git commit)")
	return 0
}

func usage() {
	fmt.Println("usage: chezmu [-b branch] [-c cachedir] [-t targetdir] [-n] [-v] <repo-url | local-dir>\n" +
		"  -b  branch or tag to fetch (default: remote HEAD)\n" +
		"  -c  where the clone lives (default: $XDG_DATA_HOME/chezmu/src)\n" +
		"  -t  where files are written (default: $HOME)\n" +
		"  -n  dry run: print what would change, write nothing\n" +
		"  -v  list every changed file")
}

func cmdApply(args []string) int {
	branch, cache := "", ""
	target = os.Getenv("HOME")
	opts, rest, bad := getopt(args, "b:c:t:nvh")
	for _, o := range opts {
		switch o.c {
		case 'b':
			branch = o.arg
		case 'c':
			cache = o.arg
		case 't':
			target = o.arg
		case 'n':
			dryRun = true
		case 'v':
			verbose = true
		case 'h':
			bad = 'h'
		}
	}
	if bad != 0 {
		usage()
		if bad == 'h' {
			return 0
		}
		return 2
	}
	if len(rest) != 1 || target == "" {
		usage()
		return 2
	}
	repo := rest[0]
	if cache == "" {
		cache = defaultDir()
	}

	var err error
	if st, e := os.Stat(repo); e == nil && st.IsDir() {
		// existing local directory (git repo or not): use it as the source
		if srcRoot, err = realpath(repo); err != nil {
			die("bad path: ", repo, err)
		}
	} else {
		if exists(cache + "/.git") {
			ref := branch
			if ref == "" {
				ref = "HEAD"
			}
			if run("git", "-C", cache, "fetch", "--depth", "1", "-q", "origin", ref) != 0 {
				die("git fetch failed", "", nil)
			}
			if run("git", "-C", cache, "reset", "--hard", "-q", "FETCH_HEAD") != 0 {
				die("git reset failed", "", nil)
			}
		} else {
			if p := parentDir(cache); p != "" {
				mkdirs(p, 0755)
			}
			argv := []string{"git", "clone", "--depth", "1", "-q"}
			if branch != "" {
				argv = append(argv, "-b", branch)
			}
			if run(append(argv, repo, cache)...) != 0 {
				die("git clone failed", "", nil)
			}
		}
		if srcRoot, err = realpath(cache); err != nil {
			die("bad path: ", cache, err)
		}
	}
	loadIgnore()

	omzRestore(0) // oh-my-zsh must exist before its custom/ files are copied in
	preztoRestore()
	if err := filepath.WalkDir(srcRoot, visit); err != nil {
		die("walk failed: ", srcRoot, err)
	}
	omzRestore(1)

	suffix := ""
	if dryRun {
		suffix = " (dry run)"
	}
	fmt.Printf("%d new, %d updated, %d unchanged%s\n", nNew, nChanged, nSame, suffix)
	return 0
}

// cmdSync asks which way to copy, then runs backup or apply on the backup folder.
// `chezmu sync backup|restore` skips the question (for scripts, no terminal).
func cmdSync(args []string) int {
	way := ""
	if len(args) > 1 {
		way = args[1]
	}
	dir := resolveDir("", true)
	if way == "" {
		if !isTTY(os.Stdin) {
			fmt.Fprintln(os.Stderr, "chezmu: no terminal to ask; use: chezmu sync backup | chezmu sync restore")
			return 2
		}
		home := os.Getenv("HOME")
		fmt.Printf("Sync which way?\n  1) backup   %s -> %s\n  2) restore  %s -> %s\nChoose 1 or 2: ",
			home, dir, dir, home)
		switch readLine() {
		case "1":
			way = "backup"
		case "2":
			way = "restore"
		default:
			fmt.Println("nothing done")
			return 1
		}
	}
	switch way {
	case "backup", "1":
		return cmdBackup([]string{"backup", "-s", dir})
	case "restore", "2":
		if !exists(dir) {
			die("backup folder does not exist yet: ", dir, nil)
		}
		return cmdApply([]string{dir})
	}
	fmt.Fprintln(os.Stderr, "usage: chezmu sync [backup|restore]")
	return 2
}

func main() {
	a := os.Args
	if len(a) == 1 || a[1] == "help" || a[1] == "--help" {
		os.Exit(cmdHelp())
	}
	switch a[1] {
	case "sync":
		os.Exit(cmdSync(a[1:]))
	case "add-readme":
		os.Exit(cmdAddReadme(a[1:]))
	case "where":
		os.Exit(cmdWhere(a[1:]))
	case "init":
		os.Exit(cmdInit(a[1:]))
	case "backup":
		os.Exit(cmdBackup(a[1:]))
	case "apply":
		os.Exit(cmdApply(a[2:]))
	}
	os.Exit(cmdApply(a[1:]))
}
