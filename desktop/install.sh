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

if [ "$(uname)" = Darwin ]; then
	command -v swiftc >/dev/null || { echo "The kk app needs swiftc: xcode-select --install" >&2; exit 1; }
	app=$HOME/Applications/$name.app
	work=$(mktemp -d)
	trap 'rm -rf "${work:?}"' EXIT
	mkdir -p "$work/kk.iconset" "$work/$name.app/Contents/MacOS" "$work/$name.app/Contents/Resources"
	for entry in 16x16:16 16x16@2x:32 32x32:32 32x32@2x:64 128x128:128 128x128@2x:256 256x256:256 256x256@2x:512 512x512:512 512x512@2x:1024; do
		sips -s format png "$icon" -z "${entry#*:}" "${entry#*:}" --out "$work/kk.iconset/icon_${entry%:*}.png" >/dev/null
	done
	iconutil -c icns "$work/kk.iconset" -o "$work/$name.app/Contents/Resources/kk.icns"
	swiftc -O kk.swift -o "$work/$name.app/Contents/MacOS/kk"
	render Info.plist >"$work/$name.app/Contents/Info.plist"
	# Notifications need a signature that names the bundle id; the linker signs the binary alone, as kk.
	codesign --force --sign - "$work/$name.app"
	mkdir -p "$HOME/Applications" "$HOME/Library/LaunchAgents"
	rm -rf "${app:?}"
	mv "$work/$name.app" "$app"
	render kk-app.plist >"$HOME/Library/LaunchAgents/$name.app.plist"
	if stop "$app/Contents/MacOS/kk\$"; then open -g "$app"; else open "$app"; fi
else
	data=${XDG_DATA_HOME:-$HOME/.local/share}
	app=$data/$name/kk.py
	mkdir -p "$data/$name" "$data/applications" "$data/icons/hicolor/scalable/apps" "${XDG_CONFIG_HOME:-$HOME/.config}/autostart"
	python3 -c 'import gi; gi.require_version("Gtk", "3.0"); gi.require_version("WebKit2", "4.1")' 2>/dev/null ||
		echo "The kk app needs PyGObject and WebKitGTK 4.1, on Debian and Ubuntu: sudo apt install python3-gi gir1.2-webkit2-4.1" >&2
	install -m 755 kk.py "$app"
	cp "$icon" "$data/icons/hicolor/scalable/apps/$name.svg"
	render kk.desktop >"$data/applications/com.konduktor.$name.desktop"
	cp "$data/applications/com.konduktor.$name.desktop" "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/"
	if stop "$app\$"; then
		systemd-run --user --collect --quiet env KK_HOME="$home" KK_BIN="$bin" KK_APP_ID="com.konduktor.$name" "$app"
	fi
fi
