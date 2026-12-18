package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type browser struct {
	t   *testing.T
	ctx context.Context
	ws  *websocket.Conn
	id  int
}

// chrome is a headless Chrome or Chromium with the given flags. On macOS Chrome lives in its app bundle, off PATH, and
// a symlink to it fails to start. Without a mock keychain it asks the user for the macOS keychain.
func chrome(t *testing.T, flags ...string) *exec.Cmd {
	t.Helper()
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			return exec.Command(path, append([]string{"--headless=new", "--remote-debugging-port=0", "--no-first-run", "--use-mock-keychain", "--password-store=basic"}, flags...)...)
		}
	}
	t.Skip("needs Chrome")
	return nil
}

// killChrome ends Chrome and its helpers, which outlive it for a moment and still write into the profile.
func killChrome(cmd *exec.Cmd) {
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	cmd.Wait()
	for end := time.Now().Add(10 * time.Second); syscall.Kill(-cmd.Process.Pid, 0) == nil && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
}

// newBrowser starts headless Chrome with the given flags and connects to its first page over the DevTools protocol.
func newBrowser(t *testing.T, flags ...string) *browser {
	t.Helper()
	profile := t.TempDir()
	cmd := chrome(t, append([]string{"--user-data-dir=" + profile, "about:blank"}, flags...)...)
	cmd.Env = append(os.Environ(), "HOME="+profile, "XDG_CONFIG_HOME="+profile, "XDG_CACHE_HOME="+profile)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killChrome(cmd) })
	var port string
	for scan := bufio.NewScanner(stderr); scan.Scan() && port == ""; {
		if m := regexp.MustCompile(`ws://127\.0\.0\.1:(\d+)/`).FindStringSubmatch(scan.Text()); m != nil {
			port = m[1]
		}
	}
	go io.Copy(io.Discard, stderr)
	resp, err := http.Get("http://127.0.0.1:" + port + "/json")
	if err != nil {
		t.Fatal(err)
	}
	var targets []struct{ Type, WebSocketDebuggerUrl string }
	json.NewDecoder(resp.Body).Decode(&targets)
	resp.Body.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	for _, target := range targets {
		if target.Type == "page" {
			ws, _, err := websocket.Dial(ctx, target.WebSocketDebuggerUrl, nil)
			if err != nil {
				t.Fatal(err)
			}
			ws.SetReadLimit(1 << 24)
			return &browser{t: t, ctx: ctx, ws: ws}
		}
	}
	t.Fatal("Chrome has no page")
	return nil
}

func (b *browser) call(method string, params any) json.RawMessage {
	b.t.Helper()
	b.id++
	data, _ := json.Marshal(map[string]any{"id": b.id, "method": method, "params": params})
	if err := b.ws.Write(b.ctx, websocket.MessageText, data); err != nil {
		b.t.Fatal(err)
	}
	for {
		_, data, err := b.ws.Read(b.ctx)
		if err != nil {
			b.t.Fatal(err)
		}
		var m struct {
			ID     int
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		json.Unmarshal(data, &m)
		if m.ID != b.id {
			continue
		}
		if m.Error != nil {
			b.t.Fatalf("%s: %s", method, m.Error.Message)
		}
		return m.Result
	}
}

func (b *browser) eval(expr string, out any) {
	b.t.Helper()
	var r struct {
		Result struct{ Value json.RawMessage }
	}
	json.Unmarshal(b.call("Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true}), &r)
	if err := json.Unmarshal(r.Result.Value, out); err != nil {
		b.t.Fatalf("%s: %v in %s", expr, err, r.Result.Value)
	}
}

func (b *browser) waitFor(what, expr string) {
	b.t.Helper()
	ok := false
	for deadline := time.Now().Add(10 * time.Second); !ok; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			b.t.Fatalf("timed out waiting for %s", what)
		}
		b.eval(expr, &ok)
	}
}

func (b *browser) open(url string, width, height int, reducedMotion bool) {
	b.t.Helper()
	b.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": 2, "mobile": false})
	value := ""
	if reducedMotion {
		value = "reduce"
	}
	b.call("Emulation.setEmulatedMedia", map[string]any{"features": []map[string]string{{"name": "prefers-reduced-motion", "value": value}}})
	b.call("Page.navigate", map[string]any{"url": url})
	b.waitFor("the sidebar", `!!document.querySelector("aside.sidebar .load")`)
}

// glenzProbe counts the frames the canvas draws, the animation frames the page asks for and the page maps it builds, one
// text range each. For each frame it keeps the solid's outline as drawn, uncut by the canvas: its left, right, top and bottom,
// and the time it was drawn in seconds.
//
// The animation frames come from a clock of the test's own, at 60 a second, which moves only when the test advances it: a
// headless Chrome on a busy machine gives far fewer frames and at uneven times, so its own clock would decide the outcome.
const glenzProbe = `window.draws = 0;
window.frames = 0;
window.maps = 0;
window.tick = 0;
let waiting = [];
let ids = 0;
window.requestAnimationFrame = (f) => (window.frames++, waiting.push([++ids, f]), ids);
window.cancelAnimationFrame = (id) => (waiting = waiting.filter(([i]) => i !== id));
const clock = () => (window.tick * 1000) / 60;
window.advance = (ms) => {
  for (const end = window.tick + Math.round((ms * 60) / 1000); window.tick < end; ) {
    window.tick++;
    const due = waiting;
    waiting = [];
    for (const [, f] of due) f(clock());
  }
  return true;
};
const count = (proto, name, counter, mine) => {
  const f = proto[name];
  proto[name] = function (...args) {
    if (mine(this)) window[counter]++;
    return f.apply(this, args);
  };
};
const glenz = (ctx) => ctx.canvas.classList.contains("glenz");
count(CanvasRenderingContext2D.prototype, "clearRect", "draws", glenz);
count(WebGL2RenderingContext.prototype, "drawArrays", "draws", glenz);
count(Document.prototype, "createRange", "maps", () => true);
window.spans = [];
const span = () => (window.spans.push({ l: Infinity, r: -Infinity, top: Infinity, b: -Infinity, t: clock() / 1000 }), window.spans.at(-1));
const point = (s, x, y) => Object.assign(s, { l: Math.min(s.l, x), r: Math.max(s.r, x), top: Math.min(s.top, y), b: Math.max(s.b, y) });
const watch = (proto, name, f) => {
  const g = proto[name];
  proto[name] = function (...args) {
    if (glenz(this)) f(...args);
    return g.apply(this, args);
  };
};
watch(CanvasRenderingContext2D.prototype, "clearRect", span);
for (const name of ["moveTo", "lineTo"]) watch(CanvasRenderingContext2D.prototype, name, (x, y) => point(window.spans.at(-1), x, y));
watch(WebGL2RenderingContext.prototype, "bufferData", (_, data) => {
  const s = span();
  for (let i = 0; i < data.length; i += 13) point(s, data[i], data[i + 1]);
});`

func (b *browser) counter(name string) int {
	b.t.Helper()
	var n int
	b.eval("window."+name, &n)
	return n
}

// advance moves the page's animation clock on by d.
func (b *browser) advance(d time.Duration) {
	b.t.Helper()
	b.eval(fmt.Sprintf("advance(%d)", d.Milliseconds()), new(bool))
}

// firstFrame advances the animation clock until a page just opened has drawn its first frame.
func (b *browser) firstFrame() {
	b.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); b.counter("draws") == 0; b.advance(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			b.t.Fatal("timed out waiting for the first frame")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (b *browser) countIn(name string, d time.Duration) int {
	b.t.Helper()
	before := b.counter(name)
	b.advance(d)
	return b.counter(name) - before
}

// checkBounces records the solid's outline for d and returns how high and low it was drawn in screenshots of the canvas
// of the given height. The outline touches both sides of the canvas, which are the inner sides of the sidebar, and never
// crosses them. Every hop reaches 72 px and lasts 19.04 s from peak to peak.
func (b *browser) checkBounces(width, height, floor float64, d time.Duration) (high, low float64) {
	b.t.Helper()
	b.eval(`window.spans = [], true`, new(bool))
	high, low = height, 0
	for at := time.Duration(0); at < d; at += 250 * time.Millisecond {
		b.advance(250 * time.Millisecond)
		img, _ := b.glenzShot()
		_, top, _, bottom := litBox(img, height)
		high, low = math.Min(high, top), math.Max(low, bottom)
	}
	var spans []struct{ L, R, B, T float64 }
	b.eval(`window.spans.filter((s) => s.l < Infinity)`, &spans)
	left, right := width, 0.0
	for _, s := range spans {
		if s.L < -0.01 || s.R > width+0.01 {
			b.t.Fatalf("the solid reaches from %.2f to %.2f px across, out of the %.0f px sidebar", s.L, s.R, width)
		}
		left, right = math.Min(left, s.L), math.Max(right, s.R)
	}
	if left > 1 || right < width-1 {
		b.t.Fatalf("the solid reaches from %.2f to %.2f px across, want touching both sides of the %.0f px sidebar", left, right, width)
	}
	var peaks, times []float64
	for i := 1; i+1 < len(spans); i++ {
		lift := floor - 1 - spans[i].B
		if lift > 1.5 && lift > floor-1-spans[i-1].B && lift >= floor-1-spans[i+1].B {
			peaks, times = append(peaks, lift), append(times, spans[i].T)
		}
	}
	if len(peaks) < int(d.Seconds()/19.04) {
		b.t.Fatalf("hops of %.1f px in %s, want one every 19.04 s", peaks, d)
	}
	for i, p := range peaks {
		if math.Abs(p-72) > 1 {
			b.t.Fatalf("hops of %.1f px, want every one 72 px", peaks)
		}
		if i > 0 && math.Abs(times[i]-times[i-1]-19.04) > 0.2 {
			b.t.Fatalf("hops peak at %.2f s, want 19.04 s apart", times)
		}
	}
	return high, low
}

func (b *browser) tab(name string) {
	b.t.Helper()
	b.eval(`[...document.querySelectorAll(".tabs .tab")].find((t) => t.textContent.trim() === "`+name+`").click(), true`, new(bool))
	time.Sleep(200 * time.Millisecond)
}

// glenzShot returns a screenshot of the canvas and how many of its pixels differ from the sidebar behind it. The rest of the
// sidebar is hidden for the shot, so the sessions and the system load under the overlay do not count.
func (b *browser) glenzShot() (image.Image, int) {
	b.t.Helper()
	var box struct{ X, Y, Width, Height float64 }
	b.eval(`(() => { const s = document.createElement("style"); s.id = "glenz-alone"; s.textContent = "aside.sidebar > :not(.glenz) { visibility: hidden !important; }"; document.head.append(s);
		const r = document.querySelector("canvas.glenz").getBoundingClientRect(); return { x: r.x, y: r.y, width: r.width, height: r.height }; })()`, &box)
	var shot struct{ Data []byte }
	json.Unmarshal(b.call("Page.captureScreenshot", map[string]any{"format": "png", "clip": map[string]any{"x": box.X, "y": box.Y, "width": box.Width, "height": box.Height, "scale": 1}}), &shot)
	b.eval(`document.getElementById("glenz-alone").remove(), true`, new(bool))
	img, err := png.Decode(bytes.NewReader(shot.Data))
	if err != nil {
		b.t.Fatal(err)
	}
	bg := img.At(0, 0)
	lit := 0
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			if img.At(x, y) != bg {
				lit++
			}
		}
	}
	return img, lit
}

// litBox returns the box of a canvas shot's drawn pixels, in CSS pixels from the canvas top left.
func litBox(img image.Image, height float64) (left, top, right, bottom float64) {
	b, bg, scale := img.Bounds(), img.At(0, 0), float64(img.Bounds().Dy())/height
	x0, y0, x1, y1 := b.Max.X, b.Max.Y, -1, -1
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.At(x, y) != bg {
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
			}
		}
	}
	return float64(x0-b.Min.X) / scale, float64(y0-b.Min.Y) / scale, float64(x1-b.Min.X+1) / scale, float64(y1-b.Min.Y+1) / scale
}

// tones returns the shares of a canvas shot's drawn pixels that are clearly light and near black.
func tones(img image.Image) (light, dark float64) {
	bg, drawn := img.At(0, 0), 0
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			if img.At(x, y) == bg {
				continue
			}
			r, g, b, _ := img.At(x, y).RGBA()
			l := (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)) / 257
			drawn++
			if l > 140 {
				light++
			} else if l < 60 {
				dark++
			}
		}
	}
	return light / float64(drawn), dark / float64(drawn)
}

func same(a, b image.Image) bool {
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			if a.At(x, y) != b.At(x, y) {
				return false
			}
		}
	}
	return true
}

// checkGlenz checks the animation in a browser started with the given flags and returns whether it drew with WebGL.
func checkGlenz(t *testing.T, flags ...string) bool {
	e := newSerialEnv(t)
	id := e.mustKK("new", "claude", "-C", e.work, "Under the glenz")
	b := newBrowser(t, flags...)
	b.call("Page.enable", nil)
	b.call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": glenzProbe})
	b.open(e.url, 1400, 900, false)
	b.firstFrame()
	var webgl bool
	b.eval(`!!document.querySelector("canvas.glenz").getContext("webgl2")`, &webgl)

	var size struct{ Width, Height, CanvasWidth, CanvasHeight, SidebarWidth, SidebarHeight, Groups, Below, Floor float64 }
	measure := `(() => { const c = document.querySelector("canvas.glenz"); const r = c.getBoundingClientRect(); const s = document.querySelector("aside.sidebar");
		const below = document.querySelector(".load").getBoundingClientRect().top;
		return { width: r.width, height: r.height, canvasWidth: c.width, canvasHeight: c.height, sidebarWidth: s.clientWidth, sidebarHeight: s.clientHeight,
			groups: document.querySelector(".groups").getBoundingClientRect().bottom, below, floor: below - r.top }; })()`
	b.eval(measure, &size)
	near := func(a, b float64) bool { return math.Abs(a-b) <= 1 }
	if !near(size.Width, size.SidebarWidth) || !near(size.Height, size.SidebarHeight) || !near(size.CanvasWidth, 2*size.Width) || !near(size.CanvasHeight, 2*size.Height) {
		t.Fatalf("the canvas does not cover the sidebar at the device pixel ratio: %+v", size)
	}
	if size.Groups != size.Below {
		t.Fatalf("the animation takes space between the session list and the system load: %+v", size)
	}

	first, lit := b.glenzShot()
	maps := b.counter("maps")
	if n := b.countIn("draws", 2*time.Second); n < 58 || n > 61 {
		t.Fatalf("%d frames in 2 s, want about 30 a second and never more", n)
	}
	if now, _ := b.glenzShot(); lit < 500 || same(first, now) {
		t.Fatalf("the solid is not drawn or does not move: %d pixels drawn", lit)
	}
	// Over two hops the solid stays in a low band just above the system load: the floor plus 72 px of travel and the solid's
	// own height as the wobble stretches it. Nothing is drawn below the floor, as the solid casts no shadow.
	high, low := b.checkBounces(size.Width, size.Height, size.Floor, 40*time.Second)
	if low > size.Floor || high < size.Floor-360 || low-high < 200 {
		t.Fatalf("the solid reaches from %.0f to %.0f px, want 200 px tall or more and within 360 px above the floor at %.0f", high, low, size.Floor)
	}
	if n := b.counter("maps") - maps; n != 0 {
		t.Fatalf("the page map was drawn %d times while nothing changed", n)
	}

	b.tab("Settings")
	if n := b.countIn("frames", time.Second); n != 0 {
		t.Fatalf("%d animation frames while the sidebar is hidden", n)
	}
	maps = b.counter("maps")
	b.tab(filepath.Base(e.work))
	if n := b.countIn("draws", time.Second); n == 0 {
		t.Fatal("the animation did not come back with the Agents tab")
	}
	b.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": 1300, "height": 900, "deviceScaleFactor": 2, "mobile": false})
	time.Sleep(200 * time.Millisecond)
	if n := b.counter("maps") - maps; webgl && n == 0 || !webgl && n != 0 {
		t.Fatalf("the page map was drawn %d times after the tab changed and the window resized, with WebGL %v", n, webgl)
	}
	// A wider sidebar moves the walls with it.
	b.eval(`document.querySelector("aside.sidebar").style.width = "420px", true`, new(bool))
	time.Sleep(200 * time.Millisecond)
	b.eval(measure, &size)
	if !near(size.Width, size.SidebarWidth) || size.Width < 410 {
		t.Fatalf("the canvas does not follow the wider sidebar: %+v", size)
	}
	b.checkBounces(size.Width, size.Height, size.Floor, 20*time.Second)

	b.open(e.url, 1400, 600, false)
	b.firstFrame()
	if n := b.countIn("draws", time.Second); n == 0 {
		t.Fatal("the animation does not draw on a short window")
	}

	b.open(e.url, 1400, 900, true)
	b.waitFor("the still frame", "window.draws > 0")
	still, lit := b.glenzShot()
	if n := b.countIn("frames", time.Second); n != 0 || lit < 500 {
		t.Fatalf("under reduced motion: %d more frames, %d pixels drawn", n, lit)
	}
	if now, _ := b.glenzShot(); !same(still, now) {
		t.Fatal("the still frame changed under reduced motion")
	}
	// The light faces are clearly light and the dark ones near black, each a large part of the solid.
	if light, dark := tones(still); light < 0.25 || dark < 0.25 {
		t.Fatalf("%.0f%% of the solid is clearly light and %.0f%% near black, want at least 25%% each", light*100, dark*100)
	}
	b.eval(measure, &size)
	if _, top, right, bottom := litBox(still, size.Height); bottom > size.Floor || top < size.Floor-260 || right < size.Width-1 {
		t.Fatalf("the still frame spans %.0f to %.0f px down and ends %.0f px across, want resting on the floor at %.0f by the right wall at %.0f",
			top, bottom, right, size.Floor, size.Width)
	}

	b.open(e.url, 1400, 900, false)
	var tile struct {
		X, Y  float64
		Under bool
	}
	b.waitFor("the session card", `!!document.querySelector(".tile[data-chain='`+id+`']")`)
	b.eval(`(() => { const r = document.querySelector(".tile[data-chain='`+id+`']").getBoundingClientRect(); const x = r.x + r.width / 2, y = r.y + r.height / 2;
		const c = document.querySelector("canvas.glenz").getBoundingClientRect();
		return { x, y, under: x > c.left && x < c.right && y > c.top && y < c.bottom && getComputedStyle(document.querySelector("canvas.glenz")).zIndex > 0 }; })()`, &tile)
	if !tile.Under {
		t.Fatalf("the session card is not under the overlay: %+v", tile)
	}
	for _, kind := range []string{"mousePressed", "mouseReleased"} {
		b.call("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": tile.X, "y": tile.Y, "button": "left", "clickCount": 1})
	}
	b.waitFor("the session to open from a click through the overlay", `!!document.querySelector(".tile.on[data-chain='`+id+`']")`)
	b.firstFrame()
	b.checkDrag()
	return webgl
}

type outline struct{ L, R, Top, B float64 }

func (b *browser) outline() outline {
	b.t.Helper()
	var o outline
	b.eval(`window.spans.at(-1)`, &o)
	return o
}

// checkDrag picks the solid up by its middle, pulls it far above the session list and lets go. It stops at the top of the
// list in the middle of the sidebar, the press and the click after it reach nothing under the solid, and the solid falls
// from there.
func (b *browser) checkDrag() {
	b.t.Helper()
	var box struct{ Left, Top, Width, Groups float64 }
	b.eval(`(() => { const r = document.querySelector("canvas.glenz").getBoundingClientRect();
		return { left: r.left, top: r.top, width: r.width, groups: document.querySelector(".groups").getBoundingClientRect().top - r.top }; })()`, &box)
	b.eval(`window.clicks = 0, document.addEventListener("click", () => window.clicks++), true`, new(bool))
	o := b.outline()
	x, y := box.Left+(o.L+o.R)/2, box.Top+(o.Top+o.B)/2
	mouse := func(kind string, x, y float64, buttons int) {
		b.call("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": x, "y": y, "button": "left", "buttons": buttons, "clickCount": 1})
	}
	mouse("mousePressed", x, y, 1)
	to := box.Left + box.Width/2
	for i := 1; i <= 10; i++ {
		mouse("mouseMoved", x+(to-x)*float64(i)/10, y-float64(i)*100, 1)
		b.advance(20 * time.Millisecond)
	}
	b.advance(200 * time.Millisecond)
	held := b.outline()
	mouse("mouseReleased", to, y-1000, 0)
	if math.Abs(held.Top-box.Groups) > 2 || math.Abs((held.L+held.R)/2-box.Width/2) > 2 {
		b.t.Fatalf("the held solid reaches from %.0f px down, centred at %.0f px, want at the top of the session list at %.0f and centred at %.0f",
			held.Top, (held.L+held.R)/2, box.Groups, box.Width/2)
	}
	b.advance(3 * time.Second)
	if n := b.counter("clicks"); n != 0 {
		b.t.Fatalf("%d clicks reached the page from dragging the solid", n)
	}
	if now := b.outline(); now.B-held.B < 3 {
		b.t.Fatalf("the solid did not fall after it was let go: from %.0f to %.0f px down", held.B, now.B)
	}
}

// The machine's GPU draws with WebGL and reflects the page; without one the 2D canvas draws, as software WebGL is slower.
func TestGlenz(t *testing.T) {
	angle := "--use-angle=gl"
	if runtime.GOOS == "darwin" {
		angle = "--use-angle=metal"
	}
	webgl := checkGlenz(t, "--enable-gpu", "--ignore-gpu-blocklist", angle)
	t.Logf("drawn with WebGL: %v", webgl)
}

func TestGlenzWithoutWebGL(t *testing.T) {
	if checkGlenz(t, "--disable-3d-apis") {
		t.Fatal("drawn with WebGL although it is disabled")
	}
}
