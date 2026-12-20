package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultCommandsPath(t *testing.T) {
	if got := filepath.Base(defaultCommandsPath()); got != "commands.json" {
		t.Fatalf("defaultCommandsPath() base = %q, want commands.json", got)
	}
}

func TestCommandsJSONRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands.json")

	// Missing file returns empty list cleanly.
	if got, src := loadCommands(path); len(got) != 0 || !strings.Contains(src, "none yet") {
		t.Fatalf("missing file: len=%d src=%q", len(got), src)
	}

	pipeCmd := "ps aux | grep foo | head -n 5"
	quotedCmd := `echo "hello 'world'" && printf '%s\n' "$HOME"`
	multiCmd := "cd /tmp\nls -la | wc -l"

	if err := saveCommand(path, 0, "Pipe check", pipeCmd, "Processes matching foo"); err != nil {
		t.Fatalf("saveCommand pipe: %v", err)
	}
	if err := saveCommand(path, 0, "Quotes", quotedCmd, ""); err != nil {
		t.Fatalf("saveCommand quotes: %v", err)
	}
	if err := saveCommand(path, 0, "Multiline", multiCmd, "Two lines"); err != nil {
		t.Fatalf("saveCommand multiline: %v", err)
	}

	got, src := loadCommands(path)
	if src != "commands.json" || len(got) != 3 {
		t.Fatalf("loadCommands = %d (%s), want 3 (commands.json)", len(got), src)
	}
	if got[0].Value != pipeCmd || got[0].Detail != "Processes matching foo" || got[0].CommandID == "" {
		t.Fatalf("entry[0] = %+v", got[0])
	}
	if got[0].ID != "cmd:"+got[0].CommandID || got[0].LineNum != 1 {
		t.Fatalf("entry[0] ids: ID=%q CommandID=%q LineNum=%d", got[0].ID, got[0].CommandID, got[0].LineNum)
	}
	if got[1].Value != quotedCmd || got[1].Detail != quotedCmd {
		t.Fatalf("entry[1] = %+v", got[1])
	}
	if got[2].Value != multiCmd {
		t.Fatalf("entry[2].Value = %q, want %q", got[2].Value, multiCmd)
	}

	// Edit in place by 1-based index preserves CommandID.
	origID := got[0].CommandID
	editedCmd := "ps aux --sort=-%mem | head -n 10"
	if err := saveCommand(path, got[0].LineNum, "Top memory", editedCmd, "Top 10 by RSS"); err != nil {
		t.Fatalf("saveCommand edit: %v", err)
	}
	got, _ = loadCommands(path)
	if len(got) != 3 || got[0].Title != "Top memory" || got[0].Value != editedCmd || got[0].CommandID != origID {
		t.Fatalf("after edit entry[0] = %+v (origID=%q)", got[0], origID)
	}

	// Delete middle entry by 1-based index.
	if err := deleteCommand(path, got[1].LineNum); err != nil {
		t.Fatalf("deleteCommand: %v", err)
	}
	got, _ = loadCommands(path)
	if len(got) != 2 || got[0].Title != "Top memory" || got[1].Title != "Multiline" || got[1].LineNum != 2 {
		t.Fatalf("after delete got = %+v", got)
	}
}

func TestLoadCommandsEmptyAndLegacyTxt(t *testing.T) {
	dir := t.TempDir()

	emptyPath := filepath.Join(dir, "commands.json")
	if err := os.WriteFile(emptyPath, []byte("  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, src := loadCommands(emptyPath); len(got) != 0 || src != "commands.json" {
		t.Fatalf("empty json: len=%d src=%q", len(got), src)
	}

	legacyPath := filepath.Join(dir, "commands.txt")
	if err := os.WriteFile(legacyPath, []byte("Git|git status|desc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, src := loadCommands(legacyPath); len(got) != 0 || !strings.Contains(src, "expected JSON") {
		t.Fatalf("legacy txt: len=%d src=%q", len(got), src)
	}
	if err := saveCommand(legacyPath, 0, "New", "echo hi", ""); err == nil {
		t.Fatal("expected saveCommand to refuse overwriting non-JSON legacy file")
	}
}

func TestParsePromptFileFrontmatterTitleMatchesFilename(t *testing.T) {
	raw := "---\ntitle: code review\ndesc: Review checklist\n---\n\n# Heading Inside Body\n\nCheck edge cases.\n"
	e := parsePromptFile("/tmp/code-review.md", "code-review.md", raw)
	if e.Title != "code review" {
		t.Fatalf("Title = %q, want %q", e.Title, "code review")
	}
	if e.Value != "# Heading Inside Body\n\nCheck edge cases." {
		t.Fatalf("Value = %q, want heading preserved", e.Value)
	}
}

func TestParsePromptFileHeadingFallback(t *testing.T) {
	raw := "---\ndesc: No explicit title\n---\n\n# Derived Heading\n\nBody text.\n"
	e := parsePromptFile("/tmp/notes.md", "notes.md", raw)
	if e.Title != "Derived Heading" {
		t.Fatalf("Title = %q, want %q", e.Title, "Derived Heading")
	}
	if e.Value != "Body text." {
		t.Fatalf("Value = %q, want %q", e.Value, "Body text.")
	}
}

func TestSampleSnippetsEnglishPhone(t *testing.T) {
	var found bool
	for _, s := range sampleSnippets {
		if strings.Contains(s.Title, "Telefone") {
			t.Fatalf("unexpected Portuguese sample title: %q", s.Title)
		}
		if s.Title == "Phone (example)" && s.Detail == "+1 555-0199" && s.Value == "+1 555-0199" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Phone (example) sample snippet not found in %+v", sampleSnippets)
	}
}
