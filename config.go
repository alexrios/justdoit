package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// version is set at build time via -ldflags "-X main.version=v0.1.0".
var version = "dev"

func defaultConfigDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "jdi")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "jdi")
	}
	return ".jdi"
}

func defaultSettingsPath() string {
	return filepath.Join(defaultConfigDir(), "settings.toml")
}

func expandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// applySettingsFile parses a minimal subset of TOML (sections, key=value,
// strings, bools, # comments) into cfg without adding external dependencies.
func applySettingsFile(cfg *config, path string, explicit map[string]bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	section := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(stripTOMLComment(scanner.Text()))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)

		fullKey := key
		if section != "" && section != "general" && section != "paths" {
			fullKey = section + "." + key
		}

		switch fullKey {
		case "data_dir":
			if !explicit["data-dir"] {
				cfg.dataDir = expandPath(unquoteTOML(val))
			}
		case "notes_file", "notes_path", "file":
			if !explicit["file"] {
				cfg.notesPath = expandPath(unquoteTOML(val))
				explicit["settings-file"] = true
			}
		case "prompts_dir", "prompts":
			if !explicit["prompts"] {
				cfg.promptsDir = expandPath(unquoteTOML(val))
				explicit["settings-prompts"] = true
			}
		case "sites_file", "sites_path", "sites":
			if !explicit["sites"] {
				cfg.sitesPath = expandPath(unquoteTOML(val))
				explicit["settings-sites"] = true
			}
		case "commands_file", "commands_path", "commands":
			if !explicit["commands"] {
				cfg.commandsPath = expandPath(unquoteTOML(val))
				explicit["settings-commands"] = true
			}
		case "shortcut":
			if !explicit["shortcut"] {
				cfg.shortcut = unquoteTOML(val)
			}
		case "hide_on_blur":
			if !explicit["hide-on-blur"] {
				b, err := strconv.ParseBool(unquoteTOML(val))
				if err != nil {
					return fmt.Errorf("invalid boolean for %s: %q: %w", fullKey, val, err)
				}
				cfg.hideOnBlur = b
			}
		case "log_jobs_to_stderr":
			if !explicit["log-jobs-to-stderr"] {
				b, err := strconv.ParseBool(unquoteTOML(val))
				if err != nil {
					return fmt.Errorf("invalid boolean for %s: %q: %w", fullKey, val, err)
				}
				cfg.logJobsToStderr = b
			}
		}
	}
	return scanner.Err()
}

func stripTOMLComment(s string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble && ch == '\\' {
			escaped = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
		} else if ch == '\'' && !inDouble {
			inSingle = !inSingle
		} else if ch == '#' && !inSingle && !inDouble {
			return s[:i]
		}
	}
	return s
}

func unquoteTOML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if s[0] == '"' && s[len(s)-1] == '"' {
			if u, err := strconv.Unquote(s); err == nil {
				return u
			}
			return s[1 : len(s)-1]
		}
		if s[0] == '\'' && s[len(s)-1] == '\'' {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func newConfigFlagSet(cfg *config, settingsPath *string, showVersion *bool) *flag.FlagSet {
	fs := flag.NewFlagSet("jdi", flag.ContinueOnError)
	fs.StringVar(settingsPath, "config", defaultSettingsPath(), "Path to settings.toml configuration file")
	fs.StringVar(&cfg.dataDir, "data-dir", cfg.dataDir, "Base directory for notes.txt, prompts/, sites.txt, and commands.json")
	fs.StringVar(&cfg.notesPath, "file", "", "Path to zmenu-compatible snippets file (Label|Value per line)")
	fs.StringVar(&cfg.promptsDir, "prompts", "", "Directory of reusable prompt .md/.txt files")
	fs.StringVar(&cfg.sitesPath, "sites", "", "Path to bookmarks file (Label|URL|Description per line)")
	fs.StringVar(&cfg.commandsPath, "commands", "", "Path to saved commands JSON file")
	fs.StringVar(&cfg.shortcut, "shortcut", cfg.shortcut, "Global shortcut to register (on macOS Alt = Option; empty to disable)")
	fs.BoolVar(&cfg.showOnBoot, "show", false, "Show window immediately on startup")
	fs.BoolVar(&cfg.hideOnBlur, "hide-on-blur", cfg.hideOnBlur, "Hide window when it loses focus")
	fs.BoolVar(&cfg.logJobsToStderr, "log-jobs-to-stderr", cfg.logJobsToStderr, "Tee command job output lines to stderr")
	fs.BoolVar(showVersion, "version", false, "Print jdi version and exit")
	fs.BoolVar(showVersion, "v", false, "Print jdi version and exit")
	return fs
}

// resolveConfig builds the effective config with precedence:
// defaults (~/.config/jdi) < settings.toml < environment variables < CLI flags.
// It returns the resolved config, first positional command (if any), whether
// --version/-v was passed, and any error.
func resolveConfig(args []string, lookupEnv func(string) (string, bool)) (config, string, bool, error) {
	cfg := config{
		dataDir:    defaultConfigDir(),
		shortcut:   defaultBind,
		hideOnBlur: true,
	}

	var showVersion bool
	var settingsPath string
	fs := newConfigFlagSet(&cfg, &settingsPath, &showVersion)

	if err := fs.Parse(args); err != nil {
		return cfg, "", false, err
	}
	cmd := ""
	if rest := fs.Args(); len(rest) > 0 {
		cmd = rest[0]
	}
	if showVersion || cmd == "version" {
		return cfg, cmd, showVersion, nil
	}

	// Track which flags were explicitly supplied so they override env and settings.toml.
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		explicit[f.Name] = true
	})

	// 1. Load settings.toml (ignore missing file only for default path).
	settingsPath = expandPath(settingsPath)
	configExplicit := explicit["config"]
	if envCfg, ok := lookupEnv("JDI_CONFIG"); ok && envCfg != "" && !explicit["config"] {
		settingsPath = expandPath(envCfg)
		configExplicit = true
	}
	if settingsPath != "" {
		if err := applySettingsFile(&cfg, settingsPath, explicit); err != nil {
			if configExplicit || !os.IsNotExist(err) {
				return cfg, "", false, fmt.Errorf("reading %s: %w", settingsPath, err)
			}
		}
	}

	// 2. Environment variables override settings.toml (unless overridden by CLI flag).
	if v, ok := lookupEnv("JDI_DATA_DIR"); ok && v != "" && !explicit["data-dir"] {
		cfg.dataDir = expandPath(v)
	}
	if v, ok := lookupEnv("JDI_SHORTCUT"); ok && !explicit["shortcut"] {
		cfg.shortcut = v
	}
	if v, ok := lookupEnv("JDI_HIDE_ON_BLUR"); ok && v != "" && !explicit["hide-on-blur"] {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, "", false, fmt.Errorf("invalid boolean for JDI_HIDE_ON_BLUR: %q: %w", v, err)
		}
		cfg.hideOnBlur = b
	}
	if v, ok := lookupEnv("JDI_LOG_JOBS_TO_STDERR"); ok && v != "" && !explicit["log-jobs-to-stderr"] {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, "", false, fmt.Errorf("invalid boolean for JDI_LOG_JOBS_TO_STDERR: %q: %w", v, err)
		}
		cfg.logJobsToStderr = b
	}

	// Derive individual paths from dataDir when not set explicitly.
	base := expandPath(cfg.dataDir)
	if base == "" {
		base = defaultConfigDir()
	}
	if !explicit["file"] && !explicit["settings-file"] {
		cfg.notesPath = filepath.Join(base, "notes.txt")
	}
	if !explicit["prompts"] && !explicit["settings-prompts"] {
		cfg.promptsDir = filepath.Join(base, "prompts")
	}
	if !explicit["sites"] && !explicit["settings-sites"] {
		cfg.sitesPath = filepath.Join(base, "sites.txt")
	}
	if !explicit["commands"] && !explicit["settings-commands"] {
		cfg.commandsPath = filepath.Join(base, "commands.json")
	}

	// Individual env vars always override settings.toml / dataDir, yield to explicit flags.
	if v, ok := lookupEnv("JDI_FILE"); ok && v != "" && !explicit["file"] {
		cfg.notesPath = expandPath(v)
	}
	if v, ok := lookupEnv("JDI_PROMPTS_DIR"); ok && v != "" && !explicit["prompts"] {
		cfg.promptsDir = expandPath(v)
	}
	if v, ok := lookupEnv("JDI_SITES_FILE"); ok && v != "" && !explicit["sites"] {
		cfg.sitesPath = expandPath(v)
	}
	if v, ok := lookupEnv("JDI_COMMANDS_FILE"); ok && v != "" && !explicit["commands"] {
		cfg.commandsPath = expandPath(v)
	}

	cfg.dataDir = base
	cfg.notesPath = expandPath(cfg.notesPath)
	cfg.promptsDir = expandPath(cfg.promptsDir)
	cfg.sitesPath = expandPath(cfg.sitesPath)
	cfg.commandsPath = expandPath(cfg.commandsPath)
	cfg.settingsPath = settingsPath
	return cfg, cmd, false, nil
}

// saveShortcutSetting persists shortcut into settings.toml while preserving
// existing comments and unrelated settings.
func saveShortcutSetting(path, shortcut string) error {
	if path == "" {
		path = defaultSettingsPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create settings dir: %w", err)
	}
	newLine := fmt.Sprintf("shortcut = %q", shortcut)

	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read settings: %w", err)
	}

	if err != nil || len(data) == 0 {
		return writeFileAtomic(path, []byte(newLine+"\n"), 0o600)
	}

	lines := strings.Split(string(data), "\n")
	section := ""
	lastMatch := -1
	hasOtherSection := false
	for i, raw := range lines {
		trimmed := strings.TrimSpace(stripTOMLComment(raw))
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			if section != "" && section != "general" && section != "paths" {
				hasOtherSection = true
			}
			continue
		}
		if section != "" && section != "general" && section != "paths" {
			continue
		}
		key, _, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		if strings.ToLower(strings.TrimSpace(key)) == "shortcut" {
			lastMatch = i
		}
	}
	if lastMatch >= 0 {
		lines[lastMatch] = newLine
	} else if hasOtherSection {
		// Prepend at root scope so the key is not captured by an unrelated trailing section.
		lines = append([]string{newLine}, lines...)
	} else if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = append(lines[:len(lines)-1], newLine, "")
	} else {
		lines = append(lines, newLine)
	}
	return writeFileAtomic(path, []byte(strings.Join(lines, "\n")), 0o600)
}
