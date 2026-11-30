#!/bin/bash
# The services get the PATH of the shell that installs, which finds tools that launchd and systemd do not.
# The build clone starts at main, so only a later move of main rebuilds.
set -euo pipefail
cd "$(dirname "$0")"
name=${KK_SERVICE:-kk}
bin=${KK_BIN:-$HOME/.local/bin/kk}
redeploy=$bin-redeploy
home=${KK_HOME:-$HOME/.kk}
git_dir=$(git rev-parse --path-format=absolute --git-common-dir)

mkdir -p "$(dirname "$bin")" "$home"
install -m 755 ../kk "$bin.new" && mv "$bin.new" "$bin"
install -m 755 redeploy.sh "$redeploy"
build=$home/build
[ -d "$build/.git" ] || { git init -q "$build" && git -C "$build" remote add origin "$git_dir"; }
git -C "$build" fetch -q origin main && git -C "$build" checkout -q -f --detach FETCH_HEAD

render() {
	sed -e "s|@NAME@|$name|g" -e "s|@BIN@|$bin|g" -e "s|@REDEPLOY@|$redeploy|g" -e "s|@GIT_DIR@|$git_dir|g" \
		-e "s|@PATH@|$PATH|g" -e "s|@LANG@|${LANG:-}|g" -e "s|@KK_HOME@|$home|g" -e "s|@KK_TMUX@|${KK_TMUX:-}|g" "$1"
}

if [ "$(uname)" = Darwin ]; then
	domain=gui/$(id -u)
	for job in "$name:kk.plist" "$name.redeploy:kk-redeploy.plist"; do
		label=${job%%:*}
		plist=$HOME/Library/LaunchAgents/$label.plist
		render "${job#*:}" >"$plist"
		launchctl bootout "$domain/$label" 2>/dev/null || true
		while launchctl print "$domain/$label" >/dev/null 2>&1; do sleep 0.2; done
		launchctl bootstrap "$domain" "$plist"
	done
else
	units=$HOME/.config/systemd/user
	mkdir -p "$units"
	render kk.service >"$units/$name.service"
	render kk-redeploy.service >"$units/$name-redeploy.service"
	render kk-redeploy.path >"$units/$name-redeploy.path"
	systemctl --user daemon-reload
	systemctl --user enable "$name.service" "$name-redeploy.path"
	systemctl --user restart "$name.service" "$name-redeploy.path"
fi

../desktop/install.sh "$name" "$bin" "$home"
git -C "$build" update-ref refs/kk/app HEAD
