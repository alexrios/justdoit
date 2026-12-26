package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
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
	lookupEnv := func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}

	// CLI flag --prompts overrides everything; env overrides settings.toml; settings.toml overrides defaults.
	flagPrompts := filepath.Join(dir, "flag-prompts")
	cfg, cmd, showVer, err := resolveConfig([]string{"--prompts", flagPrompts}, lookupEnv)
	if err != nil {
		t.Fatalf("resolveConfig() error: %v", err)
	}
	if cmd != "" {
		t.Fatalf("cmd = %q, want empty", cmd)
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
	if cfg.logJobsToStderr {
		t.Fatalf("expected logJobsToStderr=false by default")
	}

	// --version flag returns showVersion=true.
	_, _, showVer, err = resolveConfig([]string{"--version"}, lookupEnv)
	if err != nil || !showVer {
		t.Fatalf("expected showVersion=true, err=%v", err)
	}
}

func TestResolveConfigEmptyShortcutEnv(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "settings.toml")
	if err := os.WriteFile(cfgFile, []byte("shortcut = \"Alt+Shift+Space\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"JDI_CONFIG":   cfgFile,
		"JDI_SHORTCUT": "",
	}
	lookupEnv := func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}

	cfg, _, _, err := resolveConfig(nil, lookupEnv)
	if err != nil {
		t.Fatalf("resolveConfig() error: %v", err)
	}
	if cfg.shortcut != "" {
		t.Fatalf("shortcut = %q, want empty (disabled)", cfg.shortcut)
	}
}

func TestResolveConfigMissingExplicitConfigErrors(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist.toml")
	noEnv := func(string) (string, bool) { return "", false }

	if _, _, _, err := resolveConfig([]string{"--config", missing}, noEnv); err == nil {
		t.Fatal("expected error for missing explicit --config")
	}

	env := map[string]string{"JDI_CONFIG": missing}
	lookupEnv := func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
	if _, _, _, err := resolveConfig(nil, lookupEnv); err == nil {
		t.Fatal("expected error for missing explicit JDI_CONFIG")
	}
}

func TestResolveConfigInvalidBooleans(t *testing.T) {
	dir := t.TempDir()
	noEnv := func(string) (string, bool) { return "", false }

	badHideTOML := filepath.Join(dir, "bad-hide.toml")
	if err := os.WriteFile(badHideTOML, []byte("hide_on_blur = \"notabool\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := resolveConfig([]string{"--config", badHideTOML}, noEnv); err == nil {
		t.Fatal("expected error for invalid hide_on_blur in settings.toml")
	}

	badLogTOML := filepath.Join(dir, "bad-log.toml")
	if err := os.WriteFile(badLogTOML, []byte("log_jobs_to_stderr = maybe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := resolveConfig([]string{"--config", badLogTOML}, noEnv); err == nil {
		t.Fatal("expected error for invalid log_jobs_to_stderr in settings.toml")
	}

	cfgFile := filepath.Join(dir, "empty.toml")
	if err := os.WriteFile(cfgFile, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}

	envBadHide := map[string]string{
		"JDI_CONFIG":       cfgFile,
		"JDI_HIDE_ON_BLUR": "nope",
	}
	if _, _, _, err := resolveConfig(nil, func(k string) (string, bool) { v, ok := envBadHide[k]; return v, ok }); err == nil {
		t.Fatal("expected error for invalid JDI_HIDE_ON_BLUR")
	}

	envBadLog := map[string]string{
		"JDI_CONFIG":             cfgFile,
		"JDI_LOG_JOBS_TO_STDERR": "nope",
	}
	if _, _, _, err := resolveConfig(nil, func(k string) (string, bool) { v, ok := envBadLog[k]; return v, ok }); err == nil {
		t.Fatal("expected error for invalid JDI_LOG_JOBS_TO_STDERR")
	}
}

func TestResolveConfigPositionalCommandsAndParseCommand(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "settings.toml")
	if err := os.WriteFile(cfgFile, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	noEnv := func(string) (string, bool) { return "", false }

	_, cmd, showVer, err := resolveConfig([]string{"--config", cfgFile, "version"}, noEnv)
	if err != nil {
		t.Fatalf("resolveConfig(--config version) error: %v", err)
	}
	if cmd != "version" {
		t.Fatalf("cmd = %q, want version", cmd)
	}
	if showVer {
		t.Fatal("expected showVersion=false for positional version command")
	}

	_, cmd, _, err = resolveConfig([]string{"--config", cfgFile, "--data-dir", dir, "reload"}, noEnv)
	if err != nil {
		t.Fatalf("resolveConfig(--data-dir reload) error: %v", err)
	}
	if cmd != "reload" {
		t.Fatalf("cmd = %q, want reload", cmd)
	}

	if got := parseCommand([]string{"/usr/bin/jdi", "--data-dir", "/tmp/x", "reload"}); got != "reload" {
		t.Fatalf("parseCommand = %q, want reload", got)
	}
	if got := parseCommand([]string{"jdi", "--config", "/tmp/settings.toml", "hide"}); got != "hide" {
		t.Fatalf("parseCommand = %q, want hide", got)
	}
	if got := parseCommand([]string{"jdi", "--show"}); got != "show" {
		t.Fatalf("parseCommand = %q, want show", got)
	}
	if got := parseCommand([]string{"jdi"}); got != "toggle" {
		t.Fatalf("parseCommand = %q, want toggle", got)
	}
}

func TestResolveConfigLogJobsToStderr(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "settings.toml")
	if err := os.WriteFile(cfgFile, []byte("log_jobs_to_stderr = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noEnv := func(string) (string, bool) { return "", false }

	// TOML enables it.
	cfg, _, _, err := resolveConfig([]string{"--config", cfgFile}, noEnv)
	if err != nil {
		t.Fatalf("resolveConfig(toml) error: %v", err)
	}
	if !cfg.logJobsToStderr {
		t.Fatal("expected logJobsToStderr=true from settings.toml")
	}

	// Env overrides TOML.
	env := map[string]string{
		"JDI_CONFIG":             cfgFile,
		"JDI_LOG_JOBS_TO_STDERR": "false",
	}
	lookupEnv := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	cfg, _, _, err = resolveConfig(nil, lookupEnv)
	if err != nil {
		t.Fatalf("resolveConfig(env) error: %v", err)
	}
	if cfg.logJobsToStderr {
		t.Fatal("expected logJobsToStderr=false from env override")
	}

	// Flag overrides env.
	cfg, _, _, err = resolveConfig([]string{"--log-jobs-to-stderr=true"}, lookupEnv)
	if err != nil {
		t.Fatalf("resolveConfig(flag) error: %v", err)
	}
	if !cfg.logJobsToStderr {
		t.Fatal("expected logJobsToStderr=true from flag override")
	}
}

func TestSaveShortcutSetting(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "nested", "settings.toml")

	// Create new file when missing.
	if err := saveShortcutSetting(cfgFile, "Alt+Space"); err != nil {
		t.Fatalf("saveShortcutSetting(new) error: %v", err)
	}
	noEnv := func(string) (string, bool) { return "", false }
	cfg, _, _, err := resolveConfig([]string{"--config", cfgFile}, noEnv)
	if err != nil {
		t.Fatalf("resolveConfig error: %v", err)
	}
	if cfg.shortcut != "Alt+Space" {
		t.Fatalf("shortcut = %q, want Alt+Space", cfg.shortcut)
	}

	// Update existing file preserving comments and unrelated keys.
	initial := "# my config\nhide_on_blur = false\nshortcut = \"Ctrl+Alt+Space\"\n"
	if err := os.WriteFile(cfgFile, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveShortcutSetting(cfgFile, "Cmd+Shift+Space"); err != nil {
		t.Fatalf("saveShortcutSetting(update) error: %v", err)
	}
	data, err := os.ReadFile(cfgFile)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if got != "# my config\nhide_on_blur = false\nshortcut = \"Cmd+Shift+Space\"\n" {
		t.Fatalf("unexpected settings.toml contents:\n%s", got)
	}

	// Disable shortcut with empty string.
	if err := saveShortcutSetting(cfgFile, ""); err != nil {
		t.Fatalf("saveShortcutSetting(disable) error: %v", err)
	}
	cfg, _, _, err = resolveConfig([]string{"--config", cfgFile}, noEnv)
	if err != nil {
		t.Fatalf("resolveConfig(disable) error: %v", err)
	}
	if cfg.shortcut != "" {
		t.Fatalf("shortcut = %q, want empty", cfg.shortcut)
	}
}

func TestResolveConfigHelp(t *testing.T) {
	noEnv := func(string) (string, bool) { return "", false }
	_, _, _, err := resolveConfig([]string{"--help"}, noEnv)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("resolveConfig(--help) err = %v, want flag.ErrHelp", err)
	}
}

func TestShortcutTextForOS(t *testing.T) {
	in := "Ctrl+Enter Ctrl+↵ Ctrl+N Ctrl+R Ctrl+V Ctrl+H"
	if got := shortcutTextForOS(in, "darwin"); got != "⌘↵ ⌘↵ ⌘N ⌘R ⌘V Ctrl+H" {
		t.Fatalf("darwin shortcutText = %q", got)
	}
	if got := shortcutTextForOS(in, "linux"); got != in {
		t.Fatalf("linux shortcutText = %q, want %q", got, in)
	}
}

func TestCommandPlaceholderForOS(t *testing.T) {
	if got := commandPlaceholderForOS("darwin"); strings.Contains(got, "journalctl") {
		t.Fatalf("darwin placeholder should not mention journalctl: %q", got)
	}
	if got := commandPlaceholderForOS("linux"); !strings.Contains(got, "journalctl") {
		t.Fatalf("linux placeholder should mention journalctl: %q", got)
	}
}
