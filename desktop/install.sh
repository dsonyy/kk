#!/bin/bash
# Usage: install.sh <name> <kk binary> <kk home>
set -euo pipefail
cd "$(dirname "$0")"
name=$1 bin=$2 home=$3
icon=../web/public/kk.svg

# A running app is restarted in the background; one that is not running opens.
stop() {
	pids=$(pgrep -f "$1" || true)
	[ -n "$pids" ] || return 1
	kill $pids
	for pid in $pids; do while kill -0 "$pid" 2>/dev/null; do sleep 0.1; done; done
}

render() {
	sed -e "s|@NAME@|$name|g" -e "s|@BIN@|$bin|g" -e "s|@KK_HOME@|$home|g" -e "s|@APP@|$app|g" "$1"
}

# code puts kk's part of the app next to the Electron it runs in.
code() {
	rm -rf "$1/default_app.asar" "$1/app"
	mkdir -p "$1/app"
	cp main.js preload.js package.json "$1/app/"
	printf '{"name": "%s", "bin": "%s", "home": "%s"}\n' "$name" "$bin" "$home" >"$1/app/config.json"
}

command -v npm >/dev/null || { echo "The kk app needs npm to fetch Electron" >&2; exit 1; }
npm ci --no-audit --no-fund >/dev/null
node node_modules/electron/install.js
mkdir -p "$home"

if [ "$(uname)" = Darwin ]; then
	app=$HOME/Applications/$name.app
	work=$(mktemp -d)
	trap 'rm -rf "${work:?}"' EXIT
	built=$work/$name.app
	cp -R node_modules/electron/dist/Electron.app "$built"
	mkdir -p "$work/kk.iconset"
	for entry in 16x16:16 16x16@2x:32 32x32:32 32x32@2x:64 128x128:128 128x128@2x:256 256x256:256 256x256@2x:512 512x512:512 512x512@2x:1024; do
		sips -s format png "$icon" -z "${entry#*:}" "${entry#*:}" --out "$work/kk.iconset/icon_${entry%:*}.png" >/dev/null
	done
	rm "$built/Contents/Resources/electron.icns"
	iconutil -c icns "$work/kk.iconset" -o "$built/Contents/Resources/kk.icns"
	mv "$built/Contents/MacOS/Electron" "$built/Contents/MacOS/kk"
	for entry in CFBundleExecutable:kk CFBundleIconFile:kk "CFBundleName:$name" "CFBundleDisplayName:$name" "CFBundleIdentifier:com.konduktor.$name"; do
		plutil -replace "${entry%%:*}" -string "${entry#*:}" "$built/Contents/Info.plist"
	done
	code "$built/Contents/Resources"
	# Notifications need a signature that names the bundle id, over the whole bundle.
	codesign --force --deep --sign - "$built" 2>/dev/null
	mkdir -p "$HOME/Applications" "$HOME/Library/LaunchAgents"
	stopped=0
	stop "$app/Contents/MacOS/kk\$" && stopped=1
	rm -rf "${app:?}"
	mv "$built" "$app"
	render kk-app.plist >"$HOME/Library/LaunchAgents/$name.app.plist"
	# kk starts the app by this when an agent needs the browser and the app does not run.
	printf 'command: ["open", "-g", "%s"]\n' "$app" >"$home/desktop.yaml"
	if [ "$stopped" = 1 ]; then open -g "$app"; else open "$app"; fi
else
	data=${XDG_DATA_HOME:-$HOME/.local/share}
	dir=$data/$name
	app=$dir/electron/electron
	mkdir -p "$dir" "$data/applications" "$data/icons/hicolor/scalable/apps" "${XDG_CONFIG_HOME:-$HOME/.config}/autostart"
	stopped=0
	stop "$dir/kk.py\$" && stopped=1
	stop "^$app" && stopped=1
	rm -rf "$dir/electron" "$dir/kk.py"
	cp -R node_modules/electron/dist "$dir/electron"
	code "$dir/electron/resources"
	cp "$icon" "$data/icons/hicolor/scalable/apps/$name.svg"
	render kk.desktop >"$data/applications/com.konduktor.$name.desktop"
	cp "$data/applications/com.konduktor.$name.desktop" "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/"
	printf 'command: ["systemd-run", "--user", "--collect", "--quiet", "%s"]\n' "$app" >"$home/desktop.yaml"
	if [ "$stopped" = 1 ]; then
		systemd-run --user --collect --quiet "$app"
	fi
fi
