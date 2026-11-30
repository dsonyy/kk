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

func TestDesktopShellsCompile(t *testing.T) {
	if _, err := exec.LookPath("swiftc"); err == nil {
		if out, err := exec.Command("swiftc", "-typecheck", "../desktop/kk.swift").CombinedOutput(); err != nil {
			t.Errorf("desktop/kk.swift: %v\n%s", err, out)
		}
	}
	if _, err := exec.LookPath("python3"); err == nil {
		if out, err := exec.Command("python3", "-c", "import ast, sys; ast.parse(open(sys.argv[1]).read())", "../desktop/kk.py").CombinedOutput(); err != nil {
			t.Errorf("desktop/kk.py: %v\n%s", err, out)
		}
	}
}
