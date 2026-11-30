#!/bin/bash
# Usage: redeploy.sh <git dir> <binary> <service>
set -uo pipefail
git_dir=$1 bin=$2 name=$3
build=$KK_HOME/build
log=$KK_HOME/redeploy.log
note() { echo "$(date '+%F %T') $*" >>"$log"; }

[ -d "$build/.git" ] || { git init -q "$build" && git -C "$build" remote add origin "$git_dir"; } || exit 1
cd "$build"
while main=$(git --git-dir="$git_dir" rev-parse -q --verify refs/heads/main) && [ "$main" != "$(git rev-parse -q --verify HEAD)" ]; do
	git fetch -q origin main && git checkout -q -f --detach FETCH_HEAD || { note "fetching main failed"; exit 1; }
	head=$(git rev-parse --short HEAD)
	if ! out=$( (cd web && npm install --no-audit --no-fund && npm run build) 2>&1 && go build -o kk ./app 2>&1); then
		note "build of $head failed, the running kk stays:"
		echo "$out" >>"$log"
		continue
	fi
	install -m 755 kk "$bin.new" && mv "$bin.new" "$bin"
	if [ "$(uname)" = Darwin ]; then
		launchctl kickstart -k "gui/$(id -u)/$name"
	else
		systemctl --user restart "$name.service"
	fi
	note "deployed $head"
	# refs/kk/app is the commit the app was last built from; the app is built again when it or its icon changed since.
	if ! git rev-parse -q --verify refs/kk/app >/dev/null || [ -n "$(git diff --name-only refs/kk/app HEAD -- desktop web/public/kk.svg)" ]; then
		if out=$(desktop/install.sh "$name" "$bin" "$KK_HOME" 2>&1); then
			git update-ref refs/kk/app HEAD
			note "installed the app of $head"
		else
			note "build of the app of $head failed, the installed app stays:"
			echo "$out" >>"$log"
		fi
	fi
done
