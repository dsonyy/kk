package main

import (
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Settings is everything a user can change about kk. It lives in settings.yaml in the kk home.
// An environment variable, when set, wins over the file for that run.
type Settings struct {
	Addr                string   `yaml:"addr" json:"addr"`
	DefaultDir          string   `yaml:"default_dir" json:"default_dir"`
	SkillDirs           []string `yaml:"skill_dirs" json:"skill_dirs"`
	Coordinator         bool     `yaml:"coordinator" json:"coordinator"`
	CoordinatorModel    string   `yaml:"coordinator_model" json:"coordinator_model"`
	Source              string   `yaml:"source" json:"source"`
	StartTimeoutSeconds int      `yaml:"start_timeout_seconds" json:"start_timeout_seconds"`
	CompactAfterMinutes int      `yaml:"compact_after_minutes" json:"compact_after_minutes"`
	CompactTokens       int      `yaml:"compact_tokens" json:"compact_tokens"`
	// ReviewHarness and ReviewModel are the program and the model of the agents that answer review comments.
	ReviewHarness string `yaml:"review_harness" json:"review_harness"`
	ReviewModel   string `yaml:"review_model" json:"review_model"`
	// BrowserWidth and BrowserHeight are the size of a page in kk's browser, whatever the size of the panel that shows it.
	BrowserWidth  int `yaml:"browser_width" json:"browser_width"`
	BrowserHeight int `yaml:"browser_height" json:"browser_height"`
	// Notifications tells the user when a session waits for them or a konduktor wrote to them.
	Notifications bool `yaml:"notifications" json:"notifications"`

	// CoordinatorPrompt and WorkerPrompt hold only the user's own text. Empty means the built-in default, so a better
	// default reaches everyone who never edited it.
	CoordinatorPrompt string `yaml:"coordinator_prompt,omitempty" json:"coordinator_prompt"`
	WorkerPrompt      string `yaml:"worker_prompt,omitempty" json:"worker_prompt"`
}

// settingsEnv maps a setting to the environment variable that overrides it.
var settingsEnv = map[string]string{
	"addr": "KK_ADDR", "coordinator": "KK_NO_COORDINATOR", "source": "KK_SOURCE",
	"start_timeout_seconds": "KK_START_TIMEOUT", "compact_after_minutes": "KK_COMPACT_AFTER", "compact_tokens": "KK_COMPACT_TOKENS",
}

func settingsPath(dir string) string { return filepath.Join(dir, "settings.yaml") }

func loadSettings(dir string) Settings {
	h, _ := os.UserHomeDir()
	st := Settings{
		Addr: "127.0.0.1:7420", Coordinator: true, ReviewHarness: "claude", ReviewModel: "opus", Notifications: true, Source: filepath.Join(h, "repos", "kk"), SkillDirs: []string{},
		StartTimeoutSeconds: 20, CompactAfterMinutes: 55, CompactTokens: 50_000, BrowserWidth: 1440, BrowserHeight: 900,
	}
	if data, err := os.ReadFile(settingsPath(dir)); err == nil {
		yaml.Unmarshal(data, &st)
	}
	return st
}

func (st Settings) addr() string {
	if a := os.Getenv("KK_ADDR"); a != "" {
		return a
	}
	return st.Addr
}

func (st Settings) coordinator() bool {
	return st.Coordinator && os.Getenv("KK_NO_COORDINATOR") == ""
}

func (st Settings) source() string {
	if d := os.Getenv("KK_SOURCE"); d != "" {
		return d
	}
	return st.Source
}

func (st Settings) startTimeout() time.Duration {
	return envDuration("KK_START_TIMEOUT", time.Duration(st.StartTimeoutSeconds)*time.Second)
}

func (st Settings) compactAfter() time.Duration {
	return envDuration("KK_COMPACT_AFTER", time.Duration(st.CompactAfterMinutes)*time.Minute)
}

func (st Settings) compactTokens() int {
	if n, _ := strconv.Atoi(os.Getenv("KK_COMPACT_TOKENS")); n > 0 {
		return n
	}
	return st.CompactTokens
}

func (s *Server) cfg() Settings {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	return s.settings
}

type settingsView struct {
	Settings Settings `json:"settings"`
	// Env names the settings an environment variable overrides for this run.
	Env map[string]string `json:"env"`
	// Defaults holds the built-in prompts, which an empty prompt setting stands for.
	Defaults map[string]string `json:"defaults"`
	// Placeholders maps each placeholder of the prompts to what kk fills in.
	Placeholders map[string]string `json:"placeholders"`
}

// workerPromptMax keeps a launch under tmux's command size of 16 KB, next to the session's own prompt and the hooks.
const workerPromptMax = 8000

// override is what a prompt setting stores: nothing when the text is empty or the default.
func override(text, def string) string {
	if t := strings.TrimSpace(text); t == "" || t == strings.TrimSpace(def) {
		return ""
	}
	return text
}

func (s *Server) handleSettings(*http.Request) (any, error) {
	env := map[string]string{}
	for field, name := range settingsEnv {
		if os.Getenv(name) != "" {
			env[field] = name
		}
	}
	defaults := map[string]string{"coordinator_prompt": coordinatorPrompt, "worker_prompt": workerPrompt}
	return settingsView{s.cfg(), env, defaults, s.placeholders()}, nil
}

// changedSettings names the settings that differ between a and b, without their values.
func changedSettings(a, b Settings) []string {
	var ma, mb map[string]any
	da, _ := yaml.Marshal(a)
	db, _ := yaml.Marshal(b)
	yaml.Unmarshal(da, &ma)
	yaml.Unmarshal(db, &mb)
	var keys []string
	for k := range mb {
		if !reflect.DeepEqual(ma[k], mb[k]) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

func (s *Server) handleSaveSettings(r *http.Request) (any, error) {
	old := s.cfg()
	st := s.cfg()
	if err := decode(r, &st); err != nil {
		return nil, err
	}
	st.CoordinatorPrompt = override(st.CoordinatorPrompt, coordinatorPrompt)
	st.WorkerPrompt = override(st.WorkerPrompt, workerPrompt)
	if len(st.WorkerPrompt) > workerPromptMax {
		return nil, fail(400, "the worker prompt has %d bytes, at most %d fit on an agent's command line", len(st.WorkerPrompt), workerPromptMax)
	}
	if _, _, err := net.SplitHostPort(st.Addr); err != nil {
		return nil, fail(400, "address %q is not host:port", st.Addr)
	}
	if st.StartTimeoutSeconds < 1 || st.CompactAfterMinutes < 1 || st.CompactTokens < 1 {
		return nil, fail(400, "timeouts and the token limit must be positive")
	}
	if st.BrowserWidth < 320 || st.BrowserWidth > 3840 || st.BrowserHeight < 240 || st.BrowserHeight > 2160 {
		return nil, fail(400, "the browser page must be between 320x240 and 3840x2160")
	}
	claude, _ := findHarness("claude")
	if !slices.Contains(claude.Models, st.CoordinatorModel) {
		return nil, fail(400, "unknown konduktor model %q", st.CoordinatorModel)
	}
	if h, ok := findHarness(st.ReviewHarness); !ok || !slices.Contains(h.Models, st.ReviewModel) {
		return nil, fail(400, "unknown review agent program or model %q %q", st.ReviewHarness, st.ReviewModel)
	}
	dirs := []string{}
	for _, d := range st.SkillDirs {
		if d == "" {
			continue
		}
		dir, err := expandDir(d)
		if err != nil {
			return nil, err
		}
		dirs = append(dirs, dir)
	}
	st.SkillDirs = dirs
	if st.DefaultDir != "" {
		dir, err := expandDir(st.DefaultDir)
		if err != nil {
			return nil, err
		}
		st.DefaultDir = dir
	}
	data, err := yaml.Marshal(st)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(settingsPath(s.store.dir), data, 0o600); err != nil {
		return nil, err
	}
	s.settingsMu.Lock()
	s.settings = st
	s.settingsMu.Unlock()
	if keys := changedSettings(old, st); len(keys) > 0 {
		log.Printf("settings changed: %s", strings.Join(keys, ", "))
	}
	if old.BrowserWidth != st.BrowserWidth || old.BrowserHeight != st.BrowserHeight {
		go s.browser.resize()
	}
	if st.coordinator() {
		if err := s.ensureKonduktors(); err != nil {
			return nil, err
		}
	}
	return s.handleSettings(r)
}
