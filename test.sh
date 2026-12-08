#!/bin/sh
# Smoke test: build a fake dotfiles repo, apply it twice, check results.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT

repo=$t/repo; home=$t/home; cache=$t/cache
mkdir -p "$repo/dot_config/app" "$repo/private_dot_ssh" "$home"
echo 'export A=1' > "$repo/dot_bashrc"
echo 'k=v' > "$repo/dot_config/app/conf"
echo 'Host x' > "$repo/private_dot_ssh/config"
printf '#!/bin/sh\necho hi\n' > "$repo/executable_run.sh"
echo 'readme' > "$repo/README.md"
echo 'junk' > "$repo/skipme"; echo 'skipme' > "$repo/.chezmu-ignore"
git -C "$repo" init -q && git -C "$repo" add -A &&
	git -C "$repo" -c user.name=t -c user.email=t@t commit -qm init

# dry run must write nothing
"$here/chezmu" -n -c "$cache" -t "$home" "file://$repo" | grep -q 'dry run'
[ ! -e "$home/.bashrc" ]

out=$("$here/chezmu" -c "$cache" -t "$home" "file://$repo")
echo "$out" | grep -q '4 new, 0 updated, 0 unchanged' || { echo "FAIL run1: $out"; exit 1; }
[ "$(cat "$home/.bashrc")" = 'export A=1' ]
[ -f "$home/.config/app/conf" ]
[ "$(stat -c %a "$home/.ssh")" = 700 ]
[ -x "$home/run.sh" ]
[ ! -e "$home/README.md" ] && [ ! -e "$home/skipme" ]

out=$("$here/chezmu" -c "$cache" -t "$home" "file://$repo")
echo "$out" | grep -q '0 new, 0 updated, 4 unchanged' || { echo "FAIL run2: $out"; exit 1; }

echo 'export A=2' > "$repo/dot_bashrc"
git -C "$repo" -c user.name=t -c user.email=t@t commit -qam change
out=$("$here/chezmu" -c "$cache" -t "$home" "file://$repo")
echo "$out" | grep -q '0 new, 1 updated, 3 unchanged' || { echo "FAIL run3: $out"; exit 1; }
[ "$(cat "$home/.bashrc")" = 'export A=2' ]
echo "ok"

# ---- backup: home -> dotfiles dir
h2=$t/home2; d2=$t/dots
mkdir -p "$h2/.config/app" "$h2/.ssh" "$h2/.cache/x" "$h2/.local/share/y" "$h2/bin"
echo 'alias a=b' > "$h2/.zshrc"
echo 'k=v' > "$h2/.config/app/conf"
printf '#!/bin/sh\n' > "$h2/.config/app/run"; chmod +x "$h2/.config/app/run"
echo SECRET > "$h2/.ssh/id_ed25519"
echo tok > "$h2/.config/app/api_token"
echo c > "$h2/.cache/x/f"; echo d > "$h2/.local/share/y/f"
echo notdot > "$h2/visible"
echo hist > "$h2/.bash_history"
out=$("$here/chezmu" backup -a -s "$d2" -t "$h2")
echo "$out" | grep -q '3 new, 0 updated, 0 unchanged' || { echo "FAIL backup1: $out"; exit 1; }
[ "$(cat "$d2/dot_zshrc")" = 'alias a=b' ]
[ -f "$d2/dot_config/app/conf" ] && [ -f "$d2/dot_config/app/executable_run" ]
[ ! -e "$d2/dot_ssh" ] && [ ! -e "$d2/dot_cache" ] && [ ! -e "$d2/dot_local" ]
[ ! -e "$d2/visible" ] && [ ! -e "$d2/dot_bash_history" ] && [ ! -e "$d2/dot_config/app/api_token" ]
out=$("$here/chezmu" backup -a -s "$d2" -t "$h2")
echo "$out" | grep -q '0 new, 0 updated, 3 unchanged' || { echo "FAIL backup2: $out"; exit 1; }
# round trip: backed-up dir applies back to a fresh home
h3=$t/home3; mkdir "$h3"
XDG_DATA_HOME=$t/xdg "$here/chezmu" -t "$h3" "$d2" >/dev/null
[ ! -e "$t/xdg" ]
[ "$(cat "$h3/.zshrc")" = 'alias a=b' ] && [ -x "$h3/.config/app/run" ]
# versioning: first backup is a commit, no-change run adds none, a change adds one
[ "$(git -C "$d2" rev-list --count HEAD)" = 1 ]
mkdir -p "$h2/.vim/plugged-x/.git"; echo g > "$h2/.vim/plugged-x/f"   # nested clone: skipped
echo 'alias a=c' > "$h2/.zshrc"
"$here/chezmu" backup -a -s "$d2" -t "$h2" >/dev/null
[ "$(git -C "$d2" rev-list --count HEAD)" = 2 ]
[ ! -e "$d2/dot_vim" ]
"$here/chezmu" backup -a -s "$d2" -t "$h2" >/dev/null
[ "$(git -C "$d2" rev-list --count HEAD)" = 2 ]
# secret inside an innocent filename is skipped; local git dir is used directly (no cache clone)
printf 'user: a\ntoken: abc\n' > "$h2/.config/app/config.yml"
out=$("$here/chezmu" backup -a -s "$d2" -t "$h2" -v)
echo "$out" | grep -q 'looks like a secret' && [ ! -e "$d2/dot_config/app/config.yml" ]
# default (no -a): only the common list
h4=$t/home4; d4=$t/dots4
mkdir -p "$h4/.config/fish" "$h4/.config/nvim" "$h4/.config/other" "$h4/.vim/undo" "$h4/.cargo/registry" "$h4/.pnpm-store/v3"
for f in .bashrc .zshrc .vimrc .tmux.conf .gitconfig .config/fish/config.fish .config/nvim/init.lua .config/other/x .vim/undo/u .pnpm-store/v3/z .cargo/config.toml .cargo/registry/r; do echo "e=1" > "$h4/$f"; done
echo '//registry/:_authToken=abc' > "$h4/.npmrc"
mkdir -p "$t/bin" "$h4/.oh-my-zsh/custom/plugins/myplug" "$h4/.oh-my-zsh/custom/plugins/example"
cat > "$t/bin/brew" <<'EOB'
#!/bin/sh
while [ $# -gt 0 ]; do [ "$1" = --file ] && { echo 'brew "git"' > "$2"; exit 0; }; shift; done
EOB
chmod +x "$t/bin/brew"
echo 'alias x=y' > "$h4/.oh-my-zsh/custom/aliases.zsh"
echo ex > "$h4/.oh-my-zsh/custom/plugins/example/e.zsh"
git -C "$h4/.oh-my-zsh/custom/plugins/myplug" init -q
echo p > "$h4/.oh-my-zsh/custom/plugins/myplug/p.zsh"
git -C "$h4/.oh-my-zsh/custom/plugins/myplug" remote add origin https://example.com/me/myplug.git
git -C "$h4/.oh-my-zsh/custom/plugins/myplug" add -A
git -C "$h4/.oh-my-zsh/custom/plugins/myplug" -c user.name=t -c user.email=t@t commit -qm p
# no profile yet: backup refuses
if "$here/chezmu" backup -s "$d4" -t "$h4" >/dev/null 2>&1; then echo "FAIL: backup without profile"; exit 1; fi
# detection: login shell zsh (so ohmyzsh too, not bash), brew in PATH
out=$(PATH="$t/bin:$PATH" CHEZMU_SHELL=/bin/zsh "$here/chezmu" init -s "$d4" -t "$h4")
for n in zsh ohmyzsh tmux git vim nvim brew; do echo "$out" | grep -qw "$n" || { echo "FAIL detect $n: $out"; exit 1; }; done
echo "$out" | grep -qw bash && { echo "FAIL bash picked for a zsh user: $out"; exit 1; }
help=$(PATH="$t/bin:$PATH" CHEZMU_SHELL=/bin/zsh HOME="$h4" XDG_DATA_HOME="$t/xdg2" "$here/chezmu" help)
echo "$help" | grep -q 'Oh My Zsh' && echo "$help" | grep -q 'Brewfile' || { echo "FAIL help"; exit 1; }
PATH="$t/bin:$PATH" "$here/chezmu" backup -s "$d4" -t "$h4" >/dev/null
[ -f "$d4/_chezmu/Brewfile" ] && grep -q 'myplug.git' "$d4/_chezmu/ohmyzsh-clones.txt"
[ -f "$d4/dot_oh-my-zsh/custom/aliases.zsh" ] && [ ! -e "$d4/dot_oh-my-zsh/custom/plugins/myplug" ] && [ ! -e "$d4/dot_oh-my-zsh/custom/plugins/example" ]
# profile limits the backup: a bash-only profile leaves zsh files out
d5=$t/dots5
"$here/chezmu" init -s "$d5" -t "$h4" bash >/dev/null
"$here/chezmu" backup -s "$d5" -t "$h4" >/dev/null
[ -f "$d5/dot_bashrc" ] && [ ! -e "$d5/dot_zshrc" ] && [ ! -e "$d5/dot_vimrc" ]
# apply never copies the _chezmu bookkeeping into home
h6=$t/home6; mkdir "$h6"; "$here/chezmu" -t "$h6" "$d4" >/dev/null; [ ! -e "$h6/_chezmu" ]
for f in dot_zshrc dot_vimrc dot_tmux.conf dot_gitconfig dot_config/nvim/init.lua; do [ -f "$d4/$f" ] || { echo "FAIL common: $f"; exit 1; }; done
[ ! -e "$d4/dot_bashrc" ] || { echo "FAIL zsh user got .bashrc"; exit 1; }
for f in dot_config/other dot_vim/undo dot_pnpm-store dot_cargo/registry dot_npmrc; do [ ! -e "$d4/$f" ] || { echo "FAIL leaked: $f"; exit 1; }; done
echo "ok backup"

# ---- oh-my-zsh restore on a fresh machine (remotes faked with git insteadOf)
rem=$t/remote; mkdir -p "$rem/me" "$rem/ohmyzsh"
cp -r "$h4/.oh-my-zsh/custom/plugins/myplug" "$rem/me/myplug.git"
git -C "$rem/me/myplug.git" log --format=%H -1 > "$t/pinned"
echo p2 > "$rem/me/myplug.git/p.zsh"
git -C "$rem/me/myplug.git" -c user.name=t -c user.email=t@t commit -qam later   # remote moved on
git init -q "$rem/ohmyzsh/ohmyzsh.git"; echo omz > "$rem/ohmyzsh/ohmyzsh.git/oh-my-zsh.sh"
git -C "$rem/ohmyzsh/ohmyzsh.git" add -A; git -C "$rem/ohmyzsh/ohmyzsh.git" -c user.name=t -c user.email=t@t commit -qm o
cat > "$t/gitcfg" <<EOC
[url "file://$rem/"]
	insteadOf = https://example.com/
[url "file://$rem/ohmyzsh/"]
	insteadOf = https://github.com/ohmyzsh/
EOC
h7=$t/home7; mkdir "$h7"
out=$(GIT_CONFIG_GLOBAL=$t/gitcfg "$here/chezmu" -n -t "$h7" "$d4")
echo "$out" | grep -q 'would install' && [ ! -e "$h7/.oh-my-zsh" ] || { echo "FAIL omz dry run: $out"; exit 1; }
out=$(GIT_CONFIG_GLOBAL=$t/gitcfg "$here/chezmu" -t "$h7" "$d4")
[ -f "$h7/.oh-my-zsh/oh-my-zsh.sh" ] || { echo "FAIL omz base: $out"; exit 1; }
[ "$(cat "$h7/.oh-my-zsh/custom/aliases.zsh")" = 'alias x=y' ] || { echo "FAIL omz custom file"; exit 1; }
[ "$(cat "$h7/.oh-my-zsh/custom/plugins/myplug/p.zsh")" = p ] || { echo "FAIL plugin not pinned"; exit 1; }
[ "$(git -C "$h7/.oh-my-zsh/custom/plugins/myplug" rev-parse HEAD)" = "$(cat "$t/pinned")" ]
out=$(GIT_CONFIG_GLOBAL=$t/gitcfg "$here/chezmu" -t "$h7" "$d4")
echo "$out" | grep -q 'already installed' && echo "$out" | grep -q '0 restored, 1 already' || { echo "FAIL omz rerun: $out"; exit 1; }
# a hostile manifest is refused, nothing is cloned or run
d8=$t/dots8; mkdir -p "$d8/_chezmu"; echo x > "$d8/dot_x"
printf 'custom/plugins/evil ext::sh%%20-c%%20touch%%20%s/pwned abcdef1\ncustom/plugins/../../escape https://example.com/me/myplug.git abcdef1\ncustom/plugins/ok https://example.com/me/myplug.git zzzz\n' "$t" > "$d8/_chezmu/ohmyzsh-clones.txt"
h8=$t/home8; mkdir -p "$h8/.oh-my-zsh"
out=$("$here/chezmu" -t "$h8" "$d8" 2>&1)
echo "$out" | grep -q '3 refused' && [ ! -e "$t/pwned" ] && [ ! -e "$h8/.oh-my-zsh/custom" ] || { echo "FAIL hostile manifest: $out"; exit 1; }
echo "ok omz restore"

# ---- location prompt: asks once in a terminal, remembers, never asks without one
cfg=$t/cfg; hp=$t/homep; mkdir -p "$hp"; echo 'alias q=r' > "$hp/.bashrc"
python3 - "$here/chezmu" "$cfg" "$hp" "$t/chosen" <<'PY'
import os, pty, sys
exe, cfg, hp, chosen = sys.argv[1:]
env = dict(os.environ, XDG_CONFIG_HOME=cfg, HOME=hp, CHEZMU_SHELL="/bin/bash", PATH="/usr/bin:/bin")
pid, fd = pty.fork()
if pid == 0:
    os.execve(exe, [exe, "init", "bash"], env)
out = b""
while b"[" not in out or b"]: " not in out:
    out += os.read(fd, 1024)
os.write(fd, (chosen + "\n").encode())
try:
    while True:
        d = os.read(fd, 1024)
        if not d: break
        out += d
except OSError:
    pass
_, st = os.waitpid(pid, 0)
assert b"Where should chezmu store" in out and os.WEXITSTATUS(st) == 0, out
PY
[ "$(cat "$cfg/chezmu/location")" = "$t/chosen" ] && [ -f "$t/chosen/_chezmu/profile" ] || { echo "FAIL prompt save"; exit 1; }
out=$(XDG_CONFIG_HOME=$cfg HOME=$hp "$here/chezmu" backup </dev/null)     # no tty, saved: no prompt
echo "$out" | grep -q "$t/chosen" && [ -f "$t/chosen/dot_bashrc" ] || { echo "FAIL saved location: $out"; exit 1; }
[ "$(XDG_CONFIG_HOME=$cfg HOME=$hp "$here/chezmu" where)" = "$t/chosen" ]
XDG_CONFIG_HOME=$cfg HOME=$hp "$here/chezmu" where "$t/elsewhere" >/dev/null
[ "$(cat "$cfg/chezmu/location")" = "$t/elsewhere" ]
echo "ok location"


# ---- sync: one command, either direction
hs=$t/homes; mkdir -p "$hs"; echo 'alias s=1' > "$hs/.bashrc"
XDG_CONFIG_HOME=$cfg HOME=$hs "$here/chezmu" where "$t/syncdir" >/dev/null
XDG_CONFIG_HOME=$cfg HOME=$hs "$here/chezmu" init bash >/dev/null
XDG_CONFIG_HOME=$cfg HOME=$hs "$here/chezmu" sync backup >/dev/null
[ -f "$t/syncdir/dot_bashrc" ] || { echo "FAIL sync backup"; exit 1; }
hr=$t/homer; mkdir -p "$hr"
XDG_CONFIG_HOME=$cfg HOME=$hr "$here/chezmu" sync restore >/dev/null
[ "$(cat "$hr/.bashrc")" = 'alias s=1' ] || { echo "FAIL sync restore"; exit 1; }
if XDG_CONFIG_HOME=$cfg HOME=$hr "$here/chezmu" sync </dev/null 2>/dev/null; then echo "FAIL sync no tty"; exit 1; fi
echo "ok sync"

# ---- README.md listing: off by default without a terminal, on with add-readme
cr=$t/cfgr; hm=$t/homem; mkdir -p "$hm/.config/nvim"; echo x > "$hm/.bashrc"; echo y > "$hm/.config/nvim/init.lua"
XDG_CONFIG_HOME=$cr HOME=$hm "$here/chezmu" backup -G -s "$t/rd" "$hm/.bashrc" "$hm/.config/nvim" </dev/null >/dev/null
[ ! -f "$t/rd/README.md" ] || { echo "FAIL readme written without asking"; exit 1; }
XDG_CONFIG_HOME=$cr HOME=$hm "$here/chezmu" where "$t/rd" >/dev/null
XDG_CONFIG_HOME=$cr HOME=$hm "$here/chezmu" add-readme >/dev/null
grep -q '^  \.bashrc$' "$t/rd/README.md" && grep -q '^    nvim/$' "$t/rd/README.md" && ! grep -q dot_ "$t/rd/README.md" \
  || { echo "FAIL readme content"; cat "$t/rd/README.md"; exit 1; }
echo z > "$hm/.vimrc"
XDG_CONFIG_HOME=$cr HOME=$hm "$here/chezmu" backup -G "$hm/.vimrc" </dev/null >/dev/null
grep -q '^  \.vimrc$' "$t/rd/README.md" || { echo "FAIL readme refresh"; exit 1; }
hn=$t/homen; mkdir -p "$hn"
XDG_CONFIG_HOME=$cr HOME=$hn "$here/chezmu" apply "$t/rd" >/dev/null
[ ! -f "$hn/README.md" ] || { echo "FAIL readme restored into home"; exit 1; }
echo "ok readme"

# ---- shell detection: only the login shell's files (zsh user -> .zshrc, not .bashrc)
hz=$t/homez; dz=$t/dz; mkdir -p "$hz/.config/fish"; echo a > "$hz/.bashrc"; echo b > "$hz/.zshrc"
CHEZMU_SHELL=/usr/bin/zsh "$here/chezmu" init -s "$dz" -t "$hz" >/dev/null
grep -qx zsh "$dz/_chezmu/profile" && ! grep -qxE 'bash|fish' "$dz/_chezmu/profile" \
  || { echo "FAIL login shell detection"; cat "$dz/_chezmu/profile"; exit 1; }
echo "ok shell"

# ---- prezto + links: links to files in HOME are followed, others skipped
hp2=$t/homep; dp=$t/dp; out_side=$t/outside; mkdir -p "$hp2/.zprezto/runcoms" "$hp2/.config/fish" "$out_side"
git -C "$hp2/.zprezto" init -q
echo 'export P=1' > "$hp2/.zprezto/runcoms/zprofile"; echo 'zstyle x' > "$hp2/.zprezto/runcoms/zpreztorc"
echo 'a: password: hunter2' > "$hp2/.zprezto/runcoms/zshenv"
echo rc > "$hp2/.zshrc"; echo out > "$out_side/zlogin"
git -C "$hp2/.zprezto" add -A; git -C "$hp2/.zprezto" -c user.name=t -c user.email=t@t commit -qm p
git -C "$hp2/.zprezto" remote add origin https://example.com/prezto.git
ln -s "$hp2/.zprezto/runcoms/zprofile" "$hp2/.zprofile"
ln -s "$hp2/.zprezto/runcoms/zpreztorc" "$hp2/.zpreztorc"
ln -s "$hp2/.zprezto/runcoms/zshenv" "$hp2/.zshenv"     # secret: must be skipped
ln -s "$out_side/zlogin" "$hp2/.zlogin"                 # outside home: skipped
ln -s "$hp2/nowhere" "$hp2/.zlogout"                    # broken: skipped
ln -s "$hp2/.config/fish" "$hp2/.p10k.zsh"              # link to a folder: skipped
out=$(CHEZMU_SHELL=/usr/bin/zsh "$here/chezmu" init -s "$dp" -t "$hp2")
echo "$out" | grep -qw prezto || { echo "FAIL detect prezto: $out"; exit 1; }
"$here/chezmu" init -s "$dp" -t "$hp2" zsh prezto >/dev/null   # explicit: no real brew in tests
v=$("$here/chezmu" backup -G -v -s "$dp" -t "$hp2")
[ "$(cat "$dp/dot_zprofile")" = 'export P=1' ] && [ -f "$dp/dot_zpreztorc" ] && [ ! -L "$dp/dot_zprofile" ] \
  || { echo "FAIL prezto link copy"; echo "$v"; exit 1; }
for f in dot_zshenv dot_zlogin dot_zlogout dot_p10k.zsh dot_zprezto; do [ ! -e "$dp/$f" ] || { echo "FAIL copied $f"; exit 1; }; done
echo "$v" | grep -q 'link outside home' && echo "$v" | grep -q 'broken link' && echo "$v" | grep -q 'link to a folder' \
  || { echo "FAIL link skip reasons: $v"; exit 1; }
# zsh and prezto share .zshrc/.zprofile...: a second visit would count as "unchanged"
echo "$v" | grep -q ' new, 0 updated, 0 unchanged,' || { echo "FAIL shared profile path visited twice: $v"; exit 1; }
grep -q '^prezto https://example.com/prezto.git [0-9a-f]\{40\}$' "$dp/_chezmu/prezto-clones.txt" || { echo "FAIL prezto manifest"; exit 1; }
hq=$t/homeq; mkdir -p "$hq"
"$here/chezmu" -n -t "$hq" "$dp" | grep -q 'prezto: would clone https://example.com/prezto.git' || { echo "FAIL prezto restore plan"; exit 1; }
mkdir -p "$hq/.zprezto"; "$here/chezmu" -t "$hq" "$dp" | grep -q 'prezto: already installed' || { echo "FAIL prezto kept"; exit 1; }
[ -f "$hq/.zprofile" ] && [ ! -L "$hq/.zprofile" ] && [ "$(cat "$hq/.zprofile")" = 'export P=1' ] || { echo "FAIL prezto restore file"; exit 1; }
# links must not smuggle secrets: the real path goes through the same skip rules
hs2=$t/homesec; ds2=$t/dsec; mkdir -p "$hs2/.ssh"
echo 'Host x' > "$hs2/.ssh/config"; echo 'machine h login me password p' > "$hs2/.netrc"
echo 'https://me:tok@github.com' > "$hs2/.git-credentials"; echo rc > "$hs2/.zshrc"
ln -s "$hs2/.ssh/config" "$hs2/.zshenv"; ln -s "$hs2/.netrc" "$hs2/.zprofile"; ln -s "$hs2/.git-credentials" "$hs2/.zlogin"
"$here/chezmu" init -s "$ds2" -t "$hs2" zsh >/dev/null
v=$("$here/chezmu" backup -G -v -s "$ds2" -t "$hs2")
for f in dot_zshenv dot_zprofile dot_zlogin; do [ ! -e "$ds2/$f" ] || { echo "FAIL secret via link: $f"; echo "$v"; exit 1; }; done
[ -f "$ds2/dot_zshrc" ] || { echo "FAIL secret test baseline"; exit 1; }
# manifests never keep credentials from a remote URL
git -C "$hp2/.zprezto" remote set-url origin https://me:ghp_tok@github.com/x/prezto.git
"$here/chezmu" backup -G -s "$dp" -t "$hp2" >/dev/null
grep -q '^prezto https://github.com/x/prezto.git ' "$dp/_chezmu/prezto-clones.txt" && ! grep -q ghp_tok "$dp/_chezmu/prezto-clones.txt" \
  || { echo "FAIL token kept in manifest"; cat "$dp/_chezmu/prezto-clones.txt"; exit 1; }
# a ~/.zprezto that is not a clone must not record a parent repo (here: a git HOME)
hg=$t/homegit; dg=$t/dgit; mkdir -p "$hg/.zprezto/runcoms"; echo rc > "$hg/.zshrc"
git -C "$hg" init -q; git -C "$hg" remote add origin https://example.com/homedots.git
git -C "$hg" add -A; git -C "$hg" -c user.name=t -c user.email=t@t commit -qm h
"$here/chezmu" init -s "$dg" -t "$hg" zsh prezto >/dev/null
"$here/chezmu" backup -G -s "$dg" -t "$hg" >/dev/null
[ ! -e "$dg/_chezmu/prezto-clones.txt" ] || { echo "FAIL parent repo recorded as prezto"; cat "$dg/_chezmu/prezto-clones.txt"; exit 1; }
echo "ok prezto"

# ---- new backup folder: git only with the user's global identity
hi=$t/homeid; mkdir -p "$hi"; echo rc > "$hi/.zshrc"
out=$(HOME=$hi XDG_CONFIG_HOME=$hi/.config "$here/chezmu" backup -s "$t/gnone" "$hi/.zshrc" </dev/null)
[ ! -e "$t/gnone/.git" ] && echo "$out" | grep -q 'no global git name/email' || { echo "FAIL git without identity: $out"; exit 1; }
printf '[user]\n\tname = Test Person\n\temail = tp@example.com\n' > "$hi/.gitconfig"
HOME=$hi XDG_CONFIG_HOME=$hi/.config "$here/chezmu" backup -s "$t/gyes" "$hi/.zshrc" </dev/null >/dev/null
[ "$(git -C "$t/gyes" log -1 --format='%an <%ae>')" = 'Test Person <tp@example.com>' ] || { echo "FAIL git with identity"; exit 1; }
echo "ok git identity"
