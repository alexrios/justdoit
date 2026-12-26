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
	"runtime"
	"slices"
	"strings"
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
		return substituteSearchTemplate(tmpl, query)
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

func substituteSearchTemplate(tmpl, query string) string {
	// Split #fragment first so RFC 3986 path/fragment segments use PathEscape (%20)
	// and only the ?query segment uses QueryEscape (+).
	var fragPart string
	if hash := strings.IndexByte(tmpl, '#'); hash >= 0 {
		fragPart = tmpl[hash:]
		tmpl = tmpl[:hash]
		fragEsc := url.PathEscape(query)
		fragPart = strings.ReplaceAll(fragPart, "%s", fragEsc)
		fragPart = strings.ReplaceAll(fragPart, "{query}", fragEsc)
	}
	pathEsc := url.PathEscape(query)
	if q := strings.IndexByte(tmpl, '?'); q >= 0 {
		pathPart, queryPart := tmpl[:q], tmpl[q:]
		pathPart = strings.ReplaceAll(pathPart, "%s", pathEsc)
		pathPart = strings.ReplaceAll(pathPart, "{query}", pathEsc)
		qEsc := url.QueryEscape(query)
		queryPart = strings.ReplaceAll(queryPart, "%s", qEsc)
		queryPart = strings.ReplaceAll(queryPart, "{query}", qEsc)
		return pathPart + queryPart + fragPart
	}
	tmpl = strings.ReplaceAll(tmpl, "%s", pathEsc)
	tmpl = strings.ReplaceAll(tmpl, "{query}", pathEsc)
	return tmpl + fragPart
}

func defaultCommandsPath() string {
	return filepath.Join(defaultConfigDir(), "commands.json")
}

// writeFileAtomic writes data to a uniquely named temporary file in the same
// directory as path, sets perm, and atomically renames it into place.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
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
	return writeFileAtomic(path, data, 0o600)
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
	return saveCommandByID(path, "", lineNum, title, cmd, desc)
}

// saveCommandByID updates the saved command matching cmdID when non-empty,
// falling back to 1-based lineNum, or appends a new entry.
func saveCommandByID(path, cmdID string, lineNum int, title, cmd, desc string) error {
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

	idx := findSavedCommandIndex(cmds, cmdID, lineNum)
	if idx >= 0 {
		cmds[idx] = savedCommand{
			ID:          cmp.Or(cmds[idx].ID, uuid.New().String()),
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

func findSavedCommandIndex(cmds []savedCommand, cmdID string, lineNum int) int {
	if cmdID != "" {
		for i, sc := range cmds {
			if sc.ID == cmdID {
				return i
			}
		}
		return -1
	}
	if lineNum >= 1 && lineNum <= len(cmds) {
		return lineNum - 1
	}
	return -1
}

// deleteCommand removes the 1-based entry index from commands.json atomically.
func deleteCommand(path string, lineNum int) error {
	return deleteCommandByID(path, "", lineNum)
}

// deleteCommandByID removes the saved command matching cmdID when non-empty,
// falling back to 1-based lineNum, atomically.
func deleteCommandByID(path, cmdID string, lineNum int) error {
	if path == "" || (cmdID == "" && lineNum < 1) {
		return errors.New("invalid command reference")
	}
	cmds, err := readSavedCommands(path)
	if err != nil {
		return err
	}
	idx := findSavedCommandIndex(cmds, cmdID, lineNum)
	if idx < 0 {
		return errors.New("command not found")
	}
	cmds = slices.Delete(cmds, idx, idx+1)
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
	usedIDs := map[string]bool{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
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
			ID:         uniqueEntryID(usedIDs, "site:"+u),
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
	usedIDs := map[string]bool{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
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
			ID:     uniqueEntryID(usedIDs, "snip:"+title),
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

const maxSlugLen = 64

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	b.Grow(min(len(s), maxSlugLen))
	pendingDash := false
	for _, r := range s {
		isASCIIAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isASCIIAlnum {
			if pendingDash && b.Len() > 0 {
				if b.Len()+1 >= maxSlugLen {
					break
				}
				b.WriteByte('-')
			}
			if b.Len() >= maxSlugLen {
				break
			}
			b.WriteByte(byte(r))
			pendingDash = false
		} else if b.Len() > 0 {
			pendingDash = true
		}
	}
	out := strings.TrimRight(b.String(), "-")
	if out == "" {
		return "prompt"
	}
	return out
}

func splitPathComponents(p string) []string {
	// Normalize both '/' and '\' on Windows so intermediate forward-slash symlinks cannot evade Lstat.
	var parts []string
	for part := range strings.SplitSeq(filepath.ToSlash(p), "/") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

// resolvePathComponentwise resolves path strictly left-to-right like POSIX
// path traversal, expanding symlinks (including dangling ones) BEFORE
// evaluating ".." so "<symlink>/.." cannot collapse lexically.
func resolvePathComponentwise(p string) (string, error) {
	sep := string(filepath.Separator)
	if !filepath.IsAbs(p) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(p, sep) || strings.HasPrefix(p, "/") {
			// Volume-less rooted path on Windows (e.g. "\Windows\System32").
			p = filepath.VolumeName(wd) + p
		} else if v := filepath.VolumeName(p); v != "" {
			// Drive-relative path on Windows (e.g. "D:secret").
			base, err := filepath.Abs(v + ".")
			if err != nil {
				return "", err
			}
			p = base + sep + p[len(v):]
		} else {
			// Concatenate without filepath.Join so "<symlink>/.." is not pre-cleaned.
			p = wd + sep + p
		}
	}
	const maxSymlinkHops = 40
	hops := 0
	vol := filepath.VolumeName(p)
	cur := vol + sep
	rest := splitPathComponents(p[len(vol):])
	for len(rest) > 0 {
		comp := rest[0]
		rest = rest[1:]
		if comp == "" || comp == "." {
			continue
		}
		if comp == ".." {
			parent := filepath.Dir(cur)
			if len(parent) >= len(vol+sep) {
				cur = parent
			} else {
				cur = vol + sep
			}
			continue
		}
		next := filepath.Join(cur, comp)
		fi, err := os.Lstat(next)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				cur = next
				continue
			}
			return "", err
		}
		// On Windows (Go 1.23+), NTFS directory junctions report ModeIrregular instead of ModeSymlink,
		// as do non-link reparse points like OneDrive cloud placeholders (where Readlink returns ErrNotExist).
		isSymlink := fi.Mode()&os.ModeSymlink != 0
		isWinIrregular := !isSymlink && runtime.GOOS == "windows" && fi.Mode()&os.ModeIrregular != 0
		if isSymlink || isWinIrregular {
			target, err := os.Readlink(next)
			if err != nil {
				if isWinIrregular && errors.Is(err, os.ErrNotExist) {
					cur = next
					continue
				}
				return "", err
			}
			hops++
			if hops > maxSymlinkHops {
				return "", errors.New("too many levels of symbolic links")
			}
			if filepath.IsAbs(target) {
				tVol := filepath.VolumeName(target)
				vol = tVol
				cur = tVol + sep
				rest = append(splitPathComponents(target[len(tVol):]), rest...)
			} else if strings.HasPrefix(target, sep) || strings.HasPrefix(target, "/") {
				// Root-relative symlink target (e.g. "\outside\file" on Windows).
				cur = vol + sep
				rest = append(splitPathComponents(target), rest...)
			} else if tVol := filepath.VolumeName(target); tVol != "" {
				// Drive-relative symlink target on Windows (e.g. "D:outside\file").
				base, err := filepath.Abs(tVol + ".")
				if err != nil {
					return "", err
				}
				vol = tVol
				cur = tVol + sep
				prefix := append(splitPathComponents(base[len(tVol):]), splitPathComponents(target[len(tVol):])...)
				rest = append(prefix, rest...)
			} else {
				rest = append(splitPathComponents(target), rest...)
			}
			continue
		}
		cur = next
	}
	return filepath.Clean(cur), nil
}

// resolvePathInsideDir verifies that path resolves strictly inside dir
// following POSIX left-to-right symlink semantics (including dangling symlinks
// and "<symlink>/.."), returning the canonical resolved path.
func resolvePathInsideDir(dir, path string) (string, bool) {
	if dir == "" || path == "" {
		return "", false
	}
	absDir, err := resolvePathComponentwise(dir)
	if err != nil {
		return "", false
	}
	absPath, err := resolvePathComponentwise(path)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(absDir, absPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return absPath, true
}

// isPathInsideDir reports whether path resolves strictly inside dir.
func isPathInsideDir(dir, path string) bool {
	_, ok := resolvePathInsideDir(dir, path)
	return ok
}

// resolveUnlinkPathInsideDir resolves only the parent directory of path
// (without following a symlink at the final leaf), returning a safe path
// strictly inside dir so os.Remove unlinks a symlink itself rather than its target.
func resolveUnlinkPathInsideDir(dir, path string) (string, bool) {
	if dir == "" || path == "" {
		return "", false
	}
	sep := string(filepath.Separator)
	// Reject trailing separator (cannot unlink a directory path via leaf split).
	if strings.HasSuffix(path, sep) || strings.HasSuffix(path, "/") {
		return "", false
	}
	cut := strings.LastIndexAny(path, sep+"/")
	vol := filepath.VolumeName(path)
	if vol != "" && cut < len(vol) {
		// Reject drive-relative paths like "C:important.md".
		return "", false
	}
	var parent, base string
	if cut < 0 {
		parent, base = ".", path
	} else {
		parent, base = path[:cut], path[cut+1:]
		if parent == "" {
			parent = sep
		} else if vol != "" && cut == len(vol) {
			// Preserve root separator on Windows drive-root paths (e.g. "C:\file").
			parent = vol + sep
		}
	}
	if base == "" || base == "." || base == ".." || filepath.VolumeName(base) != "" {
		return "", false
	}
	absDir, err := resolvePathComponentwise(dir)
	if err != nil {
		return "", false
	}
	absParent, err := resolvePathComponentwise(parent)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(absDir, absParent)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+sep) {
		return "", false
	}
	return filepath.Join(absParent, base), true
}

func sanitizeFrontmatterField(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s))
}

// savePrompt writes a prompt markdown file atomically.
// If existingPath is non-empty and inside dir, it overwrites that file.
func savePrompt(dir, existingPath, title, desc, tagsRaw, body string) (string, error) {
	title = sanitizeFrontmatterField(title)
	desc = sanitizeFrontmatterField(desc)
	tagsRaw = sanitizeFrontmatterField(tagsRaw)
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
	var resolvedExisting string
	if existingPath != "" {
		var ok bool
		resolvedExisting, ok = resolvePathInsideDir(dir, existingPath)
		if !ok {
			return "", fmt.Errorf("prompt path %q is outside prompts directory %q", existingPath, dir)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	canonDir, err := resolvePathComponentwise(dir)
	if err != nil {
		return "", err
	}

	target := resolvedExisting
	if target == "" {
		base := slugify(title)
		const maxAttempts = 10000
		candidate := filepath.Join(canonDir, base+".md")
		for i := 2; i <= maxAttempts; i++ {
			_, err := os.Lstat(candidate)
			if errors.Is(err, os.ErrNotExist) {
				target = candidate
				break
			}
			if err != nil {
				return "", err
			}
			candidate = filepath.Join(canonDir, fmt.Sprintf("%s-%d.md", base, i))
		}
		if target == "" {
			return "", fmt.Errorf("could not allocate unique prompt filename for %q", title)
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

	if err := writeFileAtomic(target, []byte(content.String()), 0o600); err != nil {
		return "", err
	}
	return target, nil
}

func deletePrompt(dir, path string) error {
	if path == "" {
		return errors.New("prompt has no backing file")
	}
	target, ok := resolveUnlinkPathInsideDir(dir, path)
	if !ok {
		return fmt.Errorf("prompt path %q is outside prompts directory %q", path, dir)
	}
	return os.Remove(target)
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

func uniqueEntryID(used map[string]bool, base string) string {
	if !used[base] {
		used[base] = true
		return base
	}
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s#%d", base, n)
		if !used[cand] {
			used[cand] = true
			return cand
		}
	}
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
