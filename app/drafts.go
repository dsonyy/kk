package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"go.yaml.in/yaml/v3"
)

// A Draft is what the user wrote into a field and has not sent: its text, its files and, for a review comment, the lines it
// is about. The page names the field by its key.
type Draft struct {
	Text  string         `yaml:"text" json:"text"`
	Files []Attachment   `yaml:"files,omitempty" json:"files,omitempty"`
	Place map[string]any `yaml:"place,omitempty" json:"place,omitempty"`
}

var draftsMu sync.Mutex

func (s *Server) drafts() map[string]Draft {
	d := map[string]Draft{}
	if data, err := os.ReadFile(filepath.Join(s.store.dir, "drafts.yaml")); err == nil {
		yaml.Unmarshal(data, &d)
	}
	return d
}

func (s *Server) handleSaveDraft(r *http.Request) (any, error) {
	var req struct {
		Key string `json:"key"`
		Draft
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key == "" {
		return nil, fail(http.StatusBadRequest, "bad draft")
	}
	draftsMu.Lock()
	defer draftsMu.Unlock()
	all := s.drafts()
	if req.Text == "" && len(req.Files) == 0 {
		delete(all, req.Key)
	} else {
		all[req.Key] = req.Draft
	}
	data, err := yaml.Marshal(all)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(s.store.dir, "drafts.yaml.*")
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
	return map[string]bool{"ok": true}, os.Rename(tmp.Name(), filepath.Join(s.store.dir, "drafts.yaml"))
}
