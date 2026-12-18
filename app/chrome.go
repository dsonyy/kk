package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"go.yaml.in/yaml/v3"
)

// cdp is a connection to Chrome over the DevTools protocol. Answers go back to the caller; events queue up for one
// reader, which must not wait for an answer itself.
type cdp struct {
	ws     *websocket.Conn
	mu     sync.Mutex
	next   int
	waits  map[int]chan cdpAnswer
	events chan cdpEvent
	gone   chan struct{}
}

type cdpAnswer struct {
	Result json.RawMessage
	Error  *struct {
		Message string `json:"message"`
	}
}

type cdpEvent struct {
	Session string
	Method  string
	Params  json.RawMessage
}

func dialCDP(url string) (*cdp, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(-1)
	c := &cdp{ws: ws, waits: map[int]chan cdpAnswer{}, events: make(chan cdpEvent, 4096), gone: make(chan struct{})}
	go c.read()
	return c, nil
}

func (c *cdp) read() {
	defer close(c.events)
	defer close(c.gone)
	defer c.ws.CloseNow()
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			return
		}
		var m struct {
			ID      int             `json:"id"`
			Session string          `json:"sessionId"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
			cdpAnswer
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.ID == 0 {
			c.events <- cdpEvent{m.Session, m.Method, m.Params}
			continue
		}
		c.mu.Lock()
		ch := c.waits[m.ID]
		delete(c.waits, m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- m.cdpAnswer
		}
	}
}

func (c *cdp) alive() bool {
	select {
	case <-c.gone:
		return false
	default:
		return true
	}
}

// call runs a DevTools command, in a page's session or, with an empty session, on the browser.
func (c *cdp) call(ctx context.Context, session, method string, params, out any) error {
	c.mu.Lock()
	c.next++
	id := c.next
	ch := make(chan cdpAnswer, 1)
	c.waits[id] = ch
	c.mu.Unlock()
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if session != "" {
		msg["sessionId"] = session
	}
	data, _ := json.Marshal(msg)
	// A cancelled write would close the connection for every tab, so the write has its own deadline.
	wctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := c.ws.Write(wctx, websocket.MessageText, data)
	cancel()
	if err == nil {
		select {
		case a := <-ch:
			if a.Error != nil {
				return errors.New(a.Error.Message)
			}
			if out != nil {
				return json.Unmarshal(a.Result, out)
			}
			return nil
		case <-ctx.Done():
			err = ctx.Err()
		case <-c.gone:
			err = errors.New("the browser went away")
		}
	}
	c.mu.Lock()
	delete(c.waits, id)
	c.mu.Unlock()
	return err
}

// post sends a DevTools command without waiting for its answer. Commands reach Chrome in the order they were sent.
func (c *cdp) post(session, method string, params any) {
	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	data, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params, "sessionId": session})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c.ws.Write(ctx, websocket.MessageText, data)
}

// attachChrome connects to the Chrome that runs on the user data in dir, which wrote its DevTools port there.
func attachChrome(dir string) (*cdp, error) {
	data, err := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
	if err != nil {
		return nil, err
	}
	port, path, found := strings.Cut(strings.TrimSpace(string(data)), "\n")
	if !found {
		return nil, errors.New("Chrome is still starting")
	}
	return dialCDP("ws://127.0.0.1:" + port + path)
}

// launchApp starts the kk app, whose Chromium is kk's browser, in the background and in a session of its own, so it
// outlives kk. The app's install wrote how it is started.
func launchApp(home string) error {
	var app struct {
		Command []string `yaml:"command"`
	}
	data, err := os.ReadFile(filepath.Join(home, "desktop.yaml"))
	if err == nil {
		err = yaml.Unmarshal(data, &app)
	}
	if err != nil || len(app.Command) == 0 {
		return errors.New("the browser needs the kk app, which just install installs")
	}
	cmd := exec.Command(app.Command[0], app.Command[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// askApp asks the kk app for something about its tabs, over the app's socket in the kk home. The DevTools protocol
// of an app cannot open a page, and only the app knows which page belongs to which tab.
func askApp(ctx context.Context, home, method, path string, out any) error {
	client := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(home, "app.sock"))
	}}}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, method, "http://app"+path, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("the kk app answered %s", resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// retireChrome closes the headless Chrome that was kk's browser before the app was, if it still runs.
func retireChrome(home string) {
	dir := filepath.Join(home, "chrome")
	c, err := attachChrome(dir)
	if err != nil {
		return
	}
	ctx, cancel := cdpContext()
	defer cancel()
	c.call(ctx, "", "Browser.close", nil, nil)
	os.Remove(filepath.Join(dir, "DevToolsActivePort"))
	log.Print("the browser of earlier versions closed")
}

// identity is how a page of kk's browser names itself to sites: as the Chrome it is, without the name of the app,
// which some sites refuse to sign in.
type identity struct {
	UserAgent string         `json:"userAgent"`
	Metadata  map[string]any `json:"userAgentMetadata"`
}

var appNames = regexp.MustCompile(`(?i) (Electron|kk)/\S+`)

func chromeIdentity(ctx context.Context, c *cdp) (identity, error) {
	var v struct {
		Product   string `json:"product"`
		UserAgent string `json:"userAgent"`
	}
	if err := c.call(ctx, "", "Browser.getVersion", nil, &v); err != nil {
		return identity{}, err
	}
	_, full, _ := strings.Cut(v.Product, "/")
	major, _, _ := strings.Cut(full, ".")
	platform, version := "Linux", "6.0.0"
	if runtime.GOOS == "darwin" {
		platform, version = "macOS", "15.0.0"
	}
	arch := "x86"
	if runtime.GOARCH == "arm64" {
		arch = "arm"
	}
	brands := func(v string) []map[string]string {
		return []map[string]string{{"brand": "Google Chrome", "version": v}, {"brand": "Chromium", "version": v}, {"brand": "Not?A_Brand", "version": "99"}}
	}
	return identity{appNames.ReplaceAllString(v.UserAgent, ""), map[string]any{
		"brands": brands(major), "fullVersionList": brands(full), "platform": platform, "platformVersion": version, "architecture": arch, "model": "", "mobile": false,
	}}, nil
}
