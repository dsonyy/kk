const { app, BaseWindow, Menu, Notification, WebContentsView, ipcMain, nativeTheme, screen, session, shell, webContents } = require("electron");
const { execFile } = require("child_process");
const fs = require("fs");
const http = require("http");
const os = require("os");
const path = require("path");
const { promisify } = require("util");

const run = promisify(execFile);

let config = {};
try {
  config = JSON.parse(fs.readFileSync(path.join(__dirname, "config.json"), "utf8"));
} catch {}
// An installed app belongs to the kk it was installed for, whatever the environment it is opened from says.
const home = config.home || process.env.KK_HOME || path.join(os.homedir(), ".kk");
const bin = config.bin || process.env.KK_BIN || "kk";
// The tests run the app without a window on the screen.
const unseen = !!process.env.KK_APP_HIDDEN;
const mac = process.platform === "darwin";
const stateFile = path.join(home, "app.yaml");
const socketPath = path.join(home, "app.sock");

app.setName(config.name || "kk");
app.setPath("userData", path.join(home, "app"));
// kk drives the pages of the browser over the DevTools protocol; Chromium writes the port into the user data.
app.commandLine.appendSwitch("remote-debugging-port", "0");
// The app is signed anew at every install, and the keychain would ask for its password each time.
app.commandLine.appendSwitch("use-mock-keychain");
app.commandLine.appendSwitch("password-store", "basic");
app.commandLine.appendSwitch("disable-blink-features", "AutomationControlled");
// A page of the browser keeps running while it is covered by kk's own page or the window is hidden: an agent uses it.
for (const name of ["disable-renderer-backgrounding", "disable-backgrounding-occluded-windows", "disable-background-timer-throttling"]) app.commandLine.appendSwitch(name);

const offlinePage = `<!doctype html><meta name="color-scheme" content="dark"><title>kk</title>
<style>body{margin:0;height:100vh;display:grid;place-content:center;gap:12px;text-align:center;font:14px system-ui}
button{font:inherit;padding:5px 12px;color:CanvasText;background:Canvas;border:1px solid GrayText;border-radius:0}</style>
<p>kk is not running.</p><p><button onclick="webkit.messageHandlers.kk.postMessage('retry')">Retry</button></p>`;

const darkDocuments = `if (document.contentType !== "text/html") {
  const style = document.createElement("style");
  style.textContent = ":root { color-scheme: dark; background: Canvas; }";
  document.head.append(style);
}`;

let win, ui, base, retry, opening, quitting;
const notifications = new Set();

// tabs holds the pages of each tab of the browser: its own and on top the windows that page opened. placed says where
// kk's page shows which tab, by the key of the place; a tab nobody shows lies under kk's page at the size of the settings.
const tabs = new Map();
const placed = new Map();
const shown = new Set();
let pageSize = { width: 1440, height: 900 };

function local(url) {
  try {
    const u = new URL(url);
    return u.protocol === "about:" || (!!base && u.origin === base);
  } catch {
    return false;
  }
}

// openLink opens an address in the user's browser. macOS hands it to any running copy of that browser, also to a headless
// one that some tool started, where nobody sees the page. A new copy passes it on to the one with the user's windows.
async function openLink(url) {
  if (mac && /^https?:/.test(url)) {
    const { path: browser } = await app.getApplicationInfoForProtocol(url);
    const { stdout } = await run("ps", ["-axww", "-o", "command="], { maxBuffer: 1 << 26 });
    const headless = stdout.split("\n").some((line) => line.startsWith(`${browser}/Contents/MacOS/`) && line.includes(" --headless"));
    if (headless) return run("open", ["-na", browser, "--args", url]);
  }
  return shell.openExternal(url);
}

// policy keeps a page of kk on kk: any other address opens in the user's browser.
function policy(contents) {
  contents.on("will-navigate", (e, url) => {
    if (local(url) || url.startsWith("data:")) return;
    e.preventDefault();
    openLink(url);
  });
  contents.setWindowOpenHandler(({ url }) => {
    if (local(url)) return { action: "allow", overrideBrowserWindowOptions: { autoHideMenuBar: true, backgroundColor: "#000" } };
    openLink(url);
    return { action: "deny" };
  });
  // A frame in kk's page holds an agent's HTML (kk:html) and stays on what kk gave it, so it cannot carry what it holds out.
  contents.on("will-frame-navigate", (e) => {
    if (!e.isMainFrame && !e.url.startsWith("about:")) e.preventDefault();
  });
  contents.on("did-create-window", (child) => policy(child.webContents));
  contents.on("dom-ready", () => contents.executeJavaScript(darkDocuments).catch(() => {}));
  contents.on("render-process-gone", () => contents.reload());
}

function connect() {
  clearTimeout(retry);
  execFile(bin, ["url"], { env: { ...process.env, KK_HOME: home } }, async (err, out) => {
    try {
      if (err) throw err;
      const url = new URL(out.trim());
      const probe = await fetch(new URL("/kk.svg", url), { cache: "no-store", signal: AbortSignal.timeout(2000) });
      if (probe.status !== 200) throw new Error("not kk");
      base = url.origin;
      await ui.webContents.loadURL(url.href);
    } catch {
      offline();
    }
  });
}

function offline() {
  if (ui.webContents.getURL().startsWith("data:")) return again();
  ui.webContents.loadURL("data:text/html," + encodeURIComponent(offlinePage)).then(again, again);
}

function again() {
  clearTimeout(retry);
  retry = setTimeout(connect, 2000);
}

function reveal() {
  if (unseen) return;
  win.show();
  win.focus();
}

function open() {
  if (!opening || !local(ui.webContents.getURL()) || ui.webContents.isLoading()) return;
  ui.webContents.executeJavaScript(`dispatchEvent(new CustomEvent("kk:open", { detail: ${JSON.stringify(opening)} }))`).catch(() => {});
  opening = undefined;
}

function notify(n) {
  const note = new Notification({ title: n.title ?? "", body: n.body ?? "" });
  notifications.add(note);
  note.on("click", () => {
    opening = n.conversation;
    reveal();
    open();
  });
  note.on("close", () => notifications.delete(note));
  note.show();
}

function savedFrame() {
  try {
    const n = fs.readFileSync(stateFile, "utf8").match(/^frame: (-?\d+) (-?\d+) (\d+) (\d+)$/m).slice(1).map(Number);
    const frame = { x: n[0], y: n[1], width: n[2], height: n[3] };
    const area = screen.getDisplayMatching(frame).workArea;
    const inside = frame.x < area.x + area.width && frame.x + frame.width > area.x && frame.y < area.y + area.height && frame.y + frame.height > area.y;
    return inside ? frame : {};
  } catch {
    return {};
  }
}

function saveFrame() {
  const f = win.getBounds();
  fs.writeFile(stateFile, `frame: ${f.x} ${f.y} ${f.width} ${f.height}\n`, () => {});
}

function createWindow() {
  win = new BaseWindow({ width: 1400, height: 900, ...savedFrame(), show: false, title: app.getName(), backgroundColor: "#000", autoHideMenuBar: true });
  ui = new WebContentsView({ webPreferences: { preload: path.join(__dirname, "preload.js"), spellcheck: false } });
  win.contentView.addChildView(ui);
  const fill = () => {
    const [width, height] = win.getContentSize();
    ui.setBounds({ x: 0, y: 0, width, height });
  };
  fill();
  win.on("resize", () => (fill(), saveFrame()));
  win.on("move", saveFrame);
  // On a Mac the app stays in the Dock without its window, and the pages of the browser stay open for the agents.
  win.on("close", (e) => {
    if (!mac || quitting) return;
    e.preventDefault();
    win.hide();
  });
  win.on("closed", () => app.quit());
  policy(ui.webContents);
  ui.webContents.on("did-fail-load", (_e, code, _text, _url, mainFrame) => mainFrame && code !== -3 && offline());
  ui.webContents.on("did-finish-load", open);
  // A page that loads anew places its tabs anew.
  ui.webContents.on("did-start-navigation", (details) => {
    if (!details.isMainFrame || details.isSameDocument) return;
    placed.clear();
    arrange();
  });
  if (!unseen) win.show();
  connect();
}

ipcMain.on("kk", (e, message) => {
  if (e.sender !== ui.webContents) return;
  if (message === "retry") return connect();
  if (message?.notify) return notify(message.notify);
  if (message?.browser) {
    const { key, id, rect } = message.browser;
    if (rect) placed.set(key, { id, rect });
    else placed.delete(key);
    arrange();
  }
});

// browserSession is the one profile every tab of the browser shares, with the user's sign-ins. Its pages name
// themselves as Chrome: some sites refuse to sign in to an app.
function browserSession() {
  const ses = session.fromPartition("persist:browser");
  if (!ses.kk) {
    ses.kk = true;
    ses.setUserAgent(ses.getUserAgent().replace(/ (Electron|kk)\/\S+/gi, ""));
    const allowed = ["clipboard-read", "clipboard-sanitized-write", "fullscreen"];
    ses.setPermissionRequestHandler((_contents, permission, answer) => answer(allowed.includes(permission)));
  }
  return ses;
}

// arrange puts every page where it belongs: the top page of a tab that kk's page shows lies over kk's page, in the
// place kk's page gave it; every other page lies under it.
function arrange() {
  if (!win || win.isDestroyed()) return;
  const places = new Map();
  for (const { id, rect } of placed.values()) places.set(id, rect);
  const zoom = ui.webContents.getZoomFactor();
  for (const [id, pages] of tabs) {
    pages.forEach((view, i) => {
      const rect = i === pages.length - 1 ? places.get(id) : undefined;
      if (rect) {
        const bounds = { x: Math.round(rect.x * zoom), y: Math.round(rect.y * zoom), width: Math.round(rect.width * zoom), height: Math.round(rect.height * zoom) };
        if (!shown.has(view)) {
          shown.add(view);
          win.contentView.addChildView(view);
        }
        if (JSON.stringify(view.getBounds()) !== JSON.stringify(bounds)) view.setBounds(bounds);
        return;
      }
      if (shown.delete(view)) {
        const focused = view.webContents.isFocused();
        win.contentView.addChildView(view, 0);
        if (focused) ui.webContents.focus();
      }
      const bounds = { x: 0, y: 0, ...pageSize };
      if (JSON.stringify(view.getBounds()) !== JSON.stringify(bounds)) view.setBounds(bounds);
    });
  }
}

// target returns the id the DevTools protocol knows a page by, which is how kk finds it.
function target(view) {
  return (view.target ??= (async () => {
    const d = view.webContents.debugger;
    d.attach();
    try {
      return (await d.sendCommand("Target.getTargetInfo")).targetInfo.targetId;
    } finally {
      d.detach();
    }
  })());
}

function addPage(id, view) {
  tabs.get(id).push(view);
  win.contentView.addChildView(view, 0);
  const contents = view.webContents;
  contents.setWindowOpenHandler(() => ({
    action: "allow",
    createWindow: (options) => {
      const page = new WebContentsView({ webContents: options.webContents });
      if (tabs.has(id)) addPage(id, page);
      else setImmediate(() => page.webContents.close());
      return page.webContents;
    },
  }));
  contents.on("destroyed", () => {
    shown.delete(view);
    if (!win.isDestroyed()) win.contentView.removeChildView(view);
    const pages = tabs.get(id);
    if (!pages?.includes(view)) return;
    pages.splice(pages.indexOf(view), 1);
    if (!pages.length) tabs.delete(id);
    arrange();
  });
  arrange();
}

async function openTab(id) {
  if (!tabs.has(id)) {
    tabs.set(id, []);
    const view = new WebContentsView({ webPreferences: { session: browserSession(), backgroundThrottling: false, spellcheck: false } });
    addPage(id, view);
    await view.webContents.loadURL("about:blank");
  }
  return targets(id);
}

const targets = (id) => Promise.all((tabs.get(id) ?? []).map(target));

function closeTab(id) {
  const pages = tabs.get(id) ?? [];
  tabs.delete(id);
  for (const view of pages) view.webContents.close();
}

// kk asks the app for tabs over a socket in the kk home: the DevTools protocol of an app cannot open a page.
function serve() {
  fs.rmSync(socketPath, { force: true });
  const server = http.createServer(async (req, res) => {
    const url = new URL(req.url, "http://app");
    const id = url.pathname.startsWith("/tabs/") ? decodeURIComponent(url.pathname.slice(6)) : "";
    const size = { width: Number(url.searchParams.get("width")), height: Number(url.searchParams.get("height")) };
    if (size.width && size.height) pageSize = size;
    let out = {};
    try {
      if (req.method === "POST" && id) out = { targets: await openTab(id) };
      else if (req.method === "DELETE" && id) closeTab(id);
      else if (req.method === "POST" && url.pathname === "/size") arrange();
      else if (req.method === "GET" && url.pathname === "/tabs") {
        for (const [tab, pages] of tabs) out[tab] = { targets: await targets(tab), shown: shown.has(pages.at(-1)) ? pages.at(-1).getBounds() : null };
      } else res.statusCode = 404;
    } catch (err) {
      res.statusCode = 500;
      out = { error: String(err?.message ?? err) };
    }
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(out));
  });
  server.listen(socketPath);
  app.on("quit", () => fs.rmSync(socketPath, { force: true }));
}

function menu() {
  const focused = () => webContents.getFocusedWebContents() ?? ui.webContents;
  const zoom = (change) => () => {
    const contents = focused();
    contents.setZoomFactor(change ? Math.min(3, Math.max(0.5, contents.getZoomFactor() + change)) : 1);
    arrange();
  };
  // Reload loads the page of the browser the user is in, and otherwise kk's own page.
  const reload = () => {
    const contents = focused();
    if (contents !== ui.webContents) return contents.reload();
    if (local(contents.getURL())) contents.reload();
    else connect();
  };
  return Menu.buildFromTemplate([
    ...(mac ? [{ role: "appMenu" }] : []),
    { role: "editMenu" },
    {
      label: "View",
      submenu: [
        { label: "Reload", accelerator: "CmdOrCtrl+R", click: reload },
        { type: "separator" },
        { label: "Actual size", accelerator: "CmdOrCtrl+0", click: zoom(0) },
        { label: "Zoom in", accelerator: "CmdOrCtrl+=", click: zoom(0.1) },
        { label: "Zoom in", accelerator: "CmdOrCtrl+Plus", click: zoom(0.1), visible: false, acceleratorWorksWhenHidden: true },
        { label: "Zoom out", accelerator: "CmdOrCtrl+-", click: zoom(-0.1) },
        { type: "separator" },
        { role: "togglefullscreen" },
        { label: "Developer tools", accelerator: mac ? "Alt+Cmd+I" : "Ctrl+Shift+I", click: () => focused().openDevTools({ mode: "detach" }) },
      ],
    },
    { role: "windowMenu" },
  ]);
}

if (!app.requestSingleInstanceLock()) app.quit();
else {
  app.on("second-instance", reveal);
  app.on("activate", reveal);
  app.on("before-quit", () => (quitting = true));
  app.on("window-all-closed", () => app.quit());
  app.whenReady().then(() => {
    nativeTheme.themeSource = "dark";
    if (unseen) app.dock?.hide();
    Menu.setApplicationMenu(menu());
    createWindow();
    serve();
  });
}
