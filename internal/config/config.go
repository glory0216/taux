package config

import (
	"os"
	"path/filepath"
	"runtime"
	"time"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/glory0216/taux/internal/pricing"
	"github.com/glory0216/taux/internal/turn"
)

// Config is the top-level configuration loaded from ~/.config/taux/config.toml.
type Config struct {
	General   GeneralConfig   `toml:"general"`
	Providers ProvidersConfig `toml:"providers"`
	Tmux      TmuxConfig      `toml:"tmux"`
	Memorize  MemorizeConfig  `toml:"memorize"`
	Cleanup   CleanupConfig   `toml:"cleanup"`
	Pricing   PricingConfig   `toml:"pricing"`
	Turn      TurnConfig      `toml:"turn"`
}

type GeneralConfig struct {
	DefaultLimit       int  `toml:"default_limit"`
	CacheTTL           int  `toml:"cache_ttl"`
	NotifyDesktop      bool `toml:"notify_desktop"`
}

type ProvidersConfig struct {
	Enabled  []string      `toml:"enabled"`
	Claude   ClaudeConfig  `toml:"claude"`
	Cursor   CursorConfig  `toml:"cursor"`
	Aider    AiderConfig   `toml:"aider"`
	Codex    CodexConfig   `toml:"codex"`
	Gemini   GeminiConfig  `toml:"gemini"`
	OpenCode OpenCodeConfig `toml:"opencode"`
}

type ClaudeConfig struct {
	DataDir string `toml:"data_dir"`
}

type CursorConfig struct {
	DataDir string `toml:"data_dir"`
}

// defaultOpenCodeDataDir returns the default OpenCode data directory.
// OpenCode follows XDG on both Linux and macOS.
func defaultOpenCodeDataDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "opencode")
}

// DefaultCursorDataDir returns the platform-specific Cursor data directory.
func DefaultCursorDataDir() string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Cursor", "User")
	default: // linux
		return filepath.Join(home, ".config", "Cursor", "User")
	}
}

type TmuxConfig struct {
	StatusInterval  int                `toml:"status_interval"`
	StatusPosition  string             `toml:"status_position"`
	KeybindingList  TmuxKeybindingList `toml:"keybinding_list"`
}

type TmuxKeybindingList struct {
	Dashboard  string `toml:"dashboard"`
	ActiveList string `toml:"active_list"`
	Stats      string `toml:"stats"`
}

type MemorizeConfig struct {
	Dir string `toml:"dir"` // directory to save memorized sessions
}

type CleanupConfig struct {
	DefaultMaxAge string `toml:"default_max_age"`
}

type AiderConfig struct {
	ScanDirList []string `toml:"scan_dir_list"`
}

type CodexConfig struct {
	DataDir string `toml:"data_dir"` // default: ~/.codex (CODEX_HOME env takes priority)
}

type GeminiConfig struct {
	DataDir string `toml:"data_dir"` // default: ~/.gemini (GEMINI_HOME env takes priority)
}

type OpenCodeConfig struct {
	DataDir string `toml:"data_dir"` // default: ~/.local/share/opencode (OPENCODE_DATA_DIR env takes priority)
}

// TurnConfig configures the "My turn" screen and the report card it reads.
type TurnConfig struct {
	Label       string   `toml:"label"`        // card line: **<label>(<kind>):** <question>
	NoneWords   []string `toml:"none_words"`   // card values meaning nothing to do
	AnswerLabel string   `toml:"answer_label"` // answer line: **<answer_label>:** `<text>`
	AskWords    []string `toml:"ask_words"`    // used to guess when there is no card line
	StaleAfter  int      `toml:"stale_after"`  // hours idle before a session is folded
	TabTitle    string   `toml:"tab_title"`
}

// Labels returns the card words in the form the turn package takes.
func (t TurnConfig) Labels() turn.Labels {
	return turn.Labels{
		Turn:       t.Label,
		NoneWords:  t.NoneWords,
		Answer:     t.AnswerLabel,
		AskWords:   t.AskWords,
		StaleAfter: time.Duration(t.StaleAfter) * time.Hour,
	}
}

type PricingConfig struct {
	Override map[string]PricingOverride `toml:"override"`
}

type PricingOverride struct {
	Input      float64 `toml:"input"`       // $/MTok
	Output     float64 `toml:"output"`      // $/MTok
	CacheRead  float64 `toml:"cache_read"`  // $/MTok
	CacheWrite float64 `toml:"cache_write"` // $/MTok
}

// ToTokenPriceMap converts config pricing overrides to pricing package types.
func (pc *PricingConfig) ToTokenPriceMap() map[string]pricing.TokenPrice {
	if len(pc.Override) == 0 {
		return nil
	}
	result := make(map[string]pricing.TokenPrice, len(pc.Override))
	for model, o := range pc.Override {
		result[model] = pricing.TokenPrice{
			Input:      o.Input,
			Output:     o.Output,
			CacheRead:  o.CacheRead,
			CacheWrite: o.CacheWrite,
		}
	}
	return result
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		General: GeneralConfig{
			DefaultLimit:     20,
			CacheTTL:         10,
			NotifyDesktop: true,
		},
		Providers: ProvidersConfig{
			Enabled: []string{"claude", "cursor", "aider", "codex", "gemini"},
			Claude: ClaudeConfig{
				DataDir: "~/.claude",
			},
			Cursor: CursorConfig{
				DataDir: DefaultCursorDataDir(),
			},
			Aider: AiderConfig{
				ScanDirList: []string{},
			},
			Codex: CodexConfig{
				DataDir: "~/.codex",
			},
			Gemini: GeminiConfig{
				DataDir: "~/.gemini",
			},
			OpenCode: OpenCodeConfig{
				DataDir: defaultOpenCodeDataDir(),
			},
		},
		Tmux: TmuxConfig{
			StatusInterval: 10,
			StatusPosition: "right",
			KeybindingList: TmuxKeybindingList{
				Dashboard:  "H",
				ActiveList: "A",
				Stats:      "S",
			},
		},
		Memorize: MemorizeConfig{
			Dir: "~/.taux/memories",
		},
		Cleanup: CleanupConfig{
			DefaultMaxAge: "720h",
		},
		Turn: TurnConfig{
			Label:       "Your turn",
			NoneWords:   []string{"none"},
			AnswerLabel: "Answer",
			AskWords:    []string{"decision needed", "needs you"},
			StaleAfter:  24,
			TabTitle:    "My turn",
		},
	}
}

// ConfigPath returns the path to the config file.
func ConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "taux", "config.toml")
}

// Load reads the config from disk, falling back to defaults.
func Load() *Config {
	cfg := DefaultConfig()
	data, err := os.ReadFile(ConfigPath())
	if err != nil {
		return cfg
	}
	_ = toml.Unmarshal(data, cfg)
	return cfg
}

// Save writes the config to disk.
func Save(cfg *Config) error {
	path := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := toml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// ExpandPath resolves ~ to the user's home directory.
func ExpandPath(path string) string {
	if len(path) > 0 && path[0] == '~' {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, path[1:])
	}
	return path
}
