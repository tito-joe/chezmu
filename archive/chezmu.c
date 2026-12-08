/*
 * chezmu - a tiny, fast subset of chezmoi.
 *
 * Shallow-clones (or fast-forwards) a dotfiles repo into a cache dir, then
 * copies its files into a target dir (default $HOME). No templates, no
 * encryption, no state database. Files whose content already matches are
 * left untouched, so a re-run is cheap and idempotent.
 *
 * Source name mapping (chezmoi-compatible subset), applied per path part:
 *   dot_foo         -> .foo
 *   private_x       -> x, mode 0600 (dirs 0700)
 *   executable_x    -> x, mode +x
 *   prefixes may be combined: private_dot_ssh -> .ssh
 * Skipped: .git, names listed in .chezmu-ignore (one exact name per line), README*,
 *          LICENSE*.
 *
 * Commands: init (pick profiles), backup (home -> dotfiles dir), apply (repo -> home; default).
 * Build: make     Usage: chezmu -h
 */
#define _GNU_SOURCE
#include <errno.h>
#include <dirent.h>
#include <fcntl.h>
#include <ftw.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/types.h>
#include <sys/utsname.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

static const char *target;
static char src_root[PATH_MAX];
static size_t src_len;
static int dry_run, verbose;
static int n_new, n_changed, n_same;

static char (*ignore)[NAME_MAX + 1];
static int n_ignore;

static void die(const char *msg, const char *arg)
{
	fprintf(stderr, "chezmu: %s%s%s%s%s\n", msg, arg ? " '" : "",
		arg ? arg : "", arg ? "'" : "", errno ? strerror(errno) : "");
	exit(1);
}

static int run(char *const argv[])
{
	pid_t p = fork();
	if (p < 0)
		die("fork failed: ", NULL);
	if (p == 0) {
		execvp(argv[0], argv);
		_exit(127);
	}
	int st;
	if (waitpid(p, &st, 0) < 0)
		die("waitpid failed: ", NULL);
	return WIFEXITED(st) ? WEXITSTATUS(st) : 1;
}

static void load_ignore(void)
{
	char path[PATH_MAX];
	snprintf(path, sizeof path, "%s/.chezmu-ignore", src_root);
	FILE *f = fopen(path, "r");
	if (!f)
		return;
	char line[NAME_MAX + 2];
	while (fgets(line, sizeof line, f)) {
		line[strcspn(line, "\r\n")] = 0;
		if (!*line || *line == '#')
			continue;
		ignore = realloc(ignore, (n_ignore + 1) * sizeof *ignore);
		if (!ignore)
			die("out of memory", NULL);
		snprintf(ignore[n_ignore++], NAME_MAX + 1, "%.*s", NAME_MAX, line);
	}
	fclose(f);
}

static int ignored(const char *name)
{
	if (!strcmp(name, ".git") || !strncmp(name, "README", 6) ||
	    !strncmp(name, "LICENSE", 7) || !strcmp(name, ".chezmu-ignore") || !strcmp(name, "_chezmu"))
		return 1;
	for (int i = 0; i < n_ignore; i++)
		if (!strcmp(ignore[i], name))
			return 1;
	return 0;
}

/* Map one source path component to its target name; sets flags. */
static void map_part(const char *in, char *out, int *priv, int *exec)
{
	for (;;) {
		if (!strncmp(in, "private_", 8))
			*priv = 1, in += 8;
		else if (!strncmp(in, "executable_", 11))
			*exec = 1, in += 11;
		else
			break;
	}
	if (!strncmp(in, "dot_", 4))
		snprintf(out, NAME_MAX + 1, ".%s", in + 4);
	else
		snprintf(out, NAME_MAX + 1, "%s", in);
}

/*
 * Translate a source path (relative to src_root) into a target path.
 * Returns 0 if any component is ignored. *priv/*exec reflect the last part.
 */
static int map_path(const char *rel, char *dst, size_t cap, int *priv, int *exec)
{
	char buf[PATH_MAX], *save, *tok;
	snprintf(buf, sizeof buf, "%s", rel);
	snprintf(dst, cap, "%s", target);
	for (tok = strtok_r(buf, "/", &save); tok; tok = strtok_r(NULL, "/", &save)) {
		if (ignored(tok))
			return 0;
		char part[NAME_MAX + 1];
		*priv = *exec = 0;
		map_part(tok, part, priv, exec);
		size_t l = strlen(dst);
		snprintf(dst + l, cap - l, "/%s", part);
	}
	return 1;
}

static int same_content(const char *a, const char *b, off_t size)
{
	FILE *fa = fopen(a, "rb"), *fb = fopen(b, "rb");
	int same = fa && fb;
	char x[65536], y[65536];
	while (same && size > 0) {
		size_t n = size > (off_t)sizeof x ? sizeof x : (size_t)size;
		if (fread(x, 1, n, fa) != n || fread(y, 1, n, fb) != n ||
		    memcmp(x, y, n))
			same = 0;
		size -= n;
	}
	if (fa)
		fclose(fa);
	if (fb)
		fclose(fb);
	return same;
}

static void mkdirs(const char *path, mode_t mode)
{
	char buf[PATH_MAX];
	snprintf(buf, sizeof buf, "%s", path);
	for (char *p = buf + 1; *p; p++) {
		if (*p != '/')
			continue;
		*p = 0;
		if (mkdir(buf, 0755) && errno != EEXIST)
			die("mkdir failed: ", buf);
		*p = '/';
	}
	if (mkdir(buf, mode) && errno != EEXIST)
		die("mkdir failed: ", buf);
}

static void copy_file(const char *from, const char *to, mode_t mode)
{
	char tmp[PATH_MAX];
	snprintf(tmp, sizeof tmp, "%s.chezmu-tmp", to);
	int in = open(from, O_RDONLY);
	int out = open(tmp, O_WRONLY | O_CREAT | O_TRUNC, mode);
	if (in < 0 || out < 0)
		die("open failed: ", in < 0 ? from : tmp);
	char buf[65536];
	ssize_t n;
	while ((n = read(in, buf, sizeof buf)) > 0)
		if (write(out, buf, n) != n)
			die("write failed: ", tmp);
	if (n < 0)
		die("read failed: ", from);
	close(in);
	if (fchmod(out, mode))
		die("chmod failed: ", tmp);
	close(out);
	if (rename(tmp, to))
		die("rename failed: ", to);
}

static int visit(const char *path, const struct stat *sb, int flag, struct FTW *f)
{
	(void)f;
	if ((size_t)strlen(path) <= src_len)
		return 0; /* root itself */
	const char *rel = path + src_len + 1;
	char dst[PATH_MAX];
	int priv = 0, exec = 0;
	if (!map_path(rel, dst, sizeof dst, &priv, &exec))
		return (flag == FTW_D) ? FTW_SKIP_SUBTREE : 0;

	if (flag == FTW_D) {
		if (!dry_run)
			mkdirs(dst, priv ? 0700 : 0755);
		return 0;
	}
	if (flag != FTW_F)
		return 0; /* symlinks etc. are not handled */

	mode_t mode = (sb->st_mode & 0111) || exec ? 0755 : 0644;
	if (priv)
		mode &= 0700;

	struct stat ds;
	if (stat(dst, &ds) == 0) {
		if (ds.st_size == sb->st_size &&
		    same_content(path, dst, sb->st_size)) {
			n_same++;
			if (!dry_run && (ds.st_mode & 0777) != mode)
				chmod(dst, mode);
			return 0;
		}
		n_changed++;
		if (verbose || dry_run)
			printf("update %s\n", dst);
	} else {
		n_new++;
		if (verbose || dry_run)
			printf("add    %s\n", dst);
	}
	if (!dry_run) {
		char dir[PATH_MAX];
		snprintf(dir, sizeof dir, "%s", dst);
		char *slash = strrchr(dir, '/');
		if (slash && slash != dir) {
			*slash = 0;
			mkdirs(dir, 0755);
		}
		copy_file(path, dst, mode);
	}
	return 0;
}

static const char *default_dir(char *buf, size_t cap)
{
	const char *x = getenv("XDG_DATA_HOME"), *h = getenv("HOME");
	if (x && *x)
		snprintf(buf, cap, "%s/chezmu/src", x);
	else if (h)
		snprintf(buf, cap, "%s/.local/share/chezmu/src", h);
	else
		die("set -s/-c, HOME is unset", NULL);
	return buf;
}


/* ---------------------------------------------------------------- backup */

static char home_root[PATH_MAX], dotdir[PATH_MAX];
static size_t home_len;
static int b_new, b_changed, b_same, b_skipped;
static int no_git, all_dots;
static off_t max_size = 1 << 20; /* 1 MiB: configs are small, blobs are not */

/* Profiles: what a user says they use -> the paths (relative to $HOME) to back up. */
struct profile {
	const char *name;
	const char *paths[10];
};
static const struct profile profiles[] = {
	{"bash", {".bashrc", ".bash_profile", ".bash_login", ".bash_logout", ".bash_aliases", ".profile", ".inputrc"}},
	{"zsh", {".zshrc", ".zprofile", ".zshenv", ".zlogin", ".zlogout", ".p10k.zsh"}},
	{"ohmyzsh", {".zshrc", ".zprofile", ".zshenv", ".p10k.zsh", ".oh-my-zsh/custom"}},
	{"fish", {".config/fish"}},
	{"tmux", {".tmux.conf", ".config/tmux", ".screenrc"}},
	{"git", {".gitconfig", ".gitignore_global", ".gitattributes_global", ".config/git"}},
	{"vim", {".vimrc", ".gvimrc", ".vim", ".ideavimrc"}},
	{"nvim", {".config/nvim"}},
	{"emacs", {".emacs", ".emacs.d/init.el", ".config/emacs", ".spacemacs"}},
	{"nano", {".nanorc", ".config/nano"}},
	{"helix", {".config/helix"}},
	{"vscode", {".config/Code/User/settings.json", ".config/Code/User/keybindings.json",
		    ".config/Code/User/snippets"}},
	{"terminals", {".config/alacritty", ".alacritty.toml", ".config/kitty", ".wezterm.lua",
		       ".config/wezterm", ".config/foot", ".config/ghostty"}},
	{"starship", {".config/starship.toml"}},
	{"npm", {".npmrc", ".yarnrc"}},
	{"cargo", {".cargo/config.toml", ".cargo/config"}},
	{"pip", {".pip/pip.conf", ".config/pip/pip.conf"}},
	{"editorconfig", {".editorconfig"}},
	{"brew", {NULL}}, /* no files: runs `brew bundle dump` into _chezmu/Brewfile */
	{NULL, {NULL}}};

static const struct profile *find_profile(const char *name)
{
	for (int i = 0; profiles[i].name; i++)
		if (!strcmp(profiles[i].name, name))
			return &profiles[i];
	return NULL;
}

/* Relative paths never backed up: secrets, caches, history, big app data. */
static const char *skip_paths[] = {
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
	".copilot/logs", "logs", "log", "tmp", "Cache", "CachedData", "plugged", NULL};
/* Name fragments that suggest a secret. */
static const char *skip_words[] = {"token", "secret", "credential", "id_rsa",
				   "id_ed25519", "_history", ".history", "hosts.yml",
				   ".netrc", ".pem", ".key", NULL};

static int skip_rel(const char *rel)
{
	for (int i = 0; skip_paths[i]; i++) {
		size_t l = strlen(skip_paths[i]);
		const char *hit = rel;
		/* match as a path prefix, or as any component for bare names */
		if (!strncmp(rel, skip_paths[i], l) && (!rel[l] || rel[l] == '/'))
			return 1;
		if (!strchr(skip_paths[i], '/'))
			while ((hit = strstr(hit, skip_paths[i]))) {
				if ((hit == rel || hit[-1] == '/') &&
				    (!hit[l] || hit[l] == '/'))
					return 1;
				hit++;
			}
	}
	const char *base = strrchr(rel, '/');
	base = base ? base + 1 : rel;
	for (int i = 0; skip_words[i]; i++)
		if (strcasestr(base, skip_words[i]))
			return 1;
	return 0;
}

/* Build the dotfiles-dir path for a path under $HOME (reverse of map_path). */
static void rev_path(const char *abs, char *out, size_t cap)
{
	char rel[PATH_MAX], walk[PATH_MAX], *save, *tok;
	snprintf(rel, sizeof rel, "%s", abs + home_len + 1);
	snprintf(walk, sizeof walk, "%s", home_root);
	snprintf(out, cap, "%s", dotdir);
	for (tok = strtok_r(rel, "/", &save); tok; tok = strtok_r(NULL, "/", &save)) {
		size_t l = strlen(walk);
		snprintf(walk + l, sizeof walk - l, "/%s", tok);
		struct stat ds;
		const char *pre1 = "", *pre2 = "";
		if (stat(walk, &ds) == 0) {
			if (S_ISDIR(ds.st_mode) && (ds.st_mode & 077) == 0)
				pre1 = "private_";
			else if (S_ISREG(ds.st_mode) && (ds.st_mode & 0111))
				pre2 = "executable_";
		}
		l = strlen(out);
		if (*tok == '.')
			snprintf(out + l, cap - l, "/%s%sdot_%s", pre1, pre2, tok + 1);
		else
			snprintf(out + l, cap - l, "/%s%s%s", pre1, pre2, tok);
	}
}

/* Content markers of credentials; a hit skips the file (see -v). */
static const char *secret_marks[] = {"PRIVATE KEY-----", "token:", "oauth_token", "password:",
				     "password=", "api_key", "apikey", "secret:", "\"token\"",
				     "AKIA", "_authToken", "authToken", NULL};

static int has_secret(const char *path, off_t size)
{
	FILE *f = fopen(path, "rb");
	if (!f)
		return 1;
	char *buf = malloc(size + 1);
	size_t n = buf ? fread(buf, 1, size, f) : 0;
	fclose(f);
	if (!buf)
		return 1;
	buf[n] = 0;
	int hit = 0;
	for (int i = 0; secret_marks[i] && !hit; i++)
		hit = memmem(buf, n, secret_marks[i], strlen(secret_marks[i])) != NULL;
	free(buf);
	return hit;
}

static int bvisit(const char *path, const struct stat *sb, int flag, struct FTW *f)
{
	(void)f;
	const char *rel = path + home_len + 1;
	if (skip_rel(rel)) {
		b_skipped++;
		if (verbose)
			printf("skip   %s\n", path);
		return flag == FTW_D ? FTW_SKIP_SUBTREE : 0;
	}
	if (flag == FTW_D) {
		char g[PATH_MAX];
		struct stat gs;
		snprintf(g, sizeof g, "%.*s/.git", PATH_MAX - 6, path);
		if (stat(g, &gs) == 0) { /* a git clone (plugin, project): not a config */
			b_skipped++;
			if (verbose)
				printf("skip   %s (git clone)\n", path);
			return FTW_SKIP_SUBTREE;
		}
		return 0;
	}
	if (flag != FTW_F || sb->st_size > max_size) {
		b_skipped++;
		if (verbose)
			printf("skip   %s (%s)\n", path, flag != FTW_F ? "not a regular file" : "too big");
		return 0;
	}
	if (has_secret(path, sb->st_size)) {
		b_skipped++;
		if (verbose)
			printf("skip   %s (looks like a secret)\n", path);
		return 0;
	}
	char dst[PATH_MAX];
	rev_path(path, dst, sizeof dst);
	mode_t mode = (sb->st_mode & 0111) ? 0755 : 0644;
	struct stat ds;
	if (stat(dst, &ds) == 0) {
		if (ds.st_size == sb->st_size && same_content(path, dst, sb->st_size)) {
			b_same++;
			return 0;
		}
		b_changed++;
		if (verbose || dry_run)
			printf("update %s\n", dst);
	} else {
		b_new++;
		if (verbose || dry_run)
			printf("add    %s\n", dst);
	}
	if (!dry_run) {
		char dir[PATH_MAX];
		snprintf(dir, sizeof dir, "%s", dst);
		char *slash = strrchr(dir, '/');
		if (slash) {
			*slash = 0;
			mkdirs(dir, 0755);
		}
		copy_file(path, dst, mode);
	}
	return 0;
}



/* ---------------------------------------------------- backup location */

static void location_file(char *out, size_t cap)
{
	const char *x = getenv("XDG_CONFIG_HOME"), *h = getenv("HOME");
	if (x && *x)
		snprintf(out, cap, "%s/chezmu/location", x);
	else
		snprintf(out, cap, "%s/.config/chezmu/location", h ? h : "");
}

static int saved_location(char *out, size_t cap)
{
	char path[PATH_MAX];
	location_file(path, sizeof path);
	FILE *f = fopen(path, "r");
	if (!f)
		return 0;
	int ok = fgets(out, cap, f) != NULL;
	fclose(f);
	out[strcspn(out, "\r\n")] = 0;
	return ok && *out;
}

static void save_location(const char *dir)
{
	char path[PATH_MAX], parent[PATH_MAX];
	location_file(path, sizeof path);
	snprintf(parent, sizeof parent, "%s", path);
	*strrchr(parent, '/') = 0;
	mkdirs(parent, 0755);
	FILE *f = fopen(path, "w");
	if (!f)
		die("cannot write ", path);
	fprintf(f, "%s\n", dir);
	fclose(f);
}

/* Turn what the user typed (~, relative) into an absolute path. */
static void absolutize(const char *in, char *out, size_t cap)
{
	const char *h = getenv("HOME");
	char cwd[PATH_MAX];
	if (in[0] == '~' && (!in[1] || in[1] == '/') && h)
		snprintf(out, cap, "%s%s", h, in + 1);
	else if (in[0] == '/')
		snprintf(out, cap, "%s", in);
	else if (getcwd(cwd, sizeof cwd))
		snprintf(out, cap, "%s/%s", cwd, in);
	else
		die("cannot resolve path: ", in);
}

/*
 * Where the backup lives: -s wins; else the saved choice; else ask once
 * (when run in a terminal) and remember the answer; else the default.
 */
static const char *resolve_dir(const char *opt, char *buf, size_t cap, int may_ask)
{
	if (opt)
		return opt;
	if (saved_location(buf, cap))
		return buf;
	char def[PATH_MAX];
	default_dir(def, sizeof def);
	if (!may_ask || dry_run || !isatty(0) || !isatty(1)) {
		snprintf(buf, cap, "%s", def);
		return buf;
	}
	char ans[PATH_MAX];
	printf("Where should chezmu store your backup (a folder; it becomes a git repo)?\n[%s]: ", def);
	fflush(stdout);
	if (!fgets(ans, sizeof ans, stdin))
		ans[0] = 0;
	ans[strcspn(ans, "\r\n")] = 0;
	absolutize(*ans ? ans : def, buf, cap);
	save_location(buf);
	printf("Saved. Change it later with: chezmu where <folder>\n");
	return buf;
}

static int cmd_where(int argc, char **argv)
{
	char buf[PATH_MAX], abs[PATH_MAX];
	if (argc > 1) {
		absolutize(argv[1], abs, sizeof abs);
		save_location(abs);
		printf("backup folder set to %s\n", abs);
		return 0;
	}
	if (saved_location(buf, sizeof buf))
		printf("%s\n", buf);
	else
		printf("%s (default; set one with: chezmu where <folder>)\n", default_dir(buf, sizeof buf));
	return 0;
}

/* ------------------------------------------------------- profiles / init */

static char sel[32][32];
static int n_sel;

static void profile_path(char *out, size_t cap)
{
	snprintf(out, cap, "%s/_chezmu/profile", dotdir);
}

static void load_profile(void)
{
	char path[PATH_MAX], line[64];
	profile_path(path, sizeof path);
	FILE *f = fopen(path, "r");
	if (!f)
		return;
	while (n_sel < 32 && fgets(line, sizeof line, f)) {
		line[strcspn(line, "\r\n")] = 0;
		if (*line && *line != '#' && find_profile(line))
			snprintf(sel[n_sel++], sizeof sel[0], "%s", line);
	}
	fclose(f);
}

static int selected(const char *name)
{
	for (int i = 0; i < n_sel; i++)
		if (!strcmp(sel[i], name))
			return 1;
	return 0;
}

static int exists_home(const char *rel)
{
	char p[PATH_MAX];
	struct stat st;
	snprintf(p, sizeof p, "%s/%s", home_root, rel);
	return lstat(p, &st) == 0;
}

static int in_path(const char *prog)
{
	const char *pv = getenv("PATH");
	char buf[PATH_MAX], cand[PATH_MAX], *save, *tok;
	if (!pv)
		return 0;
	snprintf(buf, sizeof buf, "%s", pv);
	for (tok = strtok_r(buf, ":", &save); tok; tok = strtok_r(NULL, ":", &save)) {
		snprintf(cand, sizeof cand, "%s/%s", tok, prog);
		if (access(cand, X_OK) == 0)
			return 1;
	}
	return 0;
}

/* Guess profiles from the shell, tools and OS. Returns count written to sel. */
static void detect_profiles(void)
{
	static const struct { const char *name, *probe[4]; } rules[] = {
		{"bash", {".bashrc", ".bash_profile"}}, {"zsh", {".zshrc", ".zprofile"}},
		{"ohmyzsh", {".oh-my-zsh"}}, {"fish", {".config/fish"}},
		{"tmux", {".tmux.conf", ".config/tmux"}}, {"git", {".gitconfig", ".config/git"}},
		{"vim", {".vimrc", ".vim"}}, {"nvim", {".config/nvim"}},
		{"emacs", {".emacs", ".emacs.d", ".config/emacs"}}, {"nano", {".nanorc"}},
		{"helix", {".config/helix"}}, {"vscode", {".config/Code/User/settings.json"}},
		{"terminals", {".config/alacritty", ".config/kitty", ".wezterm.lua", ".config/ghostty"}},
		{"starship", {".config/starship.toml"}}, {"npm", {".npmrc"}},
		{"cargo", {".cargo/config.toml"}}, {"pip", {".pip/pip.conf", ".config/pip/pip.conf"}},
		{"editorconfig", {".editorconfig"}}};
	n_sel = 0;
	const char *shell = getenv("SHELL");
	const char *base = shell ? strrchr(shell, '/') : NULL;
	base = base ? base + 1 : shell;
	for (size_t i = 0; i < sizeof rules / sizeof rules[0]; i++) {
		int hit = base && !strcmp(rules[i].name, base); /* the login shell counts */
		for (int j = 0; j < 4 && rules[i].probe[j] && !hit; j++)
			hit = exists_home(rules[i].probe[j]);
		if (hit && n_sel < 32)
			snprintf(sel[n_sel++], sizeof sel[0], "%s", rules[i].name);
	}
	struct utsname u;
	if ((uname(&u) == 0 && !strcmp(u.sysname, "Darwin")) || in_path("brew"))
		snprintf(sel[n_sel++], sizeof sel[0], "brew"); /* mac, or brew is installed */
}

static int cmd_init(int argc, char **argv)
{
	const char *home = getenv("HOME"), *dir = NULL;
	char dirbuf[PATH_MAX];
	int c, list = 0;
	while ((c = getopt(argc, argv, "s:t:lh")) != -1) {
		switch (c) {
		case 's': dir = optarg; break;
		case 't': home = optarg; break;
		case 'l': list = 1; break;
		default:
			puts("usage: chezmu init [-s dotfiles-dir] [-t home] [-l] [profile...]\n"
			     "  Record which environment you use; backup then copies only that.\n"
			     "  No profile names = detect from $SHELL, installed tools and the OS (mac -> brew).\n"
			     "  -l lists the profiles. Example: chezmu init zsh ohmyzsh vim git brew");
			return c == 'h' ? 0 : 2;
		}
	}
	if (list) {
		for (int i = 0; profiles[i].name; i++) {
			printf("%-13s", profiles[i].name);
			for (int j = 0; profiles[i].paths[j]; j++)
				printf(" %s", profiles[i].paths[j]);
			puts(profiles[i].paths[0] ? "" : " (brew bundle dump -> _chezmu/Brewfile)");
		}
		return 0;
	}
	if (!home || !realpath(home, home_root))
		die("bad home dir", home);
	dir = resolve_dir(dir, dirbuf, sizeof dirbuf, 1);
	snprintf(dotdir, sizeof dotdir, "%s", dir);
	if (optind < argc) {
		n_sel = 0;
		for (int i = optind; i < argc && n_sel < 32; i++) {
			if (!find_profile(argv[i]))
				die("unknown profile (see: chezmu init -l): ", argv[i]);
			if (!selected(argv[i]))
				snprintf(sel[n_sel++], sizeof sel[0], "%s", argv[i]);
		}
	} else {
		detect_profiles();
		printf("detected:");
	}
	if (!n_sel)
		die("nothing selected or detected; name profiles, e.g. chezmu init bash vim", NULL);
	char path[PATH_MAX], d[PATH_MAX];
	profile_path(path, sizeof path);
	snprintf(d, sizeof d, "%s/_chezmu", dotdir);
	mkdirs(d, 0755);
	FILE *f = fopen(path, "w");
	if (!f)
		die("cannot write ", path);
	for (int i = 0; i < n_sel; i++) {
		fprintf(f, "%s\n", sel[i]);
		printf(" %s", sel[i]);
	}
	fclose(f);
	printf("\nprofile saved to %s (edit it, or rerun init with names)\n", path);
	return 0;
}

/* Run `git -C dir <args>` and capture the first line of output. */
static int git_out(const char *dir, const char *args, char *buf, size_t cap)
{
	char cmd[PATH_MAX + 128];
	if (strchr(dir, '\''))
		return -1;
	snprintf(cmd, sizeof cmd, "git -C '%s' %s 2>/dev/null", dir, args);
	FILE *p = popen(cmd, "r");
	if (!p)
		return -1;
	buf[0] = 0;
	if (fgets(buf, cap, p))
		buf[strcspn(buf, "\r\n")] = 0;
	return pclose(p) == 0 && *buf ? 0 : -1;
}

/*
 * Oh My Zsh custom plugins/themes are usually git clones, which backup skips.
 * Record where each came from (url + commit) so it can be cloned again.
 */
static void omz_manifest(void)
{
	static const char *subs[] = {"plugins", "themes"};
	char out[1 << 16], base[PATH_MAX], burl[512], brev[64];
	size_t used = 0;
	out[0] = 0;
	snprintf(base, sizeof base, "%s/.oh-my-zsh", home_root);
	if (!git_out(base, "remote get-url origin", burl, sizeof burl) &&
	    !git_out(base, "rev-parse HEAD", brev, sizeof brev))
		used = snprintf(out, sizeof out, "ohmyzsh %s %s\n", burl, brev);
	for (int i = 0; i < 2; i++) {
		char dir[PATH_MAX];
		snprintf(dir, sizeof dir, "%s/.oh-my-zsh/custom/%s", home_root, subs[i]);
		DIR *d = opendir(dir);
		struct dirent *e;
		if (!d)
			continue;
		while ((e = readdir(d))) {
			char clone[PATH_MAX], url[512], rev[64];
			if (e->d_name[0] == '.')
				continue;
			snprintf(clone, sizeof clone, "%s/%s", dir, e->d_name);
			if (git_out(clone, "remote get-url origin", url, sizeof url) ||
			    git_out(clone, "rev-parse HEAD", rev, sizeof rev))
				continue;
			int n = snprintf(out + used, sizeof out - used, "custom/%s/%s %s %s\n",
					 subs[i], e->d_name, url, rev);
			if (n > 0 && used + n < sizeof out)
				used += n;
		}
		closedir(d);
	}
	if (!used)
		return;
	if (verbose || dry_run)
		printf("manifest _chezmu/ohmyzsh-clones.txt:\n%s", out);
	if (dry_run)
		return;
	char path[PATH_MAX], d[PATH_MAX];
	snprintf(d, sizeof d, "%s/_chezmu", dotdir);
	mkdirs(d, 0755);
	snprintf(path, sizeof path, "%s/ohmyzsh-clones.txt", d);
	FILE *f = fopen(path, "w");
	if (!f)
		die("cannot write ", path);
	fputs(out, f);
	fclose(f);
}

static void brew_dump(void)
{
	char d[PATH_MAX], path[PATH_MAX];
	snprintf(d, sizeof d, "%s/_chezmu", dotdir);
	snprintf(path, sizeof path, "%s/Brewfile", d);
	if (dry_run) {
		printf("brew   would write %s\n", path);
		return;
	}
	mkdirs(d, 0755);
	char *argv[] = {"brew", "bundle", "dump", "--file", path, "--force", NULL};
	if (run(argv))
		fprintf(stderr, "chezmu: brew bundle dump failed (is brew installed?)\n");
	else
		printf("brew: wrote %s\n", path);
}

/* Version the dotfiles dir with git: init if needed, commit when changed. */
static void git_version(void)
{
	char stamp[64];
	time_t now = time(NULL);
	strftime(stamp, sizeof stamp, "backup %Y-%m-%d %H:%M:%S", localtime(&now));
	char gitdir[PATH_MAX];
	struct stat st;
	snprintf(gitdir, sizeof gitdir, "%s/.git", dotdir);
	if (stat(gitdir, &st)) {
		char *init[] = {"git", "-C", dotdir, "init", "-q", NULL};
		if (run(init)) {
			fprintf(stderr, "chezmu: git not available, backup is unversioned\n");
			return;
		}
	}
	char *add[] = {"git", "-C", dotdir, "add", "-A", NULL};
	if (run(add))
		die("git add failed", NULL);
	char *diff[] = {"git", "-C", dotdir, "diff", "--cached", "--quiet", NULL};
	if (run(diff) == 0) {
		puts("git: nothing new to commit");
		return;
	}
	char *commit[] = {"git", "-C", dotdir, "commit", "-q", "-m", stamp, NULL};
	if (run(commit)) { /* no git identity configured: use a local fallback */
		char *fb[] = {"git", "-C", dotdir, "-c", "user.name=chezmu", "-c",
			      "user.email=chezmu@localhost", "commit", "-q", "-m", stamp, NULL};
		if (run(fb))
			die("git commit failed", NULL);
	}
	printf("git: committed \"%s\" (not pushed)\n", stamp);
}

static int cmd_backup(int argc, char **argv)
{
	const char *home = getenv("HOME"), *dir = NULL;
	char dirbuf[PATH_MAX];
	int c;
	while ((c = getopt(argc, argv, "s:t:m:nvGah")) != -1) {
		if (c == 'G') { no_git = 1; continue; }
		if (c == 'a') { all_dots = 1; continue; }
		switch (c) {
		case 's': dir = optarg; break;
		case 't': home = optarg; break;
		case 'm': max_size = atol(optarg) * 1024; break;
		case 'n': dry_run = 1; break;
		case 'v': verbose = 1; break;
		default:
			puts("usage: chezmu backup [-s dotfiles-dir] [-t home] [-m max-KiB] [-n] [-v] [-G] [-a] [paths...]\n"
			     "  Copies the files of your profile (set it with `chezmu init`) from $HOME;\n"
			     "  -a = every top-level .* instead; paths given = just those. Goes into the\n"
			     "  dotfiles dir (default: $XDG_DATA_HOME/chezmu/src), named dot_x / private_ / executable_.\n"
			     "  Secrets (.ssh, .aws, tokens, keys...), caches, git clones and files over 1 MiB are\n"
			     "  skipped. Afterwards the dotfiles dir is git-committed (needs git; -G to skip, never pushes).");
			return c == 'h' ? 0 : 2;
		}
	}
	if (!home || !realpath(home, home_root))
		die("bad home dir", home);
	home_len = strlen(home_root);
	dir = resolve_dir(dir, dirbuf, sizeof dirbuf, 1);
	snprintf(dotdir, sizeof dotdir, "%s", dir);
	if (!dry_run)
		mkdirs(dotdir, 0755);

	if (optind < argc) {
		for (int i = optind; i < argc; i++) {
			char abs[PATH_MAX];
			if (!realpath(argv[i], abs) || strncmp(abs, home_root, home_len) ||
			    abs[home_len] != '/')
				die("not under home: ", argv[i]);
			nftw(abs, bvisit, 32, FTW_PHYS | FTW_ACTIONRETVAL);
		}
	} else if (!all_dots) {
		load_profile();
		if (!n_sel)
			die("no profile yet: run `chezmu init` (detect) or `chezmu init bash vim ...` first", NULL);
		printf("profile:");
		for (int i = 0; i < n_sel; i++)
			printf(" %s", sel[i]);
		puts("");
		for (int i = 0; i < n_sel; i++) {
			const struct profile *pr = find_profile(sel[i]);
			for (int j = 0; pr->paths[j]; j++) {
				char abs[PATH_MAX];
				struct stat cs;
				snprintf(abs, sizeof abs, "%s/%s", home_root, pr->paths[j]);
				if (lstat(abs, &cs) == 0)
					nftw(abs, bvisit, 32, FTW_PHYS | FTW_ACTIONRETVAL);
			}
		}
		if (selected("ohmyzsh"))
			omz_manifest();
		if (selected("brew"))
			brew_dump();
	} else {
		DIR *d = opendir(home_root);
		struct dirent *e;
		if (!d)
			die("cannot read ", home_root);
		while ((e = readdir(d))) {
			if (e->d_name[0] != '.' || !strcmp(e->d_name, ".") || !strcmp(e->d_name, ".."))
				continue;
			char abs[PATH_MAX];
			snprintf(abs, sizeof abs, "%s/%s", home_root, e->d_name);
			nftw(abs, bvisit, 32, FTW_PHYS | FTW_ACTIONRETVAL);
		}
		closedir(d);
	}
	printf("%d new, %d updated, %d unchanged, %d skipped%s -> %s\n", b_new, b_changed,
	       b_same, b_skipped, dry_run ? " (dry run)" : "", dotdir);
	if (!dry_run && !no_git)
		git_version();
	return 0;
}

/* ------------------------------------------------- oh-my-zsh restore */

#define OMZ_DEFAULT_URL "https://github.com/ohmyzsh/ohmyzsh.git"

/* The manifest may come from a repo pulled elsewhere: trust nothing in it. */
static int safe_url(const char *u)
{
	return (!strncmp(u, "https://", 8) || !strncmp(u, "ssh://", 6) || !strncmp(u, "git@", 4)) &&
	       !strpbrk(u, " \t'\";|&$`\\");
}

static int safe_rev(const char *r)
{
	size_t n = strlen(r);
	return n >= 7 && n <= 64 && strspn(r, "0123456789abcdefABCDEF") == n;
}

static int safe_rel(const char *r)
{
	const char *name;
	if (!strncmp(r, "custom/plugins/", 15))
		name = r + 15;
	else if (!strncmp(r, "custom/themes/", 14))
		name = r + 14;
	else
		return 0;
	return *name && *name != '.' && !strchr(name, '/');
}

/*
 * Phase 0: install oh-my-zsh itself when ~/.oh-my-zsh is missing.
 * Phase 1: re-clone each recorded custom plugin/theme, pinned to its commit.
 * Reads <source>/_chezmu/ohmyzsh-clones.txt; does nothing if it is absent.
 */
static void omz_restore(int phase)
{
	char path[PATH_MAX], base[PATH_MAX], line[1024];
	struct stat st;
	int done = 0, have = 0, bad = 0;
	snprintf(path, sizeof path, "%s/_chezmu/ohmyzsh-clones.txt", src_root);
	FILE *f = fopen(path, "r");
	if (!f)
		return;
	snprintf(base, sizeof base, "%s/.oh-my-zsh", target);
	int base_there = stat(base, &st) == 0;

	if (phase == 0) {
		char url[512] = OMZ_DEFAULT_URL;
		while (fgets(line, sizeof line, f)) {
			char tag[32], u[512], r[80];
			if (sscanf(line, "%31s %511s %79s", tag, u, r) == 3 && !strcmp(tag, "ohmyzsh") &&
			    safe_url(u))
				snprintf(url, sizeof url, "%s", u);
		}
		fclose(f);
		if (base_there) {
			puts("oh-my-zsh: already installed");
			return;
		}
		if (dry_run) {
			printf("oh-my-zsh: would install %s -> %s\n", url, base);
			return;
		}
		char *clone[] = {"git", "clone", "--depth", "1", "-q", url, base, NULL};
		if (run(clone))
			fprintf(stderr, "chezmu: could not install oh-my-zsh from %s\n", url);
		else
			printf("oh-my-zsh: installed %s\n", base);
		return;
	}

	while (fgets(line, sizeof line, f)) {
		char rel[256], url[512], rev[80], dest[PATH_MAX];
		if (sscanf(line, "%255s %511s %79s", rel, url, rev) != 3 || !strcmp(rel, "ohmyzsh"))
			continue;
		if (!safe_rel(rel) || !safe_url(url) || !safe_rev(rev)) {
			fprintf(stderr, "chezmu: refusing unsafe manifest line: %s", line);
			bad++;
			continue;
		}
		snprintf(dest, sizeof dest, "%s/%s", base, rel);
		if (stat(dest, &st) == 0) {
			have++;
			continue;
		}
		if (dry_run) {
			printf("oh-my-zsh: would clone %s -> %s @ %.8s\n", url, dest, rev);
			continue;
		}
		char parent[PATH_MAX];
		snprintf(parent, sizeof parent, "%s", dest);
		*strrchr(parent, '/') = 0;
		mkdirs(parent, 0755);
		char *clone[] = {"git", "clone", "-q", url, dest, NULL};
		if (run(clone)) {
			fprintf(stderr, "chezmu: clone failed: %s\n", url);
			continue;
		}
		char *pin[] = {"git", "-C", dest, "checkout", "-q", rev, NULL};
		if (run(pin))
			fprintf(stderr, "chezmu: %s: commit %.8s not found, left at the default branch\n", rel, rev);
		done++;
	}
	fclose(f);
	if (done || have || bad)
		printf("oh-my-zsh plugins/themes: %d restored, %d already there, %d refused\n", done, have, bad);
}

/* `chezmu help`: instructions tailored to the machine it is running on. */
static int cmd_help(void)
{
	const char *home = getenv("HOME"), *shell = getenv("SHELL");
	char dirbuf[PATH_MAX], have[32][32];
	struct utsname u;
	struct stat st;
	int n_have, mac, zsh, omz, has_brew;

	if (!home || !realpath(home, home_root))
		die("HOME is unset or unreadable", NULL);
	snprintf(dotdir, sizeof dotdir, "%s", resolve_dir(NULL, dirbuf, sizeof dirbuf, 0));
	n_sel = 0;
	load_profile();
	n_have = n_sel;
	memcpy(have, sel, sizeof have);
	detect_profiles();
	mac = uname(&u) == 0 && !strcmp(u.sysname, "Darwin");

	puts("chezmu: back up your dotfiles into a git-versioned folder.\n");
	puts("Your environment");
	printf("  system:        %s\n", uname(&u) == 0 ? u.sysname : "unknown");
	printf("  shell:         %s\n", shell ? shell : "unknown");
	printf("  home:          %s\n", home_root);
	snprintf(dirbuf, sizeof dirbuf, "%s/.git", dotdir);
	printf("  backup folder: %s (%s)\n", dotdir,
	       stat(dirbuf, &st) == 0 ? "exists, git-versioned" : "not created yet");
	printf("  profile:      ");
	if (n_have)
		for (int i = 0; i < n_have; i++)
			printf(" %s", have[i]);
	else
		printf(" not set yet");
	printf("\n  detected here:");
	zsh = omz = has_brew = 0;
	for (int i = 0; i < n_sel; i++) {
		printf(" %s", sel[i]);
		zsh |= !strcmp(sel[i], "zsh");
		omz |= !strcmp(sel[i], "ohmyzsh");
		has_brew |= !strcmp(sel[i], "brew");
	}
	puts("\n");

	puts("Do this");
	if (!n_have) {
		puts("  1. chezmu init            asks where to store the backup (once), then picks your profile");
		puts("     chezmu init zsh vim git   ...or say it yourself (chezmu init -l lists all)");
	} else {
		puts("  1. chezmu init ...        only if your setup changed (rewrites the profile)");
	}
	puts("  2. chezmu backup -n -v    preview: lists what would be copied and what is skipped");
	puts("  3. chezmu backup          copy it, then git-commit the folder (nothing is sent anywhere)");
	puts("  4. optional: in the backup folder run `git remote add origin <url>` and send it yourself\n"
	     "     (read the preview first, the secret check is a heuristic)\n");

	puts("For your setup");
	if (mac)
		puts("  macOS:  Terminal runs login shells, so with bash put things in .bash_profile too.");
	if (has_brew)
		puts("  brew:   backup writes _chezmu/Brewfile (what `brew bundle dump` lists).\n"
		     "          Restore on a new Mac: brew bundle --file=<backup folder>/_chezmu/Brewfile");
	else if (mac)
		puts("  brew:   not found in PATH; install Homebrew, then `chezmu init ... brew`.");
	if (omz)
		puts("  Oh My Zsh: .oh-my-zsh/custom is copied (your own files); plugins and themes that\n"
		     "          are git clones are recorded in _chezmu/ohmyzsh-clones.txt (url + commit).\n"
		     "          On a new machine `chezmu apply` installs oh-my-zsh if missing, then\n"
		     "          re-clones each plugin/theme at its recorded commit. Nothing else to do.");
	else if (zsh)
		puts("  zsh:    .zshrc .zprofile .zshenv are backed up. Using Oh My Zsh? chezmu init zsh ohmyzsh");
	if (shell && strstr(shell, "bash") && !mac)
		puts("  bash:   .bashrc .bash_profile .bash_aliases .profile .inputrc are backed up.");
	if (shell && strstr(shell, "fish"))
		puts("  fish:   ~/.config/fish is backed up (secrets in it are skipped).");
	puts("  Never backed up: .ssh, .aws, .gnupg, tokens, keys, history, caches, node_modules,\n"
	     "          .pnpm-store, nested git clones, files over 1 MiB.\n");

	puts("Restore on another machine");
	puts("  git clone <your-backup-repo> ~/dotfiles && chezmu apply ~/dotfiles\n"
	     "  (apply copies dot_zshrc back to ~/.zshrc, and so on; add -n to preview)\n");
	puts("Other: chezmu backup -a (every top-level dotfile), chezmu backup <paths> (just those),\n"
	     "       chezmu where [dir] (show/change the backup folder), -s <dir> (one-off folder),\n"
	     "       -t <dir> (other home), -G (skip the git commit)");
	return 0;
}

static void usage(void)
{
	puts("usage: chezmu [-b branch] [-c cachedir] [-t targetdir] [-n] [-v] <repo-url | local-dir>\n"
	     "  -b  branch or tag to fetch (default: remote HEAD)\n"
	     "  -c  where the clone lives (default: $XDG_DATA_HOME/chezmu/src)\n"
	     "  -t  where files are written (default: $HOME)\n"
	     "  -n  dry run: print what would change, write nothing\n"
	     "  -v  list every changed file");
}

int main(int argc, char **argv)
{
	const char *branch = NULL, *cache = NULL, *repo;
	int c;
	if (argc == 1 || !strcmp(argv[1], "help") || !strcmp(argv[1], "--help"))
		return cmd_help();
	if (argc > 1 && !strcmp(argv[1], "where"))
		return cmd_where(argc - 1, argv + 1);
	if (argc > 1 && !strcmp(argv[1], "init"))
		return cmd_init(argc - 1, argv + 1);
	if (argc > 1 && !strcmp(argv[1], "backup"))
		return cmd_backup(argc - 1, argv + 1);
	if (argc > 1 && !strcmp(argv[1], "apply"))
		argc--, argv++;
	target = getenv("HOME");
	while ((c = getopt(argc, argv, "b:c:t:nvh")) != -1) {
		switch (c) {
		case 'b': branch = optarg; break;
		case 'c': cache = optarg; break;
		case 't': target = optarg; break;
		case 'n': dry_run = 1; break;
		case 'v': verbose = 1; break;
		default: usage(); return c == 'h' ? 0 : 2;
		}
	}
	if (optind != argc - 1 || !target) {
		usage();
		return 2;
	}
	repo = argv[optind];

	char cachebuf[PATH_MAX];
	if (!cache)
		cache = default_dir(cachebuf, sizeof cachebuf);

	struct stat st;
	if (stat(repo, &st) == 0 && S_ISDIR(st.st_mode)) {
		/* existing local directory (git repo or not): use it as the source */
		if (!realpath(repo, src_root))
			die("bad path: ", repo);
	} else {
		char gitdir[PATH_MAX];
		snprintf(gitdir, sizeof gitdir, "%s/.git", cache);
		if (stat(gitdir, &st) == 0) {
			char *fetch[] = {"git", "-C", (char *)cache, "fetch", "--depth", "1", "-q",
					 "origin", (char *)(branch ? branch : "HEAD"), NULL};
			if (run(fetch))
				die("git fetch failed", NULL);
			char *reset[] = {"git", "-C", (char *)cache, "reset", "--hard", "-q",
					 "FETCH_HEAD", NULL};
			if (run(reset))
				die("git reset failed", NULL);
		} else {
			char parent[PATH_MAX];
			snprintf(parent, sizeof parent, "%s", cache);
			char *s = strrchr(parent, '/');
			if (s && s != parent) {
				*s = 0;
				mkdirs(parent, 0755);
			}
			char *clone[8] = {"git", "clone", "--depth", "1", "-q", NULL};
			int i = 5;
			if (branch) {
				clone[i++] = "-b";
				clone[i++] = (char *)branch;
			}
			char *full[12];
			int k = 0;
			for (int j = 0; j < i; j++)
				full[k++] = clone[j];
			full[k++] = (char *)repo;
			full[k++] = (char *)cache;
			full[k] = NULL;
			if (run(full))
				die("git clone failed", NULL);
		}
		if (!realpath(cache, src_root))
			die("bad path: ", cache);
	}
	src_len = strlen(src_root);
	load_ignore();

	omz_restore(0); /* oh-my-zsh must exist before its custom/ files are copied in */
	if (nftw(src_root, visit, 32, FTW_PHYS | FTW_ACTIONRETVAL))
		die("walk failed: ", src_root);
	omz_restore(1);

	printf("%d new, %d updated, %d unchanged%s\n", n_new, n_changed, n_same,
	       dry_run ? " (dry run)" : "");
	return 0;
}
