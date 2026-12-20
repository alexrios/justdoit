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
				if b, err := strconv.ParseBool(unquoteTOML(val)); err == nil {
					cfg.hideOnBlur = b
				}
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
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// resolveConfig builds the effective config with precedence:
// defaults (~/.config/jdi) < settings.toml < environment variables < CLI flags.
func resolveConfig(args []string, getenv func(string) string) (config, bool, error) {
	cfg := config{
		dataDir:    defaultConfigDir(),
		shortcut:   defaultBind,
		hideOnBlur: true,
	}

	fs := flag.NewFlagSet("jdi", flag.ContinueOnError)
	var showVersion bool
	var settingsPath string

	fs.StringVar(&settingsPath, "config", defaultSettingsPath(), "Path to settings.toml configuration file")
	fs.StringVar(&cfg.dataDir, "data-dir", cfg.dataDir, "Base directory for notes.txt, prompts/, sites.txt, and commands.txt")
	fs.StringVar(&cfg.notesPath, "file", "", "Path to zmenu-compatible snippets file (Label|Value per line)")
	fs.StringVar(&cfg.promptsDir, "prompts", "", "Directory of reusable prompt .md/.txt files")
	fs.StringVar(&cfg.sitesPath, "sites", "", "Path to bookmarks file (Label|URL|Description per line)")
	fs.StringVar(&cfg.commandsPath, "commands", "", "Path to saved commands file (Label|Command|Description per line)")
	fs.StringVar(&cfg.shortcut, "shortcut", cfg.shortcut, "Global shortcut to register (empty to disable)")
	fs.BoolVar(&cfg.showOnBoot, "show", false, "Show window immediately on startup")
	fs.BoolVar(&cfg.hideOnBlur, "hide-on-blur", cfg.hideOnBlur, "Hide window when it loses focus")
	fs.BoolVar(&showVersion, "version", false, "Print jdi version and exit")
	fs.BoolVar(&showVersion, "v", false, "Print jdi version and exit")

	if err := fs.Parse(args); err != nil {
		return cfg, false, err
	}
	if showVersion {
		return cfg, true, nil
	}

	// Track which flags were explicitly supplied so they override env and settings.toml.
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		explicit[f.Name] = true
	})

	// 1. Load settings.toml (ignore missing file if default path).
	if envCfg := getenv("JDI_CONFIG"); envCfg != "" && !explicit["config"] {
		settingsPath = expandPath(envCfg)
	}
	if settingsPath != "" {
		if err := applySettingsFile(&cfg, settingsPath, explicit); err != nil && !os.IsNotExist(err) {
			return cfg, false, fmt.Errorf("reading %s: %w", settingsPath, err)
		}
	}

	// 2. Environment variables override settings.toml (unless overridden by CLI flag).
	if v := getenv("JDI_DATA_DIR"); v != "" && !explicit["data-dir"] {
		cfg.dataDir = expandPath(v)
	}
	if v := getenv("JDI_SHORTCUT"); v != "" && !explicit["shortcut"] {
		cfg.shortcut = v
	}
	if v := getenv("JDI_HIDE_ON_BLUR"); v != "" && !explicit["hide-on-blur"] {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.hideOnBlur = b
		}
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
		cfg.commandsPath = filepath.Join(base, "commands.txt")
	}

	// Individual env vars always override settings.toml / dataDir, yield to explicit flags.
	if v := getenv("JDI_FILE"); v != "" && !explicit["file"] {
		cfg.notesPath = expandPath(v)
	}
	if v := getenv("JDI_PROMPTS_DIR"); v != "" && !explicit["prompts"] {
		cfg.promptsDir = expandPath(v)
	}
	if v := getenv("JDI_SITES_FILE"); v != "" && !explicit["sites"] {
		cfg.sitesPath = expandPath(v)
	}
	if v := getenv("JDI_COMMANDS_FILE"); v != "" && !explicit["commands"] {
		cfg.commandsPath = expandPath(v)
	}

	cfg.dataDir = base
	cfg.notesPath = expandPath(cfg.notesPath)
	cfg.promptsDir = expandPath(cfg.promptsDir)
	cfg.sitesPath = expandPath(cfg.sitesPath)
	cfg.commandsPath = expandPath(cfg.commandsPath)
	return cfg, false, nil
}
