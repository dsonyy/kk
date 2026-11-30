import { useEffect, useRef } from "preact/hooks";
import { Terminal as XTerm } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";

export function Terminal({ path }: { path: string }) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const css = getComputedStyle(document.documentElement);
    const term = new XTerm({
      fontFamily: css.getPropertyValue("--font-mono"),
      fontSize: 13,
      cursorBlink: true,
      // tmux keeps the scrollback, so the terminal needs no scrollbar.
      scrollback: 0,
      theme: { background: css.getPropertyValue("--bg"), foreground: css.getPropertyValue("--text") },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(box.current!);
    const url = `${location.protocol === "https:" ? "wss" : "ws"}://${location.host}${path}`;
    const encoder = new TextEncoder();
    let ws: WebSocket;
    let retry = 0;
    let first = true;
    const resize = () => {
      fit.fit();
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ cols: term.cols, rows: term.rows }));
    };
    // The server restarts on every redeploy; the terminal connects again and tmux redraws the screen.
    const connect = () => {
      let open = false;
      ws = new WebSocket(url);
      ws.binaryType = "arraybuffer";
      ws.onopen = () => {
        open = true;
        term.reset();
        resize();
        if (first) term.focus();
        first = false;
      };
      ws.onmessage = (e) => term.write(new Uint8Array(e.data));
      ws.onclose = () => {
        if (open) term.write("\r\n\x1b[2m[disconnected]\x1b[0m\r\n");
        retry = window.setTimeout(connect, 2000);
      };
    };
    connect();
    term.onData((d) => ws.readyState === WebSocket.OPEN && ws.send(encoder.encode(d)));
    const observer = new ResizeObserver(resize);
    observer.observe(box.current!);
    return () => {
      observer.disconnect();
      clearTimeout(retry);
      ws.onclose = null;
      ws.close();
      term.dispose();
    };
  }, [path]);
  return <div class="terminal" ref={box} />;
}
