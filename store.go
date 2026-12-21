package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"uuid"

	"github.com/egoist/mygo"
)

type entryKind int

const (
	kindSnippet entryKind = iota
	kindPrompt
	kindSite
	kindApp
	kindRun
	kindJob
	kindCommand
)

func (k entryKind) label() string {
	switch k {
	case kindSnippet:
		return "Snippet"
	case kindPrompt:
		return "Prompt"
	case kindSite:
		return "Site"
	case kindApp:
		return "App"
	case kindRun:
		return "Run"
	case kindJob:
		return "Job"
	case kindCommand:
		return "Saved"
	default:
		return ""
	}
}

type viewMode int

const (
	modeAll viewMode = iota
	modeSnippets
	modePrompts
	modeSites
	modeApps
	modeRun
)

var modeLabels = []string{"All", "Snippets", "Prompts", "Sites", "Apps", "Run"}

type entry struct {
	Kind        entryKind
	ID          string
	Title       string
	Detail      string // short single-line subtitle / preview
	Value       string // text copied or pasted into target box
	Tags        []string
	Source      string // e.g. "notes.txt", "review.md", "sample"
	Path        string // backing file path for editable prompts
	ReadOnly    bool
	IsSearch    bool   // true for site entries containing %s or {query}
	SearchQuery string // dynamic term extracted from the launcher input
	JobID       int    // backing job ID for kindJob entries
	JobStatus   jobStatus
	CommandID   string // stable ID in commands.json for kindCommand entries
	LineNum     int    // 1-based index in commands.json for editing/deleting
	App         *mygo.InstalledApp
	searchTitle string
	searchMeta  string
	searchBody  string
}

func (e *entry) index() {
	e.searchTitle = strings.ToLower(e.Title)
	e.searchMeta = strings.ToLower(strings.Join(append([]string{e.Detail, e.Source, e.Kind.label()}, e.Tags...), " "))
	if e.Kind == kindPrompt {
		e.searchBody = strings.ToLower(e.Value)
	} else {
		e.searchBody = ""
	}
}

var sampleSnippets = []entry{
	{Kind: kindSnippet, ID: "sample:snip:1", Title: "Email (example)", Detail: "you@example.com", Value: "you@example.com", Source: "sample", ReadOnly: true},
	{Kind: kindSnippet, ID: "sample:snip:2", Title: "Phone (example)", Detail: "+1 555-0199", Value: "+1 555-0199", Source: "sample", ReadOnly: true},
}

var samplePrompts = []entry{
	{
		Kind:   kindPrompt,
		ID:     "sample:prompt:1",
		Title:  "Code Review (Concise)",
		Detail: "Review diff for bugs, regressions, and simplicity",
		Tags:   []string{"code", "review"},
		Source: "sample",
		Value: strings.TrimSpace(`Review this diff with focus on:
1. Correctness bugs and edge cases
2. Missing tests or error handling
3. Unnecessary complexity or duplication

Skip style nits. Report only actionable findings with file:line references.`),
		ReadOnly: true,
	},
	{
		Kind:   kindPrompt,
		ID:     "sample:prompt:2",
		Title:  "Summarize for Executive",
		Detail: "3-bullet summary: decision, risk, next step",
		Tags:   []string{"writing", "summary"},
		Source: "sample",
		Value: strings.TrimSpace(`Summarize the text below in exactly 3 concise bullets:
- Context & decision
- Key risk or trade-off
- Next concrete action

Be direct and avoid filler.`),
		ReadOnly: true,
	},
	{
		Kind:     kindPrompt,
		ID:       "sample:prompt:3",
		Title:    "Rewrite in Direct PT-BR",
		Detail:   "Clear, objective Brazilian Portuguese without fluff",
		Tags:     []string{"pt-br", "writing"},
		Source:   "sample",
		Value:    "Reescreva o texto abaixo em português do Brasil claro, direto e objetivo, mantendo todos os fatos técnicos e removendo preenchimento ou tom promocional.",
		ReadOnly: true,
	},
}

var sampleSites = []entry{
	{Kind: kindSite, ID: "sample:site:1", Title: "GitHub", Detail: "Code hosting and pull requests", Value: "https://github.com", Source: "sample", ReadOnly: true},
	{Kind: kindSite, ID: "sample:site:2", Title: "GitHub Search", Detail: "Search repos and code (type: github <term>)", Value: "https://github.com/search?q=%s", Source: "sample", ReadOnly: true, IsSearch: true},
	{Kind: kindSite, ID: "sample:site:3", Title: "Go Packages", Detail: "Search Go modules and docs (type: go <term>)", Value: "https://pkg.go.dev/search?q=%s", Source: "sample", ReadOnly: true, IsSearch: true},
}

func isSearchTemplate(u string) bool {
	return strings.Contains(u, "%s") || strings.Contains(u, "{query}")
}

// resolveSiteURL substitutes %s / {query} with the escaped search term,
// or returns a clean base URL when query is empty.
func resolveSiteURL(tmpl, query string) string {
	query = strings.TrimSpace(query)
	if !isSearchTemplate(tmpl) {
		return tmpl
	}
	if query != "" {
		esc := url.QueryEscape(query)
		out := strings.ReplaceAll(tmpl, "%s", esc)
		return strings.ReplaceAll(out, "{query}", esc)
	}
	// Empty query: remove the placeholder cleanly (e.g. "?q=%s" -> "").
	out := strings.ReplaceAll(tmpl, "%s", "")
	out = strings.ReplaceAll(out, "{query}", "")
	if u, err := url.Parse(out); err == nil {
		q := u.Query()
		for k, vs := range q {
			allEmpty := true
			for _, v := range vs {
				if v != "" {
					allEmpty = false
					break
				}
			}
			if allEmpty {
				q.Del(k)
			}
		}
		u.RawQuery = q.Encode()
		return u.String()
	}
	return out
}

func defaultNotesPath() string {
	return filepath.Join(defaultConfigDir(), "notes.txt")
}

func defaultPromptsDir() string {
	return filepath.Join(defaultConfigDir(), "prompts")
}

func defaultSitesPath() string {
	return filepath.Join(defaultConfigDir(), "sites.txt")
}

func defaultCommandsPath() string {
	return filepath.Join(defaultConfigDir(), "commands.json")
}

type savedCommand struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Command     string `json:"command"`
	Description string `json:"description,omitempty"`
}

func readSavedCommands(path string) ([]savedCommand, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var cmds []savedCommand
	if err := json.Unmarshal(raw, &cmds); err != nil {
		return nil, err
	}
	return cmds, nil
}

func writeSavedCommands(path string, cmds []savedCommand) error {
	if cmds == nil {
		cmds = []savedCommand{}
	}
	data, err := json.Marshal(&cmds, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// loadCommands parses a JSON array saved-commands file (commands.json).
func loadCommands(path string) ([]entry, string) {
	if path == "" {
		return nil, "no commands file"
	}
	base := filepath.Base(path)
	cmds, err := readSavedCommands(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, base + " (none yet)"
		}
		log.Printf("loading commands %s: %v", path, err)
		if strings.EqualFold(filepath.Ext(path), ".txt") {
			return nil, base + " (expected JSON)"
		}
		return nil, base + " (error)"
	}

	var out []entry
	for i, sc := range cmds {
		cmd := strings.TrimSpace(sc.Command)
		if cmd == "" {
			continue
		}
		title := cmp.Or(strings.TrimSpace(sc.Title), cmd)
		detail := cmp.Or(strings.TrimSpace(sc.Description), cmd)
		id := cmp.Or(sc.ID, fmt.Sprintf("%d", i+1))
		e := entry{
			Kind:      kindCommand,
			ID:        "cmd:" + id,
			Title:     title,
			Detail:    detail,
			Value:     cmd,
			Source:    base,
			Path:      path,
			CommandID: sc.ID,
			LineNum:   i + 1,
		}
		e.index()
		// Keep both command text and description searchable.
		e.searchMeta = strings.ToLower(strings.Join([]string{e.Detail, e.Value, e.Source, e.Kind.label()}, " "))
		out = append(out, e)
	}
	return out, base
}

// saveCommand appends a new command bookmark or replaces lineNum (1-based index into commands.json) atomically.
func saveCommand(path string, lineNum int, title, cmd, desc string) error {
	title = strings.TrimSpace(title)
	cmd = strings.TrimSpace(cmd)
	desc = strings.TrimSpace(desc)
	if title == "" {
		return errors.New("title is required")
	}
	if cmd == "" {
		return errors.New("command is required")
	}
	if path == "" {
		return errors.New("commands file path is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	cmds, err := readSavedCommands(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if lineNum >= 1 && lineNum <= len(cmds) {
		cmds[lineNum-1] = savedCommand{
			ID:          cmp.Or(cmds[lineNum-1].ID, uuid.New().String()),
			Title:       title,
			Command:     cmd,
			Description: desc,
		}
	} else {
		cmds = append(cmds, savedCommand{
			ID:          uuid.New().String(),
			Title:       title,
			Command:     cmd,
			Description: desc,
		})
	}
	return writeSavedCommands(path, cmds)
}

// deleteCommand removes the 1-based entry index from commands.json atomically.
func deleteCommand(path string, lineNum int) error {
	if path == "" || lineNum < 1 {
		return errors.New("invalid command reference")
	}
	cmds, err := readSavedCommands(path)
	if err != nil {
		return err
	}
	if lineNum > len(cmds) {
		return errors.New("command not found")
	}
	cmds = slices.Delete(cmds, lineNum-1, lineNum)
	return writeSavedCommands(path, cmds)
}

func normalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return raw
	}
	return "https://" + raw
}

// loadSites parses a newline-delimited bookmarks file.
// Supported formats per line:
//   - Label|URL|Description
//   - Label|URL
//   - URL
func loadSites(path string) ([]entry, string) {
	if path == "" {
		return cloneIndexed(sampleSites), "sample sites"
	}
	f, err := os.Open(path)
	if err != nil {
		return cloneIndexed(sampleSites), "sample (file missing)"
	}
	defer f.Close()

	base := filepath.Base(path)
	var out []entry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var title, rawURL, desc string
		if strings.Contains(line, "|") {
			parts := strings.SplitN(line, "|", 3)
			title = strings.TrimSpace(parts[0])
			rawURL = strings.TrimSpace(parts[1])
			if len(parts) == 3 {
				desc = strings.TrimSpace(parts[2])
			}
		} else {
			rawURL = line
			title = strings.TrimPrefix(strings.TrimPrefix(line, "https://"), "http://")
		}
		u := normalizeURL(rawURL)
		if u == "" {
			continue
		}
		if title == "" {
			title = u
		}
		detail := desc
		if detail == "" {
			detail = u
		}
		e := entry{
			Kind:       kindSite,
			ID:         fmt.Sprintf("site:%d:%s", lineNum, u),
			Title:      title,
			Detail:     detail,
			Value:      u,
			Source:     base,
			Path:       path,
			IsSearch:   isSearchTemplate(u),
			searchMeta: "",
		}
		e.index()
		// Ensure URL is always searchable even when a custom description is shown.
		e.searchMeta = strings.ToLower(strings.Join([]string{e.Detail, e.Value, e.Source, e.Kind.label()}, " "))
		out = append(out, e)
	}
	if err := scanner.Err(); err != nil || len(out) == 0 {
		return cloneIndexed(sampleSites), "sample (empty/error)"
	}
	return out, base
}

// loadSnippets parses a zmenu-compatible newline-delimited file.
// Lines use "Label|Value" (copying Value), or plain "Value" when no "|" is present.
func loadSnippets(path string) ([]entry, string) {
	if path == "" {
		return cloneIndexed(sampleSnippets), "sample snippets"
	}
	f, err := os.Open(path)
	if err != nil {
		return cloneIndexed(sampleSnippets), "sample (file missing)"
	}
	defer f.Close()

	base := filepath.Base(path)
	var out []entry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		title, val, ok := strings.Cut(line, "|")
		if ok {
			title = strings.TrimSpace(title)
			val = strings.TrimSpace(val)
			if title == "" {
				title = firstLine(val)
			}
			if val == "" {
				continue
			}
		} else {
			title = line
			val = line
		}
		e := entry{
			Kind:   kindSnippet,
			ID:     fmt.Sprintf("snip:%d:%s", lineNum, title),
			Title:  title,
			Detail: firstLine(val),
			Value:  val,
			Source: base,
			Path:   path,
		}
		e.index()
		out = append(out, e)
	}
	if err := scanner.Err(); err != nil || len(out) == 0 {
		return cloneIndexed(sampleSnippets), "sample (empty/error)"
	}
	return out, base
}

// loadPrompts reads .md and .txt files from dir.
// Optional frontmatter (title, desc, tags) is parsed; otherwise the first "# Heading"
// or filename becomes the prompt title.
func loadPrompts(dir string) ([]entry, string) {
	if dir == "" {
		return cloneIndexed(samplePrompts), "sample prompts"
	}
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return cloneIndexed(samplePrompts), "sample (folder missing)"
	}

	var out []entry
	for _, de := range dirEntries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".md" && ext != ".txt" {
			continue
		}
		fullPath := filepath.Join(dir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		e := parsePromptFile(fullPath, name, string(raw))
		if strings.TrimSpace(e.Value) == "" {
			continue
		}
		e.index()
		out = append(out, e)
	}

	slices.SortFunc(out, func(a, b entry) int {
		return cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})

	if len(out) == 0 {
		return cloneIndexed(samplePrompts), "sample (no prompts yet)"
	}
	return out, fmt.Sprintf("%d in %s", len(out), filepath.Base(dir))
}

func parsePromptFile(fullPath, fileName, raw string) entry {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	title := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	title = strings.ReplaceAll(title, "-", " ")
	title = strings.ReplaceAll(title, "_", " ")
	desc := ""
	var tags []string
	body := raw
	hasFrontmatterTitle := false

	if strings.HasPrefix(raw, "---\n") {
		if end := strings.Index(raw[4:], "\n---\n"); end >= 0 {
			meta := raw[4 : 4+end]
			body = strings.TrimLeft(raw[4+end+5:], "\n")
			for line := range strings.SplitSeq(meta, "\n") {
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				k = strings.ToLower(strings.TrimSpace(k))
				v = strings.TrimSpace(v)
				switch k {
				case "title":
					if v != "" {
						title = v
						hasFrontmatterTitle = true
					}
				case "desc", "description":
					desc = v
				case "tags":
					tags = parseTags(v)
				}
			}
		}
	}

	body = strings.TrimSpace(body)
	if !hasFrontmatterTitle {
		if lines := strings.Split(body, "\n"); len(lines) > 0 && strings.HasPrefix(lines[0], "# ") {
			if heading := strings.TrimSpace(strings.TrimPrefix(lines[0], "# ")); heading != "" {
				title = heading
				body = strings.TrimSpace(strings.Join(lines[1:], "\n"))
			}
		}
	}
	if desc == "" {
		desc = firstLine(body)
	}

	return entry{
		Kind:   kindPrompt,
		ID:     "prompt:" + fullPath,
		Title:  title,
		Detail: desc,
		Value:  body,
		Tags:   tags,
		Source: fileName,
		Path:   fullPath,
	}
}

func parseTags(s string) []string {
	s = strings.Trim(s, "[] ")
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var out []string
	for _, p := range parts {
		p = strings.Trim(strings.TrimSpace(p), `"'`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(slugRe.ReplaceAllString(b.String(), "-"), "-")
	if out == "" {
		return "prompt"
	}
	return out
}

// isPathInsideDir reports whether path resolves strictly inside dir
// after cleaning both paths as absolute paths.
func isPathInsideDir(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	absDir, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absDir, absPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// savePrompt writes a prompt markdown file atomically.
// If existingPath is non-empty and inside dir, it overwrites that file.
func savePrompt(dir, existingPath, title, desc, tagsRaw, body string) (string, error) {
	title = strings.TrimSpace(title)
	desc = strings.TrimSpace(desc)
	body = strings.TrimSpace(body)
	if title == "" {
		return "", errors.New("title is required")
	}
	if body == "" {
		return "", errors.New("prompt text is required")
	}
	if dir == "" {
		return "", errors.New("prompts directory is not configured")
	}
	if existingPath != "" && !isPathInsideDir(dir, existingPath) {
		return "", fmt.Errorf("prompt path %q is outside prompts directory %q", existingPath, dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}

	target := existingPath
	if target == "" {
		base := slugify(title)
		target = filepath.Join(dir, base+".md")
		for i := 2; ; i++ {
			if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
				break
			}
			target = filepath.Join(dir, fmt.Sprintf("%s-%d.md", base, i))
		}
	}

	tags := parseTags(tagsRaw)
	var content strings.Builder
	content.WriteString("---\n")
	fmt.Fprintf(&content, "title: %s\n", title)
	if desc != "" {
		fmt.Fprintf(&content, "desc: %s\n", desc)
	}
	if len(tags) > 0 {
		fmt.Fprintf(&content, "tags: %s\n", strings.Join(tags, ", "))
	}
	content.WriteString("---\n\n")
	content.WriteString(body)
	content.WriteByte('\n')

	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, []byte(content.String()), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return target, nil
}

func deletePrompt(path string) error {
	if path == "" {
		return errors.New("prompt has no backing file")
	}
	return os.Remove(path)
}

func appToEntry(app mygo.InstalledApp) entry {
	a := app
	e := entry{
		Kind:   kindApp,
		ID:     "app:" + app.ID + ":" + app.Path,
		Title:  app.Name,
		Detail: shortAppWhere(app),
		Value:  app.Name,
		Source: "app",
		Path:   app.Path,
		App:    &a,
	}
	e.index()
	return e
}

func shortAppWhere(app mygo.InstalledApp) string {
	if id := strings.TrimSuffix(app.ID, ".desktop"); id != "" {
		return id
	}
	return filepath.Base(app.Path)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

func cloneIndexed(src []entry) []entry {
	out := slices.Clone(src)
	for i := range out {
		out[i].index()
	}
	return out
}
