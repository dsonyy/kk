#!/usr/bin/env python3
import json
import os
import subprocess
import threading
import urllib.parse
import urllib.request

import gi

gi.require_version("Gtk", "3.0")
gi.require_version("WebKit2", "4.1")
from gi.repository import Gio, GLib, Gtk, WebKit2

BIN = os.environ["KK_BIN"]
HOME = os.environ["KK_HOME"]
STATE = os.path.join(HOME, "app.yaml")
NAME = os.environ["KK_APP_ID"].rsplit(".", 1)[-1]

OFFLINE = """<!doctype html><meta name="color-scheme" content="dark"><title>kk</title>
<style>body{margin:0;height:100vh;display:grid;place-content:center;gap:12px;text-align:center;font:14px system-ui}
button{font:inherit;padding:5px 12px;color:CanvasText;background:Canvas;border:1px solid GrayText;border-radius:0}</style>
<p>kk is not running.</p><p><button onclick="webkit.messageHandlers.kk.postMessage('retry')">Retry</button></p>
"""

DARK_DOCUMENTS = """
if (document.contentType !== "text/html") {
  const style = document.createElement("style");
  style.textContent = ":root { color-scheme: dark; background: Canvas; }";
  document.head.append(style);
}
"""


class App(Gtk.Application):
    def __init__(self):
        super().__init__(application_id=os.environ["KK_APP_ID"])
        self.window = None
        self.base = None
        self.retry = 0

    def do_activate(self):
        if self.window:
            self.window.present()
            return
        Gtk.Settings.get_default().set_property("gtk-application-prefer-dark-theme", True)
        manager = WebKit2.UserContentManager()
        manager.register_script_message_handler("kk")
        manager.connect("script-message-received::kk", self.on_message)
        manager.add_script(WebKit2.UserScript(DARK_DOCUMENTS, WebKit2.UserContentInjectedFrames.TOP_FRAME, WebKit2.UserScriptInjectionTime.END, None, None))
        self.web = WebKit2.WebView.new_with_user_content_manager(manager)
        self.web.get_settings().set_enable_developer_extras(True)
        self.web.connect("load-failed", self.on_failed)
        self.web.connect("decide-policy", self.on_policy)
        self.web.connect("create", self.on_create)
        self.window = Gtk.ApplicationWindow(application=self, title="kk")
        self.window.set_default_size(1400, 900)
        self.restore()
        self.window.connect("configure-event", lambda *_: self.save())
        self.window.add(self.web)
        self.window.show_all()
        for name, keys, action in [
            ("reload", ["<Control>r", "F5"], self.reload),
            ("zoom-in", ["<Control>plus", "<Control>equal"], lambda: self.web.set_zoom_level(min(self.web.get_zoom_level() + 0.1, 3))),
            ("zoom-out", ["<Control>minus"], lambda: self.web.set_zoom_level(max(self.web.get_zoom_level() - 0.1, 0.5))),
            ("actual-size", ["<Control>0"], lambda: self.web.set_zoom_level(1)),
            ("quit", ["<Control>q"], self.quit),
        ]:
            act = Gio.SimpleAction.new(name, None)
            act.connect("activate", lambda *_, f=action: f())
            self.add_action(act)
            self.set_accels_for_action("app." + name, keys)
        opener = Gio.SimpleAction.new("open", GLib.VariantType.new("s"))
        opener.connect("activate", lambda _, id: self.open(id.get_string()))
        self.add_action(opener)
        self.connect_server()

    def on_message(self, _manager, result):
        value = result.get_js_value()
        if value.is_string():
            self.connect_server()
            return
        n = json.loads(value.to_json(0)).get("notify")
        if not n:
            return
        note = Gio.Notification.new(n["title"])
        note.set_body(n["body"])
        note.set_icon(Gio.ThemedIcon.new(NAME))
        note.set_default_action_and_target_value("app.open", GLib.Variant.new_string(n["conversation"]))
        self.send_notification(n["id"], note)

    def open(self, id):
        self.window.present()
        self.web.evaluate_javascript(f"dispatchEvent(new CustomEvent('kk:open', {{ detail: {json.dumps(id)} }}))", -1, None, None, None, None, None)

    def restore(self):
        try:
            with open(STATE) as f:
                line = next(l for l in f if l.startswith("frame: "))
            x, y, w, h = (int(n) for n in line.split()[1:5])
            self.window.resize(w, h)
            self.window.move(x, y)
        except (OSError, StopIteration, ValueError):
            pass

    def save(self):
        x, y = self.window.get_position()
        w, h = self.window.get_size()
        try:
            with open(STATE, "w") as f:
                f.write(f"frame: {x} {y} {w} {h}\n")
        except OSError:
            pass
        return False

    def connect_server(self):
        if self.retry:
            GLib.source_remove(self.retry)
            self.retry = 0

        def probe():
            try:
                address = subprocess.run([BIN, "url"], capture_output=True, text=True, check=True, env=dict(os.environ, KK_HOME=HOME)).stdout.strip()
                with urllib.request.urlopen(urllib.parse.urljoin(address, "/kk.svg"), timeout=2) as resp:
                    ok = resp.status == 200
            except (OSError, subprocess.CalledProcessError):
                ok = False
            GLib.idle_add(self.connected if ok else self.offline, address if ok else None)

        threading.Thread(target=probe, daemon=True).start()

    def connected(self, address):
        self.base = urllib.parse.urljoin(address, "/")
        self.web.load_uri(address)

    def offline(self, _=None):
        self.web.load_html(OFFLINE, None)
        self.retry = GLib.timeout_add_seconds(2, self.retry_once)

    def retry_once(self):
        self.retry = 0
        self.connect_server()
        return False

    def reload(self):
        if self.web.get_uri() and self.web.get_uri().startswith("http"):
            self.web.reload()
        else:
            self.connect_server()

    def local(self, uri):
        if not uri or uri.startswith(("about:", "data:")):
            return True
        return bool(self.base) and urllib.parse.urlsplit(uri)[:2] == urllib.parse.urlsplit(self.base)[:2]

    def on_failed(self, web, _event, _uri, error):
        expected = error.matches(WebKit2.network_error_quark(), WebKit2.NetworkError.CANCELLED) or error.matches(
            WebKit2.policy_error_quark(), WebKit2.PolicyError.FRAME_LOAD_INTERRUPTED_BY_POLICY_CHANGE
        )
        if web is self.web and not expected:
            self.offline()
        return True

    def on_policy(self, _web, decision, kind):
        if kind == WebKit2.PolicyDecisionType.NAVIGATION_ACTION:
            uri = decision.get_navigation_action().get_request().get_uri()
            if not self.local(uri):
                Gio.AppInfo.launch_default_for_uri(uri, None)
                decision.ignore()
                return True
        return False

    def on_create(self, web, action):
        uri = action.get_request().get_uri()
        if not self.local(uri):
            Gio.AppInfo.launch_default_for_uri(uri, None)
            return None
        view = WebKit2.WebView.new_with_related_view(web)
        view.connect("decide-policy", self.on_policy)
        view.connect("create", self.on_create)
        popup = Gtk.Window(title=os.path.basename(urllib.parse.urlsplit(uri).path) or "kk")
        popup.set_default_size(1200, 800)
        popup.add(view)
        view.connect("ready-to-show", lambda *_: popup.show_all())
        view.connect("close", lambda *_: popup.destroy())
        self.add_window(popup)
        return view


if __name__ == "__main__":
    GLib.set_prgname(NAME)
    App().run(None)
