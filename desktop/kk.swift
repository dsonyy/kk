import Cocoa
import UserNotifications
import WebKit

let info = Bundle.main.infoDictionary!
let kkBin = info["KKBinary"] as! String
let kkHome = info["KKHome"] as! String
let stateFile = URL(fileURLWithPath: kkHome).appendingPathComponent("app.yaml")

let offlinePage = """
<!doctype html><meta name="color-scheme" content="dark"><title>kk</title>
<style>body{margin:0;height:100vh;display:grid;place-content:center;gap:12px;text-align:center;font:14px system-ui}
button{font:inherit;padding:5px 12px;color:CanvasText;background:Canvas;border:1px solid GrayText;border-radius:0}</style>
<p>kk is not running.</p><p><button onclick="webkit.messageHandlers.kk.postMessage('retry')">Retry</button></p>
"""

let darkDocuments = """
if (document.contentType !== "text/html") {
  const style = document.createElement("style");
  style.textContent = ":root { color-scheme: dark; background: Canvas; }";
  document.head.append(style);
}
"""

func runKK(_ args: [String]) -> String? {
    let p = Process()
    p.executableURL = URL(fileURLWithPath: kkBin)
    p.arguments = args
    p.environment = ProcessInfo.processInfo.environment.merging(["KK_HOME": kkHome]) { $1 }
    let out = Pipe()
    p.standardOutput = out
    p.standardError = FileHandle.nullDevice
    guard (try? p.run()) != nil else { return nil }
    let data = out.fileHandleForReading.readDataToEndOfFile()
    p.waitUntilExit()
    return p.terminationStatus == 0 ? String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines) : nil
}

class App: NSObject, NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler, UNUserNotificationCenterDelegate {
    var window: NSWindow!
    var web: WKWebView!
    var base: URL?
    var retry: Timer?
    var popups: [NSWindow] = []
    var opening: String?

    func applicationWillFinishLaunching(_ note: Notification) {
        UNUserNotificationCenter.current().delegate = self
    }

    func applicationDidFinishLaunching(_ note: Notification) {
        NSApp.appearance = NSAppearance(named: .darkAqua)
        NSWindow.allowsAutomaticWindowTabbing = false
        NSApp.mainMenu = menu()
        let config = WKWebViewConfiguration()
        config.preferences.inactiveSchedulingPolicy = .none
        config.userContentController.add(self, name: "kk")
        config.userContentController.addUserScript(WKUserScript(source: darkDocuments, injectionTime: .atDocumentEnd, forMainFrameOnly: true))
        web = WKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.isInspectable = true
        web.setValue(false, forKey: "drawsBackground")
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1400, height: 900), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        window.title = "kk"
        window.contentView = web
        window.delegate = self
        window.isReleasedWhenClosed = false
        let saved = (try? String(contentsOf: stateFile, encoding: .utf8))?.split(separator: "\n").first { $0.hasPrefix("frame: ") }?.dropFirst(7).split(separator: " ").compactMap { Double($0) }
        if let n = saved, n.count == 4 { window.setFrame(NSRect(x: n[0], y: n[1], width: n[2], height: n[3]), display: false) }
        if saved?.count != 4 || !NSScreen.screens.contains(where: { $0.visibleFrame.intersects(window.frame) }) { window.center() }
        window.makeKeyAndOrderFront(nil)
        connect()
    }

    func connect() {
        retry?.invalidate()
        DispatchQueue.global().async {
            guard let address = runKK(["url"]), let url = URL(string: address), let probe = URL(string: "/kk.svg", relativeTo: url) else { return DispatchQueue.main.async { self.offline() } }
            var req = URLRequest(url: probe, timeoutInterval: 2)
            req.cachePolicy = .reloadIgnoringLocalCacheData
            URLSession.shared.dataTask(with: req) { _, resp, _ in
                DispatchQueue.main.async {
                    guard (resp as? HTTPURLResponse)?.statusCode == 200 else { return self.offline() }
                    self.base = URL(string: "/", relativeTo: url)?.absoluteURL
                    self.web.load(URLRequest(url: url))
                }
            }.resume()
        }
    }

    func offline() {
        web.loadHTMLString(offlinePage, baseURL: nil)
        retry = Timer.scheduledTimer(withTimeInterval: 2, repeats: false) { _ in self.connect() }
    }

    func reload() {
        if web.url?.host == nil { connect() } else { web.reload() }
    }

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        if message.body as? String == "retry" { connect() }
        if let n = (message.body as? [String: Any])?["notify"] as? [String: String] { notify(n) }
    }

    func notify(_ n: [String: String]) {
        let content = UNMutableNotificationContent()
        content.title = n["title"] ?? ""
        content.body = n["body"] ?? ""
        content.sound = .default
        content.userInfo = ["conversation": n["conversation"] ?? ""]
        let center = UNUserNotificationCenter.current()
        center.requestAuthorization(options: [.alert, .sound]) { granted, _ in
            if granted { center.add(UNNotificationRequest(identifier: n["id"] ?? UUID().uuidString, content: content, trigger: nil)) }
        }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification, withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void) {
        done([.banner, .list, .sound])
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse, withCompletionHandler done: @escaping () -> Void) {
        opening = response.notification.request.content.userInfo["conversation"] as? String
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate()
        if web?.isLoading == false { open() }
        done()
    }

    func open() {
        guard let id = opening, web.url?.host != nil, let arg = try? JSONSerialization.data(withJSONObject: id, options: .fragmentsAllowed) else { return }
        opening = nil
        web.evaluateJavaScript("dispatchEvent(new CustomEvent('kk:open', { detail: \(String(decoding: arg, as: UTF8.self)) }))")
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        if webView == web { open() }
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        if webView == web, (error as NSError).code != NSURLErrorCancelled { offline() }
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        webView.reload()
    }

    func local(_ url: URL?) -> Bool {
        guard let url, let base else { return url?.scheme == "about" }
        return url.scheme == "about" || url.host == base.host && url.port == base.port
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        if action.targetFrame?.isMainFrame == true, !local(action.request.url), let url = action.request.url, url.scheme != "data" {
            NSWorkspace.shared.open(url)
            return decisionHandler(.cancel)
        }
        decisionHandler(.allow)
    }

    func webView(_ webView: WKWebView, createWebViewWith config: WKWebViewConfiguration, for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        guard let url = action.request.url else { return nil }
        if !local(url) {
            NSWorkspace.shared.open(url)
            return nil
        }
        let view = WKWebView(frame: .zero, configuration: config)
        view.navigationDelegate = self
        view.uiDelegate = self
        let popup = NSWindow(contentRect: window.frame.insetBy(dx: 40, dy: 40), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        popup.title = url.lastPathComponent
        popup.contentView = view
        popup.isReleasedWhenClosed = false
        popup.delegate = self
        popup.makeKeyAndOrderFront(nil)
        popups.append(popup)
        return view
    }

    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.beginSheetModal(for: webView.window ?? window) { completionHandler($0 == .OK ? panel.urls : nil) }
    }

    func webViewDidClose(_ webView: WKWebView) {
        webView.window?.close()
    }

    func windowWillClose(_ note: Notification) {
        guard let closing = note.object as? NSWindow else { return }
        if closing == window { NSApp.terminate(nil) }
        popups.removeAll { $0 == closing }
    }

    func windowDidMove(_ note: Notification) { saveFrame(note) }
    func windowDidResize(_ note: Notification) { saveFrame(note) }

    func saveFrame(_ note: Notification) {
        guard note.object as? NSWindow == window else { return }
        let f = window.frame
        try? "frame: \(Int(f.minX)) \(Int(f.minY)) \(Int(f.width)) \(Int(f.height))\n".write(to: stateFile, atomically: true, encoding: .utf8)
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        window.makeKeyAndOrderFront(nil)
        NSApp.activate()
        return true
    }

    @objc func reloadPage() { reload() }
    @objc func zoomIn() { focused.pageZoom = min(focused.pageZoom + 0.1, 3) }
    @objc func zoomOut() { focused.pageZoom = max(focused.pageZoom - 0.1, 0.5) }
    @objc func actualSize() { focused.pageZoom = 1 }

    var focused: WKWebView { NSApp.keyWindow?.contentView as? WKWebView ?? web }

    func menu() -> NSMenu {
        func item(_ title: String, _ action: Selector?, _ key: String = "", _ mods: NSEvent.ModifierFlags = .command) -> NSMenuItem {
            let i = NSMenuItem(title: title, action: action, keyEquivalent: key)
            i.keyEquivalentModifierMask = mods
            return i
        }
        func sub(_ title: String, _ items: [NSMenuItem]) -> NSMenuItem {
            let m = NSMenu(title: title)
            items.forEach(m.addItem)
            let i = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            i.submenu = m
            return i
        }
        func hidden(_ i: NSMenuItem) -> NSMenuItem {
            i.isHidden = true
            return i
        }
        let main = NSMenu()
        main.addItem(sub("kk", [
            item("Hide kk", #selector(NSApplication.hide(_:)), "h"),
            item("Hide others", #selector(NSApplication.hideOtherApplications(_:)), "h", [.command, .option]),
            item("Show all", #selector(NSApplication.unhideAllApplications(_:))),
            .separator(),
            item("Quit kk", #selector(NSApplication.terminate(_:)), "q"),
        ]))
        main.addItem(sub("Edit", [
            item("Undo", Selector(("undo:")), "z"),
            item("Redo", Selector(("redo:")), "z", [.command, .shift]),
            .separator(),
            item("Cut", #selector(NSText.cut(_:)), "x"),
            item("Copy", #selector(NSText.copy(_:)), "c"),
            item("Paste", #selector(NSText.paste(_:)), "v"),
            item("Select all", #selector(NSText.selectAll(_:)), "a"),
        ]))
        main.addItem(sub("View", [
            item("Reload", #selector(reloadPage), "r"),
            .separator(),
            item("Actual size", #selector(actualSize), "0"),
            item("Zoom in", #selector(zoomIn), "="),
            hidden(item("Zoom in", #selector(zoomIn), "+")),
            item("Zoom out", #selector(zoomOut), "-"),
            .separator(),
            item("Enter full screen", #selector(NSWindow.toggleFullScreen(_:)), "f", [.command, .control]),
        ]))
        let windowMenu = sub("Window", [
            item("Minimize", #selector(NSWindow.performMiniaturize(_:)), "m"),
            item("Zoom", #selector(NSWindow.performZoom(_:))),
            item("Close", #selector(NSWindow.performClose(_:)), "w"),
        ])
        main.addItem(windowMenu)
        NSApp.windowsMenu = windowMenu.submenu
        return main
    }
}

UserDefaults.standard.setVolatileDomain([
    "WebAutomaticQuoteSubstitutionEnabled": false, "WebAutomaticDashSubstitutionEnabled": false, "WebAutomaticTextReplacementEnabled": false,
    "WebAutomaticSpellingCorrectionEnabled": false, "NSAutomaticCapitalizationEnabled": false, "NSAutomaticPeriodSubstitutionEnabled": false,
], forName: UserDefaults.argumentDomain)
let app = NSApplication.shared
let delegate = App()
app.delegate = delegate
app.setActivationPolicy(.regular)
app.run()
