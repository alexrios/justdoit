package main

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestLoadSnippetsZMenuFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	content := "# comment line\nPhone|+1 555-0199\nZip|94107\nplain line\n\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	got, src := loadSnippets(path)
	if src != "notes.txt" {
		t.Fatalf("source = %q, want notes.txt", src)
	}
	if len(got) != 3 {
		t.Fatalf("len(snippets) = %d, want 3", len(got))
	}
	if got[0].Title != "Phone" || got[0].Value != "+1 555-0199" {
		t.Fatalf("snippet[0] = %q -> %q", got[0].Title, got[0].Value)
	}
	if got[2].Title != "plain line" || got[2].Value != "plain line" {
		t.Fatalf("snippet[2] = %q -> %q", got[2].Title, got[2].Value)
	}
}

func TestPromptSaveLoadDeleteRoundTrip(t *testing.T) {
	dir := t.TempDir()
	savedPath, err := savePrompt(dir, "", "PR Review", "Check bugs and tests", "code, review", "Review this diff carefully.")
	if err != nil {
		t.Fatalf("savePrompt() error: %v", err)
	}

	got, _ := loadPrompts(dir)
	if len(got) != 1 {
		t.Fatalf("len(prompts) = %d, want 1", len(got))
	}
	if got[0].Title != "PR Review" || got[0].Detail != "Check bugs and tests" || got[0].Value != "Review this diff carefully." {
		t.Fatalf("unexpected prompt loaded: %+v", got[0])
	}
	if len(got[0].Tags) != 2 || got[0].Tags[0] != "code" || got[0].Tags[1] != "review" {
		t.Fatalf("unexpected tags: %+v", got[0].Tags)
	}

	if err := deletePrompt(dir, savedPath); err != nil {
		t.Fatalf("deletePrompt() error: %v", err)
	}
	got, _ = loadPrompts(dir)
	if len(got) == 0 || !got[0].ReadOnly {
		t.Fatalf("expected fallback sample prompts after deleting last file, got %+v", got)
	}
}

func TestPromptFrontmatterTitlePreservedOverHeading(t *testing.T) {
	raw := "---\ntitle: Short Title\ndesc: Summary\n---\n\n# Long Heading Inside Body\n\nDetails here.\n"
	e := parsePromptFile("/tmp/test.md", "test.md", raw)
	if e.Title != "Short Title" {
		t.Fatalf("Title = %q, want %q", e.Title, "Short Title")
	}
	if e.Value != "# Long Heading Inside Body\n\nDetails here." {
		t.Fatalf("Value unexpectedly stripped heading: %q", e.Value)
	}
}

func TestLoadSitesFormats(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sites.txt")
	content := "# bookmarks\nGitHub|github.com|Code hosting and PRs\nDocs|https://pkg.go.dev\nexample.org\n\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	got, src := loadSites(path)
	if src != "sites.txt" {
		t.Fatalf("source = %q, want sites.txt", src)
	}
	if len(got) != 3 {
		t.Fatalf("len(sites) = %d, want 3", len(got))
	}
	if got[0].Title != "GitHub" || got[0].Value != "https://github.com" || got[0].Detail != "Code hosting and PRs" {
		t.Fatalf("site[0] = %+v", got[0])
	}
	if got[1].Title != "Docs" || got[1].Value != "https://pkg.go.dev" {
		t.Fatalf("site[1] = %+v", got[1])
	}
	if got[2].Title != "example.org" || got[2].Value != "https://example.org" {
		t.Fatalf("site[2] = %+v", got[2])
	}

	// Matching by description works.
	filtered, _ := filterEntries(got, modeSites, "hosting")
	if len(filtered) != 1 || filtered[0].Title != "GitHub" {
		t.Fatalf("expected GitHub match by description, got %+v", filtered)
	}
}

func TestSiteSearchTemplates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sites.txt")
	content := "GitHub Search|https://github.com/search?q=%s|Search GitHub\nDocs|https://pkg.go.dev/search?q={query}\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	sites, _ := loadSites(path)
	if !sites[0].IsSearch || !sites[1].IsSearch {
		t.Fatalf("expected both sites to be detected as search templates: %+v", sites)
	}

	// Typing "<trigger> <term...>" extracts SearchQuery and resolves the URL.
	got, _ := filterEntries(sites, modeAll, "github mygo launcher")
	if len(got) == 0 || got[0].Title != "GitHub Search" || got[0].SearchQuery != "mygo launcher" {
		t.Fatalf("expected GitHub Search with query 'mygo launcher', got %+v", got)
	}
	if u := resolveSiteURL(got[0].Value, got[0].SearchQuery); u != "https://github.com/search?q=mygo+launcher" {
		t.Fatalf("resolved URL = %q", u)
	}

	// Empty query strips placeholder cleanly.
	if u := resolveSiteURL(sites[0].Value, ""); u != "https://github.com/search" {
		t.Fatalf("empty query URL = %q, want https://github.com/search", u)
	}

	// "{query}" placeholder works too.
	if u := resolveSiteURL(sites[1].Value, "http server"); u != "https://pkg.go.dev/search?q=http+server" {
		t.Fatalf("resolved {query} URL = %q", u)
	}
}

func TestCommandJobsRunBgFgAndCancel(t *testing.T) {
	mgr := newJobManager()
	doneCh := make(chan jobSnapshot, 4)
	mgr.onFinish = func(s jobSnapshot) { doneCh <- s }

	// 1. Quick command succeeds and captures stdout.
	id := mgr.start("echo hello-jdi")
	if id == 0 {
		t.Fatal("expected non-zero job ID")
	}
	snap := <-doneCh
	if snap.ID != id || snap.Status != jobDone || snap.ExitCode != 0 {
		t.Fatalf("unexpected snap: %+v", snap)
	}
	if snap.LastLine != "hello-jdi" {
		t.Fatalf("LastLine = %q, want hello-jdi", snap.LastLine)
	}

	// 2. Slow command stays running in bg and can be canceled cleanly.
	slowID := mgr.start("sleep 30")
	if mgr.runningCount() != 1 {
		t.Fatalf("runningCount = %d, want 1", mgr.runningCount())
	}
	mgr.cancel(slowID)
	slowSnap := <-doneCh
	if slowSnap.ID != slowID || slowSnap.Status != jobCanceled {
		t.Fatalf("expected canceled status, got %+v", slowSnap)
	}

	// 3. "$" is no longer a mode prefix; Ctrl+Enter runs plain queries and ignores prefixed queries.
	_, mode := filterEntries(nil, modeAll, "$ echo hi")
	if mode != modeAll {
		t.Fatalf("mode = %v, want modeAll (no $ prefix)", mode)
	}
	if !hasModePrefix(":tel") || !hasModePrefix(">review") || !hasModePrefix("w:github") || !hasModePrefix("a:fire") {
		t.Fatal("expected valid jdi prefixes to be detected")
	}
	if hasModePrefix("echo hi") || hasModePrefix("ls -la") {
		t.Fatal("expected plain shell commands not to match mode prefix")
	}
}

func TestCommandJobsPersistentLogsAndJournalTee(t *testing.T) {
	logDir := t.TempDir()
	var journal bytes.Buffer
	mgr := newJobManagerWithDir(logDir, &journal)
	doneCh := make(chan jobSnapshot, 2)
	mgr.onFinish = func(s jobSnapshot) { doneCh <- s }

	id := mgr.start("echo persist-me")
	snap := <-doneCh
	if snap.ID != id || snap.LogPath == "" {
		t.Fatalf("expected LogPath set, got %+v", snap)
	}

	logBytes, err := os.ReadFile(snap.LogPath)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	if !strings.Contains(string(logBytes), "persist-me") {
		t.Fatalf("log file missing output: %q", string(logBytes))
	}
	if !strings.Contains(journal.String(), "[jdi job#1] persist-me") {
		t.Fatalf("journal tee missing line: %q", journal.String())
	}

	// Simulate restart: a new manager loads history and log tail from index.json.
	mgr2 := newJobManagerWithDir(logDir, nil)
	reloaded, ok := mgr2.get(id)
	if !ok || reloaded.Command != "echo persist-me" || !strings.Contains(reloaded.Output, "persist-me") {
		t.Fatalf("expected reloaded job with output, got ok=%v snap=%+v", ok, reloaded)
	}

	// Removing the job deletes its backing log file.
	mgr2.remove(id)
	if _, err := os.Stat(snap.LogPath); !os.IsNotExist(err) {
		t.Fatalf("expected log file deleted after remove, err=%v", err)
	}
}

func TestSavedCommandsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands.json")

	// Save a new command bookmark with description.
	if err := saveCommand(path, 0, "Tail jdi logs", "journalctl --user -u jdi.service -f", "Follow live daemon logs"); err != nil {
		t.Fatalf("saveCommand create: %v", err)
	}
	got, src := loadCommands(path)
	if src != "commands.json" || len(got) != 1 {
		t.Fatalf("loadCommands = %d (%s)", len(got), src)
	}
	if got[0].Title != "Tail jdi logs" || got[0].Value != "journalctl --user -u jdi.service -f" || got[0].Detail != "Follow live daemon logs" {
		t.Fatalf("unexpected saved command: %+v", got[0])
	}

	// Verify a command containing a pipe round-trips cleanly.
	if err := saveCommand(path, 0, "Top procs", "ps aux | head -n 5", "Show first five processes"); err != nil {
		t.Fatalf("saveCommand pipe: %v", err)
	}
	got, _ = loadCommands(path)
	if len(got) != 2 || got[1].Value != "ps aux | head -n 5" {
		t.Fatalf("expected pipe command intact, got %+v", got)
	}
	if err := deleteCommand(path, got[1].LineNum); err != nil {
		t.Fatalf("deleteCommand pipe: %v", err)
	}
	got, _ = loadCommands(path)
	if len(got) != 1 {
		t.Fatalf("expected 1 command after deleting pipe command, got %+v", got)
	}

	// Edit its description in place.
	if err := saveCommand(path, got[0].LineNum, "Tail jdi logs", "journalctl --user -u jdi.service -f", "Follow logs including job tee output"); err != nil {
		t.Fatalf("saveCommand edit: %v", err)
	}
	got, _ = loadCommands(path)
	if len(got) != 1 || got[0].Detail != "Follow logs including job tee output" {
		t.Fatalf("expected updated description, got %+v", got)
	}

	// Search matches description and command text.
	found, _ := filterEntries(got, modeRun, "journalctl")
	hasSaved := false
	for _, e := range found {
		if e.Kind == kindCommand && e.Title == "Tail jdi logs" {
			hasSaved = true
		}
	}
	if !hasSaved {
		t.Fatalf("expected saved command match by command text, got %+v", found)
	}

	// Delete bookmark.
	if err := deleteCommand(path, got[0].LineNum); err != nil {
		t.Fatalf("deleteCommand: %v", err)
	}
	got, _ = loadCommands(path)
	if len(got) != 0 {
		t.Fatalf("expected 0 commands after delete, got %+v", got)
	}
}

func TestLauncherUIAndInteractions(t *testing.T) {
	dir := t.TempDir()
	notesPath := filepath.Join(dir, "notes.txt")
	promptsDir := filepath.Join(dir, "prompts")
	if err := os.WriteFile(notesPath, []byte("Email|alex@example.com\nPhone|+1 555-0199\nAddress|742 Evergreen Terrace, Springfield\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	l := newLauncher(config{notesPath: notesPath, promptsDir: promptsDir})
	l.jobs = newJobManager()
	l.rebuildAll()
	l.applyFilter()
	var copied, pasted string
	var hidden int
	l.onCopy = func(s string) { copied = s }
	l.onPaste = func(s string) { pasted = s }
	l.onHide = func() { hidden++ }

	tt := ui.NewTester(l.view, winWidth, winHeight)
	tt.SetDark(true)
	tt.Frame()

	// Accessibility audit: every button must have a non-empty name.
	for _, a := range tt.AccessAll() {
		if a.Role == ui.RoleButton && a.Name == "" {
			t.Errorf("unnamed button at %v", a.Bounds)
		}
	}

	// Capture default dark launcher snapshot if JDI_SNAPSHOT_DIR is set.
	if snapDir := os.Getenv("JDI_SNAPSHOT_DIR"); snapDir != "" {
		savePNG(t, tt.Image(), filepath.Join(snapDir, "launcher-all-dark.png"))
	}

	// Press Enter on first snippet (Email) -> should paste ONLY the value "alex@example.com".
	tt.Key(0, ui.KeyEnter)
	if pasted != "alex@example.com" {
		t.Fatalf("pasted = %q, want %q", pasted, "alex@example.com")
	}
	if hidden != 1 {
		t.Fatalf("hidden = %d, want 1", hidden)
	}

	// Tab to Snippets, then Tab to Prompts.
	tt.Key(0, ui.KeyTab)
	if l.mode != modeSnippets {
		t.Fatalf("mode after 1 Tab = %v, want modeSnippets", l.mode)
	}
	tt.Key(0, ui.KeyTab)
	if l.mode != modePrompts {
		t.Fatalf("mode after 2 Tabs = %v, want modePrompts", l.mode)
	}
	tt.Frame()

	if snapDir := os.Getenv("JDI_SNAPSHOT_DIR"); snapDir != "" {
		savePNG(t, tt.Image(), filepath.Join(snapDir, "launcher-prompts-dark.png"))
	}

	// Ctrl+Enter with a valid jdi prefix shows a warning and does not start a job.
	l.query = ">review"
	l.handleCtrlEnter()
	if l.statusMsg != "Not a runnable command (remove prefix first)" {
		t.Fatalf("expected not-runnable warning, got %q", l.statusMsg)
	}
	if l.activeJobID != 0 {
		t.Fatalf("expected no job started for prefixed query, got job %d", l.activeJobID)
	}
	l.query = ""
	l.statusMsg = ""

	// Cmd/Ctrl+Enter copies without auto-paste.
	tt.Key(ui.Cmd, ui.KeyEnter)
	if copied == "" {
		t.Fatalf("expected Cmd/Ctrl+Enter to copy prompt text")
	}

	// Open help cheat sheet overlay with Ctrl+H, capture snapshot, and close with Esc.
	tt.Key(ui.Ctrl, ui.KeyH)
	tt.Frame()
	if !l.showHelp {
		t.Fatal("expected Ctrl+H to open help overlay")
	}
	if snapDir := os.Getenv("JDI_SNAPSHOT_DIR"); snapDir != "" {
		savePNG(t, tt.Image(), filepath.Join(snapDir, "launcher-help-dark.png"))
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if l.showHelp {
		t.Fatal("expected Escape to close help overlay")
	}

	// Open New Prompt editor, save a prompt, and verify it appears.
	l.openNewPrompt()
	tt.Frame()
	if snapDir := os.Getenv("JDI_SNAPSHOT_DIR"); snapDir != "" {
		savePNG(t, tt.Image(), filepath.Join(snapDir, "launcher-editor-dark.png"))
	}
	l.editor.title = "Bug Report Summary"
	l.editor.tags = "bug, triage"
	l.editor.body = "Summarize steps to reproduce, expected vs actual behavior."
	l.saveEditor()
	tt.Frame()

	if l.editor.open {
		t.Fatalf("expected editor to close after save, err=%q", l.editor.errMsg)
	}
	sel, ok := l.selectedEntry()
	if !ok || sel.Title != "Bug Report Summary" {
		t.Fatalf("expected saved prompt selected, got ok=%v sel=%+v", ok, sel)
	}

	// Stress check: narrow width, high contrast, reduced transparency, text scale 1.5, inactive window.
	tt.SetSize(560, 400)
	tt.SetWindowActive(false)
	tt.SetPreferences(ui.Preferences{
		HighContrast:       true,
		ReduceTransparency: true,
		ReduceMotion:       true,
		TextScale:          1.5,
	})
	tt.Frame()

	// Layout shift check: async app load must not move the search input.
	tt.SetSize(winWidth, winHeight)
	tt.SetWindowActive(true)
	tt.SetPreferences(ui.Preferences{TextScale: 1.0})
	tt.Frame()
	before, ok := tt.Find("Search launcher")
	if !ok {
		t.Fatal("Search launcher input not found")
	}
	l.apps = []entry{appToEntry(mygo.InstalledApp{ID: "firefox.desktop", Name: "Firefox", Path: "/usr/share/applications/firefox.desktop"})}
	l.rebuildAll()
	l.applyFilter()
	tt.Frame()
	after, ok := tt.Find("Search launcher")
	if !ok {
		t.Fatal("Search launcher input not found after app load")
	}
	if before.X != after.X || before.Y != after.Y {
		t.Errorf("Search input shifted from (%.1f, %.1f) to (%.1f, %.1f)", before.X, before.Y, after.X, after.Y)
	}

	// Verify jobView renders a running job cleanly (live timer branch).
	l.setActiveJobID(l.jobs.start("sleep 5"))
	defer l.jobs.cancelAll()
	tt.Frame()
	if _, ok := tt.Find("Stop"); !ok {
		t.Error("expected Stop button in running jobView")
	}
	l.sendJobToBackground()
	tt.Frame()
}

func savePNG(t *testing.T, img *image.RGBA, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
