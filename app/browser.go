package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"
)

func (s *Server) browserSettings() map[string]string {
	st := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(s.store.dir, "browser.yaml")); err == nil {
		yaml.Unmarshal(data, &st)
	}
	return st
}

func (s *Server) handleSaveBrowserSettings(r *http.Request) (any, error) {
	var st map[string]string
	if err := json.NewDecoder(r.Body).Decode(&st); err != nil {
		return nil, fail(http.StatusBadRequest, "bad settings: %v", err)
	}
	data, err := yaml.Marshal(st)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(s.store.dir, "browser.yaml.*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	return map[string]int{"keys": len(st)}, os.Rename(tmp.Name(), filepath.Join(s.store.dir, "browser.yaml"))
}
