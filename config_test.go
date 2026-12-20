package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveConfigPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "settings.toml")
	content := `
[general]
shortcut = "Alt+Shift+Space"
hide_on_blur = false

[paths]
data_dir = "` + filepath.Join(dir, "from-toml") + `"
sites_file = "` + filepath.Join(dir, "custom-sites.txt") + `"
`
	if err := os.WriteFile(cfgFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"JDI_CONFIG":       cfgFile,
		"JDI_FILE":         filepath.Join(dir, "env-notes.txt"),
		"JDI_SHORTCUT":     "Ctrl+Shift+Space",
		"JDI_HIDE_ON_BLUR": "true",
	}
	getenv := func(k string) string { return env[k] }

	// CLI flag --prompts overrides everything; env overrides settings.toml; settings.toml overrides defaults.
	flagPrompts := filepath.Join(dir, "flag-prompts")
	cfg, showVer, err := resolveConfig([]string{"--prompts", flagPrompts}, getenv)
	if err != nil {
		t.Fatalf("resolveConfig() error: %v", err)
	}
	if showVer {
		t.Fatal("expected showVersion=false")
	}
	if cfg.dataDir != filepath.Join(dir, "from-toml") {
		t.Fatalf("dataDir = %q", cfg.dataDir)
	}
	if cfg.notesPath != env["JDI_FILE"] {
		t.Fatalf("notesPath = %q, want %q", cfg.notesPath, env["JDI_FILE"])
	}
	if cfg.promptsDir != flagPrompts {
		t.Fatalf("promptsDir = %q, want %q", cfg.promptsDir, flagPrompts)
	}
	if cfg.sitesPath != filepath.Join(dir, "custom-sites.txt") {
		t.Fatalf("sitesPath = %q", cfg.sitesPath)
	}
	if cfg.commandsPath != filepath.Join(dir, "from-toml", "commands.json") {
		t.Fatalf("commandsPath = %q", cfg.commandsPath)
	}
	if cfg.shortcut != "Ctrl+Shift+Space" {
		t.Fatalf("shortcut = %q", cfg.shortcut)
	}
	if !cfg.hideOnBlur {
		t.Fatalf("expected hideOnBlur=true from env override")
	}

	// --version flag returns showVersion=true.
	_, showVer, err = resolveConfig([]string{"--version"}, getenv)
	if err != nil || !showVer {
		t.Fatalf("expected showVersion=true, err=%v", err)
	}
}
