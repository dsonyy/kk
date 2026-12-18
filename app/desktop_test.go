package main

import (
	"net/http"
	"os/exec"
	"testing"
)

// The app shells and the browser fetch the icon and the web manifest without the token cookie; everything else still needs it.
func TestIconAndManifestNeedNoToken(t *testing.T) {
	e := newEnv(t)
	for path, want := range map[string]int{"/kk.svg": 200, "/manifest.json": 200, "/": 401, "/api/conversations": 401} {
		resp, err := http.Get("http://" + e.addr + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s without the token: %d, want %d", path, resp.StatusCode, want)
		}
	}
}

func TestDesktopAppParses(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("needs node")
	}
	for _, file := range []string{"main.js", "preload.js"} {
		if out, err := exec.Command("node", "--check", "../desktop/"+file).CombinedOutput(); err != nil {
			t.Errorf("desktop/%s: %v\n%s", file, err, out)
		}
	}
}
